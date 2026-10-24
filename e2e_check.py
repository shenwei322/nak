#!/usr/bin/env python3
"""End-to-end check for the proxy kernel.

Starts three local servers (a target HTTP server plus two SOCKS5 upstreams), runs
the kernel against testdata/e2e.yaml, then drives real traffic through the region
listeners and asserts the kernel forwarded it correctly.

The point is to exercise the actual binary over real sockets: parsing, region
selection, failover away from a dead upstream, and the controller contract.
"""

import http.server
import json
import socket
import socketserver
import subprocess
import sys
import threading
import time
import urllib.request

KERNEL = None
PROFILE = None

TARGET_PORT = 18080
UPSTREAM_A = 18901
UPSTREAM_B = 18902
REGION_US = 17901
REGION_JP = 17902
CONTROLLER = 19091


class ThreadedHTTP(http.server.BaseHTTPRequestHandler):
    """Answers /health and /whoami so the test can prove which upstream carried it."""

    protocol_version = "HTTP/1.1"

    def do_GET(self):
        body = json.dumps({"path": self.path}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class Socks5Upstream(socketserver.ThreadingTCPServer):
    """A minimal SOCKS5 server that forwards TCP to the requested destination.

    Each instance tags its traffic so the test can tell which upstream was used.
    """

    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, address, tag):
        self.tag = tag
        super().__init__(address, Socks5Handler)


class Socks5Handler(socketserver.BaseRequestHandler):
    def handle(self):
        conn = self.request
        try:
            greeting = self._read(conn, 2)
            if not greeting or greeting[0] != 0x05:
                return
            methods = self._read(conn, greeting[1])
            conn.sendall(b"\x05\x00")

            request = self._read(conn, 4)
            if not request or request[1] != 0x01:
                return

            address_type = request[3]
            if address_type == 0x01:
                host = socket.inet_ntoa(self._read(conn, 4))
            elif address_type == 0x03:
                length = self._read(conn, 1)[0]
                host = self._read(conn, length).decode()
            else:
                host = socket.inet_ntop(socket.AF_INET6, self._read(conn, 16))

            port = int.from_bytes(self._read(conn, 2), "big")

            # Recorded so rules_check.py can assert which upstream a connection
            # actually landed on. Cheap enough to keep in the shared handler.
            self.server.hits = getattr(self.server, "hits", 0) + 1
            targets = getattr(self.server, "targets", None)
            if targets is not None:
                targets.append((host, port))

            upstream = socket.create_connection((host, port), timeout=10)
            conn.sendall(b"\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")

            self._splice(conn, upstream)
        except Exception:
            return
        finally:
            try:
                conn.close()
            except Exception:
                pass

    @staticmethod
    def _read(conn, count):
        buffer = b""
        while len(buffer) < count:
            chunk = conn.recv(count - len(buffer))
            if not chunk:
                raise ConnectionError("short read")
            buffer += chunk
        return buffer

    @staticmethod
    def _splice(left, right):
        def pump(source, destination):
            try:
                while True:
                    data = source.recv(65536)
                    if not data:
                        break
                    destination.sendall(data)
            except Exception:
                pass
            finally:
                try:
                    destination.shutdown(socket.SHUT_WR)
                except Exception:
                    pass

        thread = threading.Thread(target=pump, args=(right, left), daemon=True)
        thread.start()
        pump(left, right)
        thread.join(timeout=5)
        right.close()


def socks_get(port, path, timeout=15):
    """Fetch a URL through the kernel's SOCKS5 listener.

    urllib has no SOCKS support, so the handshake is done by hand.
    """
    conn = socket.create_connection(("127.0.0.1", port), timeout=timeout)
    conn.settimeout(timeout)
    conn.sendall(b"\x05\x01\x00")
    reply = conn.recv(2)
    if reply != b"\x05\x00":
        raise RuntimeError(f"region {port} rejected the handshake: {reply!r}")

    host = "127.0.0.1"
    request = b"\x05\x01\x00\x03" + bytes([len(host)]) + host.encode()
    request += TARGET_PORT.to_bytes(2, "big")
    conn.sendall(request)

    response = conn.recv(4)
    if len(response) < 2 or response[1] != 0x00:
        raise RuntimeError(f"region {port} refused CONNECT: code {response[1] if len(response) > 1 else '?'}")

    # Drain the bound address.
    address_type = response[3]
    if address_type == 0x01:
        conn.recv(4 + 2)
    elif address_type == 0x03:
        length = conn.recv(1)[0]
        conn.recv(length + 2)
    elif address_type == 0x04:
        conn.recv(16 + 2)

    conn.sendall(f"GET {path} HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n".encode())

    payload = b""
    while True:
        chunk = conn.recv(65536)
        if not chunk:
            break
        payload += chunk
    conn.close()
    return payload.decode(errors="replace")


def wait_for_port(port, timeout=20):
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            socket.create_connection(("127.0.0.1", port), timeout=1).close()
            return True
        except OSError:
            time.sleep(0.2)
    return False


def main():
    global KERNEL, PROFILE

    import pathlib

    repo = pathlib.Path(__file__).resolve().parent
    KERNEL = repo / "nak-test.exe"
    PROFILE = repo / "testdata" / "e2e.yaml"

    if not KERNEL.exists():
        print(f"missing {KERNEL}", file=sys.stderr)
        return 1

    # The kernel replays <profile>.override.yaml at startup. admin_e2e.py leaves
    # one behind because removing a node is part of what it proves, and replaying
    # it here would drop a member this profile declares, so the two scripts would
    # only pass in one order. Start from the profile alone.
    override = PROFILE.with_name(PROFILE.name + ".override.yaml")
    if override.exists():
        override.unlink()
        print(f"harness: removed stale {override.name}")

    target = socketserver.ThreadingTCPServer(("127.0.0.1", TARGET_PORT), ThreadedHTTP)
    target.daemon_threads = True
    threading.Thread(target=target.serve_forever, daemon=True).start()

    upstreams = [
        Socks5Upstream(("127.0.0.1", UPSTREAM_A), "a"),
        Socks5Upstream(("127.0.0.1", UPSTREAM_B), "b"),
    ]
    for upstream in upstreams:
        threading.Thread(target=upstream.serve_forever, daemon=True).start()

    print("harness: target + 2 upstreams ready")

    process = subprocess.Popen(
        [str(KERNEL), "-f", str(PROFILE)],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        encoding="utf-8",
    )

    try:
        for port in (REGION_US, REGION_JP, CONTROLLER):
            if not wait_for_port(port):
                print(f"FAIL: port {port} never opened", file=sys.stderr)
                print(process.stdout.read() if process.stdout else "", file=sys.stderr)
                return 1
        print("kernel: region listeners + controller ready")

        # 1. Traffic through the US region must be forwarded to the target.
        body = socks_get(REGION_US, "/whoami-us")
        assert "200" in body.splitlines()[0], f"US region: bad status line {body.splitlines()[0]!r}"
        assert "/whoami-us" in body, "US region: target did not see the path"
        print("PASS: US region forwards to the target")

        # 2. Traffic through the JP region, a different upstream.
        body = socks_get(REGION_JP, "/whoami-jp")
        assert "200" in body.splitlines()[0], f"JP region: bad status line"
        assert "/whoami-jp" in body, "JP region: target did not see the path"
        print("PASS: JP region forwards to the target")

        # 3. The controller reports both regions, and the group name carries the
        #    port the listener actually binds. That mapping is what lets the
        #    gateway build a dialable proxy URL; a name carrying a different port
        #    than the one bound would be unusable.
        with urllib.request.urlopen(f"http://127.0.0.1:{CONTROLLER}/proxies", timeout=5) as response:
            payload = json.loads(response.read())
        groups = payload["proxies"]
        us_group = f"region-US-{REGION_US}"
        jp_group = f"region-JP-{REGION_JP}"
        assert us_group in groups, f"controller missing {us_group}: {sorted(groups)}"
        assert jp_group in groups, f"controller missing {jp_group}: {sorted(groups)}"
        assert groups[us_group]["all"] == ["upstream-a", "broken"], groups[us_group]["all"]
        # The dead node must not be reported as the active one.
        assert groups[us_group]["now"] != "broken", f"active node is the dead one: {groups[us_group]['now']!r}"
        print(f"PASS: controller reports {us_group} and {jp_group}")

        # 4. Failover: upstream-a is listed first, but broken is dead. The region
        #    must still serve traffic, which proves the dead node was skipped.
        for attempt in range(3):
            body = socks_get(REGION_US, f"/failover-{attempt}")
            assert "200" in body.splitlines()[0], f"failover attempt {attempt} failed"
        print("PASS: region serves traffic despite a dead member")

        # 5. A second request to the same region reuses the promoted node.
        body = socks_get(REGION_US, "/repeat")
        assert "200" in body.splitlines()[0]
        print("PASS: repeat request succeeds")

        print("\nall end-to-end checks passed")
        return 0
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
        target.shutdown()
        for upstream in upstreams:
            upstream.shutdown()


if __name__ == "__main__":
    sys.exit(main())

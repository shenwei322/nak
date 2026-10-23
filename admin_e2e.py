#!/usr/bin/env python3
"""End-to-end check for the writable control API.

Starts two stand-in SOCKS5 upstreams, a target HTTP server, and the kernel, then
drives the admin endpoints the way a console would: add a node, route a region to
it, verify traffic really flows through the new node, pin a different one, remove
it, and confirm the refusal when the last member would disappear.

The point is to prove the write path changes behaviour, not merely that the
handler returned 200.
"""

import http.server
import json
import socket
import socketserver
import struct
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

KERNEL = "bin/nak.exe"
CONTROLLER = "127.0.0.1:19091"
REGION_PORT = 17901
JP_PORT = 17902
TARGET_PORT = 18080
UPSTREAM_A = 18901
UPSTREAM_B = 18902
UPSTREAM_C = 18903

failures = []


def check(name, condition, detail=""):
    if condition:
        print(f"  PASS  {name}")
    else:
        print(f"  FAIL  {name} {detail}")
        failures.append(name)


def free(port):
    with socket.socket() as probe:
        probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            probe.bind(("127.0.0.1", port))
            return True
        except OSError:
            return False


class TargetHandler(http.server.BaseHTTPRequestHandler):
    """Answers every request with a body naming the server, so a caller can tell
    which upstream carried it."""

    def do_GET(self):
        body = b"target-ok"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def serve_socks(port, tag):
    """A minimal SOCKS5 server that only supports CONNECT, which is all the kernel
    uses. It records the destinations it was asked for so a test can prove the
    connection took this path."""

    seen = []

    def handle(conn):
        try:
            conn.settimeout(10)
            head = conn.recv(2)
            if len(head) < 2 or head[0] != 5:
                return
            conn.recv(head[1])
            conn.sendall(b"\x05\x00")

            request = conn.recv(4)
            if len(request) < 4:
                return
            address_type = request[3]
            if address_type == 1:
                host = socket.inet_ntoa(conn.recv(4))
            elif address_type == 3:
                length = conn.recv(1)[0]
                host = conn.recv(length).decode()
            else:
                return
            port_number = struct.unpack(">H", conn.recv(2))[0]
            seen.append(f"{host}:{port_number}")

            upstream = socket.create_connection((host, port_number), timeout=10)
            conn.sendall(b"\x05\x00\x00\x01" + socket.inet_aton("0.0.0.0") + struct.pack(">H", 0))

            def pump(source, sink):
                try:
                    while True:
                        chunk = source.recv(65536)
                        if not chunk:
                            break
                        sink.sendall(chunk)
                except OSError:
                    pass
                finally:
                    try:
                        sink.shutdown(socket.SHUT_WR)
                    except OSError:
                        pass

            threading.Thread(target=pump, args=(conn, upstream), daemon=True).start()
            pump(upstream, conn)
        except OSError:
            pass
        finally:
            try:
                conn.close()
            except OSError:
                pass

    server = socketserver.ThreadingTCPServer(("127.0.0.1", port), None, bind_and_activate=False)
    server.allow_reuse_address = True
    server.server_bind()
    server.server_activate()

    class Handler(socketserver.BaseRequestHandler):
        def handle(self):
            handle(self.request)

    server.RequestHandlerClass = Handler
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return seen


def api(method, path, payload=None, secret=None):
    url = f"http://{CONTROLLER}{path}"
    data = json.dumps(payload).encode() if payload is not None else None
    request = urllib.request.Request(url, data=data, method=method)
    if data:
        request.add_header("Content-Type", "application/json")
    if secret:
        request.add_header("Authorization", f"Bearer {secret}")
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            return response.status, json.loads(response.read() or b"{}")
    except urllib.error.HTTPError as error:
        return error.code, json.loads(error.read() or b"{}")


def socks_get(port, host, target_port):
    """Fetch through the kernel's SOCKS listener, which is what a gateway does."""
    with socket.create_connection(("127.0.0.1", port), timeout=15) as conn:
        conn.sendall(b"\x05\x01\x00")
        if conn.recv(2) != b"\x05\x00":
            raise RuntimeError("socks greeting failed")

        encoded = host.encode()
        conn.sendall(b"\x05\x01\x00\x03" + bytes([len(encoded)]) + encoded + struct.pack(">H", target_port))
        reply = conn.recv(4)
        if len(reply) < 2 or reply[1] != 0:
            raise RuntimeError(f"socks connect failed: {reply!r}")
        if reply[3] == 1:
            conn.recv(4)
        elif reply[3] == 3:
            conn.recv(conn.recv(1)[0])
        conn.recv(2)

        conn.sendall(f"GET / HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\n\r\n".encode())
        chunks = []
        while True:
            chunk = conn.recv(65536)
            if not chunk:
                break
            chunks.append(chunk)
        return b"".join(chunks)


def main():
    for port in (REGION_PORT, JP_PORT, TARGET_PORT, UPSTREAM_A, UPSTREAM_B, UPSTREAM_C, 19091):
        if not free(port):
            print(f"port {port} is busy; stop the other process first")
            return 1

    target = http.server.ThreadingHTTPServer(("127.0.0.1", TARGET_PORT), TargetHandler)
    threading.Thread(target=target.serve_forever, daemon=True).start()

    seen_a = serve_socks(UPSTREAM_A, "a")
    seen_b = serve_socks(UPSTREAM_B, "b")
    seen_c = serve_socks(UPSTREAM_C, "c")

    kernel = subprocess.Popen(
        [KERNEL, "-f", "testdata/e2e.yaml"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )

    try:
        for _ in range(50):
            time.sleep(0.2)
            try:
                status, _ = api("GET", "/version")
                if status == 200:
                    break
            except OSError:
                continue
        else:
            print("kernel did not become ready")
            return 1

        print("== baseline ==")
        status, payload = api("GET", "/proxies")
        check("proxies lists both regions", status == 200 and len(payload["proxies"]) >= 2, payload)

        body = socks_get(REGION_PORT, "127.0.0.1", TARGET_PORT)
        check("baseline traffic flows", b"target-ok" in body, body[:80])

        print("== add a node and route a region to it ==")
        status, payload = api("POST", "/nodes", {
            "node": {"name": "upstream-c", "type": "socks5", "server": "127.0.0.1", "port": UPSTREAM_C},
            "region": "US",
        })
        check("add node accepted", status == 200 and payload.get("success") is True, payload)

        status, payload = api("POST", "/regions/members", {"region": "US", "members": ["upstream-c"]})
        check("region rewritten to the new node", status == 200, payload)

        status, payload = api("POST", "/nodes/select", {"region": "US", "node": "upstream-c"})
        check("region pinned to the new node", status == 200, payload)

        before = len(seen_c)
        body = socks_get(REGION_PORT, "127.0.0.1", TARGET_PORT)
        check("traffic still flows after the rewrite", b"target-ok" in body, body[:80])
        check("traffic actually used the new node", len(seen_c) > before, f"seen_c={len(seen_c)}")

        print("== pin back to an existing node ==")
        status, payload = api("POST", "/regions/members", {"region": "US", "members": ["upstream-a", "upstream-c"]})
        check("members restored to two", status == 200, payload)

        status, payload = api("POST", "/nodes/select", {"region": "US", "node": "upstream-a"})
        check("pinned back to upstream-a", status == 200, payload)

        before_a = len(seen_a)
        body = socks_get(REGION_PORT, "127.0.0.1", TARGET_PORT)
        check("traffic flows through upstream-a again", b"target-ok" in body and len(seen_a) > before_a, body[:80])

        print("== refuse to empty a region ==")
        status, payload = api("POST", "/regions/members", {"region": "JP", "members": ["upstream-b"]})
        check("jp region narrowed to one", status == 200, payload)

        status, payload = api("DELETE", "/nodes?name=upstream-b")
        check("removing the last member is refused", status == 400 and "only member" in payload.get("error", ""), payload)

        print("== remove a node that is not the last ==")
        status, payload = api("DELETE", "/nodes?name=upstream-c")
        check("removal accepted", status == 200 and payload.get("success") is True, payload)

        status, payload = api("GET", "/nodes")
        names = [node["name"] for node in payload.get("nodes", [])]
        check("removed node is gone", "upstream-c" not in names, names)

        print("== node list reports membership ==")
        entry = next((node for node in payload["nodes"] if node["name"] == "upstream-a"), None)
        check("membership is reported", entry is not None and "US" in entry.get("regions", []), entry)

    finally:
        kernel.terminate()
        try:
            kernel.wait(timeout=10)
        except subprocess.TimeoutExpired:
            kernel.kill()
        target.shutdown()

    if failures:
        print(f"\n{len(failures)} check(s) failed: {', '.join(failures)}")
        return 1
    print("\nall checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

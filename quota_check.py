"""End-to-end check for listener quotas.

Runs a real binary against a profile whose listener has a one-byte quota. The first
SOCKS connection is allowed and spends the budget; the second must be refused with
reply 0x02 rather than dropped, because a client that cannot tell "budget spent" from
"node is down" will retry forever.

Quota is not an ADR-001 scope item, so it exists in both builds; this check uses the
full build because the MATCH,DIRECT rule that keeps the hop local needs a rule engine.
"""

import os
import socket
import socketserver
import struct
import subprocess
import sys
import tempfile
import threading
import time

REPO = os.path.dirname(os.path.abspath(__file__))
LISTEN_PORT = 19401
CONTROLLER_PORT = 19491
ECHO_PORT = 19402

PROFILE = f"""
proxies:
  - name: direct-exit
    type: socks5
    server: 127.0.0.1
    port: {ECHO_PORT}
proxy-groups:
  - name: region-LOCAL-{LISTEN_PORT}
    type: select
    proxies: [direct-exit]
listeners:
  - name: local-in
    type: socks
    port: {LISTEN_PORT}
    proxy: region-LOCAL-{LISTEN_PORT}
    quota: 1
external-controller: 127.0.0.1:{CONTROLLER_PORT}
rules:
  - MATCH,DIRECT
"""


class EchoHandler(socketserver.BaseRequestHandler):
    def handle(self):
        try:
            while True:
                data = self.request.recv(4096)
                if not data:
                    return
                self.request.sendall(data)
        except OSError:
            return


def start_echo():
    server = socketserver.ThreadingTCPServer(("127.0.0.1", ECHO_PORT), EchoHandler)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


def wait_for_port(port, deadline_seconds=10):
    deadline = time.time() + deadline_seconds
    while time.time() < deadline:
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", port)) == 0:
                return True
        time.sleep(0.1)
    return False


def socks_connect(destination_port):
    """Perform a SOCKS5 CONNECT and return (reply_code, socket)."""
    sock = socket.create_connection(("127.0.0.1", LISTEN_PORT), timeout=5)
    sock.sendall(b"\x05\x01\x00")
    greeting = sock.recv(2)
    if greeting != b"\x05\x00":
        sock.close()
        raise AssertionError(f"greeting failed: {greeting!r}")

    request = b"\x05\x01\x00\x01" + socket.inet_aton("127.0.0.1") + struct.pack("!H", destination_port)
    sock.sendall(request)
    reply = sock.recv(10)
    return reply[1], sock


def run(binary, label):
    if not os.path.exists(binary):
        raise AssertionError(f"{label}: {binary} is missing; build it first")

    workdir = tempfile.mkdtemp(prefix=f"nak-quota-{label}-")
    path = os.path.join(workdir, "sub.yaml")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(PROFILE)

    process = subprocess.Popen([binary, "-f", path], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        if not wait_for_port(LISTEN_PORT):
            raise AssertionError(f"{label}: listener never came up")

        code, first = socks_connect(ECHO_PORT)
        if code != 0x00:
            raise AssertionError(f"{label}: the first connection must be allowed, got reply {code:#04x}")
        first.sendall(b"spend the budget")
        first.recv(64)
        first.close()
        time.sleep(0.3)

        code, second = socks_connect(ECHO_PORT)
        second.close()
        if code != 0x02:
            raise AssertionError(
                f"{label}: an exhausted quota must refuse with 0x02, got {code:#04x} "
                "(0x00 would mean the quota did nothing)"
            )
        print(f"PASS: {label} allowed the first connection and refused the second with 0x02")
    finally:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()


def main():
    os.chdir(REPO)
    echo = start_echo()
    try:
        run(os.path.join(REPO, "nak-full.exe"), "full")
    finally:
        echo.shutdown()
    print("\nall quota checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

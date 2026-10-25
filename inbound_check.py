"""Verify the HTTP and mixed inbounds against a real binary.

The unit tests cover the request parser and the classifier. What they cannot cover is the
whole path: a listener declared as http in a profile, a real proxy client, a real upstream
region, and a response that came back through the tunnel. That is what this checks, for both
builds, because the lite build has to serve SOCKS5 on a listener that asked for http.
"""

import pathlib
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time

import e2e_check as base

REGION_PORT = 17931
MIXED_PORT = 17932
UPSTREAM_PORT = 18931
TARGET_PORT = 18031
CONTROLLER = 19093

# base.ThreadedHTTP echoes the request path back as JSON, so a body carrying this marker
# proves the request reached the origin through the tunnel rather than being answered locally.
MARKER = b'"/payload"' 

PROFILE = """\
external-controller: '127.0.0.1:{controller}'
log-level: info

proxies:
  - {{name: upstream-a, type: socks5, server: 127.0.0.1, port: {upstream}}}

proxy-groups:
  - name: region-US-7931
    type: url-test
    proxies: [upstream-a]
    url: "http://127.0.0.1:{target}/health"
    interval: 600
    tolerance: 50
    lazy: true

listeners:
  - {{name: in-http, type: http, port: {region}, listen: 127.0.0.1, proxy: region-US-7931}}
  - {{name: in-mixed, type: mixed, port: {mixed}, listen: 127.0.0.1, proxy: region-US-7931}}
"""


def wait_for_port(port, deadline=20.0):
    stop = time.time() + deadline
    while time.time() < stop:
        with socket.socket() as probe:
            probe.settimeout(0.5)
            if probe.connect_ex(("127.0.0.1", port)) == 0:
                return True
        time.sleep(0.1)
    return False


def http_connect(port, target_port, timeout=15):
    """Drive an HTTP proxy CONNECT and return the bytes the origin sent back."""
    conn = socket.create_connection(("127.0.0.1", port), timeout=timeout)
    conn.settimeout(timeout)
    try:
        request = (
            f"CONNECT 127.0.0.1:{target_port} HTTP/1.1\r\n"
            f"Host: 127.0.0.1:{target_port}\r\n\r\n"
        )
        conn.sendall(request.encode())

        head = b""
        while b"\r\n\r\n" not in head:
            chunk = conn.recv(1)
            if not chunk:
                return head, b""
            head += chunk

        if b" 200 " not in head.split(b"\r\n")[0]:
            return head, b""

        # The tunnel is open; speak plain HTTP through it.
        conn.sendall(f"GET /payload HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n".encode())
        body = b""
        while True:
            chunk = conn.recv(4096)
            if not chunk:
                break
            body += chunk
        return head, body
    finally:
        conn.close()


def socks_get(port, timeout=15):
    """Minimal SOCKS5 CONNECT, used to prove a mixed listener still speaks it."""
    conn = socket.create_connection(("127.0.0.1", port), timeout=timeout)
    conn.settimeout(timeout)
    try:
        conn.sendall(b"\x05\x01\x00")
        if conn.recv(2) != b"\x05\x00":
            return b""

        conn.sendall(b"\x05\x01\x00\x01" + socket.inet_aton("127.0.0.1")
                     + TARGET_PORT.to_bytes(2, "big"))
        reply = conn.recv(10)
        if len(reply) < 2 or reply[1] != 0x00:
            return b""

        conn.sendall(b"GET /payload HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n")
        body = b""
        while True:
            chunk = conn.recv(4096)
            if not chunk:
                break
            body += chunk
        return body
    finally:
        conn.close()


def run(binary, label, expect_http):
    target = socketserver.ThreadingTCPServer(("127.0.0.1", TARGET_PORT), base.ThreadedHTTP)
    target.daemon_threads = True
    threading.Thread(target=target.serve_forever, daemon=True).start()

    upstream = base.Socks5Upstream(("127.0.0.1", UPSTREAM_PORT), "a")
    upstream.targets = []
    threading.Thread(target=upstream.serve_forever, daemon=True).start()

    profile_dir = pathlib.Path(tempfile.mkdtemp(prefix="nak-inbound-"))
    profile_path = profile_dir / "inbound.yaml"
    profile_path.write_text(
        PROFILE.format(
            controller=CONTROLLER,
            upstream=UPSTREAM_PORT,
            target=TARGET_PORT,
            region=REGION_PORT,
            mixed=MIXED_PORT,
        ),
        encoding="utf-8",
    )

    process = subprocess.Popen(
        [str(binary), "-f", str(profile_path)],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        encoding="utf-8",
    )

    failures = []
    try:
        for port in (REGION_PORT, MIXED_PORT, CONTROLLER):
            if not wait_for_port(port):
                raise AssertionError(f"{label}: kernel did not open port {port}")

        for upstream_tag in (upstream,):
            upstream_tag.targets.clear()

        if expect_http:
            head, body = http_connect(REGION_PORT, TARGET_PORT)
            if b" 200 " not in head:
                failures.append(f"{label}: http listener did not answer 200: {head[:80]!r}")
            elif MARKER not in body:
                failures.append(f"{label}: http tunnel returned no payload: {body[:120]!r}")
            else:
                print(f"PASS: {label} served the http listener and relayed the origin body")

            # mixed must accept both protocols on the same port.
            head, body = http_connect(MIXED_PORT, TARGET_PORT)
            if b" 200 " in head and MARKER in body:
                print(f"PASS: {label} classified HTTP on the mixed port")
            else:
                failures.append(f"{label}: mixed port did not serve HTTP: {head[:80]!r}")

            body = socks_get(MIXED_PORT)
            if MARKER in body:
                print(f"PASS: {label} classified SOCKS5 on the mixed port")
            else:
                failures.append(f"{label}: mixed port did not serve SOCKS5: {body[:120]!r}")
        else:
            # lite carries neither inbound, so it must fall back to SOCKS5 on both ports.
            body = socks_get(REGION_PORT)
            if MARKER in body:
                print(f"PASS: {label} fell back to SOCKS5 on the http listener")
            else:
                failures.append(f"{label}: lite did not fall back to SOCKS5: {body[:120]!r}")

            body = socks_get(MIXED_PORT)
            if MARKER in body:
                print(f"PASS: {label} fell back to SOCKS5 on the mixed listener")
            else:
                failures.append(f"{label}: lite did not fall back on mixed: {body[:120]!r}")
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
        upstream.shutdown()
        upstream.server_close()
        target.shutdown()
        target.server_close()

    return failures


def main():
    repo = pathlib.Path(__file__).resolve().parent
    failures = []

    full = repo / "nak-full.exe"
    if not full.exists():
        print(f"missing {full}; build it with: go build -tags full -o nak-full.exe .")
        return 1
    failures += run(full, "full", expect_http=True)

    lite = repo / "nak-test.exe"
    if not lite.exists():
        print(f"missing {lite}; build it with: go build -o nak-test.exe .")
        return 1
    failures += run(lite, "lite", expect_http=False)

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1
    print("\nall inbound checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

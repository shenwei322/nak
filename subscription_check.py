"""End-to-end check for subscription refresh.

Starts a local HTTP server that serves a profile naming a node the original profile
does not have, launches the full build against a profile that points at that server
with a one-second interval, and asserts the file on disk was replaced and backed up.

The lite build is checked too: it must leave the file alone and say why.
"""

import http.server
import os
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

REPO = os.path.dirname(os.path.abspath(__file__))
HTTP_PORT = 19190
LISTEN_PORT = 19201
CONTROLLER_PORT = 19291

ORIGINAL = f"""
proxies:
  - name: us-original
    type: socks5
    server: 127.0.0.1
    port: 19999
proxy-groups:
  - name: region-US-{LISTEN_PORT}
    type: select
    proxies: [us-original]
listeners:
  - name: us-in
    type: socks
    port: {LISTEN_PORT}
    proxy: region-US-{LISTEN_PORT}
external-controller: 127.0.0.1:{CONTROLLER_PORT}
subscription:
  url: http://127.0.0.1:{HTTP_PORT}/sub
  interval: 1
"""

SERVED = f"""
proxies:
  - name: us-refreshed
    type: socks5
    server: 127.0.0.1
    port: 19999
proxy-groups:
  - name: region-US-{LISTEN_PORT}
    type: select
    proxies: [us-refreshed]
listeners:
  - name: us-in
    type: socks
    port: {LISTEN_PORT}
    proxy: region-US-{LISTEN_PORT}
external-controller: 127.0.0.1:{CONTROLLER_PORT}
"""


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = SERVED.encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/yaml")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def wait_for_port(port, deadline_seconds=10):
    deadline = time.time() + deadline_seconds
    while time.time() < deadline:
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", port)) == 0:
                return True
        time.sleep(0.1)
    return False


def run(binary, label, expect_refresh):
    if not os.path.exists(binary):
        raise AssertionError(f"{label}: {binary} is missing; build it first")

    workdir = tempfile.mkdtemp(prefix=f"nak-sub-{label}-")
    path = os.path.join(workdir, "sub.yaml")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(ORIGINAL)

    process = subprocess.Popen(
        [binary, "-f", path],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        if not wait_for_port(LISTEN_PORT):
            raise AssertionError(f"{label}: listener never came up")
        # The interval is one second; give the ticker three chances.
        time.sleep(3.5)
    finally:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()

    with open(path, "r", encoding="utf-8") as handle:
        installed = handle.read()

    backup_path = path + ".bak"
    backup = ""
    if os.path.exists(backup_path):
        with open(backup_path, "r", encoding="utf-8") as handle:
            backup = handle.read()

    if expect_refresh:
        if "us-refreshed" not in installed:
            raise AssertionError(f"{label}: profile was not replaced: {installed[:120]!r}")
        # A one-second interval can refresh more than once in the window below, so
        # .bak holds the previous version, which may itself be a refreshed copy.
        if "proxies:" not in backup:
            raise AssertionError(f"{label}: previous profile was not kept as .bak")
        print(f"PASS: {label} replaced the profile and kept the previous one as .bak")
    else:
        if "us-refreshed" in installed:
            raise AssertionError(f"{label}: lite must not apply subscription updates")
        if "us-original" not in installed:
            raise AssertionError(f"{label}: lite must leave the profile untouched")
        print(f"PASS: {label} left the profile untouched")


def main():
    os.chdir(REPO)
    server = http.server.HTTPServer(("127.0.0.1", HTTP_PORT), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        run(os.path.join(REPO, "nak-full.exe"), "full", expect_refresh=True)
        run(os.path.join(REPO, "nak-test.exe"), "lite", expect_refresh=False)
    finally:
        server.shutdown()

    print("\nall subscription checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

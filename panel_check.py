"""End-to-end check for the dashboard endpoint.

Launches each build against a minimal profile and asks for /panel: the full build
must return the page, the lite build must name why it has none. Also checks that a
write is refused, because the panel is a read-only view and anyone who can reach
the port should not be able to change routing through it.
"""

import os
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

REPO = os.path.dirname(os.path.abspath(__file__))
LISTEN_PORT = 19301
CONTROLLER_PORT = 19391

PROFILE = f"""
proxies:
  - name: us-1
    type: socks5
    server: 127.0.0.1
    port: 19999
proxy-groups:
  - name: region-US-{LISTEN_PORT}
    type: select
    proxies: [us-1]
listeners:
  - name: us-in
    type: socks
    port: {LISTEN_PORT}
    proxy: region-US-{LISTEN_PORT}
external-controller: 127.0.0.1:{CONTROLLER_PORT}
"""


def wait_for_port(port, deadline_seconds=10):
    deadline = time.time() + deadline_seconds
    while time.time() < deadline:
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", port)) == 0:
                return True
        time.sleep(0.1)
    return False


def fetch(url, method="GET"):
    request = urllib.request.Request(url, method=method, data=b"" if method != "GET" else None)
    try:
        with urllib.request.urlopen(request, timeout=5) as response:
            return response.status, response.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as error:
        return error.code, error.read().decode("utf-8", "replace")


def run(binary, label, expect_panel):
    if not os.path.exists(binary):
        raise AssertionError(f"{label}: {binary} is missing; build it first")

    workdir = tempfile.mkdtemp(prefix=f"nak-panel-{label}-")
    path = os.path.join(workdir, "sub.yaml")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(PROFILE)

    process = subprocess.Popen(
        [binary, "-f", path],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        if not wait_for_port(CONTROLLER_PORT):
            raise AssertionError(f"{label}: controller never came up")

        base = f"http://127.0.0.1:{CONTROLLER_PORT}"
        status, body = fetch(base + "/panel")
        if expect_panel:
            if status != 200:
                raise AssertionError(f"{label}: /panel returned {status}")
            if "<title>nak</title>" not in body:
                raise AssertionError(f"{label}: /panel is not the dashboard: {body[:120]!r}")
            if "http://" in body.replace("http://127.0.0.1", "") or "//cdn" in body:
                raise AssertionError(f"{label}: /panel references an external origin")

            write_status, _ = fetch(base + "/panel", method="POST")
            if write_status != 405:
                raise AssertionError(f"{label}: POST /panel returned {write_status}, expected 405")

            print(f"PASS: {label} serves the dashboard and refuses writes")
        else:
            if status != 501:
                raise AssertionError(f"{label}: /panel returned {status}, expected 501")
            if "-tags full" not in body:
                raise AssertionError(f"{label}: refusal does not name the build tag: {body[:120]!r}")
            print(f"PASS: {label} refuses /panel and names the reason")
    finally:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()


def main():
    os.chdir(REPO)
    run(os.path.join(REPO, "nak-full.exe"), "full", expect_panel=True)
    run(os.path.join(REPO, "nak-test.exe"), "lite", expect_panel=False)
    print("\nall panel checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

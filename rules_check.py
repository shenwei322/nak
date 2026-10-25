#!/usr/bin/env python3
"""End-to-end check for the rule router (ADR-010, B2).

Two builds, one profile, one rule that sends every connection to region-JP. The
full build must forward through the JP upstream even though the client asked the
US listener; the lite build must ignore the rule and stay on US. Both halves are
asserted here because "rules exist" and "rules are scoped to the full build" are
different claims.

The upstreams come from e2e_check.py so the harness has one SOCKS5 stand-in rather
than two that can drift.
"""

import pathlib
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

import e2e_check as base

REGION_US = 17901
REGION_JP = 17902
UPSTREAM_A = 18901
UPSTREAM_B = 18902
TARGET_PORT = 18080
CONTROLLER = 19091

PROFILE = """\
external-controller: '127.0.0.1:{controller}'
log-level: info

proxies:
  - {{name: upstream-a, type: socks5, server: 127.0.0.1, port: {upstream_a}}}
  - {{name: upstream-b, type: socks5, server: 127.0.0.1, port: {upstream_b}}}

proxy-groups:
  - name: region-US-7901
    type: url-test
    proxies: [upstream-a]
    url: "http://127.0.0.1:{target}/health"
    interval: 600
    tolerance: 50
    lazy: true
  - name: region-JP-7902
    type: url-test
    proxies: [upstream-b]
    url: "http://127.0.0.1:{target}/health"
    interval: 600
    tolerance: 50
    lazy: true

listeners:
  - {{name: in-us, type: socks, port: {region_us}, listen: 127.0.0.1, proxy: region-US-7901}}
  - {{name: in-jp, type: socks, port: {region_jp}, listen: 127.0.0.1, proxy: region-JP-7902}}

rule-providers:
  loopback:
    type: file
    behavior: ipcidr
    path: '{provider_path}'

rules:
  # The target is reached by IP, so a rule-set entry is the only way this route happens: if
  # the provider is not read the request leaves through the listener's region (upstream-a)
  # and the assertion below flips. The line is deliberately the first rule, because a
  # RULE-SET appended after MATCH would never be reached (ADR-011).
  - RULE-SET,loopback,region-JP-7902
"""


def socks_connect(port, host, target_port):
    """Open a SOCKS5 CONNECT through the listener and read the HTTP response."""
    sock = socket.create_connection(("127.0.0.1", port), timeout=10)
    sock.sendall(b"\x05\x01\x00")
    if sock.recv(2) != b"\x05\x00":
        raise AssertionError("listener refused no-auth SOCKS5")
    host_bytes = host.encode()
    sock.sendall(
        b"\x05\x01\x00\x03"
        + bytes([len(host_bytes)])
        + host_bytes
        + target_port.to_bytes(2, "big")
    )
    reply = sock.recv(10)
    if len(reply) < 2 or reply[1] != 0x00:
        raise AssertionError(f"CONNECT failed: {reply!r}")
    sock.sendall(b"GET /health HTTP/1.0\r\nHost: probe\r\n\r\n")
    body = b""
    while True:
        chunk = sock.recv(4096)
        if not chunk:
            break
        body += chunk
    sock.close()
    return body


def wait_for_port(port, deadline=20.0):
    end = time.time() + deadline
    while time.time() < end:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.5):
                return True
        except OSError:
            time.sleep(0.1)
    return False


def run(binary, label):
    """Start the harness, drive one request, and report which upstream it used."""
    target = socketserver.ThreadingTCPServer(("127.0.0.1", TARGET_PORT), base.ThreadedHTTP)
    target.daemon_threads = True
    threading.Thread(target=target.serve_forever, daemon=True).start()

    upstreams = [
        base.Socks5Upstream(("127.0.0.1", UPSTREAM_A), "a"),
        base.Socks5Upstream(("127.0.0.1", UPSTREAM_B), "b"),
    ]
    for upstream in upstreams:
        upstream.targets = []
        threading.Thread(target=upstream.serve_forever, daemon=True).start()

    profile_dir = pathlib.Path(tempfile.mkdtemp(prefix="nak-rules-"))
    profile_path = profile_dir / "rules.yaml"
    # The provider file is written next to the profile so the path needs no escaping.
    provider_path = profile_dir / "loopback.yaml"
    provider_path.write_text("payload:\n  - '127.0.0.1/32'\n", encoding="utf-8")

    profile_path.write_text(
        PROFILE.format(
            controller=CONTROLLER,
            upstream_a=UPSTREAM_A,
            upstream_b=UPSTREAM_B,
            target=TARGET_PORT,
            region_us=REGION_US,
            region_jp=REGION_JP,
            provider_path=provider_path.as_posix(),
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

    try:
        for port in (REGION_US, REGION_JP, CONTROLLER):
            if not wait_for_port(port):
                raise AssertionError(f"{label}: kernel did not open port {port}")

        # The health probes ran through the upstreams already; clear them so the
        # assertion is about the request below.
        for upstream in upstreams:
            upstream.targets.clear()

        body = socks_connect(REGION_US, "127.0.0.1", TARGET_PORT)
        if not body.startswith(b"HTTP/1.1 200"):
            raise AssertionError(f"{label}: target did not answer: {body[:80]!r}")

        on_a = list(upstreams[0].targets)
        on_b = list(upstreams[1].targets)
        return on_a, on_b
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
        for upstream in upstreams:
            upstream.shutdown()
            upstream.server_close()
        target.shutdown()
        target.server_close()


def main():
    repo = pathlib.Path(__file__).resolve().parent

    failures = 0

    full = repo / "nak-full.exe"
    if not full.exists():
        print(f"missing {full}; build it with: go build -tags full -o nak-full.exe .")
        return 1
    on_a, on_b = run(full, "full")
    if on_b and not on_a:
        print(f"PASS: full build routed the US request through region-JP ({on_b})")
    else:
        print(f"FAIL: full build did not follow the rule: us={on_a} jp={on_b}")
        failures += 1

    lite = repo / "nak-test.exe"
    if not lite.exists():
        print(f"missing {lite}; build it with: go build -o nak-test.exe .")
        return 1
    on_a, on_b = run(lite, "lite")
    if on_a and not on_b:
        print(f"PASS: lite build ignored the rule and stayed on region-US ({on_a})")
    else:
        print(f"FAIL: lite build should not apply rules: us={on_a} jp={on_b}")
        failures += 1

    if failures:
        print(f"\n{failures} check(s) failed")
        return 1
    print("\nall rule routing checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

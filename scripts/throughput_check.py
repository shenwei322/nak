"""Measure what the kernel costs on the forwarding path, against a direct connection.

Every memory figure in this repository is compared against mihomo. Throughput never was:
the claim was that the kernel is narrow, not that it is slow, and nothing tested which
one it is. This measures the one thing that can be measured without an upstream node —
the cost of relaying a byte through this process — and states that boundary in its own
output rather than implying it covers edge-to-edge speed.

Method: a sink server that reads and discards, reached twice with the same 32 MB — once
directly, once through a listener with a MATCH,DIRECT rule. The ratio between them is the
relay overhead. Nothing is written back, so the number is not dominated by the echo path.

The threshold is deliberately loose. Loopback throughput is noisy and this runs on a shared
box; a slowdown near 1.0 is the expected answer, and anything above 3.0 means the relay loop
is doing something expensive rather than that the machine was busy.
"""

import os
import socket
import subprocess
import sys
import tempfile
import threading
import time

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
KERNEL = os.path.join(REPO, "nak-full.exe")
LISTENER = 17903
SINK = 18903
CONTROLLER = "127.0.0.1:19093"
PAYLOAD_BYTES = 32 << 20
SLOWDOWN_CEILING = 3.0

PROFILE = f"""
mixed-port: 7890
external-controller: '{CONTROLLER}'
log-level: warn

# A node has to exist: the kernel refuses a profile with no proxies, because a region
# with nothing to dial is not a region. The rule below routes everything to DIRECT, so
# this node is never contacted.
proxies:
  - {{name: unused, type: socks5, server: 127.0.0.1, port: 18999}}

proxy-groups:
  - name: region-LOOP-{LISTENER}
    type: url-test
    proxies: [unused]
    url: "http://127.0.0.1:18099/never"
    interval: 600
    lazy: true

listeners:
  - {{name: throughput, type: socks, port: {LISTENER}, listen: 127.0.0.1, proxy: region-LOOP-{LISTENER}}}

rules:
  - MATCH,DIRECT
"""

def start_sink():
    """Read and discard. A sink rather than an echo halves the work and removes the
    read-back from the measurement."""
    server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    server.bind(("127.0.0.1", SINK))
    server.listen(8)
    stop = threading.Event()

    def accept_loop():
        while not stop.is_set():
            try:
                conn, _ = server.accept()
            except OSError:
                return
            threading.Thread(target=drain, args=(conn,), daemon=True).start()

    def drain(conn):
        try:
            while conn.recv(1 << 16):
                pass
        except OSError:
            pass
        finally:
            conn.close()

    threading.Thread(target=accept_loop, daemon=True).start()
    return server, stop


def push(sock, total):
    chunk = b"x" * (1 << 16)
    sent = 0
    started = time.perf_counter()
    while sent < total:
        sock.sendall(chunk)
        sent += len(chunk)
    return time.perf_counter() - started


def direct_run():
    with socket.create_connection(("127.0.0.1", SINK), timeout=10) as conn:
        return push(conn, PAYLOAD_BYTES)


def through_kernel_run():
    with socket.create_connection(("127.0.0.1", LISTENER), timeout=10) as conn:
        conn.sendall(b"\x05\x01\x00")
        if conn.recv(2) != b"\x05\x00":
            raise AssertionError("kernel refused the handshake")
        # CONNECT 127.0.0.1:SINK
        conn.sendall(b"\x05\x01\x00\x01\x7f\x00\x00\x01" + SINK.to_bytes(2, "big"))
        reply = conn.recv(10)
        if len(reply) < 2 or reply[1] != 0x00:
            raise AssertionError(f"kernel replied {reply!r} instead of granting CONNECT")
        return push(conn, PAYLOAD_BYTES)


def main():
    if not os.path.exists(KERNEL):
        raise AssertionError(f"{KERNEL} is missing; build it with -tags full")

    sink, stop = start_sink()
    profile_path = os.path.join(tempfile.gettempdir(), "nak-throughput.yaml")
    with open(profile_path, "w", encoding="utf-8", newline="\n") as handle:
        handle.write(PROFILE)

    process = subprocess.Popen([KERNEL, "-f", profile_path], cwd=REPO,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.time() + 10
        while time.time() < deadline:
            try:
                with socket.create_connection(("127.0.0.1", LISTENER), timeout=1):
                    break
            except OSError:
                time.sleep(0.2)
        else:
            raise AssertionError("the listener never came up")

        direct = min(direct_run() for _ in range(3))
        relayed = min(through_kernel_run() for _ in range(3))
    finally:
        process.terminate()
        process.wait(timeout=10)
        stop.set()
        sink.close()
        os.unlink(profile_path)

    direct_mbps = PAYLOAD_BYTES / direct / (1 << 20)
    relayed_mbps = PAYLOAD_BYTES / relayed / (1 << 20)
    # Elapsed time relative to a direct connection. 1.0 would mean relaying is free;
    # the first version of this comment had the ratio inverted, which would have made a
    # slower kernel read as a faster one.
    slowdown = relayed / direct

    print(f"direct:  {direct_mbps:7.1f} MB/s")
    print(f"relayed: {relayed_mbps:7.1f} MB/s  ({slowdown:.2f}x the direct time)")

    if slowdown > SLOWDOWN_CEILING:
        raise AssertionError(
            f"relaying took {slowdown:.2f} times as long as a direct connection, above the "
            f"{SLOWDOWN_CEILING} ceiling; the relay loop is doing something expensive"
        )

    print(f"PASS: forwarding costs {slowdown:.2f}x the direct time, ceiling {SLOWDOWN_CEILING}x "
          f"(loopback DIRECT only; this does not measure an upstream node)")
    return 0


if __name__ == "__main__":
    sys.exit(main())

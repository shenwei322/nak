"""Measure resident memory while the kernel actually relays bytes.

stress_check.py drives connections that are refused: accept, handshake, dial, fail, close.
That covers the allocation path but never holds a forwarding buffer, so it cannot answer the
question the service unit's GOMEMLIMIT depends on — what a kernel relaying real traffic
costs.

The deployment measurement (29.7 MB idle, 39.8 MB after 160 relayed connections) was taken
on a live host running lite. Nothing has measured full under relay. This script does, on
whatever machine it runs on, with a local echo upstream so no external node is needed.

What it does not measure: throughput. The upstream is a local socket pair; the number here
is memory per relayed connection, not speed.

Exits non-zero if the peak exceeds the ceiling derived from the unit file, or if memory
grows with total connections rather than live ones.
"""

import json
import os
import socket
import subprocess
import sys
import threading
import time
import urllib.request

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CONTROLLER = "127.0.0.1:19091"
LISTENER = 17901
UPSTREAM_PORT = 18901  # upstream-a in testdata/e2e.yaml
ROUNDS = 4
PER_ROUND = 40
PAYLOAD = b"x" * 16384
LEAK_TOLERANCE_MB = 1.0


def rss(pid):
    """Resident set, from procfs where it exists and from the process object elsewhere."""
    status = f"/proc/{pid}/status"
    if os.path.exists(status):
        with open(status, "r", encoding="utf-8") as handle:
            for line in handle:
                if line.startswith("VmRSS:"):
                    return int(line.split()[1]) / 1024
        raise AssertionError(f"{status} has no VmRSS line")

    command = (
        f"(Get-Process -Id {pid}).WorkingSet64"
    )
    result = subprocess.run(
        ["powershell", "-NoProfile", "-Command", command],
        capture_output=True,
        text=True,
        timeout=30,
    )
    if result.returncode != 0 or not result.stdout.strip():
        raise AssertionError(f"could not read WorkingSet64 for pid {pid}: {result.stderr.strip()}")
    return int(result.stdout.strip()) / (1024 * 1024)


def goroutines():
    with urllib.request.urlopen(f"http://{CONTROLLER}/memory", timeout=5) as handle:
        return json.loads(handle.read().decode("utf-8")).get("goroutines", -1)


def unit_memory_max():
    """The hard ceiling from the service unit, so this check tracks the unit rather than a
    number copied into the script."""
    with open(os.path.join(REPO, "nak.service"), "r", encoding="utf-8") as handle:
        for line in handle:
            if line.startswith("MemoryMax="):
                value = line.split("=", 1)[1].strip()
                if value.endswith("M"):
                    return int(value[:-1])
                if value.endswith("G"):
                    return int(value[:-1]) * 1024
                return int(value) // (1024 * 1024)
    raise AssertionError("nak.service has no MemoryMax line")


class EchoUpstream:
    """A local SOCKS5 node that echoes whatever it is sent.

    The kernel needs a real node behind it or the connection fails before a forwarding
    buffer is allocated, which is exactly the case stress_check already covers. This speaks
    just enough SOCKS5 to complete the handshake, then echoes.
    """

    def __init__(self):
        self.server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.server.bind(("127.0.0.1", UPSTREAM_PORT))
        self.server.listen(256)
        self.running = True

    def serve(self):
        while self.running:
            try:
                conn, _ = self.server.accept()
            except OSError:
                return
            threading.Thread(target=self.handle, args=(conn,), daemon=True).start()

    def handle(self, conn):
        try:
            conn.recv(2)
            conn.sendall(b"\x05\x00")
            conn.recv(4)
            # Consume the address, whose length depends on the type byte.
            atyp = conn.recv(1)
            if atyp == b"\x01":
                conn.recv(4)
            elif atyp == b"\x03":
                length = conn.recv(1)[0]
                conn.recv(length)
            elif atyp == b"\x04":
                conn.recv(16)
            conn.recv(2)
            conn.sendall(b"\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")
            while True:
                data = conn.recv(65536)
                if not data:
                    return
                conn.sendall(data)
        except OSError:
            pass
        finally:
            conn.close()

    def close(self):
        self.running = False
        self.server.close()


def one_relay(stop):
    """Open a SOCKS connection to the kernel and push bytes until told to stop.

    Holding the connection open is the point: a closed connection releases its buffers, and
    then the measurement says nothing about what a busy kernel costs.
    """
    try:
        with socket.create_connection(("127.0.0.1", LISTENER), timeout=5) as conn:
            conn.sendall(b"\x05\x01\x00")
            conn.recv(2)
            # CONNECT to the echo upstream by address, so the kernel relays to a real peer.
            conn.sendall(b"\x05\x01\x00\x01\x7f\x00\x00\x01" + UPSTREAM_PORT.to_bytes(2, "big"))
            reply = conn.recv(10)
            if len(reply) < 2 or reply[1] != 0:
                return
            while not stop.is_set():
                conn.sendall(PAYLOAD)
                received = 0
                while received < len(PAYLOAD):
                    chunk = conn.recv(65536)
                    if not chunk:
                        return
                    received += len(chunk)
    except OSError:
        pass


def relay_verdicts(samples, steady, ceiling):
    """The two decisions this script makes, separated from the measurement.

    peak: the ceiling has to cover the worst round, because MemoryMax is what stops a
    runaway from taking the host's OOM killer with it.

    drift: only meaningful while the connection count is fixed. During the ramp the live
    count is rising, so growth is expected and comparing the first round with the last
    would call correct behaviour a leak.
    """
    failures = []
    peak = max(samples) if samples else 0.0
    if peak > ceiling:
        failures.append(f"peak {peak:.1f} MB exceeds MemoryMax {ceiling} MB")
    drift = steady[-1] - steady[0] if len(steady) > 1 else 0.0
    if drift > LEAK_TOLERANCE_MB:
        failures.append(
            f"memory rose {drift:.1f} MB while the connection count was held fixed; "
            "growth at constant concurrency is a leak")
    return failures, peak, drift


def main():
    binary = sys.argv[1] if len(sys.argv) > 1 else "nak-full.exe"
    rounds = int(sys.argv[2]) if len(sys.argv) > 2 else ROUNDS
    per_round = int(sys.argv[3]) if len(sys.argv) > 3 else PER_ROUND

    ceiling = unit_memory_max()
    upstream = EchoUpstream()
    threading.Thread(target=upstream.serve, daemon=True).start()

    process = subprocess.Popen(
        [os.path.join(REPO, binary), "-f", os.path.join(REPO, "testdata", "e2e.yaml")],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    try:
        time.sleep(2.5)
        if process.poll() is not None:
            print("FAIL: the kernel exited before load could start")
            return 1

        idle = rss(process.pid)
        print(f"idle: {idle:.1f} MB")

        # Two phases, because they answer different questions.
        #
        # Ramp: add connections round by round and record the peak. This is what the memory
        # ceiling has to cover, so it is the number compared against MemoryMax.
        #
        # Steady: hold the connection count fixed and keep relaying. Growth here cannot be
        # explained by concurrency, which is what makes it the leak signal. Comparing round
        # one against round four during the ramp would compare 40 live connections against
        # 160 and call the difference a leak.
        stop = threading.Event()
        threads = []
        samples = []
        for round_number in range(1, rounds + 1):
            for _ in range(per_round):
                thread = threading.Thread(target=one_relay, args=(stop,), daemon=True)
                thread.start()
                threads.append(thread)
            time.sleep(1.5)
            current = rss(process.pid)
            samples.append(current)
            print(f"ramp {round_number}: {len(threads)} relayed connections, {current:.1f} MB")

        print(f"ramp peak: {max(samples):.1f} MB at {len(threads)} connections")

        steady = []
        for round_number in range(1, rounds + 1):
            time.sleep(1.5)
            current = rss(process.pid)
            steady.append(current)
            print(f"steady {round_number}: {len(threads)} connections held, {current:.1f} MB")

        count = goroutines()

        stop.set()
        for thread in threads:
            thread.join(timeout=3)

        failures, peak, drift = relay_verdicts(samples, steady, ceiling)

        if failures:
            for failure in failures:
                print(f"FAIL: {failure}")
            return 1

        print(
            f"PASS: {len(threads)} relayed connections, peak {peak:.1f} MB, "
            f"steady drift {drift:+.1f} MB, goroutines {count}, ceiling {ceiling} MB")
        return 0
    finally:
        upstream.close()
        process.terminate()
        try:
            process.communicate(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()


if __name__ == "__main__":
    sys.exit(main())

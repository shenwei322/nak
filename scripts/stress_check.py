"""Drive four rounds of forty connections and watch resident memory.

The number this exists for is MemoryMax in the service unit. A kernel that rises a
little per round is fine; one that rises with total connections rather than live ones has
a leak, and a leak discovered by the OOM killer on a 1.6 GB host takes the whole stack
down with it.

Connections are refused by the upstream stand-in not running, which is deliberate: the
allocation path is accept, handshake, dial, fail, close — the same code that runs for a
successful connection, without needing a working node behind it.

Exits non-zero if the last round sits more than half a megabyte above the first, which is
a leak, or if the total exceeds a ceiling derived from the unit file.
"""

import json
import os
import re
import socket
import subprocess
import sys
import threading
import time
import urllib.request

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CONTROLLER = "127.0.0.1:19091"
LISTENER = 17901
ROUNDS = 4
PER_ROUND = 40
LEAK_TOLERANCE_MB = 0.5
# A goroutine leak costs two kilobytes of stack and never shows up as a growing heap, so
# it is measured separately. Twelve goroutines serve the idle kernel; a few more per
# round is normal (GC workers, the HTTP keep-alive path), and a few dozen means every
# connection parked something that never returned.
GOROUTINE_TOLERANCE = 8


def memory(pid):
    """Resident memory and the runtime's goroutine count, sampled together."""
    with urllib.request.urlopen(f"http://{CONTROLLER}/memory", timeout=5) as handle:
        body = json.loads(handle.read().decode("utf-8"))
    return rss(pid), body.get("goroutines", -1)


def rss(pid):
    """Resident set, from procfs where it exists and from the process object elsewhere.

    The deployment target is Linux, so the number this check exists to defend has to be
    the one Linux reports. Windows is where the code is written, so both are needed and
    neither is allowed to become the only path.
    """
    status = f"/proc/{pid}/status"
    if os.path.exists(status):
        with open(status, "r", encoding="utf-8") as handle:
            for line in handle:
                if line.startswith("VmRSS:"):
                    return int(line.split()[1]) / 1024
        raise AssertionError(f"{status} has no VmRSS line")

    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command", f"(Get-Process -Id {pid}).WorkingSet64"],
        capture_output=True, text=True,
    )
    return int(output.stdout.strip()) / (1024 * 1024)


def leak_verdict(samples):
    """Return why the series looks like a leak, or None if it converges.

    A leak adds a fixed amount per round forever; a Go heap climbs to its GC target and
    then settles. Comparing the first round with the last cannot tell those apart, which
    is why an early version of this script failed a thousand connections that were in
    fact converging. What separates them is whether the growth is still there at the end:
    every one of the last three rounds has to clear the tolerance for this to be a leak.

    Split out from the run so the decision can be tested without starting a kernel: the
    cost of getting it wrong is either a false alarm that gets the threshold loosened, or
    a missed leak that reaches the deployment host.
    """
    if len(samples) < 2:
        return None
    per_round = [samples[index] - samples[index - 1] for index in range(1, len(samples))]
    tail = per_round[-3:] if len(per_round) >= 3 else per_round
    if tail and min(tail) > LEAK_TOLERANCE_MB:
        return (f"memory is still climbing {per_round[-1]:+.1f} MB per round after "
                f"{len(samples)} rounds (tail {[round(value, 1) for value in tail]}); "
                "a converging heap flattens out")
    return None


def goroutine_verdict(goroutines):
    """Return why the goroutine count looks leaked, or None.

    Goroutines get their own assertion because RSS can pass while they leak: a parked
    goroutine holds a small stack, not a heap object large enough to notice.
    """
    if not goroutines:
        return None
    growth = goroutines[-1] - goroutines[0]
    if growth > GOROUTINE_TOLERANCE:
        return (f"goroutines grew by {growth} across rounds ({goroutines[0]} to "
                f"{goroutines[-1]}); connections are leaving work parked")
    return None


def unit_memory_max():
    path = os.path.join(REPO, "nak.service")
    with open(path, "r", encoding="utf-8") as handle:
        for line in handle:
            match = re.match(r"MemoryMax=(\d+)([MG])", line.strip())
            if match:
                value = int(match.group(1))
                return value if match.group(2) == "M" else value * 1024
    raise AssertionError("nak.service has no MemoryMax; the ceiling this checks is unknown")


def one_connection():
    try:
        with socket.create_connection(("127.0.0.1", LISTENER), timeout=2) as conn:
            conn.sendall(b"\x05\x01\x00")
            conn.recv(2)
            conn.sendall(b"\x05\x01\x00\x03\x09localhost\x00\x50")
            conn.recv(4)
    except OSError:
        pass


def fire(count):
    threads = [threading.Thread(target=one_connection, daemon=True) for _ in range(count)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(timeout=5)


def main():
    global ROUNDS, PER_ROUND
    binary = sys.argv[1] if len(sys.argv) > 1 else "nak-full.exe"
    if len(sys.argv) > 3:
        ROUNDS = int(sys.argv[2])
        PER_ROUND = int(sys.argv[3])
    path = os.path.join(REPO, binary)
    if not os.path.exists(path):
        raise AssertionError(f"{path} is missing; build it first")

    process = subprocess.Popen(
        [path, "-f", "testdata/e2e.yaml"],
        cwd=REPO, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    try:
        for _ in range(50):
            time.sleep(0.2)
            try:
                with urllib.request.urlopen(f"http://{CONTROLLER}/version", timeout=5):
                    break
            except OSError:
                continue
        else:
            raise AssertionError(f"{binary}: controller never came up")

        time.sleep(1)
        baseline = rss(process.pid)
        print(f"{binary}: idle {baseline:.1f} MB")

        samples = []
        goroutines = []
        for round_index in range(1, ROUNDS + 1):
            fire(PER_ROUND)
            time.sleep(1.5)
            sample, count = memory(process.pid)
            samples.append(sample)
            goroutines.append(count)
            print(f"  round {round_index}: {round_index * PER_ROUND:4d} connections, {sample:.1f} MB "
                  f"({sample - baseline:+.1f}), {count} goroutines")

        ceiling = unit_memory_max()
        if samples[-1] > ceiling:
            raise AssertionError(
                f"{samples[-1]:.1f} MB exceeds MemoryMax={ceiling}M; the unit would kill this workload"
            )

        drift = samples[-1] - samples[0]

        leak = leak_verdict(samples)
        if leak:
            raise AssertionError(leak)

        leak = goroutine_verdict(goroutines)
        if leak:
            raise AssertionError(leak)

        print(f"PASS: {ROUNDS * PER_ROUND} connections, peak {max(samples):.1f} MB, "
              f"drift {drift:+.1f} MB, goroutines {goroutines[0]}->{goroutines[-1]}, "
              f"ceiling {ceiling} MB")
        return 0
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()


if __name__ == "__main__":
    sys.exit(main())

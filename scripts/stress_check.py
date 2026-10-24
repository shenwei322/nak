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


def rss(pid):
    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command", f"(Get-Process -Id {pid}).WorkingSet64"],
        capture_output=True, text=True,
    )
    return int(output.stdout.strip()) / (1024 * 1024)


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
    binary = sys.argv[1] if len(sys.argv) > 1 else "nak-full.exe"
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
        for round_index in range(1, ROUNDS + 1):
            fire(PER_ROUND)
            time.sleep(1.5)
            sample = rss(process.pid)
            samples.append(sample)
            print(f"  round {round_index}: {ROUNDS * 0 + round_index * PER_ROUND:3d} connections, {sample:.1f} MB "
                  f"({sample - baseline:+.1f})")

        ceiling = unit_memory_max()
        if samples[-1] > ceiling:
            raise AssertionError(
                f"{samples[-1]:.1f} MB exceeds MemoryMax={ceiling}M; the unit would kill this workload"
            )

        drift = samples[-1] - samples[0]
        if drift > LEAK_TOLERANCE_MB:
            raise AssertionError(
                f"memory grew {drift:+.1f} MB across rounds after the first, which means it tracks "
                "total connections rather than live ones"
            )

        print(f"PASS: {ROUNDS * PER_ROUND} connections, peak {max(samples):.1f} MB, "
              f"drift {drift:+.1f} MB, ceiling {ceiling} MB")
        return 0
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()


if __name__ == "__main__":
    sys.exit(main())

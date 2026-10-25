"""Measure what the kernel actually costs while it is doing its job.

A claim about lightweight needs a number taken under load, not an idle reading.
This starts the kernel, drives real connections through every region, and samples
the process while traffic is flowing, then again after it drains.
"""

import os
import subprocess
import sys
import threading
import time
import urllib.request

KERNEL = sys.argv[1] if len(sys.argv) > 1 else (
    "bin/nak.exe" if sys.platform == "win32" else "bin/nak"
)
# The listen port is overridable because testdata/e2e.yaml fixes it at 17901 and a second
# copy of this script running beside the first would attach to the wrong kernel. The
# profile path is overridable for the same reason one level up: a scratch copy can move the
# controller port without editing a tracked fixture.
PROFILE = os.environ.get("NAK_PROFILE", "testdata/e2e.yaml")
LISTEN_PORT = int(os.environ.get("NAK_LISTEN_PORT", "17901"))

CONTROLLER = "127.0.0.1:19091"


def parse_status_field(text, field):
    """Pull one numeric field out of /proc/<pid>/status content.

    Split out from the file read so the parsing can be exercised without a Linux host: the
    CI runner is the only place this branch ever runs for real, and a silent parse failure
    there would report a kernel that costs nothing.
    """
    for line in text.splitlines():
        if line.startswith(field + ":"):
            return int(line.split()[1])
    return None


def _read_status(pid):
    """VmRSS in MB from /proc, the same field the deployment numbers use."""
    with open(f"/proc/{pid}/status", "r", encoding="utf-8") as handle:
        kib = parse_status_field(handle.read(), "VmRSS")
    return None if kib is None else kib / 1024


def _read_threads(pid):
    with open(f"/proc/{pid}/status", "r", encoding="utf-8") as handle:
        return parse_status_field(handle.read(), "Threads")


def _read_handles(pid):
    return len(os.listdir(f"/proc/{pid}/fd"))


def _powershell(pid, expression):
    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command", f"(Get-Process -Id {pid}).{expression}"],
        capture_output=True, text=True, timeout=30,
    )
    text = output.stdout.strip()
    return int(text) if text else None


if sys.platform == "win32":
    def sample_rss(pid):
        value = _powershell(pid, "WorkingSet64")
        return None if value is None else value / (1024 * 1024)

    def threads(pid):
        return _powershell(pid, "Threads.Count")

    def handles(pid):
        return _powershell(pid, "HandleCount")

    RESIDENT_LABEL = "WorkingSet"
else:
    sample_rss = _read_status
    threads = _read_threads
    handles = _read_handles
    RESIDENT_LABEL = "VmRSS"


def main():
    kernel = subprocess.Popen(
        [KERNEL, "-f", PROFILE],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
    )
    pid = kernel.pid

    try:
        for _ in range(50):
            time.sleep(0.2)
            try:
                with urllib.request.urlopen(f"http://{CONTROLLER}/version", timeout=5):
                    break
            except OSError:
                continue
        else:
            print("kernel did not start")
            return 1

        time.sleep(1)
        idle_rss = sample_rss(pid)
        idle_threads = threads(pid)
        idle_handles = handles(pid)

        print(f"== 空闲（{RESIDENT_LABEL}） ==")
        print(f"  RSS      {idle_rss:.1f} MB（{RESIDENT_LABEL}）" if idle_rss is not None
              else f"  RSS      n/a（{RESIDENT_LABEL}）")
        print(f"  线程     {idle_threads}")
        print(f"  句柄     {idle_handles}")

        # Drive connections at the kernel's region listener. The upstream stand-ins
        # from e2e_check are not running here, so connections are refused — that
        # still exercises accept, the SOCKS handshake, and dial failure, which is
        # the path that allocates per connection.
        stop = threading.Event()
        workers = []

        def hammer():
            import socket
            while not stop.is_set():
                try:
                    with socket.create_connection(("127.0.0.1", LISTEN_PORT), timeout=2) as conn:
                        conn.sendall(b"\x05\x01\x00")
                        conn.recv(2)
                        conn.sendall(b"\x05\x01\x00\x03\x09localhost\x00\x50")
                        conn.recv(4)
                except OSError:
                    pass

        for _ in range(32):
            worker = threading.Thread(target=hammer, daemon=True)
            worker.start()
            workers.append(worker)

        time.sleep(4)
        load_rss = sample_rss(pid)
        load_threads = threads(pid)
        load_handles = handles(pid)

        print("\n== 32 并发连接压力下 ==")
        print(f"  RSS      {load_rss:.1f} MB（{RESIDENT_LABEL}）")
        print(f"  线程     {load_threads}")
        print(f"  句柄     {load_handles}")

        stop.set()
        for worker in workers:
            worker.join(timeout=3)

        # Give the relay idle timeout a chance to release anything held open.
        time.sleep(3)
        settled_rss = sample_rss(pid)

        print("\n== 压力释放后 ==")
        print(f"  RSS      {settled_rss:.1f} MB（{RESIDENT_LABEL}）")
        print(f"  增长     {settled_rss - idle_rss:+.1f} MB（相对空闲）")
        print(f"  峰值增长 {load_rss - idle_rss:+.1f} MB（相对空闲）")

        return 0
    finally:
        kernel.terminate()
        try:
            kernel.wait(timeout=10)
        except subprocess.TimeoutExpired:
            kernel.kill()


if __name__ == "__main__":
    sys.exit(main())

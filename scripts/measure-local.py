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

KERNEL = sys.argv[1] if len(sys.argv) > 1 else "bin/nak.exe"

CONTROLLER = "127.0.0.1:19091"


def sample_rss(pid):
    """Read resident memory for a process, in megabytes."""
    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command",
         f"(Get-Process -Id {pid}).WorkingSet64"],
        capture_output=True, text=True, timeout=30,
    )
    text = output.stdout.strip()
    if not text:
        return None
    return int(text) / (1024 * 1024)


def threads(pid):
    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command",
         f"(Get-Process -Id {pid}).Threads.Count"],
        capture_output=True, text=True, timeout=30,
    )
    text = output.stdout.strip()
    return int(text) if text else None


def handles(pid):
    output = subprocess.run(
        ["powershell", "-NoProfile", "-Command",
         f"(Get-Process -Id {pid}).HandleCount"],
        capture_output=True, text=True, timeout=30,
    )
    text = output.stdout.strip()
    return int(text) if text else None


def main():
    kernel = subprocess.Popen(
        [KERNEL, "-f", "testdata/e2e.yaml"],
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

        print("== 空闲 ==")
        print(f"  RSS      {idle_rss:.1f} MB")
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
                    with socket.create_connection(("127.0.0.1", 17901), timeout=2) as conn:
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
        print(f"  RSS      {load_rss:.1f} MB")
        print(f"  线程     {load_threads}")
        print(f"  句柄     {load_handles}")

        stop.set()
        for worker in workers:
            worker.join(timeout=3)

        # Give the relay idle timeout a chance to release anything held open.
        time.sleep(3)
        settled_rss = sample_rss(pid)

        print("\n== 压力释放后 ==")
        print(f"  RSS      {settled_rss:.1f} MB")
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

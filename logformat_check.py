"""End-to-end check for log-format.

Three runs of the real binary, because the interesting failures are all at the edges:
json must actually parse, the default must stay text so existing deployments see no
change, and a typo must stop the process instead of being absorbed.

The kernel writes logs to stdout and exits when its profile is rejected, so this needs
no controller and no listeners to be reachable.
"""

import json
import os
import subprocess
import sys
import tempfile

REPO = os.path.dirname(os.path.abspath(__file__))
BINARY = os.path.join(REPO, "nak-test.exe")

BASE = """
proxies:
  - name: n1
    type: socks5
    server: 127.0.0.1
    port: 17902
proxy-groups:
  - name: region-JP-17901
    type: select
    proxies: [n1]
listeners:
  - name: jp-in
    type: socks
    port: 17901
    proxy: region-JP-17901
external-controller: 127.0.0.1:19091
"""


def run(extra, expect_success=True):
    workdir = tempfile.mkdtemp(prefix="nak-logformat-")
    path = os.path.join(workdir, "sub.yaml")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(BASE + extra)

    process = subprocess.Popen(
        [BINARY, "-f", path],
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
    )
    try:
        line = process.stdout.readline()
        if expect_success:
            return line, process
        process.wait(timeout=10)
        return line, process
    except subprocess.TimeoutExpired:
        process.kill()
        raise


def main():
    if not os.path.exists(BINARY):
        raise AssertionError(f"{BINARY} is missing; build it first")

    line, process = run("log-format: json\n")
    process.terminate()
    try:
        parsed = json.loads(line)
    except json.JSONDecodeError:
        raise AssertionError(f"log-format: json produced a non-json line: {line!r}")
    if parsed.get("msg") != "proxies loaded":
        raise AssertionError(f"unexpected first record: {parsed}")
    print(f"PASS: json log line parsed, msg={parsed['msg']!r}, count={parsed.get('count')}")

    line, process = run("")
    process.terminate()
    try:
        json.loads(line)
    except json.JSONDecodeError:
        print(f"PASS: the default stayed text: {line.strip()[:60]}")
    else:
        raise AssertionError("the default format produced json; existing deployments would see a change")

    line, process = run("log-format: logfmt\n", expect_success=False)
    process.wait(timeout=10)
    if process.returncode == 0:
        raise AssertionError("an unknown log-format started anyway; the typo was absorbed")
    if "log-format" not in (line or ""):
        raise AssertionError(f"the refusal did not name log-format: {line!r}")
    print(f"PASS: unknown format refused at startup with exit {process.returncode}")

    print("\nall log-format checks passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())

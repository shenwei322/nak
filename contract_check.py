"""Verify the discovery contract between the nak kernel and new-api.

The two sides only agree through the /proxies payload shape, so this reads a live
kernel and runs it through the same parsing new-api performs. A drift here is
silent: the pool would simply stop updating.
"""

import json
import subprocess
import sys
import time
import urllib.request

CONTROLLER = "127.0.0.1:19091"


def fetch(path):
    with urllib.request.urlopen(f"http://{CONTROLLER}{path}", timeout=10) as response:
        return json.loads(response.read())


def main():
    kernel = subprocess.Popen(
        ["bin/nak.exe", "-f", "testdata/e2e.yaml"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
    )
    try:
        for _ in range(50):
            time.sleep(0.2)
            try:
                fetch("/version")
                break
            except OSError:
                continue
        else:
            print("kernel did not start")
            return 1

        proxies = fetch("/proxies")["proxies"]

        # This mirrors parseProxyKernelRegionGroup in new-api: split region-<LABEL>-<PORT>.
        endpoints = []
        for name, group in proxies.items():
            if not name.startswith("region-"):
                continue
            trimmed = name[len("region-"):]
            separator = trimmed.rfind("-")
            if separator <= 0:
                continue
            try:
                port = int(trimmed[separator + 1:])
            except ValueError:
                continue
            if not 0 < port < 65536:
                continue
            endpoints.append({
                "region": trimmed[:separator],
                "port": port,
                "nodes": len(group.get("all") or []),
                "alive": group.get("alive"),
                "now": group.get("now"),
            })

        endpoints.sort(key=lambda item: item["port"])

        print("== discovered regions ==")
        for item in endpoints:
            print(f"  {item['region']}: port={item['port']} nodes={item['nodes']} alive={item['alive']}")

        if len(endpoints) != 2:
            print(f"expected 2 regions, got {len(endpoints)}")
            return 1

        labels = [item["region"] for item in endpoints]
        if labels != ["US", "JP"]:
            print(f"unexpected region labels: {labels}")
            return 1

        print("\ncontract holds: new-api can parse this payload")
        return 0
    finally:
        kernel.terminate()
        try:
            kernel.wait(timeout=10)
        except subprocess.TimeoutExpired:
            kernel.kill()


if __name__ == "__main__":
    sys.exit(main())

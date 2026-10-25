"""Check that the README's numbers describe the build that exists now.

Why this exists: the README claimed 9.21 MB and 12.53 MB for three releases while the
build had moved to 9.16 MB and 14.66 MB. The badge generator held the size as a literal,
so re-running it reproduced the stale number. Nothing failed, because nothing compared the
text with the artifact.

This compares, and only compares:

  - the size of both builds against the two rows in the build table, in both languages
  - the badge's binary size against the default build
  - the Go version in the badge against the `go` directive in go.mod
  - the protocol names the README lists against the registry in proxy/proxy.go

It does not check prose, and it does not check the historical A/B table: those numbers
describe commits that are not HEAD, so a mismatch there is correct rather than a defect.

Requires a Go toolchain and network-free module cache. Builds into a temporary file under
the repository so `-trimpath` behaves as it does for a real release.
"""

import os
import re
import subprocess
import sys

REPO = os.path.dirname(os.path.abspath(__file__))
README = os.path.join(REPO, "README.md")
GOMOD = os.path.join(REPO, "go.mod")
PROXY = os.path.join(REPO, "proxy", "proxy.go")
BADGE = os.path.join(REPO, ".github", "badges", "binary.svg")
GO_BADGE = os.path.join(REPO, ".github", "badges", "go.svg")


def build_size(tags):
    """Build the kernel and return its size in MB, rounded as the README rounds it."""
    target = os.path.join(REPO, "nak-readme-check-tmp")
    env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH="amd64")
    command = ["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", target]
    if tags:
        command.extend(["-tags", tags])
    command.append(".")
    try:
        subprocess.run(command, cwd=REPO, check=True, env=env,
                       capture_output=True, text=True)
        size = os.path.getsize(target) / (1024 * 1024)
    finally:
        if os.path.exists(target):
            os.unlink(target)
    return f"{size:.2f}"


def registered_types():
    """The outbound types proxy.Build actually dispatches on."""
    with open(PROXY, "r", encoding="utf-8") as handle:
        source = handle.read()
    switch = re.search(r"switch strings\.ToLower\(entry\.Type\)\s*\{(.*?)\n\tdefault:", source, re.S)
    if not switch:
        raise AssertionError("proxy.Build no longer has the switch this check reads")
    cases = re.findall(r'case ((?:"[^"]+"(?:,\s*)?)+):', switch.group(1))
    types = set()
    for case in cases:
        for name in re.findall(r'"([^"]+)"', case):
            types.add(name)
    # Aliases the kernel accepts are not separate capabilities.
    types -= {"socks", "hy2", "shadowsocks"}
    return types


def main():
    with open(README, "r", encoding="utf-8") as handle:
        readme = handle.read()

    lite = build_size(None)
    full = build_size("full")

    failures = []

    # The build table appears once per language. Both have to carry the measured size.
    for label, expected, pattern in [
        ("zh default", lite, r"\| 默认 \| ([\d.]+) MB \|"),
        ("zh full", full, r"\| `-tags full` \| ([\d.]+) MB \|"),
        ("en default", lite, r"\| default \| ([\d.]+) MB \|"),
        ("en full", full, r"\| `-tags full` \| ([\d.]+) MB \| adds"),
    ]:
        found = re.findall(pattern, readme)
        if not found:
            failures.append(f"{label}: the build table row is gone")
        elif expected not in found:
            failures.append(f"{label}: README says {found}, build is {expected} MB")

    # The badges are generated, so they must agree with the same measurement.
    with open(BADGE, "r", encoding="utf-8") as handle:
        badge = handle.read()
    badge_size = re.search(r"aria-label=\"binary: ([\d.]+) MB\"", badge)
    if not badge_size:
        failures.append("binary badge: no size in the label")
    elif badge_size.group(1) != lite:
        failures.append(f"binary badge says {badge_size.group(1)} MB, build is {lite} MB")

    with open(GOMOD, "r", encoding="utf-8") as handle:
        go_version = re.search(r"^go (\S+)$", handle.read(), re.M)
    with open(GO_BADGE, "r", encoding="utf-8") as handle:
        go_badge = re.search(r"aria-label=\"go: ([\d.]+)\"", handle.read())
    if not go_version:
        failures.append("go.mod has no go directive")
    elif not go_badge:
        failures.append("go badge: no version in the label")
    elif go_badge.group(1) != go_version.group(1):
        failures.append(f"go badge says {go_badge.group(1)}, go.mod pins {go_version.group(1)}")

    # Every registered protocol has to be named in the two build tables. Checking the whole
    # file is too weak: a protocol named once in prose would pass while the table that
    # operators actually read omitted it.
    # Each language is checked on its own. Concatenating them would let a protocol listed in
    # one table cover for its absence from the other, which is exactly the drift this is
    # meant to catch.
    for language, pattern in [
        ("zh", r"\| 构建 \| 二进制（linux/amd64） \| 能力 \|(.*?)\n\n"),
        ("en", r"\| Build \| Binary \(linux/amd64\) \| Capabilities \|(.*?)\n\n"),
    ]:
        found = re.findall(pattern, readme, re.S)
        if len(found) != 1:
            # Distinguish "the table is gone" from "the header was reworded": the second
            # looks identical to this check but means the regex, not the README, is stale.
            # Any row starting with the table's first cell, whatever the other cells say.
            marker = "| 构建 |" if language == "zh" else "| Build |"
            seen = [line for line in readme.splitlines()
                    if line.strip().startswith(marker) and "---" not in line]
            failures.append(
                f"{language}: expected one build table, found {len(found)}"
                + (f"; the header now reads {seen[0].strip()!r}, so this check's pattern is stale"
                   if seen else ""))
            continue
        for name in sorted(registered_types()):
            if name not in found[0]:
                failures.append(
                    f"{language}: protocol {name} is registered but missing from the build table")

    if failures:
        print("README and the build disagree:")
        for line in failures:
            print("  -", line)
        return 1

    print(f"PASS: README matches the build (lite {lite} MB, full {full} MB, "
          f"go {go_version.group(1)}, {len(registered_types())} protocols named)")
    return 0


if __name__ == "__main__":
    sys.exit(main())

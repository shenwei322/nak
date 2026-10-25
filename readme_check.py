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

import glob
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


# Which protocols carry UDP in-band, read from the tree rather than from a list here. The
# README paragraph about UDP coverage drifted twice: it kept saying vless and vmess were not
# implemented after both were, because nothing tied the prose to the code. The dialers are the
# fact; the sentence has to agree with them.
UDP_CAPABLE = {"socks5", "trojan", "vless", "vmess"}


def udp_capable_types():
    """Protocols whose dialer implements a UDP interface, read from the source."""
    found = set()
    for path in sorted(glob.glob(os.path.join(REPO, "proxy", "*.go"))):
        if path.endswith("_test.go"):
            continue
        with open(path, "r", encoding="utf-8", errors="replace") as handle:
            source = handle.read()
        for marker in ("func (d *socks5Dialer) DialUDP", "func (d *trojanDialer) DialUDP",
                       "func (d *vlessDialer) DialUDPTo", "func (d *vmessDialer) DialUDPTo"):
            if marker in source:
                found.add(marker.split("*")[1].split(")")[0].replace("Dialer", ""))
    return found


def check_udp_claim(failures, readme):
    """The UDP paragraph must match which dialers actually carry datagrams."""
    implemented = udp_capable_types()
    missing = UDP_CAPABLE - implemented
    if missing:
        failures.append(
            f"the UDP check expects dialers that no longer implement UDP: {sorted(missing)}")
        return

    # Both language editions have to name every UDP-capable protocol in their UDP paragraph.
    paragraphs = [line for line in readme.splitlines()
                  if "UDP ASSOCIATE" in line and ("出口" in line or "exits" in line)]
    if not paragraphs:
        failures.append("README: the UDP coverage paragraph is gone")
        return

    for paragraph in paragraphs:
        for protocol in sorted(UDP_CAPABLE):
            if protocol not in paragraph:
                failures.append(
                    f"README: the UDP paragraph does not name {protocol}, which carries UDP")
        # A stale denial is the failure this check exists for, and it hides inside a
        # sentence that still names the protocol: "vless and vmess are not implemented"
        # satisfies a name check while saying the opposite of the truth.
        #
        # The denial has to be tied to a protocol name, not merely present in the paragraph:
        # the same sentence legitimately says lite answers UDP ASSOCIATE with "command not
        # supported", which is true and about a command, not about a protocol.
        for protocol in sorted(UDP_CAPABLE):
            pattern = re.compile(
                rf"{protocol}[^。.]{{0,24}}(还没做|尚未实现|没实现|not implemented|unimplemented)",
                re.I)
            if pattern.search(paragraph):
                failures.append(
                    f"README: the UDP paragraph denies {protocol} while its dialer carries UDP")


def check_memory_rows(failures, readme):
    """Every memory row has to say which basis produced it.

    The README carried "32 并发中继" for a measurement that was not 32 concurrent relays at
    all: measure-local.py's threads dial in a loop for four seconds, so the run passes
    hundreds of connections while only 32 are in flight at once. Reading that number as a
    per-connection cost gave 84-88 KB; the same file's relay_check.py, which holds 160
    connections open, gives 18 KB. Both numbers are real and they measure different things,
    so a row that does not name its basis invites the wrong division.
    """
    bases = ["WorkingSet", "VmRSS"]
    # Only the footprint table, which is the one comparing nak against mihomo. Sliced by its
    # header rather than matched by keyword, because the build table also has MB rows and
    # matching those produced four false failures.
    # Each language is checked on its own, for the same reason the protocol check is: a row
    # present in one table covers for its absence from the other if the two are concatenated.
    # Removing the zh live-relay row passed the concatenated version.
    tables = {}
    for language, pattern in [
        ("zh", r"\| \| nak \| mihomo \| 比值 \|(.*?)\n\n"),
        ("en", r"\| \| nak \| mihomo \| ratio \|(.*?)\n\n"),
    ]:
        blocks = re.findall(pattern, readme, re.S)
        if len(blocks) != 1:
            failures.append(
                f"footprint table ({language}): found {len(blocks)} tables, expected one")
            continue
        tables[language] = [line for line in blocks[0].splitlines() if line.startswith("| ")]

    if len(tables) != 2:
        return
    rows = tables["zh"] + tables["en"]

    # A row measured on a host has to name the counter. The deployment rows do not, because
    # they are the two that carry the mihomo comparison and predate the rule.
    # Only rows that report memory need a basis. A binary size is a file size and a thread
    # count is a count; neither is a resident-set figure and neither can be compared with
    # the other rows as if it were.
    for row in rows:
        if "mihomo" in row or "---" in row:
            continue
        if "二进制" in row or "Binary" in row or "线程" in row or "Threads" in row:
            continue
        if not any(basis in row for basis in bases):
            failures.append(
                f"footprint table: {row[:60]!r} names no basis (WorkingSet or VmRSS); "
                "a row without one cannot be compared with the others")

    # The live-relay row is the only one that measures forwarding buffers. If it disappears,
    # the table goes back to describing refusals as relays.
    for language, marker in [("zh", "同时存活"), ("en", "live relay")]:
        if not any(marker in row for row in tables[language]):
            failures.append(
                f"footprint table ({language}): no row for concurrent live relays; without it "
                "every row measures connections that were refused and never held a "
                "forwarding buffer")


def main():
    with open(README, "r", encoding="utf-8") as handle:
        readme = handle.read()

    lite = build_size(None)
    full = build_size("full")

    failures = []
    check_memory_rows(failures, readme)
    check_udp_claim(failures, readme)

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

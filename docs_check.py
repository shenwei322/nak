"""Check that the documentation index and the files on disk agree.

AGENTS.md makes docs/nak-dev-docs/README.md the index and the ADR filenames the numbering.
Both decay silently: an ADR added without an index line is invisible to everyone who
looks at the index, and a renumbered file breaks every reference that named the old
number. Neither failure shows up in a build, so it needs its own check.

Checks:
  - every .md under the docs tree is linked from the index
  - ADR numbers form a gap-free sequence starting at 001
  - each ADR's first heading names the same number its filename does
  - every ADR-NNN mentioned anywhere in the docs has a file behind it
"""

import os
import re
import sys

REPO = os.path.dirname(os.path.abspath(__file__))
DOCS = os.path.join(REPO, "docs", "nak-dev-docs")
INDEX = os.path.join(DOCS, "README.md")


def relative(path):
    return os.path.relpath(path, DOCS).replace("\\", "/")


TODO = os.path.join(DOCS, "8-部署运维", "TODO.md")

# Capabilities the TODO has claimed were outstanding while the code had already shipped
# them. Each entry pairs a phrase that would only appear in an active item with the file
# that disproves it. This is deliberately a short fixed list: a general "does this sentence
# contradict the tree" check is not decidable, and pretending otherwise produces a checker
# that passes on everything.
TODO_CONTRADICTIONS = [
    ("AnyTLS", "未做", "proxy/anytls.go"),
    ("Hysteria2", "未做", "proxy/hysteria2.go"),
    ("xhttp", "未做", "proxy/xhttp.go"),
    ("原生 QUIC", "未做", "proxy/quic.go"),
    ("Shadowsocks", "未做", "proxy/shadowsocks.go"),
]


def active_section():
    """Return the text between the active-todo heading and the closed-todo heading."""
    with open(TODO, "r", encoding="utf-8") as handle:
        text = handle.read()
    start = text.find("## 活跃待办")
    end = text.find("## 已闭环")
    if start == -1 or end == -1 or end < start:
        return None
    return text[start:end]


def check_todo_claims(failures):
    """The TODO is the single source of truth for outstanding work.

    It listed "B5 xhttp / QUIC 未做", "AnyTLS 未做" and "Hysteria2 需要真实服务端" while all
    three had shipped and had third-party servers behind their tests. A reader planning the
    next round would have scheduled work that was already done. Only the active section is
    checked: the closed section is supposed to name finished capabilities.
    """
    active = active_section()
    if active is None:
        failures.append("TODO.md: could not find the 活跃待办 and 已闭环 sections")
        return
    for capability, denial, relative in TODO_CONTRADICTIONS:
        if capability not in active:
            continue
        if denial not in active:
            continue
        if not os.path.exists(os.path.join(REPO, relative.replace("/", os.sep))):
            continue
        failures.append(
            f"TODO.md: the active list says {capability} is {denial}, but {relative} exists; "
            "move the item to 已闭环 with the evidence")


def main():
    if not os.path.exists(INDEX):
        raise AssertionError(f"{INDEX} is missing; there is no index to check")
    with open(INDEX, "r", encoding="utf-8") as handle:
        index = handle.read()

    documents = []
    for root, _, files in os.walk(DOCS):
        for name in files:
            if name.endswith(".md"):
                documents.append(os.path.join(root, name))

    failures = []

    # 1. Everything on disk is reachable from the index.
    for path in sorted(documents):
        rel = relative(path)
        if rel == "README.md":
            continue
        if rel not in index:
            failures.append(f"not linked from the index: {rel}")

    # 2. ADR numbers are gap-free.
    adrs = {}
    for path in documents:
        match = re.match(r"ADR-(\d{3})-", os.path.basename(path))
        if match:
            adrs[int(match.group(1))] = path

    expected = list(range(1, max(adrs) + 1)) if adrs else []
    missing = [number for number in expected if number not in adrs]
    if missing:
        failures.append(f"ADR numbers with no file: {['%03d' % n for n in missing]}")

    # 3. The heading inside an ADR names the same number as its filename.
    for number, path in sorted(adrs.items()):
        with open(path, "r", encoding="utf-8") as handle:
            first = handle.readline().strip()
        if not re.match(rf"^#\s+ADR-{number:03d}\b", first):
            failures.append(
                f"ADR-{number:03d}: first heading does not name it: {first[:70]!r}"
            )

    # 4. Every reference resolves. A dangling ADR reference is the one a reader follows
    #    and finds nothing behind.
    referenced = set()
    for path in documents:
        with open(path, "r", encoding="utf-8") as handle:
            for match in re.finditer(r"ADR-(\d{3})", handle.read()):
                referenced.add(int(match.group(1)))
    dangling = sorted(number for number in referenced if number not in adrs)
    if dangling:
        failures.append(f"references to nonexistent ADRs: {['%03d' % n for n in dangling]}")

    check_todo_claims(failures)

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1

    print(f"PASS: {len(documents) - 1} docs linked, {len(adrs)} ADRs contiguous and correctly "
          f"titled, {len(referenced)} references resolve")
    print(f"      TODO has no active item whose capability already shipped "
          f"({len(TODO_CONTRADICTIONS)} pairs checked)")
    return 0


if __name__ == "__main__":
    sys.exit(main())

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

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1

    print(f"PASS: {len(documents) - 1} docs linked, {len(adrs)} ADRs contiguous and correctly "
          f"titled, {len(referenced)} references resolve")
    return 0


if __name__ == "__main__":
    sys.exit(main())

"""Check that the systemd unit can actually do what the code needs.

The failure this guards against is quiet: with ProtectSystem=strict and no
ReadWritePaths, the process starts, serves proxy traffic, and fails only when an
operator saves an edit — and the controller's error goes to a log nobody is reading
while the UI keeps looking saved.

So the check is a comparison, not a spelling test: the directory the code writes the
override into has to be inside ReadWritePaths. If someone moves the profile or changes
the default override location, this fails instead of shipping.
"""

import os
import re
import sys

REPO = os.path.dirname(os.path.abspath(__file__))
UNIT = os.path.join(REPO, "nak.service")


def unit_directives():
    with open(UNIT, "r", encoding="utf-8") as handle:
        lines = handle.read().splitlines()

    directives = {}
    for line in lines:
        stripped = line.strip()
        if not stripped or stripped.startswith("#") or "=" not in stripped:
            continue
        key, _, value = stripped.partition("=")
        directives.setdefault(key.strip(), []).append(value.strip())
    return directives


def profile_path(directives):
    exec_start = directives.get("ExecStart", [""])[0].split()
    if "-f" not in exec_start:
        raise AssertionError("ExecStart does not pass a profile with -f")
    return exec_start[exec_start.index("-f") + 1]


def main():
    directives = unit_directives()
    failures = []

    if directives.get("ProtectSystem", [""])[0] != "strict":
        failures.append("ProtectSystem is no longer strict; this check assumes it is")

    profile = profile_path(directives)
    profile_dir = os.path.dirname(profile)

    writable = []
    for entry in directives.get("ReadWritePaths", []):
        writable.extend(part for part in entry.split() if part)

    # systemd accepts a leading - to mean "ignore if missing"; the directory itself is
    # what has to match, so strip it before comparing.
    writable = [path.lstrip("-") for path in writable]

    if not any(profile_dir == path or profile_dir.startswith(path.rstrip("/") + "/") for path in writable):
        failures.append(
            f"the profile lives in {profile_dir!r} but ReadWritePaths is {writable}; "
            "every controller write would fail at the filesystem"
        )

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1

    print(f"PASS: ProtectSystem=strict with ReadWritePaths={writable} covers {profile_dir}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

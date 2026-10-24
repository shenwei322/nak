"""Check that CI runs what AGENTS.md says must run, and that every command in it exists.

Two failures this catches, both silent:

  - a check documented in AGENTS.md §2 that the workflow never invokes. The commands
    would pass locally for whoever remembered them, and CI would be green while covering
    less than the documentation claims.
  - a workflow step naming a script that was renamed or removed. GitHub reports a failed
    step, but the reason looks like a broken CI rather than a stale workflow.

Parsed with regexes rather than a YAML library: the workflow uses a small, fixed subset of
YAML and adding a dependency to read one file is not worth it. If the structure ever
outgrows that subset, this check will start missing things, which is why it also asserts
that it found a plausible number of scripts.

Offline. The workflow itself is exercised by GitHub on push; this only proves the
references resolve.
"""

import os
import re
import sys

REPO = os.path.dirname(os.path.abspath(__file__))
WORKFLOW = os.path.join(REPO, ".github", "workflows", "ci.yml")
AGENTS = os.path.join(REPO, "AGENTS.md")

# Scripts that need a built binary named on the command line, or that are positional:
# these are the ones a bare "python3 x.py" in the docs cannot express.
SKIP_FROM_AGENTS = set()


def scripts_in(text):
    """Every .py invoked either as `python x.py` or `python3 x.py`."""
    return set(re.findall(r"python3?\s+([A-Za-z0-9_./\\-]+\.py)", text))


def main():
    for path in (WORKFLOW, AGENTS):
        if not os.path.exists(path):
            raise AssertionError(f"{path} is missing")

    with open(WORKFLOW, "r", encoding="utf-8") as handle:
        workflow = handle.read()
    with open(AGENTS, "r", encoding="utf-8") as handle:
        agents = handle.read()

    failures = []

    # 1. Every script the workflow names exists on disk.
    invoked = scripts_in(workflow)
    for script in sorted(invoked):
        resolved = os.path.join(REPO, script.replace("/", os.sep))
        if not os.path.exists(resolved):
            failures.append(f"ci.yml runs a script that does not exist: {script}")

    # 2. Every script AGENTS.md requires is invoked. A required check that CI skips is
    #    worse than one CI never mentioned, because the documentation vouches for it.
    required = scripts_in(agents) - SKIP_FROM_AGENTS
    for script in sorted(required):
        if script not in invoked:
            failures.append(f"AGENTS.md requires {script} but ci.yml never runs it")

    # 3. The workflow must actually build both flavours. A lite-only pipeline would pass
    #    while every full-build capability went untested.
    for flag, name in [("-tags full", "full"), ("", "lite")]:
        pattern = re.compile(rf"go build (-tags full )?-trimpath")
        if not pattern.search(workflow):
            failures.append("ci.yml has no trimmed build; the size budget measures an untrimmed binary")
            break

    if "go build -tags full" not in workflow:
        failures.append("ci.yml never builds with -tags full")
    if re.search(r"go build(?! -tags full)[^\n]*\n", workflow) is None:
        failures.append("ci.yml never builds the lite binary")

    # 4. The size budget and the memory ceiling are the two numbers that make ADR-010
    #    enforceable rather than descriptive.
    # The comparison, not the constant. A first version of this check looked for "9500"
    # and passed while the surrounding `if` had been defanged, because the number was
    # still in the file doing nothing.
    for needle, description in [
        ('if [ "$size" -gt "$limit" ]', "the lite 9.5 MB budget"),
        ('if [ "$full" -gt "$full_limit" ]', "the full 40 MB ceiling"),
        ("stress_check.py nak-full.exe 10 100", "the thousand-connection memory run"),
    ]:
        if needle not in workflow:
            failures.append(f"ci.yml no longer enforces {description} (missing: {needle})")

    # 5. A guard against the parser silently matching nothing.
    if len(invoked) < 8:
        failures.append(
            f"only {len(invoked)} scripts parsed from ci.yml; the extraction pattern probably "
            "stopped matching"
        )

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1

    print(f"PASS: ci.yml invokes {len(invoked)} scripts, all present; AGENTS.md requires "
          f"{len(required)}, all covered; both builds, size budgets and the memory ceiling present")
    return 0


if __name__ == "__main__":
    sys.exit(main())

import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")
subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """measure memory on Linux too, so CI can hold the first convention

measure-local.py read memory, threads and handles through PowerShell, which meant the
script that guards the repository's first convention only ran on the machine it was written
on. CI runs on Linux, so the guard was manual and a regression could sit in main for rounds
without anything going red.

The readings now dispatch on platform: VmRSS, Threads and the fd count come from /proc,
WorkingSet64 and HandleCount still come from PowerShell. The three print sites label
which basis they used, because 14.3 MB of WorkingSet and 29.7 MB of VmRSS describe
different things and an unlabelled number invites the wrong comparison.

The /proc parser is a pure function over status text. The CI runner is the only place the
Linux branch executes for real, so parsing is exercised here against a captured status
file: VmRSS 20088 kB becomes 19.62 MB, Threads is 12, and an absent field returns None
rather than 0. Returning 0 was the tempting shape and the one that would report a kernel
that costs nothing.

measure_check.py guards that, and four things were confirmed by inverting them:

- a missing field returning 0 instead of None
- an RSS line losing its measurement basis
- the platform dispatch inverted, so Linux readers install on Windows
- the profile and port overrides removed

The label check counts prints at first and passed when one of three lost its label, so it
now checks each line.

CI gains a measurement step. It is the only place the VmRSS branch runs, and it prints the
numbers the footprint doc quotes for Linux.

Two things this round turned up:

- The workflow was invalid YAML. readme_check.py, added last round, was written at column
  zero and terminated the run block it was meant to sit inside. GitHub would have rejected
  the file rather than skipped a step. Fixed and the file now parses.
- mixed-port is never read. Holding 7890 did not stop the kernel from starting, and grepping
  config, main and socks found no reference: testdata/e2e.yaml declares it but the kernel
  only parses the keys it uses. The listen port comes from listeners and the region group
  name alone. Recorded in AGENTS.md §6, because the profile looks like it sets a port and
  does not.

Verified:
- measure_check.py PASS; four inversions each caught
- the port override exercised for real: a scratch profile on 17911 attaches and reads
  11.8 MB, and the same profile with the script left on 17901 shows +0.0 MB under load,
  which is the load missing the kernel rather than a kernel that costs nothing
- go test 0 FAIL in all three tag combinations; gofmt clean
- eleven check scripts, all exit 0, including the new measure_check.py
- ci_check.py: 17 scripts invoked, all 17 required by AGENTS.md

Refs: ADR-010
""",
    encoding="utf-8", newline="\n",
)
r = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", r.stdout.strip().splitlines()[0] if r.stdout else r.stderr[:400])
r = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((r.stdout + r.stderr).strip().splitlines() or ["none"])[-1])

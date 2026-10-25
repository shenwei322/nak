import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")
subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """test the leak verdicts instead of only running them

stress_check.py decides whether a run fails, and both of its assertions lived inside main()
where nothing could reach them without starting a kernel and driving a hundred connections.
The two decisions are now leak_verdict() and goroutine_verdict(), and measure_check.py
exercises them against thirteen series.

The cases are the ones that matter and the ones that were wrong before:

- a converging heap: climbs then flattens, which is what a thousand connections actually
  produced and what the first version of this script wrongly failed
- a linear leak: a fixed increment every round, still there at the end
- growth that stopped: the last three rounds flat, so it converged
- a warm-up jump followed by flat rounds, which is not a leak
- exactly at the tolerance, which must pass because the comparison is "greater than"
- just over the tolerance in every tail round, which must fail
- one sample, no samples, and two samples, where the tail is the whole series

Two inversions confirm the tests are reachable: changing ">" to ">=" makes the
exactly-at-tolerance case fail, and disabling the goroutine comparison makes the leaking
case pass silently.

Also removed .mo.py, a scratch script an earlier round committed by accident, and ignored
the two scratch binaries readme_check.py and gen-badges.py build. Both were unignored, so a
crashed run would have left one in the working tree for the next commit to pick up.

Verified:
- measure_check.py PASS, including 13 stress verdicts
- both inversions caught, then restored
- stress_check.py still passes on both builds: 13.0 MB / drift +0.2 and 14.6 MB / +0.3
- ten check scripts, all exit 0
- go test 0 FAIL in all three tag combinations; gofmt and vet clean
""",
    encoding="utf-8", newline="\n",
)
r = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", r.stdout.strip().splitlines()[0] if r.stdout else r.stderr[:400])
r = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((r.stdout + r.stderr).strip().splitlines() or ["none"])[-1])

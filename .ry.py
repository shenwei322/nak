import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")
subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """bring the README and the footprint doc up to the build, and check them

The README claimed 9.21 MB and 12.53 MB, a protocol list ending at shadowsocks, and a
transport list ending at grpc. The build had been at 9.16 / 14.66 MB with ten protocols and
six transports for several rounds. Nothing failed, because nothing compared the text with
the artifact.

The badge generator was the reason re-running it did not help: the size was a literal in
BADGES, so `python scripts/gen-badges.py` faithfully reproduced the stale number. It now
builds the default binary and reads its size, and reads the go directive out of go.mod. The
go badge said 1.25.1 while go.mod pinned 1.26.0, and the scope badge still said "TCP only".

readme_check.py is the new guard. It builds both binaries, then compares:

- the two size rows in the build table, in each language
- the binary badge against the default build
- the go badge against go.mod
- every registered protocol against each language's build table, separately — concatenating
  the tables let a protocol listed in one cover for its absence from the other

Four drift cases were confirmed by mutating the files and watching the check go red: a stale
size, a protocol dropped from the Chinese table, a protocol dropped from the English table,
and a badge that disagreed with the build. The first version of the protocol check only
searched the whole file, so a protocol named once in prose passed; that was caught by the
same probing and the check was tightened to the tables.

Memory figures are re-measured rather than carried forward. Working set on this host: lite
11.6 MB idle / 14.3 MB at 32 connections, full 13.1 / 15.9. Four rounds of 40 connections
peak at 12.9 and 14.6 MB with drift +0.2 / +0.3; ten rounds to 1000 connections reach 14.3
and 15.9 MB. The footprint doc's two stress tables and the working-set table now carry
these, and the per-connection estimate moved from 66-72 KB to 84-88 KB.

The deployment-host VmRSS figures (19.6 MB idle, 29.7 MB at 40 relays) are left as they are
and still labelled as such: measure-live.sh needs the systemd service on that machine, and
substituting a different measurement would make the comparison meaningless.

Verified:
- readme_check.py PASS: lite 9.16 MB, full 14.66 MB, go 1.26.0, 10 protocols named
- all four drift cases caught, then restored
- go test 0 FAIL in all three tag combinations; gofmt and vet clean in both
- e2e, rules, panel, quota, subscription, matrix, docs, ci and unit checks all pass
- ci_check.py now counts 15 scripts and confirms AGENTS.md covers them

Refs: ADR-010
""",
    encoding="utf-8", newline="\n",
)
r = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", r.stdout.strip().splitlines()[0] if r.stdout else r.stderr[:300])
r = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((r.stdout + r.stderr).strip().splitlines() or ["none"])[-1])

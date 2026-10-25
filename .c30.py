import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")

subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """implement anytls with a replace directive, and test it against its own server

Last round recorded anytls as blocked because go get github.com/anytls/anytls-go fails
with "module declares its path as: anytls". That was true and it was not the whole story:
a replace directive gets around it, and the reason it is needed is worth writing down
rather than treating as a wall.

  replace anytls => github.com/anytls/anytls-go v0.0.13

"anytls" has no dot in its first path element, so it is not a legal module path and go get
refuses it outright. The replace is the only way in and deleting it breaks the build.

The library keeps its protocol layer in proxy/session with NewClientSession and
NewServerSession side by side, so the tests drive a server written by the anytls project.
That is a real counterpart, not a pair of stubs: the frames, the authentication block and
the stream lifecycle all come from the other side.

proxy/anytls.go builds the session client lazily and opens one stream per destination. The
authentication block is sha256(password) followed by a big-endian uint16 padding length and
that many bytes; the dialer sends a zero-length block, which is what the reference client
does. The destination is written inside the stream rather than in a session frame, so
DialContext writes it before handing the stream back.

Not implemented: the padding scheme is the library default, idle session reuse is on, and
there is no UDP.

Size: full 14.39 -> 14.59 MB, +0.20 MB. lite stays at 9.16 MB; the lite shim returns
ErrUnsupported naming -tags full.

One thing this round surfaced: go.mod says go 1.26.0, not the 1.25.1 the docs claimed.
apernet/hysteria/core/v2 declares go 1.26 in its own go.mod, so the floor moved when that
dependency landed and the docs did not. Lowering it back makes the build refuse with
"updates to go.mod needed". ci.yml and AGENTS.md now both say 1.26.0, with a note that the
floor is set by the dependency.

Verified:
- TestAnyTLSCarriesBytes passes against NewServerSession, including the destination parse
  and the echo round trip; TestAnyTLSRequiresServerPortPassword covers the constructor
- go test 0 FAIL in both builds; gofmt and vet clean in both
- e2e, rules, panel, quota, subscription, matrix, docs, ci and unit checks all pass
- stress_check: 160 connections peak 13.2 MB lite / 14.5 MB full, goroutines 12->12
- matrix_check.py: 11 rows, 10 supported types

Refs: ADR-010
""",
    encoding="utf-8", newline="\n",
)
result = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", result.stdout.strip().splitlines()[0] if result.stdout else result.stderr[:200])
result = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((result.stdout + result.stderr).strip().splitlines() or ["none"])[-1])

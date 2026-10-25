import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")
subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """implement xhttp in its default shape and check it against Xray's own listener

xhttp splits one connection across ordinary HTTP requests: numbered POSTs up, one long-lived
GET down. Nothing in a single request looks like a tunnel, which is the point.

The server in the test is Xray's ListenXH, not something written here. Three things about
the wire format were only found by running it, and each produced the same 400 until fixed:

- Every request must carry padding. Xray's IsPaddingValid returns false for an empty value
  unconditionally, so a request without it is refused whatever range the server configured.
- The padding does not travel in the request URL and does not travel in a header called
  X-Padding. With obfuscation off — the default — it goes in the query string of a Referer
  header. Reading the wrong location looks exactly like sending nothing.
- Xray normalises its configured path by appending a slash, then splits what follows on "/"
  to read the session and sequence. A base URL without that trailing slash makes the two
  sides disagree about segment boundaries.

Only packet-up with stream-down is implemented. Xray has six modes and three placements for
both payload and metadata; a client that ignored the setting would connect to some servers
and then behave differently from what the operator wrote. Those profiles are refused at dial
time with the setting named, and TestXHTTPRefusesUnimplementedShapes covers each one.

Where it lives is a measured decision, not a guess. Putting it in lite came to 9.57 MB,
which is 296 KiB over the 9500 KiB budget in ci.yml. The 9.5 MB ceiling is lite's only
leading number, so the transport goes behind -tags full and lite stays at 9.16 MB.

xray-core is a test-only dependency: it appears in no product build. It raised the indirect
utls pin, which moved full by +0.05 MB (14.59 -> 14.64) without lite changing at all.

Verified:
- TestXHTTPRoundTripThroughXray carries bytes both ways through ListenXH
- TestXHTTPReferenceClientWorks runs Xray's own dialer against the same listener, so a
  future failure can be attributed to this client rather than to the fixture
- Reverting the padding call fails the round trip; reverting the path normalisation fails it
  too, so both assertions are reachable
- go test 0 FAIL in both builds; gofmt and vet clean in both
- lite 9.16 MB against the 9500 KiB budget, full 14.64 MB against 40 MB
- e2e, rules, panel, quota, subscription, matrix, docs, ci and unit checks all pass
- stress_check: 160 connections peak 13.1 MB lite / 14.6 MB full, goroutines 12->12

Refs: ADR-010
""",
    encoding="utf-8", newline="\n",
)
r = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", r.stdout.strip().splitlines()[0] if r.stdout else r.stderr[:300])
r = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((r.stdout + r.stderr).strip().splitlines() or ["none"])[-1])

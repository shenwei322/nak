import pathlib, subprocess
ROOT = pathlib.Path(r"D:\nak")
subprocess.run(["git", "add", "-A"], cwd=ROOT, check=True)
msg = ROOT / ".git-msg.txt"
msg.write_text(
    """add the quic transport, checked against sing-box's own server

A proxy connection is one QUIC stream over a shared connection. There is no framing beyond
what QUIC provides, which is why the dialer is short: the stream is the tunnel, and a client
that got the ALPN wrong fails at the handshake instead of halfway through a transfer.

Two things this round turned up that the matrix had wrong or unstated:

- Xray has no quic transport. transport/internet has tcp, tls, websocket, grpc, httpupgrade,
  splithttp, kcp, reality — no quic. The matrix already said so for Xray, and checking
  mihomo showed it has no standalone quic transport either, only quic inside hysteria, tuic
  and shadowquic. sing-box is the one with v2rayquic, so that is the server the test drives.
- sing-box's v2rayquic package sits entirely under a with_quic build tag. Without that tag
  the test cannot even see the symbols, so `go test -tags full` never ran it. CI now runs
  three combinations: no tags, full, and "full with_quic". A test that only passes locally
  is worse than no test, because the matrix would count it as a real counterpart.

Two assertions were unreachable on the first attempt and had to be rewritten:

- The round trip passed an explicit ALPN, so a wrong h3 default would still have passed.
  It now omits ALPN and relies on the default.
- The reuse test read whatever the connection field held after both dials, which is the
  newest connection either way. It now compares the pointer before and after the second
  dial, so dropping the cache fails it.

Both were confirmed by inverting the code and watching them go red.

Size: full 14.64 -> 14.66 MB, lite unchanged at 9.16 MB. quic-go was already in the tree for
TUIC, so this is code rather than a new dependency.

Verified:
- TestQUICCarriesBytesThroughSingBox round-trips through sing-box's NewServer, including the
  destination write and the echo
- TestQUICDefaultsToH3 pins the default; TestQUICReusesOneConnectionForManyStreams pins the
  connection reuse
- go test 0 FAIL in all three tag combinations; gofmt and vet clean
- lite 9.16 MB against the 9500 KiB budget, full 14.66 MB against 40 MB
- e2e, rules, panel, quota, subscription, matrix, docs, ci and unit checks all pass
- stress_check: 160 connections peak 13.0 MB lite / 14.4 MB full, goroutines 12->12

Refs: ADR-010
""",
    encoding="utf-8", newline="\n",
)
r = subprocess.run(["git", "commit", "-F", str(msg)], cwd=ROOT, capture_output=True, text=True)
msg.unlink()
print("commit:", r.stdout.strip().splitlines()[0] if r.stdout else r.stderr[:300])
r = subprocess.run(["git", "push", "origin", "main"], cwd=ROOT, capture_output=True, text=True)
print("push:", ((r.stdout + r.stderr).strip().splitlines() or ["none"])[-1])

# nak — Narrow AI Kernel

A small proxy kernel that gives each outbound region its own SOCKS5 listener, so a
gateway can route a request through a specific country by choosing a port.

"Lightweight" is the design, not modesty. The kernel handles only what an AI API
gateway needs — plain TCP to a known host — and refuses everything else. That
refusal is where the footprint comes from.

## Measured footprint

Both kernels were measured on the same host (1.6 GB, Shanghai), which also runs
Postgres, Redis, the gateway, and nginx. Figures are from `/proc/<pid>/status`, not
from documentation.

| | nak | mihomo | ratio |
| --- | --- | --- | --- |
| Binary (linux/amd64) | 11.02 MB | 59.10 MB | 5.4× smaller |
| Idle RSS | 19.6 MB | 94.6 MB | 4.8× less |
| Threads idle | 8 | 8 | equal |
| 40 concurrent relays | 29.7 MB | — | +10.1 MB |

Binary size grew from 8.82 MB to 11.02 MB with the ADR-009 feature set: VMess,
uTLS client fingerprints, REALITY, and the h2/gun transports. uTLS alone is
1.84 MB because it forks all of `crypto/tls`; that is the cost of dialing the
REALITY nodes modern subscriptions mostly ship.

The RSS rows above come from the deployment host and have not been re-sampled
for this build. A same-profile A/B on Linux 6.18 (`/proc/<pid>/status` VmRSS,
`testdata/e2e.yaml`) shows the delta the new code actually costs:

| Build | Idle | 40 held connections |
| --- | --- | --- |
| `96f9f4a` (before ADR-009) | 8.14 MB | 8.35 MB |
| this build | 8.8–9.1 MB | 9.08 MB |

The absolute numbers are lower than the table above because that profile has two
regions and no upstream traffic; only the difference is meaningful.

Under sustained load the resident set stays bounded: four rounds of 40 connections
(160 in total) moved RSS from 29.7 MB to 39.8 MB while the open-handle count held
flat at 14, so the growth is the collector's working set rather than a connection
leak. A soft `GOMEMLIMIT` and `GODEBUG=madvdontneed=1` in the unit file keep that
working set from being a permanent reservation — Go otherwise returns freed heap
to the OS lazily and RSS reads high long after traffic stops.

Adding a feature that widens the scope should be weighed against these numbers,
because the numbers are the point.

It exists because a general-purpose proxy kernel (mihomo) needed 94.6 MB to run on
a 1.6 GB host that also runs Postgres, Redis, a gateway, and nginx. `nak` does only
what an AI API gateway needs — plain TCP through a known host — and fits in 19.6 MB.

## What it deliberately does not do

TUN, DNS interception, UDP relay, a rule engine, a geo database, and process
matching are all absent. That omission is the entire reason for the memory
difference, not an oversight. If a deployment needs any of them, use mihomo.

## Layout

| Path | Role |
| --- | --- |
| `main.go` | Loads the profile, builds the registry, opens one listener per region |
| `config/` | Profile parsing and validation |
| `proxy/` | One dialer per node protocol: `vmess`, `vless`, `tuic`, `trojan`, `socks5`, `http`, over tcp, ws, grpc, h2 or httpupgrade |
| `region/` | Region groups, health checking, failover selection |
| `socks/` | Inbound SOCKS5 server, one per region |
| `admin/` | Operator edits: add, remove, and pin nodes, with persistence |
| `control/` | HTTP endpoints the gateway and the console use |
| `testdata/` | Offline fixtures used by tests and the end-to-end scripts |

## Region contract

A group named `region-<LABEL>-<PORT>` becomes a region whose label is `LABEL` and
whose listener binds `<PORT>`. The listener's own declared port always wins, so a
group name can never silently move a listener.

The gateway reads the port back from the control endpoint rather than parsing the
name, which keeps the two sides from drifting.

## Control endpoints

Read-only, safe to expose to a monitoring caller:

| Endpoint | Reports |
| --- | --- |
| `GET /proxies` | Each region's members, selected node, and liveness |
| `GET /configs` | Listeners |
| `GET /version` | `nak/1.0` and uptime |

Writable, for the console:

| Endpoint | Does |
| --- | --- |
| `GET /nodes` | Lists every node, its regions, and its failure state |
| `POST /nodes` | Adds a node, optionally appending it to a region |
| `DELETE /nodes?name=` | Removes a node and its memberships |
| `POST /nodes/select` | Pins a region to one of its members |
| `POST /regions/members` | Replaces a region's member list |

Writes require `secret` in the profile, sent as `Authorization: Bearer <secret>`.
The kernel refuses to start with a writable API, no secret, and a controller bound
to a routable address, because an open reconfiguration port is a foothold rather
than a feature. A loopback bind may omit the secret.

Operator edits persist to `override-path` (default `<profile>.override.yaml`) and
are replayed at startup. The profile stays the provider's source of truth; the
override records only what an operator changed. A node the operator created
survives a profile refresh, and a subscription node the operator removed stays
removed.

Two invariants are enforced rather than merely documented: a region cannot be left
with no dialable members, and pinning a node expresses preference — failover still
moves off it if it stops working, so a pinned dead node degrades a region instead
of killing it.

## Running

Two modes, separated by whether a profile is named:

```sh
nak                      # interactive menu: edit ports, controller, secret
nak -f /opt/nak/sub.yaml # serve, which is what the systemd unit does
nak -version             # print the version
```

The split is deliberate. systemd always passes `-f`, so a stray `nak` typed by
hand opens the menu instead of starting a second kernel that fails to bind the
same ports. The menu refuses to run without a terminal rather than reading
end-of-file from a pipe and spinning.

Menu edits go through the parsed YAML tree, not through this kernel's own config
struct, because a subscription profile carries rules, DNS, and keys the kernel
never reads — round-tripping a partial struct would delete them. Every save writes
a `.bak` beside the profile, and changing a listener port also renames its region
group so the name and the bind port cannot disagree.

## Building

```sh
./build.sh                 # host platform, into ./bin
TARGET_OS=linux TARGET_ARCH=amd64 ./build.sh
```

## Testing

```sh
go test ./...              # unit and offline end-to-end
python e2e_check.py        # drives real traffic through the built binary
python admin_e2e.py        # exercises the writable API and proves traffic follows
python contract_check.py   # verifies the /proxies payload new-api parses
```

`proxy/realprofile_test.go` reads `testdata/prod-sub.yaml` when it exists and skips
otherwise. That file holds live subscription credentials, so it is never committed.

## Deploying

```sh
sudo ./install.sh          # installs to /opt/nak, enables nak.service
```

Rollback: `systemctl disable --now nak && systemctl enable --now mihomo`.

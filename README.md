# nak — Narrow AI Kernel

A small proxy kernel that gives each outbound region its own SOCKS5 listener, so a
gateway can route a request through a specific country by choosing a port.

"Narrow" is the design, not modesty. The kernel handles only what an AI API gateway
needs — plain TCP to a known host — and refuses everything else. That refusal is
where the memory difference comes from: ~20 MB here against ~300 MB for a
general-purpose kernel. Adding a feature that widens the scope should be weighed
against that number, because the number is the point.

It exists because a general-purpose proxy kernel (mihomo) needed ~300 MB to run on
a 1.6 GB host that also runs Postgres, Redis, a gateway, and nginx. `nak` does only
what an AI API gateway needs — plain TCP through a known host — and fits in ~20 MB.

## What it deliberately does not do

TUN, DNS interception, UDP relay, a rule engine, a geo database, and process
matching are all absent. That omission is the entire reason for the memory
difference, not an oversight. If a deployment needs any of them, use mihomo.

## Layout

| Path | Role |
| --- | --- |
| `main.go` | Loads the profile, builds the registry, opens one listener per region |
| `config/` | Profile parsing and validation |
| `proxy/` | One dialer per node protocol: `vless`, `tuic`, `trojan`, `socks5`, `http` |
| `region/` | Region groups, health checking, failover selection |
| `socks/` | Inbound SOCKS5 server, one per region |
| `control/` | Read-only HTTP endpoints the gateway polls |
| `testdata/` | Offline fixtures used by tests and the end-to-end script |

## Region contract

A group named `region-<LABEL>-<PORT>` becomes a region whose label is `LABEL` and
whose listener binds `<PORT>`. The listener's own declared port always wins, so a
group name can never silently move a listener.

The gateway reads the port back from the control endpoint rather than parsing the
name, which keeps the two sides from drifting.

## Control endpoints

`GET /proxies` reports each region's members, the selected node, and whether it is
alive. `GET /configs` lists listeners. `GET /version` reports `nak/1.0`.

## Building

```sh
./build.sh                 # host platform, into ./bin
TARGET_OS=linux TARGET_ARCH=amd64 ./build.sh
```

## Testing

```sh
go test ./...              # unit and offline end-to-end
python e2e_check.py        # drives real traffic through the built binary
```

`proxy/realprofile_test.go` reads `testdata/prod-sub.yaml` when it exists and skips
otherwise. That file holds live subscription credentials, so it is never committed.

## Deploying

```sh
sudo ./install.sh          # installs to /opt/nak, enables nak.service
```

Rollback: `systemctl disable --now nak && systemctl enable --now mihomo`.

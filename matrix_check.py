"""Check the capability matrix against the code.

The matrix is a claim; this script is what makes the protocol column a fact. It reads
the registered protocol types out of proxy/proxy.go and compares them with the rows of
the outbound table in 功能差距矩阵.md.

Two failures are possible and both are worth catching:

- a row says full supports a protocol but nothing is registered under that type, which
  means the table is lying about a capability;
- a type is registered but no row mentions it, which means someone added a protocol and
  forgot the table, and the next reader will conclude it is not there.

The other five tables have no code to compare against, so they get shape checks instead:
every table has to keep the column count its header declares, and the last column of every
row has to say something. The last column is where a gap explains itself, and a blank one
turns a deliberate exclusion into something that looks like an oversight.
"""

import os
import re
import sys

import readme_check

REPO = os.path.dirname(os.path.abspath(__file__))
ADR = os.path.join(REPO, "docs", "nak-dev-docs", "1-决策记录",
                   "ADR-010-双轨发行与scope扩展.md")
MATRIX = os.path.join(REPO, "docs", "nak-dev-docs", "2-架构设计", "功能差距矩阵.md")
PROXY = os.path.join(REPO, "proxy", "proxy.go")


# A profile may name either spelling; the table lists one. Folding them here keeps the
# check honest without forcing a row per alias.
ALIASES = {
    "socks": "socks5",
    "shadowsocks": "ss",
    "hy2": "hysteria2",
}


def canonical(types):
    return {ALIASES.get(name, name) for name in types}


def registered_types():
    with open(PROXY, "r", encoding="utf-8") as handle:
        source = handle.read()

    # Only the Build switch matters. Every `case "..."` there is a type a profile may
    # name; aliases share a case and are counted separately because a profile can use
    # either spelling.
    start = source.find("switch strings.ToLower(entry.Type)")
    if start < 0:
        raise AssertionError("the protocol switch moved; update this script")
    body = source[start:]
    end = body.find("default:")
    if end < 0:
        raise AssertionError("the protocol switch has no default; update this script")
    body = body[:end]

    return set(re.findall(r'"([^"]+)"', body))


def matrix_rows():
    with open(MATRIX, "r", encoding="utf-8") as handle:
        lines = handle.read().splitlines()

    rows = []
    in_section = False
    for line in lines:
        if line.startswith("## 出站协议"):
            in_section = True
            continue
        if in_section and line.startswith("## "):
            break
        if not in_section or not line.startswith("|"):
            continue

        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if len(cells) < 9 or cells[0] in ("协议", "---") or set(cells[0]) <= {"-"}:
            continue

        protocol, lite, full = cells[0], cells[1], cells[2]
        code_type = cells[-2].strip("`")
        verification = cells[-1]
        rows.append({"protocol": protocol, "lite": lite, "full": full,
                     "type": code_type, "verified": verification})
    return rows


def table_shapes():
    """Every markdown table in the file, as (section, header cells, [row cells])."""
    with open(MATRIX, "r", encoding="utf-8") as handle:
        lines = handle.read().splitlines()

    tables = []
    section = ""
    current = None
    for line in lines:
        if line.startswith("## "):
            section = line[3:].strip()
            current = None
            continue
        if not line.startswith("|"):
            current = None
            continue

        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if set(cells[0]) <= {"-"}:
            continue
        if current is None:
            current = {"section": section, "header": cells, "rows": []}
            tables.append(current)
            continue
        current["rows"].append(cells)
    return tables


def adr_batch_rows():
    """Parse the B1-B8 completion table out of ADR-010.

    The batch table is the document that says which capabilities are done. It drifted:
    B3 said VLESS UDP had no real-server verification while TestVLESSExchangeUDPWithRealServer
    was passing, and B6 said AnyTLS and Hysteria2 were not implemented while both had
    third-party servers behind their tests. A reader planning a deployment would have
    concluded two protocols were missing that shipped rounds earlier.
    """
    with open(ADR, "r", encoding="utf-8") as handle:
        text = handle.read()
    rows = []
    for line in text.splitlines():
        match = re.match(r"\| (B\d+b?) \| ([^|]+) \| ([^|]+) \|", line)
        if match:
            rows.append({"batch": match.group(1), "content": match.group(2).strip(),
                         "verdict": match.group(3).strip()})
    return rows


def check_adr_batches(failures):
    """Cross-check every "not done" claim in the batch table against the tree.

    Only the negative claims are checked, and only where the claim names a capability that
    leaves a file behind. "vmess UDP is not done" is verifiable by looking for
    vmess_udp.go; "geoip is not done" is not, because a skipped rule type leaves nothing
    to find. That asymmetry is why this checks a fixed list rather than trying to read
    intent out of prose.
    """
    rows = adr_batch_rows()
    if len(rows) < 8:
        failures.append(f"ADR-010 batch table: parsed {len(rows)} rows, expected at least 8")
        return

    by_batch = {row["batch"]: row["verdict"] for row in rows}

    # Each entry: the batch, a phrase that must still appear in its verdict, and the file
    # that proves the capability exists. If the file exists the verdict must not still say
    # the capability is missing.
    implemented = [
        ("B1b", "2022", "proxy/shadowsocks_2022.go"),
        ("B2", "规则", "proxy/rules.go"),
        ("B3", "ASSOCIATE", "socks/udp_full.go"),
        ("B4", "DoH", "resolver/doh.go"),
        ("B5", "xhttp", "proxy/xhttp.go"),
        ("B5", "quic", "proxy/quic.go"),
        ("B6", "AnyTLS", "proxy/anytls.go"),
        ("B6", "Hysteria2", "proxy/hysteria2.go"),
        ("B7", "定时拉取", "subscription/subscription_full.go"),
        ("B8", "quota", "socks/limiter.go"),
    ]

    for batch, phrase, relative in implemented:
        verdict = by_batch.get(batch)
        if verdict is None:
            failures.append(f"ADR-010 batch table: no row for {batch}")
            continue
        path = os.path.join(REPO, relative.replace("/", os.sep))
        if not os.path.exists(path):
            failures.append(f"{batch}: the table describes {phrase} but {relative} is gone")
            continue
        if phrase not in verdict:
            failures.append(
                f"{batch}: {relative} exists, so the verdict has to mention {phrase!r}; "
                f"it reads {verdict[:60]!r}")
            continue
        # Mentioning the name is not enough. The drift this catches said "AnyTLS and
        # Hysteria2 are not done" while both had third-party servers behind their tests, so
        # the phrase was present and the claim was still false. What matters is whether the
        # denial is attached to this capability, not whether the row contains the word
        # somewhere: B3 says "vmess 未做" and B8 says "按节点限速未做", and both are true.
        for denial in re.finditer(r"(未做|尚未|还没|not implemented)", verdict):
            clause = verdict[:denial.start()].rsplit("；", 1)[-1].rsplit("。", 1)[-1]
            if phrase in clause or phrase.lower() in clause.lower():
                failures.append(
                    f"{batch}: {relative} exists but the verdict says {phrase!r} is "
                    f"{denial.group(1)!r}; the file and the sentence disagree")

    # The negative claims: these must still be named as outstanding. Matched as whole
    # words, because a substring test finds "vmess" inside "sing-vmess" and concludes the
    # gap is still documented when the sentence saying so has been deleted.
    for batch, phrase in [("B3", "vmess"), ("B2", "geoip")]:
        verdict = by_batch.get(batch, "")
        if not re.search(rf"(?<![\w/-]){re.escape(phrase)}(?![\w-])", verdict, re.I):
            failures.append(
                f"{batch}: the table no longer names {phrase!r} as the outstanding gap; "
                "either it was done and the row needs rewording, or the gap was lost")


def performance_sizes():
    """Read the binary sizes the matrix claims, and the sizes the tree actually produces.

    The performance table carried 9.20 and 12.13 MB for two rounds after the real numbers
    became 9.16 and 14.66. Nothing caught it because nothing built the kernel: readme_check
    compares the README against the build, but this file is not the README.
    """
    with open(MATRIX, "r", encoding="utf-8") as handle:
        text = handle.read()
    match = re.search(r"\| 二进制 \| ([0-9.]+) MB \| ([0-9.]+) MB \|", text)
    if not match:
        return None, None, text
    return match.group(1), match.group(2), text


def check_performance_sizes(failures):
    claimed_lite, claimed_full, _ = performance_sizes()
    if claimed_lite is None:
        failures.append("功能差距矩阵: the performance table lost its binary row")
        return
    try:
        actual_lite = readme_check.build_size(None)
        actual_full = readme_check.build_size("full")
    except Exception as error:  # noqa: BLE001 - a build failure is a failure to report
        failures.append(f"功能差距矩阵: could not build the kernel to check sizes: {error}")
        return
    if claimed_lite != actual_lite:
        failures.append(
            f"功能差距矩阵: binary row says lite {claimed_lite} MB, the build is {actual_lite} MB")
    if claimed_full != actual_full:
        failures.append(
            f"功能差距矩阵: binary row says full {claimed_full} MB, the build is {actual_full} MB")


def check_endpoint_list(failures):
    """The ops table names the control endpoints. Check them against the mux.

    It listed six of twelve, so /version, /nodes/select, /regions/members and /panel were
    documented nowhere outside the API reference. A reader deciding whether this kernel can
    answer a question would conclude it cannot.
    """
    with open(MATRIX, "r", encoding="utf-8") as handle:
        text = handle.read()
    match = re.search(r"\| 控制端点（读） \|[^|]*\|[^|]*\|[^|]*\|[^|]*\| ([^|]+) \|", text)
    if not match:
        failures.append("功能差距矩阵: the read-endpoint row is gone")
        return
    named = set(re.findall(r"`(/[a-z/]*)`", match.group(1)))

    with open(os.path.join(REPO, "control", "server.go"), "r", encoding="utf-8") as handle:
        source = handle.read()
    registered = set(re.findall(r'mux\.HandleFunc\("([^"]+)"', source))
    # The bare "/" handler is the catch-all 404; it is not an endpoint worth naming.
    registered.discard("/")

    for missing in sorted(registered - named):
        failures.append(
            f"功能差距矩阵: control/server.go registers {missing!r} but the ops table omits it")
    for extra in sorted(named - registered):
        failures.append(
            f"功能差距矩阵: the ops table names {extra!r}, which control/server.go does not register")


def main():
    types = canonical(registered_types())
    rows = matrix_rows()
    if not rows:
        raise AssertionError("no rows parsed from the outbound table; the format changed")

    failures = []

    claimed = set()
    for row in rows:
        supported = row["full"] == "✓" or row["lite"] == "✓"
        if not supported:
            if row["type"] != "—":
                failures.append(
                    f"{row['protocol']}: marked as not supported but names a code type "
                    f"({row['type']}); use — instead"
                )
            continue

        if row["type"] == "—":
            failures.append(f"{row['protocol']}: marked as supported but names no code type")
            continue

        claimed.add(row["type"])
        if row["type"] not in types:
            failures.append(
                f"{row['protocol']}: the table claims support for type {row['type']!r}, "
                "but proxy.Build does not register it"
            )

    # A supported protocol has to say how it was verified. "Supported but never
    # exercised" is the state that produced this column: Trojan and VMess were marked ✓
    # with no successful handshake behind them, and TUIC had no test file at all.
    for row in rows:
        if row["full"] != "✓" and row["lite"] != "✓":
            continue
        # 真对端 means a third-party server completed a real exchange. 真对端（解码层） means a
        # third-party implementation decoded what the client wrote without the exchange
        # completing end to end: a real check of wire format and authentication, short of a
        # working tunnel. Collapsing the two would either overstate VMess or understate it.
        if row["verified"] not in ("真对端", "真对端（解码层）", "自建制", "单元", "无"):
            failures.append(
                f"{row['protocol']}: verification column reads {row['verified']!r}, which is not "
                "one of 真对端 / 真对端（解码层） / 自建制 / 单元 / 无"
            )
        if row["verified"] == "无":
            failures.append(
                f"{row['protocol']}: marked supported but has no test at all; either add one or "
                "stop claiming the capability"
            )

    for code_type in sorted(types - canonical(claimed)):
        failures.append(
            f"proxy.Build registers {code_type!r} but no matrix row mentions it; "
            "a reader would conclude the protocol is missing"
        )

    # The remaining tables describe capabilities with no registry behind them. What can be
    # checked mechanically is that they keep their shape and that no row leaves its
    # explanation blank.
    check_adr_batches(failures)
    check_performance_sizes(failures)
    check_endpoint_list(failures)

    tables = table_shapes()
    checked_rows = 0
    for table in tables:
        width = len(table["header"])
        for cells in table["rows"]:
            checked_rows += 1
            if len(cells) != width:
                failures.append(
                    f"{table['section']} / {cells[0]}: {len(cells)} cells against a "
                    f"{width}-column header"
                )
                continue
            if not cells[-1]:
                failures.append(
                    f"{table['section']} / {cells[0]}: the last column is empty; a gap has to "
                    "say why, or it reads as an oversight"
                )

    if len(tables) < 5:
        failures.append(
            f"only {len(tables)} tables parsed; the file lost a section or the format changed"
        )

    if failures:
        for failure in failures:
            print(f"FAIL: {failure}")
        return 1

    print(f"PASS: {len(rows)} rows, {len(claimed)} supported types, all consistent with proxy.Build")
    print(f"      {len(adr_batch_rows())} ADR-010 batches, every verdict matches the tree")
    lite_mb, full_mb, _ = performance_sizes()
    print(f"      binary row matches the build: lite {lite_mb} MB, full {full_mb} MB")
    print(f"      every control endpoint in the ops table matches the mux")
    print(f"      {len(tables)} tables, {checked_rows} rows, every cell count and trailing note intact")
    print("registered: " + ", ".join(sorted(types)))
    return 0


if __name__ == "__main__":
    sys.exit(main())

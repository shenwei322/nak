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

REPO = os.path.dirname(os.path.abspath(__file__))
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
        if row["verified"] not in ("真对端", "自建制", "单元", "无"):
            failures.append(
                f"{row['protocol']}: verification column reads {row['verified']!r}, which is not "
                "one of 真对端 / 自建制 / 单元 / 无"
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
    print(f"      {len(tables)} tables, {checked_rows} rows, every cell count and trailing note intact")
    print("registered: " + ", ".join(sorted(types)))
    return 0


if __name__ == "__main__":
    sys.exit(main())

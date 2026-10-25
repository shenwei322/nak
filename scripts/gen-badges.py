#!/usr/bin/env python3
"""Generate the README badges as local SVGs.

shields.io is unreliable from mainland networks, and a badge that renders as a
broken image is worse than a plain number, so the shapes live in the repository
and are committed. Re-run this after changing a number it prints.

    python scripts/gen-badges.py
"""

import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / ".github" / "badges"


def go_directive():
    """The Go version go.mod pins, which is what the badge claims."""
    text = (ROOT / "go.mod").read_text(encoding="utf-8")
    match = re.search(r"^go (\S+)$", text, re.M)
    return match.group(1) if match else "unknown"


def lite_binary_size():
    """Build the default binary and read its size.

    Hardcoding this number is how the badge drifted three releases behind the
    text it sits above: regenerating did not help, because the value was a
    literal. Measuring makes the badge unable to disagree with the build.
    """
    target = ROOT / "nak-badge-tmp"
    env = {"CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": "amd64"}
    subprocess.run(
        ["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", str(target), "."],
        cwd=ROOT, check=True, env={**__import__("os").environ, **env},
    )
    size = target.stat().st_size / (1024 * 1024)
    target.unlink()
    return f"{size:.2f} MB"


BADGES = {
    "release.svg": ("release", "v1.0.0", "#0e7fc0"),
    "go.svg": ("go", go_directive(), "#00ADD8"),
    "binary.svg": ("binary", lite_binary_size(), "#2ea043"),
    "idle-rss.svg": ("idle rss", "19.6 MB", "#2ea043"),
    "scope.svg": ("scope", "10 protocols", "#6e7681"),
    "license.svg": ("license", "MIT", "#3da639"),
}

TEMPLATE = """<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="20" role="img" aria-label="{label}: {value}">
  <title>{label}: {value}</title>
  <clipPath id="r"><rect width="{width}" height="20" rx="3" fill="#fff"/></clipPath>
  <g clip-path="url(#r)">
    <rect width="{left}" height="20" fill="#555"/>
    <rect x="{left}" width="{right}" height="20" fill="{color}"/>
  </g>
  <g fill="#fff" text-anchor="middle" font-family="Verdana,DejaVu Sans,sans-serif" font-size="11">
    <text x="{lx}" y="14">{label}</text>
    <text x="{rx}" y="14">{value}</text>
  </g>
</svg>
"""


def measure(text: str) -> int:
    """Approximate the rendered width of a label at 11px Verdana."""
    return int(len(text) * 6.5) + 10


def render(label: str, value: str, color: str) -> str:
    left = measure(label)
    right = measure(value)
    return TEMPLATE.format(
        label=label,
        value=value,
        color=color,
        left=left,
        right=right,
        width=left + right,
        lx=left / 2,
        rx=left + right / 2,
    )


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    for name, (label, value, color) in BADGES.items():
        path = OUT / name
        path.write_text(render(label, value, color), encoding="utf-8", newline="\n")
        print(f"wrote {path.relative_to(OUT.parent.parent)}")


if __name__ == "__main__":
    main()

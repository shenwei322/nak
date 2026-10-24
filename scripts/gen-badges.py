#!/usr/bin/env python3
"""Generate the README badges as local SVGs.

shields.io is unreliable from mainland networks, and a badge that renders as a
broken image is worse than a plain number, so the shapes live in the repository
and are committed. Re-run this after changing a number it prints.

    python scripts/gen-badges.py
"""

from pathlib import Path

OUT = Path(__file__).resolve().parent.parent / ".github" / "badges"

BADGES = {
    "release.svg": ("release", "v1.0.0", "#0e7fc0"),
    "go.svg": ("go", "1.25.1", "#00ADD8"),
    "binary.svg": ("binary", "9.19 MB", "#2ea043"),
    "idle-rss.svg": ("idle rss", "19.6 MB", "#2ea043"),
    "scope.svg": ("scope", "TCP only", "#6e7681"),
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

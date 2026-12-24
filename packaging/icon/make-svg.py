#!/usr/bin/env python3
"""Writes icon.svg (gauge and NZB) and icon-small.svg (gauge only, for 16-32 px).

Plain shapes only: no font is needed, so the icon looks the same everywhere.
"""
import math
import os

BG, TRACK, FAST, INK = "#0F172A", "#334155", "#F59E0B", "#F8FAFC"


def gauge(cx, cy, r, width, needle, hub):
    def at(deg, rr=r):
        return cx + rr * math.cos(math.radians(deg)), cy - rr * math.sin(math.radians(deg))
    (x1, y1), (x2, y2), (xt, yt) = at(225), at(-45), at(90)
    nx, ny = at(40, r * 0.78)
    return (
        f'<path d="M {x1:.1f} {y1:.1f} A {r} {r} 0 1 1 {x2:.1f} {y2:.1f}" fill="none" '
        f'stroke="{TRACK}" stroke-width="{width}" stroke-linecap="round"/>'
        f'<path d="M {xt:.1f} {yt:.1f} A {r} {r} 0 0 1 {x2:.1f} {y2:.1f}" fill="none" '
        f'stroke="{FAST}" stroke-width="{width}" stroke-linecap="round"/>'
        f'<line x1="{cx}" y1="{cy}" x2="{nx:.1f}" y2="{ny:.1f}" stroke="{INK}" '
        f'stroke-width="{needle}" stroke-linecap="round"/>'
        f'<circle cx="{cx}" cy="{cy}" r="{hub}" fill="{INK}"/>'
    )


def letters(top, bottom, width, gap, stroke):
    x = 256 - (3 * width + 2 * gap) / 2
    mid = (top + bottom) / 2
    n = f"M {x} {bottom} L {x} {top} L {x + width} {bottom} L {x + width} {top}"
    x += width + gap
    z = f"M {x} {top} L {x + width} {top} L {x} {bottom} L {x + width} {bottom}"
    x += width + gap
    r1, r2 = (mid - top) / 2, (bottom - mid) / 2
    e1, e2 = x + width - r1 - 4, x + width - r2 - 2
    b = (f"M {x} {bottom} L {x} {top} L {e1} {top} A {r1} {r1} 0 0 1 {e1} {mid} L {x} {mid} "
         f"L {e2} {mid} A {r2} {r2} 0 0 1 {e2} {bottom} L {x} {bottom}")
    return (f'<path d="{n} {z} {b}" fill="none" stroke="{INK}" stroke-width="{stroke}" '
            f'stroke-linecap="round" stroke-linejoin="round"/>')


def svg(body):
    return ('<svg xmlns="http://www.w3.org/2000/svg" width="512" height="512" viewBox="0 0 512 512">'
            f'<rect x="32" y="32" width="448" height="448" rx="104" fill="{BG}"/>{body}</svg>\n')


here = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(here, "icon.svg"), "w") as f:
    f.write(svg(gauge(256, 218, 132, 38, 22, 26) + letters(348, 420, 54, 24, 24)))
with open(os.path.join(here, "icon-small.svg"), "w") as f:
    f.write(svg(gauge(256, 284, 150, 76, 56, 52)))

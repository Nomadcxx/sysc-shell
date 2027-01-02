#!/usr/bin/env python3
"""Draws the weather illustrations. Needs rsvg-convert. See SOURCE.md."""
import math
import pathlib
import subprocess

HERE = pathlib.Path(__file__).parent
SIZE = 384

# One palette for dark grounds and one for light, where a white cloud would
# disappear into the surface.
PALETTES = {
    "dark": dict(cloud="#EEF3FC", shade="#C3CFE4", grey="#B8C4D8", greyshade="#8D9BB5", sun="#FFB938",
                 core="#FFD36B", moon="#C9D2FF", drop="#6FB4FF", flake="#DCEBFF", bolt="#FFC64B", mist="#B8C4D8"),
    "light": dict(cloud="#AFC0DE", shade="#8499BF", grey="#8C9BB8", greyshade="#65748F", sun="#F29A00",
                  core="#FFBE3D", moon="#6873C4", drop="#1F78D8", flake="#4F8FDC", bolt="#E08A00", mist="#7485A3"),
}


def cloud(x, y, s, a="cloud", b="shade"):
    return (f'<g transform="translate({x} {y}) scale({s})">'
            f'<path d="M11 30a8 8 0 0 1 .6-16A11 11 0 0 1 32.6 13.2 8.5 8.5 0 0 1 33 30Z" fill="{{{a}}}"/>'
            f'<path d="M11 30a8 8 0 0 1-7.35-5.6C12 27.5 30 27 39.8 23.5A8.5 8.5 0 0 1 33 30Z" fill="{{{b}}}"/></g>')


def sun(cx, cy, r):
    amp = r * 0.07
    pts = []
    for i in range(144):
        a = 2 * math.pi * i / 144
        q = r - amp + amp * math.cos(10 * a)
        pts.append(f"{cx + q * math.cos(a):.2f} {cy + q * math.sin(a):.2f}")
    return f'<path d="M{" L".join(pts)}Z" fill="{{sun}}"/><circle cx="{cx}" cy="{cy}" r="{r * 0.62:.2f}" fill="{{core}}"/>'


def moon(x, y, s):
    return f'<path transform="translate({x} {y}) scale({s})" d="M9-9A12 12 0 1 0 12 5 10 10 0 0 1 9-9Z" fill="{{moon}}"/>'


def line(d, ink, w=3):
    return f'<path d="{d}" stroke="{{{ink}}}" stroke-width="{w}" stroke-linecap="round" fill="none"/>'


def dots(points, r):
    return "".join(f'<circle cx="{x}" cy="{y}" r="{r}" fill="{{flake}}"/>' for x, y in points)


ART = {
    "clear-day": sun(24, 24, 17),
    "clear-night": moon(24, 24, 1.25),
    "partly-cloudy": sun(31, 17, 12) + cloud(2, 11, 0.98),
    "partly-cloudy-night": moon(32, 16, 0.85) + cloud(2, 11, 0.98, "grey", "greyshade"),
    "cloud": cloud(10, 3, 0.8, "grey", "greyshade") + cloud(1, 10, 1),
    "fog": cloud(2, -1, 1) + line("M9 35H33M39 35H40M15 42H16M22 42H39", "mist"),
    "rain": cloud(2, 1, 1) + "".join(line(f"M{x} 35l-2.5 6.5", "drop") for x in (16, 25, 34)),
    "snow": cloud(2, 1, 1) + dots([(15, 37), (24, 41), (33, 37)], 2.2),
    "heavy-snow": cloud(2, -1, 1, "grey", "greyshade") + dots([(12, 35), (24, 35), (36, 35), (18, 42), (30, 42)], 2.6),
    "thunderstorm": cloud(2, 1, 1, "grey", "greyshade") + '<path d="M25 28l-7 9h6l-2 8 9-11h-6l3-6Z" fill="{bolt}"/>',
}

for ground, palette in PALETTES.items():
    for name, body in ART.items():
        svg = f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48">{body.format(**palette)}</svg>'
        subprocess.run(["rsvg-convert", "-w", str(SIZE), "-h", str(SIZE), "-o", str(HERE / f"{name}-{ground}.png")],
                       input=svg.encode(), check=True)

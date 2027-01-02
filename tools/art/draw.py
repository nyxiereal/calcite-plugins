"""Draws each plugin's icon and banner: `python3 tools/art/draw.py [PLUGIN ...]`.

Both are pixel art, which the store shows sharp at every size: icons of 64 by 64 pixels scaled to
512, banners of 320 by 180 scaled to 1920 by 1080. Needs Pillow, NumPy and `make setup`, which has
the typeface: Bricolage Grotesque, the one Calcite's site uses.
"""

import sys
from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFont

from voxels import (BRIGHT, DARK, GROUND, INK, LEAVES, LOG, NAVY, PAPER, ROCK, SHADE, SNOW, TONES, WATER,
                    box, dither, fill, noise, render, spruce)

ROOT = Path(__file__).resolve().parents[2]
FONT = ROOT / ".toolchain/calcite/site/src/app/fonts/BricolageGrotesque-ExtraBold.ttf"
WIDE, HIGH = 320, 180


# ---- banners ----

# Rows above this belong to the lettering.
CLEAR = 88


def lettered(picture, title, line):
    """Puts the plugin's name and what it does above the picture, with no smoothing."""
    image = Image.fromarray(picture)
    draw = ImageDraw.Draw(image)
    draw.fontmode = "1"
    size = 60
    while draw.textlength(title, font=ImageFont.truetype(FONT, size)) > WIDE - 28:
        size -= 1
    draw.text((13, 56), title, font=ImageFont.truetype(FONT, size), fill=INK, anchor="ls")
    draw.text((15, 82), line, font=ImageFont.truetype(FONT, 15), fill=INK, anchor="ls")
    return np.asarray(image)


def scene(voxels, eye, target, fov, haze=None, sun=(-0.6, 0.7, -0.45), middle=0.74):
    """A dithered picture with nothing in the rows of the lettering."""
    # The ground goes on past the edges of the scene.
    beyond, before = 90, 70
    voxels = np.pad(voxels, ((beyond, beyond), (0, 0), (before, 0)), "edge")
    eye, target = ((x + beyond, y, z + before) for x, y, z in (eye, target))
    tone = render(voxels, TONES, (WIDE, HIGH), eye, target, fov, 0.0, sun, haze, middle)
    tone[:CLEAR] = 0
    return dither(tone)


def flat(wide, deep, rough=3, seed=5):
    """Low ground to stand things on, and how high it is."""
    heights = (2 + noise((wide, deep), 26, seed) * rough).astype(int)
    voxels = np.zeros((wide, 70, deep), np.uint8)
    fill(voxels, heights, GROUND)
    return voxels, heights


def hitch():
    """Two hikers across a ravine. The rope hangs in front of the distant peaks."""
    y, x = np.mgrid[:HIGH, :WIDE]
    tone = np.zeros_like(y, float)
    for n, ridge in enumerate(((144, 116, 140, 108, 132, 96, 123, 108, 148),
                               (109, 136, 122, 147, 125, 150, 128, 145, 114),
                               (128, 156, 142, 171, 152, 167, 146, 136, 130))):
        line = np.interp(x[0] // 4 * 4, np.arange(9) * 40, ridge)
        tone[y > line] = (0.12, 0.26, 0.46)[n]
    image = Image.fromarray(dither(tone))
    pen = ImageDraw.Draw(image)
    for x, ground, step in ((83, 159, 1), (238, 146, -1)):
        def rect(u, v, w, h, colour):
            left = x + (u if step == 1 else -u - w)
            pen.rectangle((left, ground + v, left + w - 1, ground + v + h - 1), colour)
        # Exposed rock and turf.
        rect(-85, 0, 100, 40, NAVY)
        rect(-85, 0, 105, 8, INK)
        for k in range(10):
            rect(k * 10 - 84, 8, 6, k * 7 % 13 + 1, INK)
            rect(k * 10 - 84, -(k * 5 % 7), 2, k * 5 % 7 + 1, INK)
        for u, h in ((-59, 52), (-38, 29)):
            rect(u - 2, -h + 8, 4, h, NAVY)
            for i in range(1, 8):
                size = int(h * (i + i % 3) / 31)
                rect(u - size, -h + i * h // 10, size * 2, h // 9 + 1, INK)
        for u in (-10, 2):
            rect(u, -17, 8, 16, INK)
            rect(u, -5, 10, 5, NAVY)
        rect(-10, -35, 20, 19, NAVY)
        rect(-14, -33, 8, 15, INK)
        rect(-12, -32, 4, 9, SHADE)
        rect(0, -31, 18, 8, INK)
        rect(13, -31, 6, 8, NAVY)
        rect(14, -30, 4, 5, PAPER)
        rect(-11, -55, 22, 21, NAVY)
        rect(-4, -48, 14, 12, PAPER)
        rect(-1, -45, 3, 4, NAVY)
        rect(7, -45, 3, 4, NAVY)
        rect(-11, -55, 22, 6, INK)
        if step == 1:
            rect(-11, -51, 26, 3, INK)
            rect(-6, -34, 16, 3, SHADE)
        else:
            rect(-11, -55, 22, 4, SHADE)
            rect(-7, -58, 8, 4, INK)
    for x in range(101, 221):
        t = (x - 101) / 119
        v = round(131 - 13 * t + 93 * t * (1 - t))
        pen.line((x, v - 2, x, v + 3), PAPER)
        pen.line((x, v - 1, x, v + 2), NAVY)
        if x % 5 < 3:
            pen.point((x, v), SHADE)
    return np.asarray(image)


def timber():
    """A stump and its felled trunk, a wood behind them, and a bare peak above the timberline."""
    v = np.zeros((220, 74, 190), np.uint8)
    x, z = np.meshgrid(np.arange(220), np.arange(190), indexing="ij")
    peaks = np.maximum(46 - np.hypot(x - 150, z - 165) * 0.62, 34 - np.hypot(x - 62, z - 175) * 0.6)
    h = (np.maximum(peaks, 2) + noise((220, 190), 20, 3) * 5).astype(int).clip(3, 60)
    h = np.where(z < 58, 5, h)
    fill(v, h, GROUND)
    for i, k in zip(*np.nonzero(h > 24)):
        v[i, h[i, k] - 4:h[i, k], k] = SNOW
    rng = np.random.default_rng(4)
    for i, k in zip(rng.integers(4, 216, 420), rng.integers(62, 186, 420)):
        y = h[i, k]
        if y < 22 and not (v[max(i - 3, 0):i + 4, y:y + 2, max(k - 3, 0):k + 4] > 0).any():
            spruce(v, i, y, k, int(rng.integers(11, 18)))
    y = 5
    box(v, (74, 81), (y, y + 5), (18, 25), DARK)
    box(v, (75, 80), (y + 5, y + 6), (19, 24), BRIGHT)
    box(v, (88, 122), (y, y + 6), (18, 24), DARK)
    for n, wide in enumerate((5, 8, 6, 9, 7, 5, 3)):
        box(v, (118 + n * 4, 122 + n * 4), (y, y + 3 + wide), (21 - wide, 21 + wide), LEAVES)
    return scene(v, (108, 27, -64), (108, 13, 40), 62, haze=420, middle=0.74)


def ridgeline():
    """Ranges behind ranges, each one fainter, in steps of a block."""
    tone = np.zeros((HIGH, WIDE))
    rows = np.arange(HIGH)[:, None]
    for n, (top, tall, block, dark) in enumerate(((92, 26, 2, 0.13), (106, 28, 2, 0.3), (121, 28, 3, 0.5), (137, 28, 3, 0.75), (154, 24, 4, 1.0))):
        rough = noise((WIDE, 4), 66 - n * 6, 21 + n * 7, 4)[:, 0]
        rough = (rough - rough.min()) / np.ptp(rough)
        line = (top + (1 - rough) * tall)[(np.arange(WIDE) // block) * block] // block * block
        below = rows >= line[None, :]
        tone[below] = dark
        # Light on each crest, so the ranges stand apart.
        tone[below & (rows < line[None, :] + 2)] = 0
    return dither(np.where(rows < CLEAR, 0, tone))


def aragonite():
    """A loose heap of world, and the same world packed tight beside it."""
    v, _ = flat(200, 90, 2, 12)
    rng = np.random.default_rng(3)
    kinds = [ROCK, WATER, LEAVES, LOG]
    for i in range(9):
        for k in range(3):
            for j in range(4):
                if j > 3 - abs(i - 4) * 0.8 + rng.random():
                    continue
                x, y, z = 14 + i * 10, 3 + j * 9, 18 + k * 10 + int(rng.integers(0, 3))
                box(v, (x, x + 8), (y, y + 8), (z, z + 8), kinds[(i + j * 2 + k) % 4])
    low = 3
    for thick, kind in ((7, DARK), (3, BRIGHT), (5, DARK), (2, BRIGHT), (3, DARK), (2, BRIGHT)):
        box(v, (142, 166), (low, low + thick), (20, 44), kind)
        low += thick
    return scene(v, (90, 36, -128), (90, 16, 30), 64, middle=0.77)


def touchstone():
    """A path through the air that no player can walk, beside the stone that tells."""
    v, _ = flat(220, 90, 3, 5)
    for i in range(46):
        box(v, (150 + i, 151 + i), (0, 37 - (abs(i - 22) > 18) * 3), (26, 48), DARK)
    for i in range(24):
        box(v, (157 + i, 160 + i), (8 + i, 12 + i), (25, 27), BRIGHT)
        if i % 4 < 2:
            box(v, (170 + i, 173 + i), (6 + i, 9 + i), (25, 27), BRIGHT)
    for n in range(9):
        x, y = 16 + n * 14, 4 + int(23 * np.sin(np.pi * n / 8))
        box(v, (x, x + 6), (y, y + 7), (32, 36), LEAVES if n in (0, 8) else ROCK)
        box(v, (x + 1, x + 5), (y + 7, y + 11), (32, 36), DARK if n in (0, 8) else WATER)
    return scene(v, (106, 28, -140), (106, 17, 36), 66, middle=0.77)


def vivecraft():
    """A headset and two hands, and their double, as through a crystal of Iceland spar."""
    v, _ = flat(220, 90, 3, 9)
    for x, body in ((32, LEAVES), (126, ROCK)):
        box(v, (x, x + 44), (18, 38), (24, 40), body)
        box(v, (x + 5, x + 39), (38, 40), (26, 38), body)
        for lens in (x + 5, x + 24):
            box(v, (lens, lens + 15), (23, 34), (22, 25), DARK)
            box(v, (lens + 1, lens + 14), (24, 33), (21, 23), BRIGHT)
        for hand in (x - 9, x + 46):
            box(v, (hand, hand + 7), (8, 15), (16, 32), body)
            box(v, (hand + 1, hand + 6), (9, 14), (14, 17), DARK)
    return scene(v, (101, 30, -122), (101, 19, 34), 66, middle=0.75)


def voicechat():
    """Sound as rings that run over the ground from whoever speaks."""
    size = 260
    v = np.zeros((size, 70, size), np.uint8)
    x, z = np.meshgrid(np.arange(size), np.arange(size), indexing="ij")
    away = np.hypot(x - 130, z - 96)
    wave = np.cos(away / 4.2) * np.exp(-away / 80)
    top = (8 + 5 * wave).astype(int).clip(2, 40)
    fill(v, top, GROUND)
    for i, k in zip(*np.nonzero((np.cos(away / 4.2) > 0.35) & (away > 12))):
        v[i, top[i, k] - 2:top[i, k], k] = LEAVES if away[i, k] < 105 else LOG
    box(v, (122, 138), (8, 27), (92, 100), LEAVES)
    box(v, (121, 139), (27, 43), (88, 104), ROCK)
    box(v, (121, 139), (39, 44), (87, 105), DARK)
    for eye in (124, 132):
        box(v, (eye, eye + 4), (33, 36), (86, 89), DARK)
    return scene(v, (130, 66, -46), (130, 24, 96), 66, haze=520, middle=0.72)


def discord_bridge():
    """Two shores, a causeway of basalt columns between them and a message on each side."""
    v = np.zeros((260, 70, 130), np.uint8)
    x, z = np.meshgrid(np.arange(260), np.arange(130), indexing="ij")
    shore = np.maximum(52 - x, x - 208)
    fill(v, np.where(shore > 0, 6 + shore * 0.1 + noise((260, 130), 22, 6) * 5, 0).astype(int), ROCK)
    fill(v, np.full((260, 130), 3), GROUND)
    rng = np.random.default_rng(2)
    for i in range(28):
        for k in range(4):
            cx, cz = 46 + i * 6, 34 + k * 6 + (i % 2) * 3
            tall = int(7 + 7 * np.sin(np.pi * i / 27) + rng.integers(0, 4))
            box(v, (cx, cx + 6), (0, tall), (cz, cz + 6), LEAVES if (i + k) % 3 else LOG)
    for at, body, mark, tail in ((12, DARK, BRIGHT, 40), (208, BRIGHT, DARK, 214)):
        box(v, (at, at + 40), (23, 44), (44, 50), body)
        box(v, (tail, tail + 6), (16, 23), (44, 50), body)
        for dot in range(3):
            box(v, (at + 7 + dot * 10, at + 13 + dot * 10), (31, 37), (42, 45), mark)
    # The white one needs an edge to stand out from the sky.
    box(v, (206, 250), (21, 46), (50, 52), DARK)
    return scene(v, (131, 38, -152), (131, 20, 40), 68, middle=0.75)


# ---- icons ----

class Icon:
    """64 by 64 pixels in flat colours on blue."""

    def __init__(self, ground=INK):
        self.px = np.full((64, 64, 3), ground, np.uint8)

    def rect(self, x0, y0, x1, y1, colour):
        self.px[max(y0, 0):max(y1, 0), max(x0, 0):max(x1, 0)] = colour

    def where(self, test, colour):
        """Colours each pixel (x, y) for which `test(x, y)` holds."""
        y, x = np.mgrid[0:64, 0:64]
        self.px[test(x, y)] = colour

    def cube(self, cx, top, half, high, faces, bands=None):
        """A block in the usual view, `half` wide on each side. `bands` colours rows of its sides."""
        for x in range(cx - half, cx + half):
            away = (cx - 1 - x if x < cx else x - cx) // 2
            start, end = top + away, top + half - 1 - away
            self.px[start:end, x] = faces[0]
            for row in range(high):
                left, right = bands[row] if bands else faces[1:]
                if 0 <= end + row < 64:
                    self.px[end + row, x] = left if x < cx else right


def icon_timber():
    i = Icon()
    i.where(lambda x, y: y > 47, NAVY)
    for top, wide, high in ((5, 7, 11), (13, 11, 13), (23, 16, 15)):
        i.where(lambda x, y: (y >= top) & (y < top + high) & (np.abs(x - 31.5) < 2 + (y - top) // 2 * 2 * wide / high), PAPER)
        i.where(lambda x, y: (y >= top) & (y < top + high) & (x > 31) & (np.abs(x - 31.5) < 2 + (y - top) // 2 * 2 * wide / high), SHADE)
    i.rect(28, 38, 36, 56, PAPER)
    i.rect(32, 38, 36, 56, SHADE)
    # The notch an axe leaves.
    i.where(lambda x, y: (x >= 28) & (x < 34) & (np.abs(y - 47.5) < (34 - x) * 0.6), NAVY)
    i.rect(24, 56, 40, 59, PAPER)
    return i


def icon_ridgeline():
    i = Icon()
    x, y = np.arange(64), np.mgrid[0:64, 0:64][0]
    def range_of(points, colour):
        line = np.interp(x, *zip(*points)).astype(int) // 2 * 2
        i.px[y >= line[None, :]] = colour
    i.where(lambda x, y: (x - 47) ** 2 + (y - 15) ** 2 < 49, PAPER)
    range_of(((0, 30), (10, 21), (18, 29), (28, 14), (40, 29), (50, 23), (63, 33)), (92, 116, 224))
    range_of(((0, 41), (12, 30), (22, 40), (36, 27), (50, 41), (63, 34)), SHADE)
    range_of(((0, 47), (16, 52), (30, 40), (44, 52), (63, 45)), PAPER)
    range_of(((0, 57), (20, 60), (40, 55), (63, 59)), NAVY)
    return i


def icon_aragonite():
    i = Icon()
    bands = [side for thick, blue in ((9, 0), (3, 1), (6, 0), (3, 1), (3, 0), (2, 1), (2, 0))
             for side in [(NAVY, NAVY) if blue else (PAPER, SHADE)] * thick]
    i.cube(32, 6, 26, len(bands), (PAPER, PAPER, SHADE), bands)
    # An outline of the lid, so the top reads as a face of its own.
    for x in range(6, 58):
        away = (31 - x if x < 32 else x - 32) // 2
        i.px[6 + 25 - away, x] = NAVY
    return i


def icon_touchstone():
    i = Icon()
    corners = lambda x, y, r: (np.abs(x - 31.5) + np.abs(y - 31.5) < r)
    i.where(lambda x, y: (x > 5) & (x < 58) & (y > 5) & (y < 58) & corners(x, y, 42), NAVY)
    i.where(lambda x, y: (x > 5) & (x < 58) & (y > 5) & (y < 53) & corners(x, y, 41), PAPER)
    i.where(lambda x, y: (np.abs(x + y - 52) < 32) & (np.abs(x - y - (-4)) < 6) & corners(x, y, 34), INK)
    # The second streak breaks up: that one was not gold.
    streak = lambda x, y: (np.abs(x + y - 70) < 25) & (np.abs(x - y - 15) < 5)
    i.where(lambda x, y: streak(x, y) & ((x // 3 + y // 3) % 2 == 0), INK)
    return i


def icon_vivecraft():
    i = Icon()
    # A headset, and its double beside it, as Iceland spar shows whatever lies under it.
    def headset(dx, dy, body, lens):
        i.rect(8 + dx, 16 + dy, 50 + dx, 40 + dy, body)
        i.rect(12 + dx, 13 + dy, 46 + dx, 16 + dy, body)
        i.rect(24 + dx, 35 + dy, 34 + dx, 40 + dy, INK)
        i.rect(13 + dx, 21 + dy, 26 + dx, 32 + dy, lens)
        i.rect(32 + dx, 21 + dy, 45 + dx, 32 + dy, lens)
    headset(8, 10, NAVY, INK)
    i.rect(32, 45, 42, 50, INK)
    headset(0, 0, PAPER, INK)
    i.rect(15, 23, 19, 27, SHADE)
    i.rect(34, 23, 38, 27, SHADE)
    return i


def icon_voicechat():
    i = Icon()
    ring = lambda r0, r1: (lambda x, y: (np.hypot(x - 17.5, y - 31.5) >= r0) & (np.hypot(x - 17.5, y - 31.5) < r1) & (np.abs(y - 31.5) < (x - 17) * 0.95))
    i.where(ring(19, 24), PAPER)
    i.where(ring(29, 34), SHADE)
    i.where(ring(39, 43), (92, 116, 224))
    # A stone that rings when it's struck.
    i.where(lambda x, y: (np.abs(x - 17.5) < 11) & (np.abs(y - 31.5) < 19) & (np.abs(x - 17.5) + np.abs(y - 31.5) * 0.62 < 17.5), NAVY)
    i.where(lambda x, y: (np.abs(x - 16.5) < 10) & (np.abs(y - 30.5) < 18) & (np.abs(x - 16.5) + np.abs(y - 30.5) * 0.62 < 16), PAPER)
    i.where(lambda x, y: (x > 18) & (np.abs(x - 16.5) < 10) & (np.abs(y - 30.5) < 18) & (np.abs(x - 16.5) + np.abs(y - 30.5) * 0.62 < 16), SHADE)
    return i


def icon_discord_bridge():
    i = Icon()
    for x0, colour, mark, tail in ((5, PAPER, INK, 10), (35, NAVY, PAPER, 49)):
        i.rect(x0, 7, x0 + 24, 26, colour)
        i.rect(tail, 26, tail + 5, 31, colour)
        for dot in range(3):
            i.rect(x0 + 4 + dot * 6, 14, x0 + 8 + dot * 6, 18, mark)
    # Basalt columns, tallest in the middle.
    tops = (47, 44, 41, 39, 39, 41, 44, 47)
    for n, top in enumerate(tops):
        i.rect(n * 8, top, n * 8 + 8, 64, SHADE if n % 2 else PAPER)
        i.rect(n * 8 + 7, top + 2, n * 8 + 8, 64, INK)
        i.rect(n * 8, top + 9 + n % 3 * 3, n * 8 + 7, top + 10 + n % 3 * 3, INK)
    i.rect(0, 59, 64, 64, NAVY)
    return i


def icon_hitch():
    """A loop of braided lead with a sliding knot and a loose end."""
    i = Icon()
    loop = [(17, 39), (12, 34), (10, 28), (10, 20), (14, 13), (21, 9), (33, 9),
            (41, 12), (47, 18), (49, 26), (47, 33), (40, 39), (33, 41), (21, 41)]
    tail = [(21, 37), (25, 45), (34, 54), (45, 55), (52, 51), (55, 44)]
    for points in (loop, tail):
        for (x, y), (a, b) in zip(points, points[1:]):
            n = max(abs(a - x), abs(b - y))
            for k in range(n + 1):
                u, v = round(x + (a - x) * k / n), round(y + (b - y) * k / n)
                i.rect(u - 3, v - 3, u + 4, v + 4, SHADE)
                i.rect(u - 3, v - 3, u + 3, v + 1, PAPER)
    for x, y in ((9, 23), (22, 9), (36, 10), (48, 24), (39, 39), (44, 54)):
        for k in range(4):
            i.rect(x + k - 2, y - k, x + k, y - k + 1, INK)
    for k in range(3):
        x, y = 10 + k * 4, 39 + k * 4
        for j in range(10):
            i.rect(x + j, y - j, x + j + 4, y - j + 5, NAVY)
            i.rect(x + j, y - j, x + j + 3, y - j + 3, PAPER)
    return i


def icon_followers(cat=False):
    i = Icon()
    for x in (11, 41):
        i.rect(x, 8, x + 12, 24, NAVY)
        i.rect(x + 2, 6, x + 10, 21, PAPER)
        i.rect(x + 4, 11, x + 8, 20, SHADE)
    i.rect(8, 20, 56, 49, NAVY)
    i.rect(10, 18, 54, 46, PAPER)
    i.rect(14, 46, 50, 51, SHADE)
    i.rect(16, 51, 48, 56, NAVY)
    i.rect(29, 51, 35, 58, PAPER)
    for x in (16, 42):
        i.rect(x, 28, x + 6, 35, NAVY)
    if cat:
        for x in (4, 44):
            for y in (38, 42):
                i.rect(x, y, x + 16, y + 2, NAVY)
        i.rect(28, 36, 36, 40, NAVY)
    else:
        i.rect(21, 36, 43, 48, SHADE)
        i.rect(26, 34, 38, 41, NAVY)
        i.rect(30, 40, 34, 44, NAVY)
    return i


def followers():
    image = Image.new("RGB", (WIDE, HIGH), PAPER)
    pen = ImageDraw.Draw(image)
    pen.rectangle((0, 147, WIDE, HIGH), NAVY)
    pen.rectangle((78, 91, 241, 170), NAVY)
    pen.rectangle((90, 99, 229, 162), INK)
    for x in range(7, WIDE, 13):
        y = 110 + x * 7 % 33
        pen.rectangle((x, y, x + 3, y + 3), SHADE)
    image.paste(Image.fromarray(icon_followers().px), (93, 99))
    image.paste(Image.fromarray(icon_followers(cat=True).px), (163, 99))
    return np.asarray(image)


def patting_hand(rect, x, y):
    """A hand with its fingers to the left and a sleeve to the right, 44 wide and 15 high."""
    rect(x + 15, y, x + 32, y + 13, PAPER)
    rect(x + 15, y + 10, x + 32, y + 13, SHADE)
    for k, start in enumerate((5, 1, 0, 4)):
        rect(x + start, y + k * 3, x + 16, y + k * 3 + 2, PAPER)
    rect(x + 30, y - 2, x + 44, y + 15, NAVY)
    rect(x + 30, y - 2, x + 33, y + 15, PAPER)


def icon_headpat():
    i = Icon()
    # A dog, ears folded back under the hand.
    for x in (9, 47):
        i.rect(x, 25, x + 8, 42, SHADE)
    i.rect(13, 23, 51, 52, PAPER)
    i.rect(13, 48, 51, 52, SHADE)
    for x in (19, 38):
        i.rect(x, 33, x + 7, 36, NAVY)
    i.rect(23, 39, 41, 55, SHADE)
    i.rect(28, 39, 36, 44, NAVY)
    i.rect(31, 44, 33, 49, NAVY)
    patting_hand(i.rect, 12, 9)
    return i


def headpat():
    """The dog has its turn. A cat and a parrot wait."""
    image = Image.new("RGB", (WIDE, HIGH), PAPER)
    pen = ImageDraw.Draw(image)

    def rect(x0, y0, x1, y1, colour):
        pen.rectangle((x0, y0, x1 - 1, y1 - 1), colour)

    rect(0, 160, WIDE, HIGH, NAVY)
    rect(0, 160, WIDE, 163, INK)
    # The dog.
    for x in (136, 150, 178, 192):
        rect(x, 144, x + 7, 164, INK)
    rect(132, 124, 202, 148, INK)
    rect(198, 116, 205, 130, INK)
    rect(108, 112, 142, 140, INK)
    rect(98, 124, 110, 138, INK)
    rect(98, 124, 103, 129, NAVY)
    rect(114, 120, 119, 123, PAPER)
    rect(134, 114, 142, 128, NAVY)
    # The cat.
    for x in (40, 62):
        rect(x, 148, x + 5, 164, NAVY)
    rect(38, 138, 70, 152, NAVY)
    rect(20, 132, 42, 150, NAVY)
    for x in (22, 35):
        rect(x, 127, x + 5, 133, NAVY)
    for x in (24, 33):
        rect(x, 138, x + 4, 141, PAPER)
    rect(68, 118, 72, 142, NAVY)
    # The parrot.
    rect(252, 126, 270, 156, INK)
    rect(250, 112, 268, 130, INK)
    rect(244, 119, 251, 127, NAVY)
    rect(254, 117, 258, 121, PAPER)
    rect(260, 130, 274, 150, NAVY)
    rect(266, 150, 272, 166, INK)
    rect(257, 104, 260, 113, INK)
    for x in (256, 262):
        rect(x, 156, x + 2, 161, INK)

    def outlined(x0, y0, x1, y1, colour):
        rect(x0 - 1, y0 - 1, x1 + 1, y1 + 1, INK)
        rect(x0, y0, x1, y1, colour)

    for k, start in enumerate((4, 1, 0, 3)):
        outlined(104 + start, 97 + k * 3, 124, 99 + k * 3, SHADE)
    outlined(118, 97, 138, 109, SHADE)
    rect(136, 94, 156, 112, INK)
    return np.asarray(image)


def icon_turn():
    i = Icon()
    i.rect(29, 11, 33, 25, NAVY)
    i.rect(23, 7, 30, 13, NAVY)
    for k in range(4):
        i.rect(33 + 3*k, 13 - 2*k, 39 + 3*k, 19 - 2*k, SHADE)
    for colour, offset in ((NAVY, 3), (PAPER, 0)):
        for y, left, right in ((19, 16, 48), (23, 11, 53), (28, 8, 56), (32, 8, 48),
                               (36, 8, 43), (40, 10, 46), (45, 13, 51), (49, 16, 48), (53, 21, 43)):
            i.rect(left, y + offset, right, y + 5 + offset, colour)
    i.rect(26, 19, 36, 23, INK)
    i.rect(29, 53, 35, 58, INK)
    i.rect(15, 29, 19, 36, SHADE)
    i.rect(19, 25, 25, 29, SHADE)
    return i


def turn():
    image = Image.new("RGB", (WIDE, HIGH), PAPER)
    pen = ImageDraw.Draw(image)
    pen.rectangle((0, 94, WIDE, HIGH), INK)
    pen.rectangle((0, 161, WIDE, 167), SHADE)
    pen.rectangle((0, 168, WIDE, HIGH), NAVY)
    image.paste(Image.fromarray(icon_turn().px[:61]), (92, 100))
    for left, top, width, height, colour in (
        (187, 101, 16, 10, NAVY), (181, 110, 28, 5, PAPER), (185, 115, 20, 17, SHADE),
        (177, 129, 36, 26, SHADE), (172, 134, 46, 16, SHADE), (182, 155, 26, 6, NAVY),
        (177, 137, 36, 12, NAVY), (182, 149, 26, 5, NAVY), (189, 115, 4, 14, PAPER),
        (181, 133, 6, 8, PAPER), (187, 143, 4, 4, PAPER), (200, 125, 3, 3, INK)):
        pen.rectangle((left, top, left + width - 1, top + height - 1), colour)
    return np.asarray(image)


ART = {
    "aragonite": (icon_aragonite, aragonite, "Aragonite", "Worlds in a sixth of the space"),
    "discord_bridge": (icon_discord_bridge, discord_bridge, "Causeway", "Chat between Minecraft and Discord"),
    "followers": (icon_followers, followers, "Followers", "Teleport with your pets"),
    "headpat": (icon_headpat, headpat, "Headpat", "Pat players, dogs, cats and parrots"),
    "hitch": (icon_hitch, hitch, "Hitch", "Use a lead on another player"),
    "ridgeline": (icon_ridgeline, ridgeline, "Ridgeline", "Distant Horizons and Voxy terrain"),
    "timber": (icon_timber, timber, "Timberline", "One chop fells the whole tree"),
    "touchstone": (icon_touchstone, touchstone, "Touchstone", "Anti-cheat for survival servers"),
    "turn": (icon_turn, turn, "Turn", "Zombie kills always turn villagers"),
    "vivecraft": (icon_vivecraft, vivecraft, "Doublespar", "Play in VR with Vivecraft"),
    "voicechat": (icon_voicechat, voicechat, "Phonolite", "Proximity voice chat"),
}


def save(pixels, scale, path):
    path.parent.mkdir(exist_ok=True)
    image = Image.fromarray(pixels)
    image.resize((image.width * scale, image.height * scale), Image.Resampling.NEAREST).quantize(8).save(path, optimize=True)


def main():
    for name in sys.argv[1:] or ART:
        icon, banner, title, line = ART[name]
        save(icon().px, 8, ROOT / "plugins" / name / "art/icon.png")
        save(lettered(banner(), title, line), 6, ROOT / "plugins" / name / "art/banner.png")
        print(name)


if __name__ == "__main__":
    main()

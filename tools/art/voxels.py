"""A small voxel renderer: boxes and height fields, lit from one side, drawn in Calcite's blue ink.

A scene is a 3D array of materials. `render` walks a ray through it for each pixel and gives the
tone there, from 0 for paper to 1 for ink. `dither` turns tones into the two or three flat colours
the pixel has in the end, with the same ordered 4 by 4 pattern as Calcite's own pictures.
"""

import numpy as np

PAPER, SHADE, INK, NAVY = (248, 248, 245), (199, 208, 240), (24, 56, 208), (14, 32, 122)
BAYER = (np.array([[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]) + 0.5) / 16


def render(voxels, tones, size, eye, target, fov=50, sky=0.0, sun=(-0.5, 0.8, 0.35), haze=None, middle=0.5):
    """The tone of each pixel of `size` (width, height) for a camera at `eye` that looks at `target`.

    `voxels[x, y, z]` is 0 for air or a material, whose tone is `tones[material]`. `haze` is the
    distance at which things have faded into the sky. The camera's target is `middle` of the way down.
    """
    width, height = size
    eye, target, sun = (np.asarray(v, float) for v in (eye, target, sun))
    sun = sun / np.linalg.norm(sun)
    ahead = target - eye
    ahead /= np.linalg.norm(ahead)
    right = np.cross((0, 1, 0), ahead)
    right /= np.linalg.norm(right)
    up = np.cross(ahead, right)
    half = np.tan(np.radians(fov) / 2)
    xs = (np.arange(width) + 0.5 - width / 2) / (width / 2) * half
    ys = -(np.arange(height) + 0.5 - height * middle) / (width / 2) * half
    rays = ahead + xs[None, :, None] * right + ys[:, None, None] * up
    rays = (rays / np.linalg.norm(rays, axis=2, keepdims=True)).reshape(-1, 3)
    hit, far, side, material = march(voxels, np.broadcast_to(eye, rays.shape), rays)

    out = np.full(len(rays), float(sky))
    at = eye + rays[hit] * far[hit, None]
    normal = np.zeros((hit.sum(), 3))
    normal[np.arange(len(normal)), side[hit]] = -np.sign(rays[hit])[np.arange(len(normal)), side[hit]]
    lit = np.clip(normal @ sun, 0, 1)
    shaded, *_ = march(voxels, at + normal * 1e-3, np.broadcast_to(sun, at.shape), limit=90)
    lit = np.where(shaded, 0, lit)
    tone = np.asarray(tones)[material[hit]] + (1 - lit) * 0.4 - lit * 0.2
    # Thin lines between blocks, where they're near enough to be more than noise.
    inside = at - np.floor(at)
    edge = np.min(np.where(normal == 0, np.minimum(inside, 1 - inside), 1), axis=1)
    tone += np.where((edge < 0.045) & (far[hit] < 26), 0.16, 0)
    if haze:
        clear = np.clip(1 - far[hit] / haze, 0, 1) ** 0.7
        tone = tone * clear + sky * (1 - clear)
    out[hit] = tone
    return np.clip(out, 0, 1).reshape(height, width)


def march(voxels, start, rays, limit=600):
    """Whether each ray hits a block, how far away, on which axis's side, and its material."""
    shape = np.array(voxels.shape)
    rays = np.where(np.abs(rays) < 1e-9, 1e-9, rays)
    step = np.sign(rays).astype(int)
    delta = np.abs(1 / rays)
    # Begin where the ray enters the array.
    low, high = (0 - start) / rays, (shape - start) / rays
    enter = np.minimum(low, high)
    begin = np.clip(enter.max(axis=1), 0, None)
    leave = np.maximum(low, high).min(axis=1)
    point = start + rays * (begin + 1e-6)[:, None]
    cell = np.floor(point).astype(int)
    nxt = begin[:, None] + (np.where(step > 0, cell + 1 - point, point - cell)) * delta
    side = np.where(begin > 0, enter.argmax(axis=1), 1)
    far = begin.copy()
    hit = np.zeros(len(rays), bool)
    material = np.zeros(len(rays), int)
    live = np.flatnonzero(begin < leave)
    for _ in range(limit):
        if not len(live):
            break
        c = cell[live]
        inside = np.all((c >= 0) & (c < shape), axis=1)
        live, c = live[inside], c[inside]
        found = voxels[c[:, 0], c[:, 1], c[:, 2]]
        solid = found > 0
        hit[live[solid]] = True
        material[live[solid]] = found[solid]
        live = live[~solid]
        axis = nxt[live].argmin(axis=1)
        far[live] = nxt[live, axis]
        side[live] = axis
        cell[live, axis] += step[live, axis]
        nxt[live, axis] += delta[live, axis]
    return hit, far, side, material


def dither(tone, dark=INK, light=PAPER):
    """Tones as two flat colours, by the ordered pattern."""
    height, width = tone.shape
    pattern = np.tile(BAYER, (height // 4 + 1, width // 4 + 1))[:height, :width]
    return np.where((tone > pattern)[..., None], np.array(dark), np.array(light)).astype(np.uint8)


def noise(shape, scale, seed, octaves=4):
    """Smooth random hills from 0 to 1."""
    rng = np.random.default_rng(seed)
    out, weight, total = np.zeros(shape), 1.0, 0.0
    for octave in range(octaves):
        cell = max(scale / 2**octave, 1)
        grid = rng.random((int(shape[0] / cell) + 3, int(shape[1] / cell) + 3))
        x, z = np.arange(shape[0]) / cell, np.arange(shape[1]) / cell
        i, j = x.astype(int), z.astype(int)
        u, v = x - i, z - j
        u, v = (u * u * (3 - 2 * u))[:, None], (v * v * (3 - 2 * v))[None, :]
        a, b = grid[np.ix_(i, j)], grid[np.ix_(i + 1, j)]
        c, d = grid[np.ix_(i, j + 1)], grid[np.ix_(i + 1, j + 1)]
        out += weight * ((a * (1 - u) + b * u) * (1 - v) + (c * (1 - u) + d * u) * v)
        total += weight
        weight /= 2
    return out / total


def fill(voxels, heights, material):
    """Fills every column up to its height."""
    levels = np.arange(voxels.shape[1])[None, :, None]
    voxels[(levels < heights[:, None, :]) & (voxels == 0)] = material


def box(voxels, x, y, z, material):
    """Fills a box, given as (from, to) on each axis."""
    voxels[slice(*x), slice(*y), slice(*z)] = material


def spruce(voxels, x, y, z, height):
    """A pine of `height` blocks that stands on y."""
    for k in range(height):
        level = y + k
        if level >= voxels.shape[1]:
            break
        if k < 2:
            voxels[x, level, z] = LOG
            continue
        left = height - k
        radius = min(3, (left + 1) // 2 if left % 2 else left // 3)
        for i in range(-radius, radius + 1):
            for j in range(-radius, radius + 1):
                if abs(i) + abs(j) <= radius + (radius > 1) and 0 <= x + i < voxels.shape[0] and 0 <= z + j < voxels.shape[2]:
                    voxels[x + i, level, z + j] = LEAVES


# Materials that scenes share, and how dark each is in full light.
GROUND, SNOW, ROCK, LOG, LEAVES, WATER, BRIGHT, DARK = range(1, 9)
TONES = [0, 0.26, 0.02, 0.36, 0.62, 0.7, 0.46, 0.0, 0.95]

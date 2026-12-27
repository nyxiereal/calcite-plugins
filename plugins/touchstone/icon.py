"""Draws the Touchstone icon as 64 x 64 pixel art and scales it to the store's 512 x 512.

A touchstone is a dark stone that gold is rubbed on to test it. Real gold leaves a whole streak, and
the fake one beside it breaks up. The shading is Calcite's: its blue on paper through a 4 x 4 Bayer matrix.
"""
import subprocess, pathlib
PAPER, BLUE, NAVY, HONEY = (248,248,245), (24,56,208), (14,32,122), (240,178,62)
N, K, DEPTH = 64, 8, 8
BAYER = ((0,8,2,10), (12,4,14,6), (3,11,1,9), (15,7,13,5))
# The stone's top face, a slab with chipped corners.
FACE = ((20,5), (52,5), (60,13), (60,38), (47,51), (12,51), (4,43), (4,21))

def inside(x, y):
    hit = False
    for (x0, y0), (x1, y1) in zip(FACE, FACE[1:] + FACE[:1]):
        if (y0 > y) != (y1 > y) and x < (x1-x0)*(y-y0)/(y1-y0) + x0: hit = not hit
    return hit

def dither(x, y, share): return share > (BAYER[y%4][x%4] + .5)/16

face = [[inside(x+.5, y+.5) for x in range(N)] for y in range(N)]
px = [[PAPER]*N for _ in range(N)]
for y in range(N):
    for x in range(N):
        if face[y][x]:
            # Light from the top left. The streaks run up and to the right.
            px[y][x] = NAVY if dither(x, y, (x+y-46)/60) else BLUE
            along, across = x-y, x+y
            if -25 <= along <= 28 and 42 <= across < 54: px[y][x] = HONEY
            if -21 <= along <= 32 and 63 <= across < 75 and dither(x, y, 1.1-(along+21)/48): px[y][x] = HONEY
        elif any(y-d >= 0 and face[y-d][x] for d in range(1, DEPTH+1)): px[y][x] = NAVY
raw = b''.join(bytes(px[y//K][x//K]) for y in range(N*K) for x in range(N*K))
subprocess.run(['magick','-size',f'{N*K}x{N*K}','-depth','8','rgb:-','PNG24:'+str(pathlib.Path(__file__).parent/'icon.png')], input=raw, check=True)

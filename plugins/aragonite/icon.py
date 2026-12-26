"""Draws the Aragonite icon as 64 x 64 pixel art and scales it to the store's 512 x 512."""
import subprocess, pathlib
HONEY, PAPER, SHADE, BLUE, NAVY = (240,178,62), (248,248,245), (205,212,238), (24,56,208), (14,32,122)
N, K, TOP, HALF = 64, 8, 5, 26
# Layers down a side, each thinner than the last: (is it blue, its height).
bands = [blue for blue, n in ((1,10),(0,3),(1,6),(0,3),(1,3),(0,2),(1,2)) for _ in range(n)]
px = [[HONEY]*N for _ in range(N)]
for x in range(32-HALF, 32+HALF):
    d = (31-x if x < 32 else x-32)//2        # 2:1 steps, out from the middle
    edge = TOP + HALF - 1 - d
    for y in range(TOP + d, edge): px[y][x] = PAPER
    for i, blue in enumerate(bands):
        px[edge+i][x] = (BLUE if blue else PAPER) if x < 32 else (NAVY if blue else SHADE)
raw = b''.join(bytes(px[y//K][x//K]) for y in range(N*K) for x in range(N*K))
subprocess.run(['magick','-size',f'{N*K}x{N*K}','-depth','8','rgb:-','PNG24:'+str(pathlib.Path(__file__).parent/'icon.png')], input=raw, check=True)

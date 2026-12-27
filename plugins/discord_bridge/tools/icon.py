"""Draws assets/icon.png: a stone bridge, block by block, between two speech bubbles."""

from pathlib import Path

from PIL import Image

PALETTE = {".": "#1f4a45", "~": "#2f6d73", "=": "#3c828a", "s": "#b9a98a", "d": "#8d7d62", "c": "#efe3c8", "o": "#d9773f", "k": "#1b2c2a"}
ROWS = """
................
.cccccc..oooooo.
.cccccc..oooooo.
.ckckkc..okkoko.
.cccccc..oooooo.
.cccccc..oooooo.
..cc........oo..
..c..........o..
ssssssssssssssss
dsddsdddddsddsdd
ssdd........ddss
sd............ds
dd............dd
dd~~=~~~~=~~~~dd
~~=~~~~~~~~=~~~~
~~~~~=~~~~~~~=~~
""".split()

icon = Image.new("RGB", (16, 16))
icon.putdata([tuple(bytes.fromhex(PALETTE[c][1:])) for row in ROWS for c in row])
icon.resize((256, 256), Image.Resampling.NEAREST).save(Path(__file__).parent.parent / "assets/icon.png", optimize=True)

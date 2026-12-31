package java

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func TestEditorPackets(t *testing.T) {
	c, out := testSession()
	var pos model.BlockPos
	requireOK(t, c.CommandBlock(pos, "x", 2, true, false, true))
	requireOK(t, c.CommandMinecart(130, "y", true))
	requireOK(t, c.Jigsaw(pos, "a", "b", "c", "air", "aligned"))
	e := StructureEdit{Name: "z", Mode: 1, Action: 2, Offset: model.BlockPos{X: -48}, Size: model.BlockPos{Y: 48}, Mirror: 1, Rotation: 2, Data: "d", Integrity: .5, Seed: 128, IgnoreEntities: true, ShowBox: true}
	requireOK(t, c.StructureBlock(e))
	checkWrites(t, out, packet{55, 0, 0, 0, 0, 0, 0, 0, 0, 1, 'x', 2, 5}, packet{56, 130, 1, 1, 'y', 1},
		packet{59, 0, 0, 0, 0, 0, 0, 0, 0, 1, 'a', 1, 'b', 1, 'c', 3, 'a', 'i', 'r', 7, 'a', 'l', 'i', 'g', 'n', 'e', 'd', 0, 0},
		packet{60, 0, 0, 0, 0, 0, 0, 0, 0, 2, 1, 1, 'z', 208, 0, 0, 0, 48, 0, 1, 2, 1, 'd', 63, 0, 0, 0, 128, 1, 5})
	e.Integrity = float32(math.NaN())
	for _, err := range []error{c.StructureBlock(e), c.CommandMinecart(1, "\xff", false), c.CommandBlock(pos, "", 3, false, false, false), c.Jigsaw(pos, "a", "b", "bad pool", "air", "aligned")} {
		if err != ErrInvalidEdit {
			t.Fatal(err)
		}
	}
	checkWrites(t, out)
}

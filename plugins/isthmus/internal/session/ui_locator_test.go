package session

import (
	"math"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func TestLocator(t *testing.T) {
	b := &collision.Border{MinX: -20, MaxX: 20, MinZ: -20, MaxZ: 20}
	if len(borderPoints(model.Vec3{}, b)) != 0 || len(borderPoints(model.Vec3{X: 19}, b)) != 7 {
		t.Fatal("border visibility")
	}
	w := locator(java.Waypoint{Kind: 3, Angle: math.Pi / 2}, model.Vec3{Y: 3}, 1)
	pos, ok := w.WorldPosition.Value()
	if !ok || pos.DimensionID != 1 || pos.Position[0] != -2048 || pos.Position[1] != 3 {
		t.Fatal(w)
	}
}

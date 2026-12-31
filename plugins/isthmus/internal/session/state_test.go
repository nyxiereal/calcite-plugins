package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

func TestDayClockKeepsRunningWithoutClockUpdates(t *testing.T) {
	var c dayClock
	for _, x := range []struct {
		e    java.Time
		want int32
	}{
		{java.Time{GameTime: 13000}, 13000},
		{java.Time{GameTime: 13010, Clocks: []java.Clock{{Name: "minecraft:the_end", Ticks: 5, Rate: 1}, {Name: "minecraft:overworld", Ticks: 1000, Rate: 1}}}, 1000},
		{java.Time{GameTime: 13030}, 1020},
		{java.Time{GameTime: 13040, Clocks: []java.Clock{{Name: "minecraft:overworld", Ticks: 23990, Rate: 0}}}, 23990},
		{java.Time{GameTime: 13900}, 23990},
	} {
		if got := c.update(x.e); got != x.want {
			t.Errorf("update(%+v) = %d, want %d", x.e, got, x.want)
		}
	}
}

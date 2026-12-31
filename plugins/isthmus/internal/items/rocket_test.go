package items

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestRocketComponents(t *testing.T) {
	for _, e := range Registry() {
		if e.Name != "minecraft:firework_rocket" {
			continue
		}
		if !e.ComponentBased || e.Version != protocol.ItemEntryVersionDataDriven || e.Data["id"] != int32(e.RuntimeID) {
			t.Fatalf("invalid rocket definition %+v", e)
		}
		if _, err := nbt.Marshal(e.Data); err != nil {
			t.Fatal(err)
		}
		c := e.Data["components"].(map[string]any)
		if c["minecraft:throwable"] == nil || c["minecraft:projectile"] == nil || c["item_properties"].(map[string]any)["max_stack_size"] != int32(64) {
			t.Fatal(c)
		}
		return
	}
	t.Fatal("missing firework rocket")
}

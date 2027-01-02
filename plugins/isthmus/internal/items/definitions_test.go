package items

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The client leaves the slot empty for a data-driven item that has no definition.
func TestItemDefinitions(t *testing.T) {
	defined := map[string]bool{}
	for _, e := range Registry() {
		if len(e.Data) == 0 {
			if e.Version == protocol.ItemEntryVersionDataDriven {
				t.Errorf("%s has no definition", e.Name)
			}
			continue
		}
		defined[e.Name] = true
		if e.Data["components"] == nil {
			t.Errorf("%s: version %d, %v", e.Name, e.Version, e.Data)
		}
		if id, ok := e.Data["id"].(int32); ok && id != int32(e.RuntimeID) {
			t.Errorf("%s is %d, its definition says %d", e.Name, e.RuntimeID, id)
		}
		if _, err := nbt.Marshal(e.Data); err != nil {
			t.Error(e.Name, err)
		}
	}
	for _, name := range []string{"bundle", "red_bundle", "diamond_spear", "netherite_spear", "wind_charge", "bread", "trial_key"} {
		if !defined["minecraft:"+name] {
			t.Errorf("%s has no definition", name)
		}
	}
}

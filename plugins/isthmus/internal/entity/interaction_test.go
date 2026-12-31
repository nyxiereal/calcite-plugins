package entity

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"testing"
)

func TestInteractionTags(t *testing.T) {
	for _, tc := range []struct{ name, item, action string }{
		{"villager", "", "trade"}, {"wandering_trader", "", "trade"}, {"sheep", "shears", "shear"}, {"cow", "bucket", "milk"}, {"goat", "bucket", "milk"}, {"chicken", "lead", "leash"}, {"wolf", "bone", "tame"}, {"pig", "saddle", "saddle"}, {"horse", "", "mount"}, {"minecart", "", "ride.minecart"}, {"oak_boat", "", "ride.boat"}, {"chest_minecart", "", "opencontainer"}, {"mooshroom", "bowl", "moostew"}, {"piglin", "gold_ingot", "barter"}, {"creeper", "flint_and_steel", "creeper"}, {"pig", "carrot", "feed"},
	} {
		s := kind(tc.name).NewState(0)
		s.data["VILLAGER_DATA"] = Villager{Profession: 5}
		var stack items.Stack
		if tc.item != "" {
			id, ok := items.JavaID("minecraft:" + tc.item)
			if !ok {
				t.Fatal(tc.item)
			}
			stack = items.Stack{ID: id, Count: 1}
		}
		in := Interaction{Tags: map[string][]int32{"minecraft:pig_food": {stack.ID}}}
		if got := s.InteractText(in, stack); got != "action.interact."+tc.action {
			t.Error(tc, got)
		}
	}
}

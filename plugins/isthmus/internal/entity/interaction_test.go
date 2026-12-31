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

func TestLeashPrompt(t *testing.T) {
	id, _ := items.JavaID("minecraft:lead")
	lead := items.Stack{ID: id, Count: 1}
	for _, name := range []string{"panda", "turtle", "zombie", "villager", "drowned", "sulfur_cube", "camel_husk"} {
		s := kind(name).NewState(0)
		s.data["BABY"] = true
		if tag := s.InteractText(Interaction{MobRider: true}, lead); tag == "action.interact.leash" {
			t.Error(name)
		}
	}
	for _, name := range []string{"zoglin", "sulfur_cube", "copper_golem", "llama", "parrot", "frog", "axolotl"} {
		if tag := kind(name).NewState(0).InteractText(Interaction{Body: true}, lead); tag != "action.interact.leash" {
			t.Error(name, tag)
		}
	}
	wolf := kind("wolf").NewState(0)
	wolf.data["ANGER_END_TIME"] = int64(100)
	if wolf.InteractText(Interaction{GameTime: 99}, lead) != "" || wolf.InteractText(Interaction{GameTime: 100}, lead) != "action.interact.leash" {
		t.Fatal("wolf anger")
	}
}

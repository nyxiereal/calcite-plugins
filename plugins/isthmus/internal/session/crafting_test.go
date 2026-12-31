package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestRecipePackets(t *testing.T) {
	i := testInventory()
	add := func(id byte) {
		t.Helper()
		// One Java shapeless display with one ingredient, no group or book flags.
		if err := i.recipes.Add([]byte{1, id, 0, 1, 4, 1, 4, 2, 4, 1, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	rules := bedrockRules{t: t}
	packets := func() []packet.Packet {
		t.Helper()
		pks := i.recipePackets()
		if i.err != nil {
			t.Fatal(i.err)
		}
		rules.screen = i.menu != &i.own || i.own.opened
		for _, pk := range pks {
			rules.check(pk)
		}
		return pks
	}
	if pks := packets(); len(pks) != 1 || !pks[0].(*packet.CraftingData).ClearRecipes {
		t.Fatal(pks)
	}
	if _, ok := i.available.Lookup(1023); ok {
		t.Fatal("fallback recipe was actionable")
	}
	add(1)
	i.recipeReload = true
	if pks := packets(); len(pks) != 2 || pks[1].(*packet.UnlockedRecipes).UnlockType != packet.UnlockedRecipesTypeInitiallyUnlocked {
		t.Fatal(pks)
	}
	i.own.opened = true
	add(2)
	pks := packets()
	if len(pks) != 2 {
		t.Fatal(pks)
	}
	d, u := pks[0].(*packet.CraftingData), pks[1].(*packet.UnlockedRecipes)
	if len(d.ShapelessRecipes) != 1 || d.ShapelessRecipes[0].RecipeNetworkID != 3<<10 || len(u.Recipes) != 1 || u.Recipes[0] != d.ShapelessRecipes[0].RecipeID || u.UnlockType != packet.UnlockedRecipesTypeNewlyUnlocked {
		t.Fatal(d, u)
	}
	if pks = packets(); len(pks) != 0 {
		t.Fatal("resent unchanged recipes", pks)
	}
	if err := i.recipes.Remove([]byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	if pks = packets(); len(pks) != 1 || pks[0].(*packet.UnlockedRecipes).UnlockType != packet.UnlockedRecipesTypeRemoveUnlocked {
		t.Fatal(pks)
	}
	add(2)
	if pks = packets(); len(pks) != 1 || pks[0].(*packet.UnlockedRecipes).UnlockType != packet.UnlockedRecipesTypeNewlyUnlocked {
		t.Fatal(pks)
	}
	i.recipeDirty, i.recipeReload = true, true
	if pks = packets(); len(pks) != 0 || !i.recipeDirty {
		t.Fatal("reload during player inventory", pks)
	}
	i.own.opened = false
	layout, _ := items.Menu(2)
	m := i.makeMenu(layout, 1)
	i.menu = &m
	if pks = packets(); len(pks) != 0 || !i.recipeDirty {
		t.Fatal("reload during chest", pks)
	}
	i.menu = &i.own
	if pks = packets(); len(pks) != 2 || !pks[0].(*packet.CraftingData).ClearRecipes || i.recipeDirty {
		t.Fatal("missed deferred reload", pks)
	}
}

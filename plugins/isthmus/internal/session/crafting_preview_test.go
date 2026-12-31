package session

import (
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestGridRecipe(t *testing.T) {
	i, sent := windowTest(t)
	i.crafting()
	i.send(i.recipePackets()...)
	i.set(&i.player[3], testStack("paper", 1), 0)
	i.set(&i.player[4], testStack("gunpowder", 1), 0)
	i.dispatch(java.ContainerSlot{Slot: 0, Stack: testStack("firework_rocket", 3)})
	if i.menu.gridAt.IsZero() {
		t.Fatal("missing preview")
	}
	*sent = nil
	i.menu.gridAt = time.Now()
	i.dispatch(tick{})
	if len(*sent) != 5 {
		t.Fatal(*sent)
	}
	d := (*sent)[2].(*packet.CraftingData)
	if d.ClearRecipes || len(d.ShapedRecipes) != 1 {
		t.Fatal(d)
	}
	recipe := d.ShapedRecipes[0]
	if recipe.Width != 2 || recipe.Height != 1 || recipe.Output[0].Count != 3 || recipe.RecipeNetworkID <= previewBase {
		t.Fatal(recipe)
	}
	for n := range 2 {
		before, after := (*sent)[n].(*packet.InventorySlot), (*sent)[n+3].(*packet.InventorySlot)
		if before.WindowID != p.WindowIDUI || before.Slot != uint32(30+n) || before.NewItem.Stack.Count != 0 || after.Slot != before.Slot || after.NewItem.StackNetworkID != i.player[3+n].view.StackNetworkID {
			t.Fatal(before, after)
		}
	}
	if i.gridRecipe(true) != recipe.RecipeNetworkID || len(*sent) != 5 {
		t.Fatal("repeated definition")
	}
	i.player[3], i.player[4] = i.player[4], i.player[3]
	if i.gridRecipe(false) != recipe.RecipeNetworkID {
		t.Fatal("mirrored inputs")
	}
	i.set(&i.player[3], testStack("red_dye", 1), 0)
	if i.gridRecipe(false) != 0 {
		t.Fatal("accepted a different ingredient")
	}
	i.dispatch(java.ContainerSlot{Slot: 0})
	if !i.menu.gridAt.IsZero() || i.gridRecipe(true) != 0 {
		t.Fatal("learned an empty preview")
	}
}

func TestKnownShapeless(t *testing.T) {
	i, sent := windowTest(t)
	i.send(i.recipePackets()...)
	i.set(&i.player[1], testStack("paper", 1), 0)
	i.set(&i.player[4], testStack("gunpowder", 1), 0)
	i.set(&i.player[0], testStack("firework_rocket", 3), 0)
	inputs := []p.ItemDescriptorCount{
		{Descriptor: &p.DefaultItemDescriptor{Name: "minecraft:gunpowder"}, Count: 1},
		{Descriptor: &p.DefaultItemDescriptor{Name: "minecraft:paper", MetadataValue: 32767}, Count: 1},
	}
	i.indexRecipes(&packet.CraftingData{ShapelessRecipes: []p.ShapelessRecipe{{Input: inputs, Block: "crafting_table", Output: []p.ItemStack{i.player[0].view.Stack}}}})
	*sent = nil
	if i.gridRecipe(true) != 0 || len(*sent) != 0 {
		t.Fatal("known recipe was redefined")
	}
	i.set(&i.player[3], testStack("gunpowder", 1), 0)
	if i.gridRecipe(true) == 0 {
		t.Fatal("missed extra ingredient")
	}
}

func TestSmithingPreview(t *testing.T) {
	i, sent := windowTest(t)
	i.send(i.recipePackets()...)
	for id := int32(0); id <= 25; id++ {
		layout, _ := items.Menu(id)
		if layout.ContainerType != p.ContainerTypeSmithingTable {
			continue
		}
		m := i.makeMenu(layout, 1)
		m.opened = true
		i.menu = &m
		for n, name := range []string{"netherite_upgrade_smithing_template", "diamond_sword", "netherite_ingot", "netherite_sword"} {
			i.set(m.slots[n], testStack(name, 1), 0)
		}
		*sent = nil
		if i.gridRecipe(true) == 0 || len(*sent) != 3 || len((*sent)[1].(*packet.CraftingData).SmithingTransformRecipes) != 1 || (*sent)[2].(*packet.InventorySlot).Slot != 52 {
			t.Fatal(*sent)
		}
		return
	}
	t.Fatal("missing smithing layout")
}

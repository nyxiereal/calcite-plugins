package items

import (
	"bytes"
	"testing"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func recipeFixtures() ([]byte, []byte) {
	wire := []byte{2}
	for _, set := range []struct {
		name  string
		items []string
	}{
		{"minecraft:brewing_input", []string{"potion"}},
		{"minecraft:brewing_reagent", []string{"blaze_powder", "gunpowder"}},
	} {
		wire = append(wire, byte(len(set.name)))
		wire = append(wire, set.name...)
		wire = append(wire, byte(len(set.items)))
		for _, item := range set.items {
			id, _ := JavaID("minecraft:" + item)
			wire = appendVar(wire, id)
		}
	}
	wire = append(wire, 2, 2, 1, 5, 2, 1, 0, 0, 2, 1, 5, 3, 1, 0, 0)
	book := []byte{6}
	entry := func(id byte, s []byte) {
		book = append(book, id)
		book = append(book, s...)
		book = append(book, 0, 0, 1, 1, 2, 1, 0)
	}
	entry(0, []byte{0, 1, 6, 2, 1, 5, 2, 1, 0, 0, 4, 1})
	entry(1, []byte{1, 2, 1, 2, 0, 4, 1, 5, 2, 1, 0, 0, 4, 1})
	furnace, _ := JavaID("minecraft:furnace")
	entry(2, append(appendVar([]byte{2, 4, 1, 1, 4, 2, 4}, furnace), 20, 0x3f, 0x80, 0, 0))
	entry(3, []byte{3, 4, 1, 5, 3, 1, 0, 0, 4, 1})
	entry(4, []byte{4, 4, 1, 4, 2, 4, 3, 4, 4, 4, 1})
	entry(5, []byte{4, 4, 1, 4, 2, 4, 3, 8, 4, 2, 4, 3, 1, 4, 1})
	return wire, append(book, 1)
}
func TestRecipes(t *testing.T) {
	wire, entries := recipeFixtures()
	var book RecipeBook
	if err := book.Update(wire); err != nil {
		t.Fatal(err)
	}
	if err := book.Add(entries); err != nil {
		t.Fatal(err)
	}
	clear(wire)
	clear(entries)
	s, err := book.CraftingData(Context{})
	if err != nil {
		t.Fatal(err)
	}
	data := s.Data
	if len(data.PotionRecipes) == 0 || len(data.PotionContainerChangeRecipes) != 1 || len(data.ShapelessRecipes) != 4 || len(data.ShapedRecipes) != 1 || len(data.SmithingTransformRecipes) != 1 || len(data.SmithingTrimRecipes) != 1 || s.Skipped != 0 {
		t.Fatal(data)
	}
	var buf bytes.Buffer
	data.Marshal(p.NewWriter(&buf, 0))
	var read packet.CraftingData
	read.Marshal(p.NewReader(&buf, 0, true))
	if buf.Len() != 0 || len(read.ShapedRecipes) != 1 {
		t.Fatal("failed packet round trip")
	}
	stone := data.ShapelessRecipes[3].RecipeNetworkID
	if ref, ok := s.Lookup(stone); !ok || ref.DisplayID != 3 || ref.Button != 1 || ref.StoneInput != 1 {
		t.Fatal(ref)
	}
	if ref, ok := s.Lookup(data.ShapelessRecipes[1].RecipeNetworkID); !ok || ref.Station != "furnace" || ref.CookingTicks != 20 || ref.Experience != 1 {
		t.Fatal(ref)
	}
	if err := book.Remove([]byte{1, 0}); err != nil {
		t.Fatal(err)
	}
	if err := book.Add([]byte{1, 1, 5}); err == nil {
		t.Fatal("invalid recipe accepted")
	}
	after, err := book.CraftingData(Context{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Lookup(data.ShapelessRecipes[0].RecipeNetworkID); ok {
		t.Fatal("removed recipe")
	}
	if ref, ok := after.Lookup(stone); !ok || ref.DisplayID != 3 {
		t.Fatal("unstable recipe ID")
	}
}
func TestRecipeTags(t *testing.T) {
	var b RecipeBook
	entries := []byte{1, 3, 0, 1, 6, 0, 1, 't', 4, 1, 4, 1, 0, 0, 0, 0, 1}
	if err := b.Add(entries); err != nil {
		t.Fatal(err)
	}
	result, err := b.CraftingData(Context{ItemTags: map[string][]int32{"t": {1, 2}}})
	if err != nil || len(result.Data.ShapelessRecipes) != 2 {
		t.Fatal(result, err)
	}
	for _, x := range result.Data.ShapelessRecipes {
		if ref, ok := result.Lookup(x.RecipeNetworkID); !ok || ref.DisplayID != 3 {
			t.Fatal(ref)
		}
	}
}
func FuzzRecipes(f *testing.F) {
	update, book := recipeFixtures()
	f.Add(update, book)
	f.Fuzz(func(t *testing.T, update, book []byte) {
		var b RecipeBook
		_ = b.Update(update)
		_ = b.Add(book)
		_ = b.Remove(update)
		result, err := b.CraftingData(Context{})
		if err == nil {
			var buf bytes.Buffer
			result.Data.Marshal(p.NewWriter(&buf, 0))
		}
	})
}

func TestRecipeProperties(t *testing.T) {
	_, entries := recipeFixtures()
	var book RecipeBook
	if err := book.Add(entries); err != nil {
		t.Fatal(err)
	}
	// The server can restrict a station's inputs after book unlocks.
	var wire = []byte{2}
	for _, key := range []string{"minecraft:smithing_base", "minecraft:furnace_input"} {
		wire = append(wire, byte(len(key)))
		wire = append(wire, key...)
		wire = append(wire, 3, 7, 6, 7)
	}
	wire = append(wire, 0)
	if err := book.Update(wire); err != nil {
		t.Fatal(err)
	}
	result, err := book.CraftingData(Context{})
	if err != nil || result.Skipped != 3 || len(result.Data.SmithingTransformRecipes) != 0 || len(result.Data.SmithingTrimRecipes) != 0 || !book.Allows("minecraft:furnace_input", 6) {
		t.Fatal(result, err)
	}
}

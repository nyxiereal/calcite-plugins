package items

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"testing"
)

func TestMining(t *testing.T) {
	c := Context{Enchantments: []string{"minecraft:efficiency", "minecraft:aqua_affinity"}}
	id, _ := JavaID("minecraft:diamond_pickaxe")
	block := world.Info(1).BlockID
	rules := appendVar([]byte{1, 2}, block)
	rules = append(rules, 1, 0x40, 0x80, 0, 0, 1, 1, 0x3f, 0x80, 0, 0, 1, 1)
	m := c.Mining(Stack{ID: id, Count: 1, Added: []Component{{28, rules}, {13, []byte{2, 0, 3, 1, 1}}}})
	if speed, ok := m.Rule(1); speed != 4 || !ok || !m.AquaAffinity || m.Efficiency != 3 || m.Tool != "minecraft:diamond_pickaxe" {
		t.Fatal(m)
	}
	if speed, _ := c.Mining(Stack{ID: id, Count: 1, Removed: []int32{28}}).Rule(1); speed != 1 {
		t.Fatal(speed)
	}
}
func TestActorItem(t *testing.T) {
	c := Context{BannerPatterns: []string{"minecraft:creeper"}}
	if id, ok := c.BannerPatternID("cre"); !ok || id != 0 {
		t.Fatal(id)
	}
	item := c.ActorItem(map[string]any{"id": "minecraft:written_book", "components": map[string]any{"minecraft:written_book_content": map[string]any{"title": map[string]any{"raw": "Title"}, "pages": []any{map[string]any{"raw": "Page"}}}}})
	tag := item["tag"].(map[string]any)
	if tag["title"] != "Title" || tag["pages"].([]any)[0].(map[string]any)["text"] != "Page" {
		t.Fatal(item)
	}
	contents, err := c.BundleContents(Stack{ID: 1, Count: 1, Added: []Component{{53, []byte{1, 2, 1, 0, 0}}}})
	if err != nil || len(contents) != 1 || contents[0].ID != 2 {
		t.Fatal(contents, err)
	}
}

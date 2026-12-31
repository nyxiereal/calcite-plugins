package entity

import (
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"testing"
)

func TestActorIdentifiers(t *testing.T) {
	var list struct {
		IDs []struct {
			ID string `nbt:"id"`
		} `nbt:"idlist"`
	}
	if err := nbt.Unmarshal(ActorIdentifiers().SerialisedEntityIdentifiers, &list); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, entry := range list.IDs {
		if seen[entry.ID] || entry.ID == "" {
			t.Fatal(entry.ID)
		}
		seen[entry.ID] = true
	}
	for _, name := range []string{"minecraft:player", "minecraft:boat", "minecraft:zombie"} {
		if !seen[name] {
			t.Fatal(name)
		}
	}
}

package entity

import (
	"sync"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Use Dragonfly's idlist format with the actor types the bridge can send.
var ActorIdentifiers = sync.OnceValue(func() *packet.AvailableActorIdentifiers {
	seen := make(map[string]bool)
	var ids []map[string]string
	for _, t := range types {
		if t.Bedrock != "" && !seen[t.Bedrock] {
			ids = append(ids, map[string]string{"id": t.Bedrock})
			seen[t.Bedrock] = true
		}
	}
	data, err := nbt.Marshal(map[string]any{"idlist": ids})
	if err != nil {
		panic(err)
	}
	return &packet.AvailableActorIdentifiers{SerialisedEntityIdentifiers: data}
})

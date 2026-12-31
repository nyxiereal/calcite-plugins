package session

import (
	"slices"
	"strings"
	"sync"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

// Keep the Java identifiers, including names unavailable as Bedrock items.
var commandResources = sync.OnceValue(func() map[string][]string {
	values := make(map[string][]string)
	for id := int32(1); ; id++ {
		name := items.JavaName(id)
		if name == "" {
			break
		}
		values["item"] = append(values["item"], name)
	}
	for _, name := range blockNames() {
		values["block"] = append(values["block"], name)
	}
	for id := range entity.TypeCount {
		e, _ := entity.Lookup(id)
		values["entity_type"] = append(values["entity_type"], e.Java)
	}
	for _, key := range []string{"mob_effect", "attribute"} {
		for _, name := range entity.CommandResources("minecraft:" + key) {
			values[key] = append(values[key], "minecraft:"+name)
		}
	}
	for _, names := range values {
		slices.Sort(names)
	}
	return values
})

func (c *commandBuilder) resource(n java.CommandNode) uint32 {
	var key string
	switch n.Parser {
	case "minecraft:item_stack", "minecraft:item_predicate":
		key = "item"
	case "minecraft:block_state", "minecraft:block_predicate":
		key = "block"
	case "minecraft:resource", "minecraft:resource_or_tag", "minecraft:resource_selector":
		key = strings.TrimPrefix(n.Registry, "minecraft:")
	case "minecraft:dimension":
		key = "dimension"
	}
	if n.Suggestions == "minecraft:summonable_entities" {
		key = "entity_type"
	}
	if key == "" {
		return 0
	}
	var names []string
	switch key {
	case "item", "block", "entity_type", "mob_effect", "attribute":
		names = commandResources()[key]
	case "enchantment", "worldgen/biome", "dimension":
		names = c.registries["minecraft:"+key]
	default:
		return 0
	}
	if len(names) == 0 || len(names) > 2048 {
		return 0
	}
	for i, e := range c.DynamicEnums {
		if e.Type == key {
			return p.CommandArgValid | p.CommandArgSoftEnum | uint32(i)
		}
	}
	if c.skipped[key] {
		return 0
	}
	size := 0
	for _, name := range names {
		size += len(name) + 2
		if !validToken(name) || size+c.resourceBytes > 96<<10 {
			c.skipped[key] = true
			return 0
		}
	}
	c.resourceBytes += size
	i := len(c.DynamicEnums)
	c.DynamicEnums = append(c.DynamicEnums, p.DynamicEnum{Type: key, Values: names})
	return p.CommandArgValid | p.CommandArgSoftEnum | uint32(i)
}

var commandDescriptions = map[string]string{
	"help": "Show help for a server command", "list": "List players online", "msg": "Send a private message", "tell": "Send a private message", "w": "Whisper to a player",
	"say": "Announce a message", "me": "Describe an action", "teammsg": "Message your team", "trigger": "Change a trigger score",
	"give": "Give items to players", "gamemode": "Change a player's game mode", "time": "Read or change world time", "weather": "Change the weather",
	"effect": "Apply or remove a status effect", "summon": "Create an entity", "enchant": "Enchant a held item", "setblock": "Place a block", "fill": "Fill a region with blocks",
	"teleport": "Teleport an entity", "tp": "Teleport an entity", "kill": "Kill an entity", "clear": "Remove items from inventories", "spawnpoint": "Set a respawn point",
	"scoreboard": "Manage scores and objectives", "team": "Manage player and entity teams", "advancement": "Grant or revoke advancements",
	"locate": "Find a biome or structure", "difficulty": "Show or change the difficulty", "worldborder": "Configure the world border",
	"title": "Show titles or action bar messages", "bossbar": "Manage boss bars", "tellraw": "Send formatted chat", "gamerule": "Read or change a game rule",
	"execute": "Run a command in a different context", "experience": "Change player experience", "xp": "Change player experience",
	"op": "Grant operator access", "deop": "Remove operator access", "kick": "Disconnect a player", "ban": "Ban a player", "pardon": "Unban a player",
}

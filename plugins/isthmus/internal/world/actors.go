package world

import (
	"bytes"
	"io"
	"maps"
	"strconv"
	"strings"
	"sync"

	dragonfly "github.com/df-mc/dragonfly/server/world"
	"github.com/df-mc/dragonfly/server/world/chunk"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world/data"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// ActorHooks connects session-owned registries and skins without importing items.
// Item returns fresh Bedrock item NBT. Skull receives the Java profile so the
// session can render its texture with a skin entity or custom block.
type ActorHooks struct {
	SpawnEntity func(name string) (bedrock string, width, height float32)
	Render      func(component any) string
	Item        func(map[string]any) map[string]any
	Skull       func(model.BlockPos, map[string]any)
	EntityID    func([4]int32) (int64, bool)
}

var actorNames = map[string]string{
	"furnace": "Furnace", "chest": "Chest", "trapped_chest": "Chest", "ender_chest": "EnderChest",
	"jukebox": "Jukebox", "dispenser": "Dispenser", "dropper": "Dropper", "sign": "Sign", "hanging_sign": "HangingSign",
	"mob_spawner": "MobSpawner", "creaking_heart": "CreakingHeart", "piston": "MovingBlock",
	"brewing_stand": "BrewingStand", "enchanting_table": "EnchantTable", "end_portal": "EndPortal",
	"beacon": "Beacon", "skull": "Skull", "daylight_detector": "DaylightDetector", "hopper": "Hopper",
	"comparator": "Comparator", "banner": "Banner", "structure_block": "StructureBlock", "end_gateway": "EndGateway",
	"command_block": "CommandBlock", "shulker_box": "ShulkerBox", "conduit": "Conduit", "barrel": "Barrel",
	"smoker": "Smoker", "blast_furnace": "BlastFurnace", "lectern": "Lectern", "bell": "Bell", "jigsaw": "JigsawBlock",
	"campfire": "Campfire", "beehive": "Beehive", "sculk_sensor": "SculkSensor", "calibrated_sculk_sensor": "CalibratedSculkSensor",
	"sculk_catalyst": "SculkCatalyst", "sculk_shrieker": "SculkShrieker", "chiseled_bookshelf": "ChiseledBookshelf",
	"shelf": "Shelf", "brushable_block": "BrushableBlock", "decorated_pot": "DecoratedPot", "crafter": "Crafter",
	"trial_spawner": "TrialSpawner", "vault": "Vault", "copper_golem_statue": "CopperGolemStatue", "potent_sulfur": "PotentSulfurBlock",
	"bed": "Bed", "flower_pot": "FlowerPot", "piston_arm": "PistonArm", "note_block": "Music", "cauldron": "Cauldron", "end_portal_frame": "EndPortal",
}

// BlockEntityData merges the current state with a Java block entity update.
// A stale type, invalid network tag or position outside the dimension is ignored.
func BlockEntityData(entity model.BlockEntity, id uint32, dim model.Dimension, hooks ActorHooks) *packet.BlockActorData {
	if !limits(dim).contains(dim, entity.Pos.Y) {
		return nil
	}
	a := facts.Actors[lookup(id).actor]
	if a.Type < 0 || entity.Type != uint32(a.Type) {
		return nil
	}
	tag, ok := readActor(entity.NBT)
	if !ok {
		return nil
	}
	pkt := actorPacket(entity.Pos, a, tag, hooks)
	if pkt == nil || !writeActor(new(actorBuffer), pkt.NBTData) {
		return nil
	}
	return pkt
}

func actorPacket(pos model.BlockPos, a data.Actor, tag compound, hooks ActorHooks) *packet.BlockActorData {
	id := actorNames[a.Kind]
	if id == "" {
		return nil
	}
	p := protocol.BlockPos{pos.X, pos.Y, pos.Z}
	n := compound{"id": id, "x": pos.X, "y": pos.Y, "z": pos.Z}
	if name := hooks.render(first(tag, "CustomName", "custom_name")); name != "" {
		n["CustomName"] = name
	}
	props := a.Props
	switch a.Kind {
	case "sign", "hanging_sign":
		width := 90
		if a.Kind == "hanging_sign" {
			width = 60
		}
		n["FrontText"] = hooks.signText(obj(tag["front_text"]), width)
		n["BackText"] = hooks.signText(obj(tag["back_text"]), width)
		n["IsWaxed"] = flag(integer(tag["is_waxed"]) != 0)
	case "bed":
		n["color"] = dye(strings.TrimSuffix(a.Name, "_bed"))
	case "banner":
		n["Base"] = int32(15 - dye(strings.TrimSuffix(strings.TrimSuffix(a.Name, "_banner"), "_wall")))
		if layers := patterns(list(tag["patterns"])); ominous(layers) {
			n["Type"] = int32(1)
		} else if len(layers) > 0 {
			n["Patterns"] = layers
		}
	case "chest", "trapped_chest":
		if side := props["type"]; side == "left" || side == "right" {
			// A left chest connects clockwise when looking along its facing.
			d := directions[props["facing"]]
			dx, dz := -d.Z, d.X
			if side == "right" {
				dx, dz = -dx, -dz
			}
			n["pairx"], n["pairz"] = pos.X+dx, pos.Z+dz
			if side == "right" {
				n["pairlead"] = int32(1)
			}
		}
	case "shulker_box":
		n["facing"] = faces[props["facing"]]
	case "copper_golem_statue":
		n["isMovable"] = byte(0)
		n["Pose"] = map[string]int32{"standing": 0, "sitting": 1, "running": 2, "star": 3}[props["copper_golem_pose"]]
	case "skull":
		// The palette identifies the skull type on 26.70.
		if angle, ok := props["rotation"]; ok {
			n["Rotation"] = float32(number(angle)) * 22.5
		}
		if props["powered"] == "true" {
			n["MouthMoving"] = byte(1)
		}
		if hooks.Skull != nil && strings.HasPrefix(a.Name, "player_") {
			profile := obj(tag["profile"])
			if name := str(tag["profile"]); name != "" {
				profile = compound{"name": name}
			}
			// A missing profile clears a previous texture at the same position.
			hooks.Skull(pos, profile)
		}
	case "flower_pot":
		n["isMovable"] = byte(1)
		if plant, ok := strings.CutPrefix(a.Name, "potted_"); ok {
			if plant == "azalea_bush" || plant == "flowering_azalea_bush" {
				plant = strings.TrimSuffix(plant, "_bush")
			}
			n["PlantBlock"] = MovingBlock(facts.Blocks["minecraft:"+plant].Default)
		}
	case "note_block":
		n["note"] = byte(number(props["note"]))
		n["powered"] = flag(props["powered"] == "true")
	case "cauldron":
		n["PotionId"] = int16(-1)
		n["PotionType"] = int16(-1)
	case "piston_arm":
		extended := flag(props["extended"] == "true")
		n["Sticky"] = flag(a.Name == "sticky_piston")
		n["State"], n["NewState"] = extended*2, extended*2
		n["Progress"], n["LastProgress"] = float32(extended), float32(extended)
		n["isMovable"] = byte(0)
	case "piston":
		n["isMovable"] = byte(1)
		moved := obj(tag["blockState"])
		SetMovingBlock(n, pos, javaState(str(moved["Name"]), obj(moved["Properties"])))
		n["expanding"] = flag(integer(tag["extending"]) != 0)
		d := directions[props["facing"]]
		sign := int32(1)
		if integer(tag["extending"]) != 0 {
			sign = -1
		}
		n["pistonPosX"], n["pistonPosY"], n["pistonPosZ"] = pos.X+sign*d.X, pos.Y+sign*d.Y, pos.Z+sign*d.Z
	case "beacon":
		n["Levels"] = integer(tag["Levels"])
		for _, key := range []string{"primary", "secondary"} {
			effect := max(int32(0), integer(tag[key]))
			if name := str(tag[key+"_effect"]); name != "" {
				effect = effects[name]
			}
			n[key] = effect
		}
	case "end_gateway":
		n["Age"] = integer(tag["Age"])
		// Bedrock needs a list of three ints even before Java chooses an exit.
		dest := first(tag, "exit_portal", "ExitPortal")
		exit := ints(dest)
		if len(exit) != 3 {
			m := obj(dest)
			exit = []int32{integer(m["X"]), integer(m["Y"]), integer(m["Z"])}
		}
		n["ExitPortal"] = exit
	case "conduit":
		n["Target"] = int64(-1)
		if id, ok := hooks.entity(tag["Target"]); ok {
			n["Target"] = id
		}
	case "bell":
		n["Direction"] = map[string]int32{"south": 0, "west": 1, "north": 2, "east": 3}[props["facing"]]
		n["Ringing"] = flag(integer(tag["ringing"]) != 0)
		n["Ticks"] = integer(tag["ticks"])
	case "comparator":
		n["OutputSignal"] = integer(tag["OutputSignal"])
	case "hopper":
		n["TransferCooldown"] = integer(tag["TransferCooldown"])
	case "crafter":
		var disabled int32
		for _, slot := range ints(tag["disabled_slots"]) {
			if slot >= 0 && slot < 9 {
				disabled |= 1 << slot
			}
		}
		n["disabled_slots"] = disabled
		n["crafting_ticks_remaining"] = integer(tag["crafting_ticks_remaining"])
		n["triggered"] = flag(props["triggered"] == "true" || integer(tag["triggered"]) != 0)
	case "furnace", "smoker", "blast_furnace":
		n["BurnTime"] = int16(integer(first(tag, "lit_time_remaining", "BurnTime")))
		n["BurnDuration"] = int16(integer(tag["lit_total_time"]))
		n["CookTime"] = int16(integer(first(tag, "cooking_time_spent", "CookTime")))
	case "brewing_stand":
		n["CookTime"] = int16(integer(tag["BrewTime"]))
		n["FuelAmount"] = int16(integer(tag["Fuel"]))
		n["FuelTotal"] = int16(20)
	case "mob_spawner", "trial_spawner":
		hooks.spawner(n, tag, a.Kind == "trial_spawner")
	case "potent_sulfur":
		n["countdown"] = integer(tag["countdown"])
	case "command_block":
		n["conditionalMode"] = flag(props["conditional"] == "true")
		if n["CustomName"] == nil {
			n["CustomName"] = ""
		}
		n["LastExecution"] = long(tag["LastExecution"])
		n["Command"] = str(tag["Command"])
		n["LastOutput"] = hooks.render(tag["LastOutput"])
		n["SuccessCount"] = integer(tag["SuccessCount"])
		for _, k := range []string{"TrackOutput", "auto", "powered", "conditionMet", "UpdateLastExecution"} {
			n[k] = flag(integer(tag[k]) != 0)
		}
	case "jigsaw":
		for _, k := range []string{"name", "target", "target_pool", "joint", "final_state"} {
			n[k] = str(tag[k])
		}
		if n["joint"] == "" {
			front, _, _ := strings.Cut(props["orientation"], "_")
			if front == "up" || front == "down" {
				n["joint"] = "rollable"
			} else {
				n["joint"] = "aligned"
			}
		}
	case "structure_block":
		if len(tag) >= 5 {
			structure(n, tag)
		}
	case "sculk_sensor", "calibrated_sculk_sensor":
		n["last_vibration_frequency"] = integer(tag["last_vibration_frequency"])
	case "sculk_shrieker":
		n["warning_level"] = integer(tag["warning_level"])
	case "chiseled_bookshelf":
		n["LastInteractedSlot"] = integer(tag["last_interacted_slot"])
	}
	hooks.items(n, tag, a)
	return &packet.BlockActorData{Position: p, NBTData: n}
}

var directions = map[string]model.BlockPos{"down": {Y: -1}, "up": {Y: 1}, "north": {Z: -1}, "south": {Z: 1}, "west": {X: -1}, "east": {X: 1}}
var faces = map[string]byte{"down": 0, "up": 1, "north": 2, "south": 3, "west": 4, "east": 5}
var effects = map[string]int32{"minecraft:speed": 1, "minecraft:haste": 3, "minecraft:strength": 5, "minecraft:jump_boost": 8, "minecraft:regeneration": 10, "minecraft:resistance": 11}

func first(m compound, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}
func number(s string) int { n, _ := strconv.Atoi(s); return n }

func (h ActorHooks) entity(v any) (int64, bool) {
	if h.EntityID != nil {
		if a := ints(v); len(a) == 4 {
			return h.EntityID([4]int32(a))
		}
	}
	return 0, false
}

var blockRegistry = sync.OnceValue(func() *dragonfly.BasicBlockRegistry {
	br := dragonfly.DefaultBlockRegistry.Clone()
	br.Finalize()
	return br
})

func javaState(name string, props compound) uint32 {
	b := facts.Blocks[name]
	id := b.Default
	if len(props) > 0 {
		id = b.Base
		for k, options := range b.Values {
			delta, ok := options[str(props[k])]
			if !ok {
				id = b.Default
				break
			}
			id += delta
		}
	}
	return id
}

// SetMovingBlock carries a pushed piston's own arm state at the destination.
func SetMovingBlock(n map[string]any, pos model.BlockPos, id uint32) {
	n["movingBlock"], n["movingBlockExtra"] = MovingBlock(id), MovingBlock(0)
	if a := facts.Actors[lookup(id).actor]; a.Kind == "piston_arm" {
		n["movingEntity"] = actorPacket(pos, a, nil, ActorHooks{}).NBTData
	}
}

// Waterlogged reports water stored in the second Bedrock layer.
func Waterlogged(id uint32) bool { return lookup(id).wet() }

// ActorProperties returns a private copy of the Java properties used by the actor.
func ActorProperties(id uint32) map[string]string {
	return maps.Clone(facts.Actors[lookup(id).actor].Props)
}

// MovingBlock returns a Bedrock block state tag for a piston animation.
func MovingBlock(id uint32) map[string]any {
	bed, states, _ := blockRegistry().RuntimeIDToState(uint32(lookup(id).rid))
	return compound{"name": bed, "states": maps.Clone(states), "version": chunk.CurrentBlockVersion}
}

func (h ActorHooks) spawner(n, tag compound, trial bool) {
	spawn := obj(first(tag, "SpawnData", "spawn_data"))
	entity := obj(spawn["entity"])
	name := str(entity["id"])
	var width, height float32
	bed := name
	if name != "" && h.SpawnEntity != nil {
		bed, width, height = h.SpawnEntity(name)
	}
	if trial {
		if len(entity) > 0 {
			weight := int32(1)
			if entity["Size"] != nil {
				weight = integer(entity["Size"])
			}
			data := compound{"Weight": weight}
			if bed != "" {
				data["TypeId"] = bed
			}
			n["spawn_data"] = data
		}
		for _, k := range []string{"cooldown_ends_at", "next_mob_spawns_at"} {
			if v, ok := tag[k]; ok {
				n[k] = long(v)
			}
		}
		for _, k := range []string{"spawn_range", "total_mobs_spawned"} {
			if v, ok := tag[k]; ok {
				n[k] = integer(v)
			}
		}
		return
	}
	n["isMovable"] = byte(1)
	for _, k := range []string{"Delay", "MinSpawnDelay", "MaxSpawnDelay", "SpawnCount", "MaxNearbyEntities", "RequiredPlayerRange", "SpawnRange"} {
		if v, ok := tag[k]; ok {
			n[k] = int16(integer(v))
		}
	}
	if name != "" {
		n["EntityIdentifier"] = name
	}
	if width > 0 && height > 0 {
		n["DisplayEntityWidth"], n["DisplayEntityHeight"], n["DisplayEntityScale"] = width, height, float32(1)
	}
}

// The writer also checks item data supplied by a hook before it reaches a packet.
func writeActor(buf *actorBuffer, tag compound) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return nbt.NewEncoder(buf).Encode(tag) == nil
}

type actorBuffer struct{ bytes.Buffer }

func (b *actorBuffer) Write(p []byte) (int, error) {
	if len(p) > maxActorBytes-b.Len() {
		return 0, io.ErrShortBuffer
	}
	return b.Buffer.Write(p)
}

func (b *actorBuffer) WriteByte(v byte) error {
	if b.Len() >= maxActorBytes {
		return io.ErrShortBuffer
	}
	return b.Buffer.WriteByte(v)
}

func long(v any) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return int64(integer(v))
}

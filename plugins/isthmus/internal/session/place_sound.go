package session

import (
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Java sends both clicked and adjacent blocks, including unchanged states on refusal.
type pendingSound struct {
	seq              int32
	item             string
	target, adjacent model.BlockPos
	before, neighbor uint32
}

func (a *blockActions) rememberSound(hit java.BlockHit, state uint32, hand int32) {
	if len(a.sounds) >= 32 {
		return
	}
	dest := adjacent(hit.Pos, hit.Face)
	old, _ := a.block(dest)
	a.sounds = append(a.sounds, pendingSound{a.seq, items.JavaName(a.held(hand == 1).ID), hit.Pos, dest, state, old})
}

func (a *blockActions) confirmSound(c model.BlockChange) {
	for i, s := range a.sounds {
		old := s.before
		if c.Pos != s.target {
			if c.Pos != s.adjacent {
				continue
			}
			old = s.neighbor
		}
		if old == c.State {
			continue
		}
		if pk := interactionSound(s.item, old, c); pk != nil {
			a.send(pk)
			a.sounds = append(a.sounds[:i], a.sounds[i+1:]...)
			return
		}
	}
}

func interactionSound(item string, old uint32, c model.BlockChange) packet.Packet {
	name, was := world.Info(c.State).Name, world.Info(old).Name
	pos := mgl32.Vec3{float32(c.Pos.X), float32(c.Pos.Y), float32(c.Pos.Z)}
	id := int32(world.NetworkID(c.State))
	event := &packet.LevelSoundEvent{EntityType: ":", Position: pos, ExtraData: id}
	if name == was {
		toggle := func(prop, yes, no string) packet.Packet {
			v := world.Property(c.State, prop)
			if v == "" || world.Property(old, prop) == v {
				return nil
			}
			event.Position = pos.Add(mgl32.Vec3{.5, .5, .5})
			event.SoundType = no
			if v == "true" {
				event.SoundType = yes
			}
			return event
		}
		switch {
		case name == "minecraft:iron_door", name == "minecraft:iron_trapdoor":
			return nil
		case strings.HasSuffix(name, "_door"):
			return toggle("open", packet.SoundEventDoorOpen, packet.SoundEventDoorClose)
		case strings.HasSuffix(name, "_trapdoor"):
			return toggle("open", packet.SoundEventTrapdoorOpen, packet.SoundEventTrapdoorClose)
		case strings.HasSuffix(name, "_fence_gate"):
			return toggle("open", packet.SoundEventFenceGateOpen, packet.SoundEventFenceGateClose)
		case strings.HasSuffix(name, "_button"):
			return toggle("powered", packet.SoundEventButtonClickOn, packet.SoundEventButtonClickOff)
		case name == "minecraft:lever", name == "minecraft:comparator":
			prop, value, data := "powered", "true", int32(600)
			if name == "minecraft:comparator" {
				prop, value, data = "mode", "subtract", 550
			}
			if world.Property(old, prop) == world.Property(c.State, prop) {
				return nil
			}
			if world.Property(c.State, prop) != value {
				data = 500
			}
			return &packet.LevelEvent{EventType: packet.LevelEventSoundClick, Position: pos, EventData: data}
		}
	}
	switch {
	case name == item && name != "" && c.State != 0:
		event.SoundType = packet.SoundEventPlace
	case name == "minecraft:farmland" && strings.HasSuffix(item, "_hoe"), name == "minecraft:dirt_path" && strings.HasSuffix(item, "_shovel"):
		event.SoundType = packet.SoundEventItemUseOn
	case item == "minecraft:flint_and_steel" && (name == "minecraft:fire" || name == "minecraft:soul_fire" || world.Property(c.State, "lit") == "true"):
		event.SoundType, event.ExtraData = packet.SoundEventIgnite, -1
	case strings.HasSuffix(item, "bucket"):
		event.SoundType, event.ExtraData = bucketSound(item, was, name), -1
	}
	if event.SoundType == "" {
		return nil
	}
	return event
}

func bucketSound(item, old, next string) string {
	switch item {
	case "minecraft:bucket":
		switch old {
		case "minecraft:water", "minecraft:water_cauldron":
			return packet.SoundEventBucketFillWater
		case "minecraft:lava", "minecraft:lava_cauldron":
			return packet.SoundEventBucketFillLava
		case "minecraft:powder_snow", "minecraft:powder_snow_cauldron":
			return packet.SoundEventBucketFillPowderSnow
		}
	case "minecraft:lava_bucket":
		if next == "minecraft:lava" || next == "minecraft:lava_cauldron" {
			return packet.SoundEventBucketEmptyLava
		}
	case "minecraft:powder_snow_bucket":
		if next == "minecraft:powder_snow" || next == "minecraft:powder_snow_cauldron" {
			return packet.SoundEventBucketEmptyPowderSnow
		}
	case "minecraft:water_bucket":
		if next == "minecraft:water" || next == "minecraft:water_cauldron" {
			return packet.SoundEventBucketEmptyWater
		}
	case "minecraft:cod_bucket", "minecraft:salmon_bucket", "minecraft:axolotl_bucket", "minecraft:pufferfish_bucket", "minecraft:tropical_fish_bucket", "minecraft:tadpole_bucket":
		if next == "minecraft:water" {
			return packet.SoundEventBucketEmptyFish
		}
	}
	return ""
}

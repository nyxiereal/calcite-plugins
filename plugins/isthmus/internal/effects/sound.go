// Package effects translates Java audiovisual events to Bedrock packets without sending them.
package effects

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"strings"
)

type Sound struct {
	Java, Bedrock string
	Volume, Pitch float32
}

const SoundCount = int32(len(sounds))

var byName = func() map[string]int32 {
	index := make(map[string]int32, len(sounds))
	for i, s := range sounds {
		index[s.Java] = int32(i)
	}
	return index
}()

// LookupSound takes a zero-based registry ID. Inline holders carry a name instead.
func LookupSound(id int32, inline string) (Sound, bool) {
	if inline != "" {
		if len(inline) > 256 {
			return Sound{}, false
		}
		if !strings.Contains(inline, ":") {
			inline = "minecraft:" + inline
		}
		var ok bool
		if id, ok = byName[inline]; !ok {
			return Sound{}, false
		}
	}
	if id < 0 || id >= SoundCount {
		return Sound{}, false
	}
	s := sounds[id]
	// The optional resource pack and Java-only ambient sounds have no native ID.
	if s.Bedrock == "" {
		switch strings.TrimPrefix(s.Java, "minecraft:") {
		case "block.bell.resonate":
			s.Bedrock = "block.bell.hit"
		case "block.fungus.hit", "block.fungus.fall", "block.lily_pad.place", "item.crop.plant":
			s.Bedrock = "dig.grass"
		case "entity.boat.paddle_land":
			s.Bedrock = "step.wood"
		case "entity.boat.paddle_water", "entity.fishing_bobber.retrieve", "entity.player.splash.high_speed", "entity.skeleton_horse.jump_water", "entity.skeleton_horse.step_water", "entity.skeleton_horse.gallop_water":
			s.Bedrock = "random.splash"
		case "entity.illusioner.mirror_move", "entity.illusioner.prepare_blindness", "entity.illusioner.prepare_mirror":
			s.Bedrock = "mob.evocation_illager.cast_spell"
		case "entity.player.attack.knockback", "entity.player.attack.sweep", "entity.puffer_fish.sting":
			s.Bedrock = "game.player.attack.strong"
		case "entity.skeleton_horse.ambient_water":
			s.Bedrock = "mob.horse.skeleton.idle"
		case "entity.puffer_fish.blow_out", "entity.puffer_fish.blow_up", "entity.player.breath":
			s.Bedrock = "bubble.pop"
		case "entity.small_sulfur_cube.eat":
			s.Bedrock = "random.eat"
		case "entity.zombie.attack_iron_door":
			s.Bedrock = "mob.zombie.metal"
		case "entity.zombie.infect":
			s.Bedrock = "mob.zombie.infect"
		case "item.armor.equip_turtle":
			s.Bedrock = "armor.equip_generic"
		case "ui.toast.challenge_complete":
			s.Bedrock = "random.levelup"
		case "event.mob_effect.freezing":
			s.Bedrock = "dig.glass"
		}
	}
	return s, true
}

func valid(v mgl32.Vec3) bool {
	for _, x := range v {
		if !(x >= -3.2e7 && x <= 3.2e7) {
			return false
		}
	}
	return true
}

func (s Sound) Play(pos mgl32.Vec3, volume, pitch float32) *packet.PlaySound {
	volume *= s.Volume
	pitch *= s.Pitch
	if !valid(pos) || s.Bedrock == "" || len(s.Bedrock) > 256 || !(volume >= 0 && volume <= 1024 && pitch >= 0 && pitch <= 32) {
		return nil
	}
	// Leave LoopCount at 0 in every PlaySound. The client repeats a sound forever at -1.
	return &packet.PlaySound{SoundName: s.Bedrock, Position: pos, Volume: volume, Pitch: pitch}
}

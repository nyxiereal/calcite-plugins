package effects

import (
	"math/rand/v2"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var levelIDs = map[int32]int32{
	1000: packet.LevelEventSoundClick, 1001: packet.LevelEventSoundClickFail,
	1015: packet.LevelEventSoundGhastWarning, 1016: packet.LevelEventSoundGhastFireball, 1017: packet.LevelEventSoundGhastFireball, 1018: packet.LevelEventSoundBlazeFireball,
	1019: packet.LevelEventSoundZombieWoodenDoor, 1020: packet.LevelEventSoundZombieWoodenDoor,
	1021: packet.LevelEventSoundZombieDoorCrash, 1022: packet.LevelEventSoundZombieDoorCrash,
	1026: packet.LevelEventSoundZombieInfected, 1029: packet.LevelEventSoundAnvilBroken, 1030: packet.LevelEventSoundAnvilUsed, 1031: packet.LevelEventSoundAnvilLand,
	1045: packet.LevelEventSoundPointedDripstoneLand,
	1500: packet.LevelEventParticleCropGrowth, 1501: packet.LevelEventParticlesEvaporate, 1502: packet.LevelEventParticlesEvaporate, 1503: packet.LevelEventParticlesEvaporate,
	1504: packet.LevelEventParticlesDripstoneDrip, 1505: packet.LevelEventParticleCropGrowth,
	2000: packet.LevelEventParticlesShoot, 2001: packet.LevelEventParticlesDestroyBlock,
	2002: packet.LevelEventParticlesPotionSplash, 2003: packet.LevelEventParticlesEyeOfEnderDeath,
	2004: packet.LevelEventParticlesMobBlockSpawn, 2006: packet.LevelEventParticlesEyeOfEnderDeath,
	2007: packet.LevelEventParticlesPotionSplash, 2008: packet.LevelEventParticleLegacyEvent | packet.ParticleTypeDragonDestroyBlock,
	2009: packet.LevelEventParticlesEvaporateWater, 2010: packet.LevelEventParticlesShootWhiteSmoke,
	2011: packet.LevelEventParticleCropGrowth, 2012: packet.LevelEventParticleTurtleEgg, 2013: packet.LevelEventParticleSmashAttackGroundDust,
	2014: packet.LevelEventParticlesDestroyBlockNoSound, 2015: packet.LevelEventParticlesDragonEgg,
	2016: packet.LevelEventParticlesTeleport, 2017: packet.LevelEventParticlesTeleport, 2018: packet.LevelEventParticlesTeleport,
	2019: packet.LevelEventParticlesCrackBlock, 2020: packet.LevelEventParticlesCrackBlock,
	3000: packet.LevelEventParticlesExplosion, 3002: packet.LevelEventParticlesElectricSpark, 3003: packet.LevelEventWaxOn,
	3004: packet.LevelEventWaxOff, 3005: packet.LevelEventScrape,
	3008: packet.LevelEventParticleLegacyEvent | packet.ParticleTypeBrushDust,
	3009: packet.LevelEventParticleLegacyEvent | packet.ParticleTypeVillagerHappy,
	3011: packet.LevelEventParticlesTrialSpawnerSpawning, 3012: packet.LevelEventParticlesTrialSpawnerSpawning,
	3013: packet.LevelEventParticlesTrialSpawnerDetection,
	3015: packet.LevelEventAnimationVaultActivate, 3016: packet.LevelEventAnimationVaultDeactivate, 3017: packet.LevelEventAnimationVaultEjectItem,
	3018: packet.LevelEventAnimationSpawnCobweb, 3019: packet.LevelEventParticlesTrialSpawnerDetectionCharged,
	3020: packet.LevelEventParticlesTrialSpawnerBecomeCharged, 3021: packet.LevelEventParticlesTrialSpawnerEjecting,
}
var soundEvents = map[int32]string{
	1009: packet.SoundEventExtinguishFire, 1011: packet.SoundEventRecordNull,
	1023: packet.SoundEventSpawn, 1024: packet.SoundEventShoot, 1025: packet.SoundEventTakeoff,
	1027: packet.SoundEventUnfect, 1028: packet.SoundEventDeath, 1033: packet.SoundEventChorusGrow,
	1034: packet.SoundEventChorusDeath, 1035: packet.SoundEventPotionBrewed, 1038: packet.SoundEventEndPortalCreated,
	1039: packet.SoundEventAttack, 1040: packet.SoundEventConvertToDrowned, 1041: packet.SoundEventConvertHuskToZombie,
	1042: packet.SoundEventGrindstoneUse, 1044: packet.SoundEventSmithingTableUse,
	1046: packet.SoundEventPointedDripstoneCauldronDripLava, 1047: packet.SoundEventPointedDripstoneCauldronDripWater,
	1048: packet.SoundEventConvertToStray, 1049: packet.SoundEventCrafterCraft, 1050: packet.SoundEventCrafterFail,
	1056: packet.SoundEventConvertToFrostbite, 1057: packet.SoundEventConvertToZombie, 1058: packet.SoundEventConvertToZombie,
	1500: packet.SoundEventComposterFill, 1501: packet.SoundEventExtinguishFire, 1502: packet.SoundEventExtinguishFire,
	1503: "block.end_portal_frame.fill", 3000: packet.SoundEventExplode, 3008: packet.SoundEventBrushCompleted,
}
var emitters = map[int32]string{1023: "minecraft:wither", 1024: "minecraft:wither", 1025: "minecraft:bat", 1028: "minecraft:ender_dragon", 1039: "minecraft:phantom"}
var levelSounds = map[int32]string{1032: "portal.travel", 1043: "item.book.page_turn", 1052: "block.sulfur_spike.land", 1053: "entity.splash_potion.break", 1054: "entity.splash_potion.break", 1055: "block.icicle.land", 3001: "mob.enderdragon.growl", 3011: "trial_spawner.spawn_mob", 3014: "trial_spawner.eject_item"}

func (c Context) Level(id, data int32, pos mgl32.Vec3, global bool) []packet.Packet {
	if !valid(pos) {
		return nil
	}
	var out []packet.Packet
	event, sound := levelIDs[id], soundEvents[id]
	effectPos := pos
	switch id {
	case 1000:
		data = 1000
	case 1001:
		data = 1200
	case 1010:
		if data < 0 || int(data) >= len(c.Jukebox) {
			return nil
		}
		s, ok := LookupSound(0, c.Jukebox[data])
		if !ok || !strings.HasPrefix(s.Bedrock, "record.") {
			return nil
		}
		sound = s.Bedrock
	case 1500:
		if data > 0 {
			sound = packet.SoundEventComposterFillLayer
		}
		data = 0
	case 1501, 1502, 1503:
		effectPos = pos.Add(mgl32.Vec3{-.5, [3]float32{.7, 0, .3125}[id-1501], -.5})
		data = 0
	case 2002, 2007:
		effectPos[1] -= .5
		sound = packet.SoundEventGlass
	case 2006:
		if data == 1 {
			sound = packet.SoundEventExplode
		}
		data = 0
	case 2009:
		effectPos = pos.Add(mgl32.Vec3{-.5, .5, -.5})
	case 2000, 2010:
		if data < 0 || data >= 6 {
			return nil
		}
		effectPos = pos.Add([6]mgl32.Vec3{{0, -.9, 0}, {0, .5, 0}, {0, -.2, -.7}, {0, -.2, .7}, {-.7, -.2, 0}, {.7, -.2, 0}}[data])
		data = [6]int32{4, 4, 1, 7, 3, 5}[data]
	case 2001, 2014, 2019, 2020:
		if c.Block == nil || data < 0 || data > 1<<24 {
			return nil
		}
		data = int32(c.Block(uint32(data)))
	case 3002, 3003, 3004, 3005, 3008:
		data = 0
	case 3006, 3007:
		return sculk(id, data, pos.Sub(mgl32.Vec3{.5, .5, .5}))
	case 3013, 3019, 3020:
		effectPos = pos.Sub(mgl32.Vec3{.5, .75, .5})
		if id != 3013 {
			out = append(out, &packet.SpawnParticleEffect{Dimension: c.Dimension, EntityUniqueID: -1, Position: effectPos, ParticleName: "minecraft:trial_spawner_detection_ominous"})
			data = 0
		}
		if id == 3020 {
			effectPos[1] += .25
		}
	}
	if event != 0 {
		out = append(out, level(effectPos, event, data))
	}
	if sound != "" {
		out = append(out, &packet.LevelSoundEvent{SoundType: sound, Position: pos, ExtraData: -1, EntityType: emitters[id], EntityUniqueID: -1, DisableRelativeVolume: global})
	}
	if name := levelSounds[id]; name != "" {
		play := &packet.PlaySound{SoundName: name, Position: pos, Pitch: 1, Volume: 1, LoopCount: -1, BypassListenerRangeCheck: global}
		if id == 3011 || id == 3014 {
			play.Pitch = .8 + rand.Float32()*.3
		}
		if id == 1032 {
			play.Volume = .25
		}
		if id == 3001 {
			play.Volume = 64
		}
		out = append(out, play)
	}
	return out
}

func sculk(id, data int32, origin mgl32.Vec3) []packet.Packet {
	x, y, z := int32(origin[0]), int32(origin[1]), int32(origin[2])
	if id == 3007 {
		return []packet.Packet{generic(packet.LevelEventParticleSculkShriek, map[string]any{"originX": x, "originY": y, "originZ": z}), &packet.LevelSoundEvent{SoundType: packet.SoundEventSculkShriekerShriek, Position: origin, ExtraData: -1, EntityUniqueID: -1}}
	}
	tag := map[string]any{"x": x, "y": y, "z": z}
	event := int32(packet.LevelEventSculkChargePop)
	if charge := data >> 6; charge > 0 {
		event = packet.LevelEventSculkCharge
		tag["charge"] = int16(min(charge, 32767))
		// North, south and west occupy bits 2, 3, 4 on Java and 4, 2, 3 on Bedrock.
		tag["facing"] = int16(data&0x23 | (data&4)<<2 | (data&24)>>1)
	}
	return []packet.Packet{generic(event, tag)}
}

// BlockEvent needs the note from the block state. The Java event data is usually zero.
func BlockEvent(block string, pos p.BlockPos, action, data, note byte) packet.Packet {
	if len(block) > 128 {
		return nil
	}
	name := strings.TrimPrefix(block, "minecraft:")
	result := &packet.BlockEvent{Position: pos, EventType: 1}
	switch {
	case name == "chest" || strings.HasSuffix(name, "_chest") || name == "shulker_box" || strings.HasSuffix(name, "_shulker_box"):
		if action != 1 {
			return nil
		}
		if data > 0 {
			result.EventData = 1
		}
	case name == "spawner" || name == "end_gateway":
	case name == "note_block":
		if note > 24 {
			return nil
		}
		result.EventType = 0
		result.EventData = int32(note)
	case name == "bell":
		if data < 2 || data > 5 {
			return nil
		}
		return &packet.BlockActorData{Position: pos, NBTData: map[string]any{"id": "Bell", "x": pos[0], "y": pos[1], "z": pos[2], "Direction": [6]int32{0, 0, 2, 0, 1, 3}[data], "Ringing": byte(1), "Ticks": int32(0)}}
	case name == "piston" || name == "sticky_piston":
		if action > 2 || data > 5 {
			return nil
		}
		sound := packet.SoundEventPistonIn
		if action == 0 {
			sound = packet.SoundEventPistonOut
		}
		return &packet.LevelSoundEvent{SoundType: sound, Position: mgl32.Vec3{float32(pos[0]) + .5, float32(pos[1]) + .5, float32(pos[2]) + .5}, ExtraData: -1, EntityUniqueID: -1}
	default:
		return nil
	}
	return result
}

// Explosion emits visuals and sound. Java sends block changes and player impulse separately.
func (c Context) Explosion(pos mgl32.Vec3, radius float32, particle Particle, sound Sound) []packet.Packet {
	if !valid(pos) || !(radius >= 0 && radius <= 1024) {
		return nil
	}
	var out []packet.Packet
	if fx := c.Particle(particle, pos); fx != nil {
		out = append(out, fx)
	}
	if fx := generic(packet.LevelEventParticlesBlockExplosion, map[string]any{"originX": pos[0], "originY": pos[1], "originZ": pos[2], "radius": radius, "size": int32(0)}); fx != nil {
		out = append(out, fx)
	}
	if s := sound.Play(pos, 4, .7*(1+.2*(rand.Float32()-rand.Float32()))); s != nil {
		out = append(out, s)
	}
	return out
}

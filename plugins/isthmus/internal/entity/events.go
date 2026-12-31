package entity

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"math"
)

type Modifier struct {
	Operation byte
	Amount    float64
}

// AttributeValue applies Java modifiers in operation order, including the additive base.
func AttributeValue(id int32, base float64, mods []Modifier) (string, float32, bool) {
	if id < 0 || int(id) >= len(attributeNames) || len(mods) > 256 || !(base >= -1e12 && base <= 1e12) {
		return "", 0, false
	}
	for _, m := range mods {
		if m.Operation > 2 || !(m.Amount >= -1e12 && m.Amount <= 1e12) {
			return "", 0, false
		}
		if m.Operation == 0 {
			base += m.Amount
		}
	}
	total := base
	for _, m := range mods {
		if m.Operation == 1 {
			total += base * m.Amount
		}
	}
	for _, m := range mods {
		if m.Operation == 2 {
			total *= 1 + m.Amount
		}
	}
	if !(total >= -math.MaxFloat32 && total <= math.MaxFloat32) {
		return "", 0, false
	}
	return "minecraft:" + attributeNames[id], float32(total), true
}

// Attribute maps the computed Java value. Pass current health or absorption for maximums.
// Apply minecraft:scale to State.Scale. Java-only attributes have no Bedrock packet.
func Attribute(name string, value, current float32) (p.Attribute, bool) {
	if !finite(value) || !finite(current) {
		return p.Attribute{}, false
	}
	var low, high, def float32
	switch name {
	case "minecraft:movement_speed":
		name = "minecraft:movement"
		high = 1024
		def = .1
	case "minecraft:flying_speed":
		name = "minecraft:movement"
		high = 1024
		def = .4
	case "minecraft:jump_strength":
		name = "minecraft:horse.jump_strength"
		high = 2
		def = .7
	case "minecraft:attack_damage", "minecraft:bounciness", "minecraft:friction_modifier":
		high = 2048
		def = 1
	case "minecraft:follow_range":
		high = 2048
		def = 32
	case "minecraft:knockback_resistance", "minecraft:air_drag_modifier":
		high = 1
	case "minecraft:luck":
		low = -1024
		high = 1024
	case "minecraft:max_health", "minecraft:max_absorption":
		high = min(1024, max(0, value))
		value = current
		if name == "minecraft:max_health" {
			name = "minecraft:health"
			high = max(1, high)
			def = min(20, high)
		} else {
			name = "minecraft:absorption"
		}
	default:
		return p.Attribute{}, false
	}
	return p.Attribute{AttributeValue: p.AttributeValue{Name: name, Min: low, Max: high, Value: min(high, max(low, value))}, DefaultMin: low, DefaultMax: high, Default: def}, true
}
func finite(v float32) bool { return v >= -math.MaxFloat32 && v <= math.MaxFloat32 }

type Slot byte

const (
	MainHand Slot = iota
	OffHand
	Feet
	Legs
	Chest
	Head
	Body
	Saddle
)

type Equipment [8]p.ItemInstance

// Equip retains unchanged armor slots. A saddle change requires another metadata snapshot.
func (s *State) Equip(c Context, eq *Equipment, runtime uint64, slot Slot, stack items.Stack) (packet.Packet, error) {
	if eq == nil || slot > Saddle || runtime == 0 {
		return nil, items.ErrInvalid
	}
	item, err := c.Items.Bedrock(stack, 1)
	if err != nil {
		return nil, err
	}
	eq[slot] = item
	switch slot {
	case Saddle:
		s.Saddled = stack.Count > 0
		return nil, nil
	case MainHand, OffHand:
		window := byte(p.WindowIDInventory)
		if slot == OffHand {
			window = p.WindowIDOffHand
		}
		return &packet.MobEquipment{EntityRuntimeID: runtime, WindowID: window, NewItem: item}, nil
	default:
		return &packet.MobArmourEquipment{EntityRuntimeID: runtime, Helmet: eq[Head], Chestplate: eq[Chest], Leggings: eq[Legs], Boots: eq[Feet], Body: eq[Body]}, nil
	}
}

var events = [...]byte{
	1: packet.ActorEventJump, 2: packet.ActorEventKineticDamageDealt, 3: packet.ActorEventDeath, 4: packet.ActorEventStartAttacking, 5: packet.ActorEventStopAttacking,
	6: packet.ActorEventTamingFailed, 7: packet.ActorEventTamingSucceeded, 8: packet.ActorEventShakeWetness, 9: packet.ActorEventUseItem, 10: packet.ActorEventEatGrass,
	11: packet.ActorEventStartOfferFlower, 12: packet.ActorEventLoveHearts, 13: packet.ActorEventVillagerAngry, 14: packet.ActorEventVillagerHappy,
	15: packet.ActorEventWitchHatMagic, 16: packet.ActorEventZombieConverting, 17: packet.ActorEventFireworksExplode, 18: packet.ActorEventInLoveHearts,
	19: packet.ActorEventSquidFleeing, 20: packet.ActorEventSilverfishMergeAnimation, 21: packet.ActorEventGuardianAttackSound,
	31: packet.ActorEventFishhookHookTime, 32: packet.ActorEventHurt, 34: packet.ActorEventStopOfferFlower, 35: packet.ActorEventTalismanActivate,
	38: packet.ActorEventTreasureHunt, 39: packet.ActorEventShake, 40: packet.ActorEventTamingFailed, 41: packet.ActorEventTamingSucceeded,
	45: packet.ActorEventUseItem, 56: packet.ActorEventWetnessStop, 58: packet.ActorEventStartAttacking, 59: packet.ActorEventStopAttacking,
	60: packet.ActorEventInstantDeath, 61: packet.ActorEventVibrationDetected, 62: packet.ActorEventStartAttacking,
	66: packet.ActorEventShake, 69: packet.ActorEventStartAttacking, 70: packet.ActorEventCartWithPrimeTNT,
}

func (t Type) Event(runtime uint64, event byte) *packet.ActorEvent {
	if runtime == 0 || int(event) >= len(events) || events[event] == 0 {
		return nil
	}
	typ := events[event]
	if event == 10 && t.name() == "tnt_minecart" {
		typ = packet.ActorEventCartWithPrimeTNT
	}
	if event == 3 && t.name() == "ender_dragon" {
		typ = packet.ActorEventDragonStartDeathAnim
	}
	return &packet.ActorEvent{EntityRuntimeID: runtime, EventType: typ}
}

// Animation handles ClientboundAnimatePacket. Swings have a separate packet in Java 779.
func Animation(runtime uint64, action byte) *packet.Animate {
	if runtime == 0 || action > 2 {
		return nil
	}
	return &packet.Animate{EntityRuntimeID: runtime, ActionType: [3]byte{packet.AnimateActionStopSleep, packet.AnimateActionCriticalHit, packet.AnimateActionMagicCriticalHit}[action], Data: [3]float32{0, 55, 15}[action]}
}
func Swing(runtime uint64, offhand bool) *packet.Animate {
	if runtime == 0 {
		return nil
	}
	return &packet.Animate{EntityRuntimeID: runtime, ActionType: packet.AnimateActionSwingArm, Hand: bit(offhand), SwingSource: packet.AnimateSwingSourceEvent}
}

var effectIDs = [len(mobeffectNames)]int32{
	1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23,
	0, 24, 0, 0, 27, 26, 0, 28, 29, 30, 31, 36, 32, 33, 34, 35, 37, 38,
}

func Effect(runtime uint64, id, amplifier, duration int32, flags, operation byte) *packet.MobEffect {
	if runtime == 0 || id < 0 || int(id) >= len(effectIDs) || effectIDs[id] == 0 || amplifier < 0 || amplifier > 255 || duration < -1 || operation < packet.MobEffectAdd || operation > packet.MobEffectRemove {
		return nil
	}
	return &packet.MobEffect{EntityRuntimeID: runtime, Operation: operation, EffectType: effectIDs[id], Amplifier: amplifier, Duration: duration, Ambient: flags&1 != 0, Particles: flags&2 != 0}
}

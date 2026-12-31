package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/heads"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The block handler checks this before using or mining a frame's temporary block.
type frameAction struct {
	Pos             model.BlockPos
	Attack, Handled bool
}

func (a *actors) installCombat() {
	s := a.session
	a.installEmotes()
	on(s, a.equipment)
	on(s, func(q *actorOwner) { q.unique = a.owners[q.id] })
	on(s, a.attributes)
	on(s, a.effect)
	on(s, func(e java.Animation) {
		if v := a.ensure(e.EntityID); v != nil {
			if pk := entity.Animation(v.Runtime, e.Action); pk != nil {
				s.send(pk)
			}
		}
	})
	on(s, func(e java.SwingAnimation) {
		if v := a.ensure(e.EntityID); v != nil && v.Runtime != self {
			s.send(entity.Swing(v.Runtime, e.Hand == 1))
		}
	})
	on(s, func(e java.EntityEvent) {
		if v := a.ensure(e.EntityID); v != nil {
			if a.equipmentEvent(v, e.Event) {
				return
			}
			if pk := v.state.Type.Event(v.Runtime, e.Event); pk != nil {
				s.send(pk)
			}
		}
	})
	on(s, func(e java.Hurt) { a.hurt(e.EntityID) })
	on(s, func(e java.Damage) { a.hurt(e.EntityID) })
	on(s, a.pickup)
	on(s, func(e java.Leash) {
		if v := a.all[e.EntityID]; v != nil {
			v.leash = a.ids.Unique(e.Holder)
			if e.Holder == 0 {
				v.leash = 0
			}
			v.metadata = true
			a.dirty[v] = true
		}
	})
	on(s, func(e *frameAction) {
		if v := a.frames[e.Pos]; v != nil {
			e.Handled = true
			a.interact(v.Runtime, e.Attack, 0, mgl32.Vec3{.5, .5, .5})
		}
	})
	on(s, func(pk *packet.InventoryTransaction) {
		u, ok := pk.TransactionData.(*p.UseItemOnEntityTransactionData)
		if !ok || u == nil || s.dead || u.ActionType < 0 || u.ActionType > p.UseItemOnEntityActionAttack || u.Hand > p.HandSlotOffHand || u.HotBarSlot < 0 || u.HotBarSlot >= 9 {
			return
		}
		slot := 36 + u.HotBarSlot
		if u.Hand == p.HandSlotOffHand {
			slot = 45
		}
		held := s.inventory.player[slot].view
		if held.Stack.ItemType != u.HeldItem.Stack.ItemType || u.HeldItem.StackNetworkID != 0 && held.StackNetworkID != u.HeldItem.StackNetworkID {
			s.inventory.sendSlot(&s.inventory.own, int(slot))
			return
		}
		if u.Hand == p.HandSlotMainHand && !s.selectSlot(u.HotBarSlot) {
			return
		}
		hand, at := a.entityClick(u)
		a.interact(u.TargetEntityRuntimeID, u.ActionType == p.UseItemOnEntityActionAttack, hand, at)
	})
	on(s, func(e *packet.Animate) {
		if e.EntityRuntimeID == self && e.ActionType == packet.AnimateActionSwingArm && !s.dead && a.uses.Allow() {
			s.dispatch(armSwing{animate: true})
		}
	})
}

func (a *actors) ensure(id int32) *actor {
	v := a.all[id]
	if v == nil {
		return nil
	}
	if !v.visible {
		a.publishActor(v)
	}
	if !v.visible || v.frame != nil {
		return nil
	}
	return v
}

func (a *actors) interact(runtime uint64, attack bool, hand int32, at mgl32.Vec3) {
	if a.dead || runtime <= self {
		return
	}
	id, ok := a.ids.Java(runtime)
	if !ok {
		return
	}
	for _, n := range at {
		if !(n >= -32 && n <= 32) {
			return
		}
	}
	// Only the server knows whether a target is in reach or the held item can act on it.
	if v := a.all[id]; v != nil {
		if !attack && !a.insideBorderPoint(float64(v.motion.Position[0]), float64(v.motion.Position[2])) {
			return
		}
		if !v.visible || v.state.Type.Java == "minecraft:marker" {
			return
		}
	} else {
		found := false
		for i := int32(1); i <= 8; i++ {
			if parent := a.all[id-i]; parent != nil && parent.visible && parent.dragon != nil {
				found = true
				break
			}
		}
		if !found {
			return
		}
	}
	if a.joined.GameMode == 3 {
		if a.uses.Allow() {
			a.forward(a.java.SpectatorAction(id))
		}
		return
	}
	if attack {
		if !piercingWeapon(a.held(false)) && a.attacks.Allow() {
			a.forward(a.java.Attack(id))
			a.dispatch(armSwing{})
		}
	} else if a.uses.Allow() {
		a.forward(a.java.Interact(id, hand, model.Vec3{X: float64(at[0]), Y: float64(at[1]), Z: float64(at[2])}, a.sneaking))
	}
}

func (a *actors) hurt(id int32) {
	if v := a.ensure(id); v != nil && !v.hurt {
		a.send(&packet.ActorEvent{EntityRuntimeID: v.Runtime, EventType: packet.ActorEventHurt})
		v.hurt = true
		a.dirty[v] = true
	}
}

func (a *actors) equipment(e java.Equipment) {
	v := a.all[e.EntityID]
	if v == nil {
		return
	}
	if v.equipment == nil {
		v.equipment = &entity.Equipment{}
	}
	a.dirty[v] = true
	for _, slot := range e.Slots {
		if v.player && !a.config.Unverified && a.skins != nil && slot.Slot == byte(entity.Head) && a.helmetTexture(slot.Stack) != (heads.Texture{}) {
			slot.Stack = items.Stack{}
		}
		pk, err := v.state.Equip(a.context(), v.equipment, v.Runtime, entity.Slot(slot.Slot), slot.Stack)
		if err != nil {
			continue
		}
		switch pk.(type) {
		case *packet.MobArmourEquipment:
			v.pendingEquipment[2] = pk
		case *packet.MobEquipment:
			v.pendingEquipment[slot.Slot] = pk
		case nil:
			v.metadata = true
		}
	}
}

func (a *actors) attributes(e java.Attributes) {
	v := a.all[e.EntityID]
	if v == nil {
		return
	}
	out := v.pendingAttributes
	for _, attr := range e.Attributes {
		if len(attr.Modifiers) > 256 {
			continue
		}
		mods := make([]entity.Modifier, len(attr.Modifiers))
		for i, m := range attr.Modifiers {
			mods[i] = entity.Modifier{Operation: byte(m.Operation), Amount: m.Amount}
		}
		name, value, ok := entity.AttributeValue(attr.ID, attr.Base, mods)
		if !ok {
			continue
		}
		switch name {
		case "minecraft:movement_speed":
			v.state.Speed = min(2, max(0, value))
		case "minecraft:flying_speed":
			v.state.FlyingSpeed = min(.25, max(0, value))
		case "minecraft:attack_speed":
			if v.Runtime == self {
				a.dispatch(attackSpeed(value))
			}
			continue
		case "minecraft:scale":
			v.state.Scale = max(.0625, min(16, value))
			v.metadata = true
			a.dirty[v] = true
			continue
		case "minecraft:max_health":
			v.maxHealth = min(1024, max(1, value))
		case "minecraft:entity_interaction_range", "minecraft:max_absorption":
			continue
		}
		if next, ok := entity.Attribute(name, value, v.health); ok {
			replaced := false
			for i, old := range out {
				if old.Name == next.Name {
					out[i] = next
					replaced = true
					break
				}
			}
			if !replaced {
				out = append(out, next)
			}
		}
	}
	if len(out) > 0 {
		v.pendingAttributes = out
		a.dirty[v] = true
	}
}

func (a *actors) effect(e java.MobEffect) {
	v := a.ensure(e.EntityID)
	if v == nil || e.Effect < 0 || e.Effect >= 64 {
		return
	}
	mask := uint64(1) << e.Effect
	op := byte(packet.MobEffectAdd)
	if e.Remove {
		op = packet.MobEffectRemove
	} else if v.effects&mask != 0 {
		op = packet.MobEffectModify
	}
	if pk := entity.Effect(v.Runtime, e.Effect, e.Amplifier, e.Duration, e.Flags, op); pk != nil {
		if e.Remove {
			v.effects &^= mask
		} else {
			v.effects |= mask
		}
		a.send(pk)
	}
}

func (a *actors) reassign(v *actor) {
	ids, ok := a.ids.Reassign(v.IDs)
	if !ok {
		return
	}
	a.send(&packet.RemoveActor{EntityUniqueID: v.Unique})
	if a.owners[v.uuid] == v.Unique {
		a.owners[v.uuid] = ids.Unique
	}
	v.IDs = ids
	v.visible = false
	delete(a.dirty, v)
}

func (a *actors) pickup(e java.Pickup) {
	v, taker := a.ensure(e.ItemID), a.ensure(e.CollectorID)
	if v == nil || taker == nil {
		return
	}
	switch v.state.Type.Java {
	case "minecraft:experience_orb":
		a.send(&packet.LevelEvent{EventType: packet.LevelEventSoundExperienceOrbPickup, Position: v.motion.Position})
	case "minecraft:item", "minecraft:arrow", "minecraft:spectral_arrow", "minecraft:trident":
		a.send(&packet.TakeItemActor{ItemEntityRuntimeID: v.Runtime, TakerEntityRuntimeID: taker.Runtime})
		// A partial stack returns in the next Java metadata update.
		a.reassign(v)
	}
}

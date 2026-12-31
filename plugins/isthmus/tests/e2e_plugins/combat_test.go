//go:build linux

package plugins

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (s *server) confirm(b *bot, cond string) {
	b.t.Helper()
	s.command("execute if " + cond + " run say condition-ok")
	s.command("say condition-end")
	ok := false
	until(b, func(text *packet.Text) bool {
		if strings.Contains(text.Message, "condition-ok") {
			ok = true
		}
		return strings.Contains(text.Message, "condition-end")
	})
	if !ok {
		b.t.Errorf("Calcite did not confirm %s", cond)
	}
}

func TestTouchstoneCombat(t *testing.T) {
	s := start(t)
	a := join(t, "Fighter")
	b := join(t, "Target")
	target := a.see(".Target")
	b.see(".Fighter")
	s.tp(a, .5, -60, .5, 0, 10)
	s.tp(b, .5, -60, 2.5, 180, 0)
	s.equip(a, "wooden_sword", 1)
	a.stage = "combat"
	a.stand(18)
	b.stand(4)
	a.action(target, p.UseItemOnEntityActionAttack)
	hit := until(b, func(m *packet.SetActorMotion) bool { return m.EntityRuntimeID == 1 && m.Velocity[2] > .01 })
	b.stage = "knockback"
	vel := hit.Velocity
	ticks(16, func(i int) {
		b.pos = b.pos.Add(vel)
		b.pos[1] = max(b.pos[1], -58.38)
		vel[1] = (vel[1] - .08) * .98
		drag := float32(.91)
		input := b.sample()
		if b.pos[1] > -58.38 {
			input.InputData.Unset(packet.InputFlagVerticalCollision)
		} else {
			vel[1] = 0
			drag = .546
		}
		vel[0] *= drag
		vel[2] *= drag
		b.write(input)
	})
	b.stand(5)
	s.at(b)
	s.checkpoint(b, "knockback")
	s.checkpoint(a, "attack")

	s.tp(b, .5, -60, 2.5, 180, 0)
	b.stand(3)
	s.equip(a, "iron_sword", 1)
	a.stand(15)
	a.pitch = 31
	a.stage = "critical"
	speed := float32(.42)
	ticks(12, func(i int) {
		a.pos[1] = max(-58.38, a.pos[1]+speed)
		speed = (speed - .08) * .98
		input := a.sample()
		if i == 0 {
			input.InputData.Set(packet.InputFlagStartJumping)
		}
		if a.pos[1] > -58.38 {
			input.InputData.Unset(packet.InputFlagVerticalCollision)
		}
		a.write(input)
		if i == 9 {
			a.action(target, p.UseItemOnEntityActionAttack)
		}
	})
	a.stand(4)
	until(a, func(m *packet.Animate) bool {
		return m.EntityRuntimeID == target && m.ActionType == packet.AnimateActionCriticalHit
	})
	s.checkpoint(a, "critical")
}

func TestTouchstoneGlide(t *testing.T) {
	s := start(t)
	b := join(t, "Glider")
	s.command("item replace entity .Glider armor.chest with elytra")
	s.tp(b, .5, -35, .5, 0, 0)
	b.stage = "elytra"
	ticks(24, func(i int) {
		b.pos[1] -= .08
		b.pos[2] += min(float32(i)*.01, .22)
		in := b.sample(packet.InputFlagUp)
		in.InputData.Unset(packet.InputFlagVerticalCollision)
		if i == 2 {
			in.InputData.Set(packet.InputFlagStartGliding)
		}
		b.write(in)
	})
	s.confirm(b, "entity @a[name=.Glider,nbt={FallFlying:1b}]")
	s.at(b)
	s.checkpoint(b, "elytra")
}

func TestTouchstoneBoat(t *testing.T) {
	s := start(t)
	b := join(t, "Sailor")
	s.tp(b, .5, -60, .5, 0, 18)
	s.equip(b, "stick", 1)
	b.stand(4)
	s.command("summon oak_boat 0.5 -60 2.5")
	boat := until(b, func(m *packet.AddActor) bool { return m.EntityType == "minecraft:boat" })
	link := func(kind byte) {
		t.Helper()
		until(b, func(m *packet.SetActorLink) bool {
			return m.EntityLink.Type == kind && m.EntityLink.RiddenEntityUniqueID == boat.EntityUniqueID && m.EntityLink.RiderEntityUniqueID == 1
		})
	}
	b.action(boat.EntityRuntimeID, p.UseItemOnEntityActionInteract)
	link(p.EntityLinkRider)
	b.ack = true
	b.stage = "riding"
	ticks(19, func(i int) {
		v := b.sample(packet.InputFlagClientPredictedVehicle, packet.InputFlagUp)
		v.Position = boat.Position.Add(mgl32.Vec3{0, 0, .05 * float32(min(i+1, 14))})
		v.ClientPredictedVehicle = p.Option(boat.EntityUniqueID)
		v.VehicleRotation = p.Option(mgl32.Vec2{0, boat.Yaw})
		b.write(v)
	})
	s.confirm(b, "entity @e[type=oak_boat,x=0.5,y=-60,z=3.2,distance=..0.2]")
	s.checkpoint(b, "riding")
	b.write(&packet.Interact{ActionType: packet.InteractActionLeaveVehicle, TargetEntityRuntimeID: boat.EntityRuntimeID})
	link(p.EntityLinkRemove)
	s.history(b, "dismount")
}

func TestTouchstoneEating(t *testing.T) {
	s := start(t)
	b := join(t, "Hungry")
	s.tp(b, .5, -60, .5, 0, 0)
	s.equip(b, "golden_apple", 2)
	b.stand(4)
	b.stage = "eating"
	b.write(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickAir, Position: b.pos, HeldItem: b.hand, TriggerType: p.TriggerTypePlayerInput}})
	ticks(36, func(int) {
		b.pos[2] += .037
		b.write(b.sample(packet.InputFlagUp))
	})
	b.stand(4)
	b.held("golden_apple", 1)
	s.at(b)
	s.checkpoint(b, "eating")
}

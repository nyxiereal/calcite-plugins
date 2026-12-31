package session

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func (a *actors) target(runtime uint64) *actor {
	id, ok := a.ids.Java(runtime)
	v := a.all[id]
	if !ok || runtime <= self || v == nil || !v.visible || v.frame != nil {
		return nil
	}
	return v
}

func (a *actors) entityClick(u *p.UseItemOnEntityTransactionData) (int32, mgl32.Vec3) {
	hand, at := int32(u.Hand), u.ClickedPosition
	if v := a.target(u.TargetEntityRuntimeID); v != nil {
		if hand == 0 && u.ActionType == p.UseItemOnEntityActionInteract {
			_, hand = a.prompt(v)
		}
		// Clients send a world hit point. Some input modes already report a local offset.
		local := at.Sub(v.state.Type.Transform(v.motion, v.translation).Position)
		if local.LenSqr() < at.LenSqr() {
			at = local
		}
	}
	return hand, at
}

func (a *actors) prompt(v *actor) (string, int32) {
	if !a.canInteract() || a.joined.GameMode == 3 || v.health <= 0 {
		return "", 0
	}
	in := entity.Interaction{
		GameTime: a.gameTime, MobRider: len(v.riders) > 0 && v.riders[0].state.Type.Mob(),
		Player: a.bed.Identity.UUID, Sneaking: a.sneaking, Passengers: len(v.riders), Leash: v.leash,
		Body: v.equipment != nil && v.equipment[entity.Body].Stack.Count > 0,
		Tags: a.itemContext().ItemTags,
	}
	for hand := range int32(2) {
		if tag := v.state.InteractText(in, a.held(hand == 1)); tag != "" {
			return tag, hand
		}
	}
	return "", 0
}

func (a *actors) installPrompts() {
	var target *actor
	var previous string
	update := func() {
		text := ""
		if target != nil {
			if a.target(target.Runtime) != target {
				target = nil
			} else {
				text, _ = a.prompt(target)
			}
		}
		if text != previous {
			a.send(&packet.SetActorData{EntityRuntimeID: self, EntityMetadata: p.EntityMetadata{p.EntityDataKeyInteractText: text}})
			previous = text
		}
	}
	on(a.session, func(pk *packet.Interact) {
		if pk.ActionType == packet.InteractActionMouseOverEntity {
			target = a.target(pk.TargetEntityRuntimeID)
			update()
		}
	})
	on(a.session, func(tick) {
		if target != nil {
			update()
		}
	})
	on(a.session, func(worldReset) { target = nil; update() })
}

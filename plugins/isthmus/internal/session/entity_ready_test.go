package session

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestPassengersBeforeGroundChunk(t *testing.T) {
	d := driveSession(t, &java.Client{})
	d.join()
	d.handle(java.Position{Sequence: 1, Pos: model.Vec3{X: .5, Y: 64, Z: .5}})
	if d.ready || !d.positioned || d.err != nil {
		t.Fatal("expected to be waiting for terrain", d.err)
	}
	var horse, links, effects, events, swings int
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		switch v := pk.(type) {
		case *packet.AddActor:
			if v.EntityRuntimeID == 44 {
				horse++
			}
		case *packet.SetActorLink:
			if v.EntityLink.RiddenEntityUniqueID != 44 || v.EntityLink.RiderEntityUniqueID != self || v.EntityLink.Type != p.EntityLinkRider {
				t.Fatal(v)
			}
			links++
		case *packet.MobEffect:
			if v.EntityRuntimeID != 44 || v.EffectType != packet.EffectSpeed || v.Amplifier != 2 || v.Operation != packet.MobEffectAdd {
				t.Fatal(v)
			}
			effects++
		case *packet.ActorEvent:
			if v.EntityRuntimeID == 44 && v.EventType == packet.ActorEventTamingSucceeded {
				events++
			}
		case *packet.Animate:
			if v.EntityRuntimeID == 44 && v.ActionType == packet.AnimateActionSwingArm {
				swings++
			}
		}
		if (links+effects+events+swings) > 0 && horse == 0 {
			t.Fatal("event before horse spawn", pk)
		}
		return nil
	}
	d.handle(java.EntitySpawn{EntityID: 42, UUID: uuid.New(), Type: 68})
	d.handle(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	d.handle(java.VehicleMove{Pos: model.Vec3{X: 3, Y: 64, Z: 4}})
	d.handle(java.MobEffect{EntityID: 42, Effect: 0, Duration: 300, Amplifier: 1})
	d.handle(java.MobEffect{EntityID: 42, Effect: 0, Duration: 300, Amplifier: 2})
	d.handle(java.MobEffect{EntityID: 42, Effect: 1, Duration: 300})
	d.handle(java.MobEffect{EntityID: 42, Effect: 1, Remove: true})
	d.handle(java.EntityEvent{EntityID: 42, Event: 7})
	d.handle(java.SwingAnimation{EntityID: 42})
	d.dispatch(tick{})
	if !d.riding || d.pos.Pos.X != 3 || horse != 0 || d.err != nil {
		t.Fatal("lost early mount or sent early spawn", d.riding, d.pos.Pos, horse, d.err)
	}
	d.handle(java.Chunk{Column: &model.Column{Sections: make([]model.Section, 24)}})
	d.dispatch(tick{})
	d.dispatch(tick{})
	if !d.ready || horse != 1 || links != 1 || effects != 1 || events != 1 || swings != 1 || d.err != nil {
		t.Fatal(d.ready, horse, links, effects, events, swings, d.err)
	}
}

func TestEarlyActorRemoval(t *testing.T) {
	a, sent := recordingActors(t)
	a.installCombat()
	a.ready = false
	a.add(42, uuid.New(), 68, 0, java.Position{}, 0, false)
	a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{7}})
	a.dispatch(java.MobEffect{EntityID: 42, Effect: 0, Duration: 300})
	a.dispatch(java.EntityEvent{EntityID: 42, Event: 7})
	a.remove(a.all[42], true)
	a.add(42, uuid.New(), 68, 0, java.Position{}, 0, false)
	a.ready = true
	a.flush()
	if a.riding || a.mount() != nil {
		t.Fatal("stale rider")
	}
	for _, pk := range *sent {
		switch pk.(type) {
		case *packet.MobEffect, *packet.SetActorLink, *packet.ActorEvent, *packet.UpdateClientInputLocks:
			t.Fatalf("stale %T", pk)
		}
	}
}

func TestPassengerSpawnOrder(t *testing.T) {
	for _, first := range []int32{42, 43} {
		a, sent := recordingActors(t)
		a.ready = false
		for _, id := range []int32{42, 43} {
			a.add(id, uuid.New(), 68, 0, java.Position{}, 0, false)
		}
		a.passengers(java.Passengers{Vehicle: 42, Passengers: []int32{43}})
		a.ready = true
		a.publishActor(a.all[first])
		if len(*sent) != 1 {
			t.Fatal("unexpected link before both actors spawned", *sent)
		}
		a.flush()
		if len(*sent) != 3 || (*sent)[2].(*packet.SetActorLink).EntityLink.RiderEntityUniqueID != 45 {
			t.Fatal("missing or duplicate link", *sent)
		}
	}
}

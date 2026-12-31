package session

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func recordingActors(t *testing.T) (*actors, *[]packet.Packet) {
	a := testActors()
	a.err = nil
	a.handlers = make(map[reflect.Type][]func(any))
	a.results = make(chan any, 8)
	rules := bedrockRules{t: t}
	var sent []packet.Packet
	a.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	return a, &sent
}

func TestRelayEmote(t *testing.T) {
	a, _ := recordingActors(t)
	b, sent := recordingActors(t)
	a.bed.Identity = model.Identity{Verified: true, XUID: 1234, UUID: uuid.New()}
	defer a.joinSkins()()
	defer b.joinSkins()()
	a.installEmotes()
	b.installEmotes()
	b.add(99, a.bed.Identity.UUID, 161, 0, java.Position{}, 0, true)
	a.dispatch(&packet.Emote{EntityRuntimeID: self, EmoteID: "invalid"})
	id := uuid.NewString()
	for range 2 {
		a.dispatch(&packet.Emote{EntityRuntimeID: self, EmoteID: id, XUID: "fake", PlatformID: "fake", Flags: 255})
	}
	if len(a.results) != 0 || len(b.results) != 1 {
		t.Fatal("wrong emote recipients or rate")
	}
	e := <-b.results
	b.dispatch(e)
	b.remove(b.all[99], false)
	b.dispatch(e)
	if len(*sent) != 1 {
		t.Fatal(*sent)
	}
	pk := (*sent)[0].(*packet.Emote)
	if pk.EntityRuntimeID != b.runtimeID(99) || pk.XUID != "1234" || pk.PlatformID != "" || pk.EmoteID != id || pk.Flags != packet.EmoteFlagServerSide|packet.EmoteFlagMuteChat {
		t.Fatal(pk)
	}
}

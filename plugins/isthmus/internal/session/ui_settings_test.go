package session

import (
	"reflect"
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDelayedSettings(t *testing.T) {
	var packets []packet.Packet
	rules := bedrockRules{t: t}
	s := &session{handlers: map[reflect.Type][]func(any){}, writePacket: func(pk packet.Packet) error { rules.check(pk); packets = append(packets, pk); return nil }}
	u := ui{forms: forms{session: s}, coords: true}
	u.installSettings()
	u.forms.listen()
	s.dispatch(java.Difficulty{})
	before := time.Now()
	s.dispatch(&packet.ServerSettingsRequest{})
	s.dispatch(tick{})
	if len(packets) != 2 || packets[0].(*packet.SetDifficulty).Difficulty != 1 || packets[1].(*packet.SetDifficulty).Difficulty != 0 || u.settingsAt.Before(before.Add(time.Second)) {
		t.Fatal(packets)
	}
	u.settingsAt = before
	s.dispatch(tick{})
	id := packets[2].(*packet.ServerSettingsResponse).FormID
	s.dispatch(&packet.ModalFormResponse{FormID: id, ResponseData: p.Option([]byte("[true,false,0]"))})
	if packets[3].(*packet.SetDifficulty).Difficulty != 1 || u.coords {
		t.Fatal(packets)
	}
	u.settings = pendingForm{id: 4, until: before}
	s.dispatch(tick{})
	if u.settings.id != 0 || packets[len(packets)-1].(*packet.SetDifficulty).Difficulty != 1 {
		t.Fatal("expired settings left peaceful active")
	}
	u.settingsAt = time.Now()
	s.dispatch(worldReset{})
	if !u.settingsAt.IsZero() || packets[len(packets)-1].(*packet.SetDifficulty).Difficulty != 1 {
		t.Fatal("stale settings after reset")
	}
	u.coords, u.reduced = true, true
	u.coordinates()
	if packets[len(packets)-1].(*packet.GameRulesChanged).GameRules[0].Value != false {
		t.Fatal("reduced debug ignored")
	}
}
func TestSleepCounter(t *testing.T) {
	m := map[string]any{"translate": "sleep.players_sleeping", "with": []any{map[string]any{"": "2"}, int32(4)}}
	pk := sleepProgress(m, text.Language{}.Plain)
	if pk == nil || pk.EventID != packet.LevelEventSleepingPlayers {
		t.Fatal(pk)
	}
	var data map[string]any
	raw := append(append([]byte{10, 0}, pk.SerialisedEventData...), 0)
	if err := nbt.UnmarshalEncoding(raw, &data, nbt.NetworkLittleEndian); err != nil || data["ableToSleep"] != int32(4) || data["sleepingPlayerCount"] != int32(2) {
		t.Fatal(err, data)
	}
	m["with"] = []any{"-1", "bad"}
	if sleepProgress(m, text.Language{}.Plain) != nil {
		t.Fatal("bad progress")
	}
	m["translate"] = "sleep.skipping_night"
	if sleepProgress(m, text.Language{}.Plain) == nil {
		t.Fatal("no skip")
	}
}

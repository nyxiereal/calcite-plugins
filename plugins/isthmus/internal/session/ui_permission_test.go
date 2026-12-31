package session

import (
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/collision"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"reflect"
	"testing"
)

func TestMenuPermission(t *testing.T) {
	var pk packet.Packet
	rules := bedrockRules{t: t}
	s := session{writePacket: func(v packet.Packet) error { rules.check(v); pk = v; return nil }}
	s.joined.EntityID = 3
	s.permissions.abilities.MayFly = true
	s.permission(java.EntityEvent{EntityID: 4, Event: 28})
	if pk != nil {
		t.Fatal("other player changed permissions")
	}
	for _, level := range []byte{0, 1, 2, 3, 4, 0} {
		s.permission(java.EntityEvent{EntityID: 3, Event: 24 + level})
		a := pk.(*packet.UpdateAbilities).AbilityData
		op := level >= 2
		if (a.PlayerPermissions == packet.PermissionLevelOperator) != op || (a.CommandPermissions == p.CommandPermissionLevelGameDirectors) != op || (a.Layers[0].Values&p.AbilityOperatorCommands != 0) != op || a.Layers[0].Values&p.AbilityMayFly == 0 {
			t.Fatal(level, a)
		}
	}
	s.requestGameMode(&packet.SetPlayerGameType{GameType: packet.GameTypeCreative})
	if pk.(*packet.SetPlayerGameType).GameType != packet.GameTypeSurvival {
		t.Fatal(pk)
	}
}
func TestBorderInteraction(t *testing.T) {
	s := session{handlers: make(map[reflect.Type][]func(any))}
	on(&s, func(q *borderQuery) { q.bounds = &collision.Border{MinX: -1, MaxX: 1, MinZ: -1, MaxZ: 1} })
	if !s.insideBorder(model.BlockPos{X: -1}) || s.insideBorder(model.BlockPos{X: 1}) || s.insideBorderPoint(0, -1) {
		t.Fatal("border edges")
	}
}

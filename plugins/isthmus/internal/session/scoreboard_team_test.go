package session

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestTeamNames(t *testing.T) {
	b := newScoreboard(text.Language{})
	player, mob := uuid.UUID{1}, uuid.UUID{2}
	b.players[player] = "Peer"
	b.members["Viewer"] = "red"
	for rule, expected := range [4][3]bool{{}, {true, true, true}, {false, false, true}, {false, true, false}} {
		b.team(java.Team{Name: "green", Color: 10, Players: []string{"Peer", mob.String(), "Friend"}, NameTags: int32(rule), Prefix: "[", Suffix: "]"})
		for i, viewer := range []string{"Neutral", "Friend", "Viewer"} {
			for _, id := range []uuid.UUID{player, mob} {
				m := p.NewEntityMetadata()
				m.SetFlag(p.EntityDataKeyFlags, p.EntityDataFlagAlwaysShowName)
				name := "Peer"
				if id == mob {
					name = "Cow"
					m[p.EntityDataKeyName] = name
				}
				b.actorName(&actorName{uuid: id, metadata: m, player: id == player}, viewer)
				if expected[i] {
					if m[p.EntityDataKeyName] != "" || m.Flag(p.EntityDataKeyFlags, p.EntityDataFlagAlwaysShowName) || m[p.EntityDataKeyAlwaysShowNameTag] != byte(0) {
						t.Fatal(rule, viewer, m)
					}
				} else if !strings.Contains(m[p.EntityDataKeyName].(string), "[§r§a"+name) || id == player && m[p.EntityDataKeyAlwaysShowNameTag] != byte(1) {
					t.Fatal(rule, viewer, m)
				}
			}
		}
	}
	s := &session{handlers: map[reflect.Type][]func(any){}}
	v := &actor{uuid: mob}
	a := actors{session: s, all: map[int32]*actor{5: v}, dirty: map[*actor]bool{}}
	a.watchTeams()
	for _, remove := range []bool{false, true} {
		if remove {
			b.team(java.Team{Name: "green", Action: 1})
		}
		clear(a.dirty)
		s.dispatch(teamNames{&b})
		if !a.dirty[v] {
			t.Fatal("missed team update", remove)
		}
	}
}

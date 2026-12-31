package session

import (
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestDisplay(t *testing.T) {
	s := session{}
	c := java.Chat{Type: "minecraft:team_msg_command_incoming", Sender: "Sam", Target: "Red", Text: "hi"}
	if got := s.language.Plain(chatComponent(c)); got != "Red <Sam> hi" {
		t.Fatal(got)
	}
	p := s.titlePacket(java.Title{Action: "times", FadeIn: 5, Stay: 20, FadeOut: 15})
	if p.ActionType != packet.TitleActionSetDurations || p.FadeInDuration != 5 || p.RemainDuration != 20 || p.FadeOutDuration != 15 {
		t.Fatal(p)
	}
}

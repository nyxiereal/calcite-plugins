package session

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestOperatorCommands(t *testing.T) {
	base := availableCommands(java.Commands{})
	expanded := operatorCommands(base)
	for _, name := range adminCommands {
		if slices.Contains(base.EnumValues, name) || !slices.Contains(expanded.EnumValues, name) {
			t.Fatal(name)
		}
	}
	rules := bedrockRules{t: t}
	rules.check(expanded)
	var output []string
	s := &session{handlers: map[reflect.Type][]func(any){}, writePacket: func(pk packet.Packet) error {
		rules.check(pk)
		output = append(output, pk.(*packet.Text).Message)
		return nil
	}}
	u := ui{forms: forms{session: s}}
	u.installDiagnostics()
	u.command("version")
	if !strings.Contains(output[0], "operators") {
		t.Fatal(output)
	}
	s.permissions.level = 2
	u.command("version")
	if !strings.Contains(output[1], "Java protocol") {
		t.Fatal(output)
	}
	u.connection = connectionTest{roundTrip: roundTrip{token: 55}}
	s.dispatch(java.CommandSuggestions{Request: 56})
	s.dispatch(&packet.NetworkStackLatency{Timestamp: 55})
	if len(output) != 2 {
		t.Fatal("mismatched reply")
	}
	s.dispatch(java.CommandSuggestions{Request: 55})
	if len(output) != 3 || !strings.Contains(output[2], "Current connection") || u.connection.token != 0 {
		t.Fatal(output)
	}
}

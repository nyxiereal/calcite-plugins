package session

import (
	"fmt"
	"slices"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var adminCommands = []string{"version", "dump", "connectiontest"}

// The first enum belongs to /isthmus. Keep the original packet for deop.
func operatorCommands(commands *packet.AvailableCommands) *packet.AvailableCommands {
	out := *commands
	out.Enums = slices.Clone(commands.Enums)
	enum := &out.Enums[0]
	enum.ValueIndices = slices.Clone(enum.ValueIndices)
	out.EnumValues = slices.Clone(commands.EnumValues)
	for _, name := range adminCommands {
		index := slices.Index(out.EnumValues, name)
		if index < 0 {
			index = len(out.EnumValues)
			out.EnumValues = append(out.EnumValues, name)
		}
		enum.ValueIndices = append(enum.ValueIndices, uint32(index))
	}
	return &out
}

type connectionTest struct {
	roundTrip
	bedrock, server string
}

func (u *ui) admin(cmd localCommand) {
	version := fmt.Sprintf("Isthmus %s\nBedrock %s, protocol %d\nJava protocol %d", control.Version(), p.CurrentVersion, p.CurrentProtocol, java.Protocol)
	switch cmd {
	case "version":
		u.notice(version)
	case "dump":
		// Keep diagnostics local and omit player identities, addresses and credentials.
		body := fmt.Sprintf("%s\nView distance: %d chunks\nPlayers listed: %d\nAdvancements: %d\nPending packets: %d", version, u.terrain.radius, len(u.players), len(u.advancements), len(u.session.waiting))
		u.simple("Isthmus diagnostics", body, []string{"Close"}, func(int) {}, nil)
	case "connectiontest":
		if u.connection.token != 0 {
			return
		}
		u.connection = connectionTest{roundTrip: u.probe()}
		u.forward(u.java.CommandSuggestion(int32(u.connection.token), "/list "))
	}
}

func (u *ui) installDiagnostics() {
	test := &u.connection
	report := func() {
		if test.bedrock != "" && test.server != "" {
			if u.permissions.level >= 2 {
				u.notice(fmt.Sprintf("Current connection\nBedrock: %s\nJava: %s", test.bedrock, test.server))
			}
			*test = connectionTest{}
		}
	}
	elapsed := func() string { return fmt.Sprintf("%d ms", time.Since(test.sent).Milliseconds()) }
	on(u.session, func(e java.CommandSuggestions) {
		if test.token > 0 && e.Request == int32(test.token) && test.server == "" {
			test.server = elapsed()
			report()
		}
	})
	on(u.session, func(e *packet.NetworkStackLatency) {
		if test.matches(e) && test.bedrock == "" {
			test.bedrock = elapsed()
			report()
		}
	})
	on(u.session, func(tick) {
		if test.token > 0 && time.Since(test.sent) > 5*time.Second {
			if test.bedrock == "" {
				test.bedrock = "timed out"
			}
			if test.server == "" {
				test.server = "timed out"
			}
			report()
		}
	})
	on(u.session, func(worldReset) { *test = connectionTest{} })
}

package session

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestScoreboard(t *testing.T) {
	b := newScoreboard(text.Language{})
	b.objective(java.Objective{Name: "coins", Title: "Coins"})
	b.slots[1] = "coins"
	b.slots[2] = "coins"
	b.team(java.Team{Name: "blue", Color: 9, Players: []string{"p19"}, Prefix: "[", Suffix: "]"})
	for i := range 20 {
		b.score(java.Score{Owner: fmt.Sprintf("p%02d", i), Objective: "coins", Value: int32(i)})
	}
	b.score(java.Score{Owner: "#hidden", Objective: "coins", Value: 200})
	pk := b.render(1, "p19", nil)
	rows := pk[1].(*packet.SetScore).Entries
	if len(rows) != 15 || !strings.Contains(rows[0].DisplayName, "§9p19") || rows[14].Score != 5 {
		t.Fatal(rows)
	}
	if len(b.render(1, "p19", nil)) != 0 {
		t.Fatal("duplicate rows")
	}
	b.score(java.Score{Owner: "p19", Objective: "coins", Value: 18, Format: &java.NumberFormat{Kind: 2, Value: "fixed"}})
	pk = b.render(1, "p19", nil)
	if len(pk) != 2 || len(pk[0].(*packet.SetScore).Entries) != 2 || !strings.HasSuffix(pk[1].(*packet.SetScore).Entries[1].DisplayName, "fixed") {
		t.Fatal(pk)
	}
	if b.tag("p19").score != "fixed §rCoins" {
		t.Fatal(b.tag("p19"))
	}
	b.score(java.Score{Owner: "p19", Reset: true})
	if b.count != 20 {
		t.Fatal(b.count)
	}
	b.objective(java.Objective{Name: "coins", Action: 1})
	if b.count != 0 || len(b.render(1, "", nil)) != 1 || len(b.render(1, "", nil)) != 0 {
		t.Fatal("stale objective")
	}
}

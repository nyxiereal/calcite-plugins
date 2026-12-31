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
	rules := bedrockRules{t: t}
	render := func() []packet.Packet {
		out := b.render(1, "p19", nil)
		for _, pk := range out {
			rules.check(pk)
		}
		return out
	}
	b.objective(java.Objective{Name: "coins", Title: "Coins"})
	b.slots[1] = "coins"
	b.slots[2] = "coins"
	b.team(java.Team{Name: "blue", Color: 9, Players: []string{"p19"}, Prefix: "[", Suffix: "]"})
	for i := range 20 {
		b.score(java.Score{Owner: fmt.Sprintf("p%02d", i), Objective: "coins", Value: int32(i)})
	}
	b.score(java.Score{Owner: "#hidden", Objective: "coins", Value: 200})
	pk := render()
	rows := pk[1].(*packet.SetScore).Entries
	if len(rows) != 15 || !strings.Contains(rows[0].DisplayName, "§9p19") || rows[14].Score != 5 {
		t.Fatal(rows)
	}
	if len(render()) != 0 {
		t.Fatal("duplicate rows")
	}
	b.score(java.Score{Owner: "p19", Objective: "coins", Value: 18, Format: &java.NumberFormat{Kind: 2, Value: "fixed"}})
	pk = render()
	if len(pk) != 2 || len(pk[0].(*packet.SetScore).Entries) != 2 || !strings.HasSuffix(pk[1].(*packet.SetScore).Entries[1].DisplayName, "fixed") {
		t.Fatal(pk)
	}
	if b.tag("p19").score != "fixed §rCoins" {
		t.Fatal(b.tag("p19"))
	}
	b.score(java.Score{Owner: "p19", Reset: true})
	if len(b.scores) != 20 {
		t.Fatal(len(b.scores))
	}
	b.objective(java.Objective{Name: "coins", Action: 2, Title: "Money"})
	if len(render()) < 2 {
		t.Fatal("missing replacement objective")
	}
	b.objective(java.Objective{Name: "coins", Action: 1})
	if len(b.scores) != 0 || len(render()) != 1 || len(render()) != 0 {
		t.Fatal("stale objective")
	}
}

func TestScoreboardPriority(t *testing.T) {
	b := newScoreboard(text.Language{})
	b.objective(java.Objective{Name: "a"})
	b.objective(java.Objective{Name: "b"})
	for i := range maxScores {
		b.score(java.Score{Owner: fmt.Sprint(i), Value: int32(i), Objective: "a"})
	}
	b.score(java.Score{Owner: "0", Objective: "a", Value: maxScores + 1})
	b.score(java.Score{Owner: "new", Objective: "b", Value: maxScores + 2})
	b.score(java.Score{Owner: "low", Objective: "b", Value: -1})
	if b.rows["a"]["1"] != nil || b.rows["b"]["low"] != nil || b.rows["b"]["new"] == nil || len(b.scores) != maxScores {
		t.Fatal("wrong eviction")
	}
	b.score(java.Score{Owner: "new", Objective: "b", Value: -4})
	b.score(java.Score{Owner: "late", Objective: "a", Value: maxScores + 3})
	rows := b.sorted("a", true, nil)
	if b.rows["b"]["new"] != nil || len(rows) != 15 || rows[0].owner != "late" || rows[1].owner != "0" {
		t.Fatal(rows)
	}
	b.score(java.Score{Owner: "late", Reset: true})
	b.objective(java.Objective{Name: "a", Action: 1})
	if len(b.scores) != 0 {
		t.Fatal("stale heap entries", len(b.scores))
	}
	for i := range 500 {
		b.team(java.Team{Name: fmt.Sprintf("team%d", i), Players: []string{fmt.Sprint(i)}, Prefix: "!"})
	}
	if !strings.Contains(b.name("499"), "!") {
		t.Fatal("late team missing")
	}
}

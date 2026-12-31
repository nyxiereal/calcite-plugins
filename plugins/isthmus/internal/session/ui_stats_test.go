package session

import (
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

func TestAdvancementProgress(t *testing.T) {
	a := advancement{requirements: [][]string{{"one", "two"}, {"three"}}}
	when := int64(1)
	if a.update(map[string]*int64{"one": &when, "three": nil}) || a.progress != 1 {
		t.Fatal(a)
	}
	done := map[string]*int64{"two": &when, "three": &when}
	if !a.update(done) || a.update(done) {
		t.Fatal("toast repeated or missing")
	}
	if a.update(nil) || !a.update(done) {
		t.Fatal("re-earned")
	}
	if !strings.Contains(statName(0, 1), "stone") || statName(8, 23) != "jump" {
		t.Fatal(statName(0, 1), statName(8, 23))
	}
}

func TestAdvancementTabs(t *testing.T) {
	u := ui{forms: forms{session: &session{}}, advancements: map[string]*advancement{
		"r":     {title: advancementLabel{value: "Root"}},
		"child": {parent: "r"}, "nested": {parent: "child"}, "secret": {parent: "r", hidden: true},
		"other": {}, "cycle": {parent: "cycle"}, "missing": {parent: "nope"},
	}}
	if roots := u.choices(""); len(roots) != 2 {
		t.Fatal(roots)
	}
	list := u.choices("r")
	if len(list) != 2 || list[0].id != "child" || list[1].id != "nested" {
		t.Fatal(list)
	}
	a := u.advancements["secret"]
	a.requirements = [][]string{{"one"}}
	a.progress = 1
	if len(u.choices("r")) != 3 {
		t.Fatal("earned advancement stayed hidden")
	}
}

func TestServerSelectsTab(t *testing.T) {
	rules := bedrockRules{t: t}
	u := ui{forms: forms{session: &session{writePacket: rules.write}}, advancements: map[string]*advancement{"root": {title: advancementLabel{value: "Root"}}}}
	u.showAdvancements()
	u.selectAdvancementTab(java.AdvancementTab{ID: "root"})
	if !strings.Contains(string(u.active.data), "Root") || u.active.id != 2 {
		t.Fatal(string(u.active.data))
	}
	u.simple("Other", "", []string{"OK"}, nil, nil)
	u.selectAdvancementTab(java.AdvancementTab{})
	if u.active.id != 3 {
		t.Fatal("server replaced unrelated form")
	}
}

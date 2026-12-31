package session

import (
	"strings"
	"testing"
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

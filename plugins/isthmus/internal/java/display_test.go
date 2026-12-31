package java

import (
	"bytes"
	"testing"
)

func TestDeepText(t *testing.T) {
	for _, depth := range []int{100, 512, 513} {
		p := append(packet{10}, bytes.Repeat([]byte{10, 0, 0}, depth)...)
		p = append(p, make(packet, depth+1)...)
		r := reader{b: p}
		text := r.component()
		if depth > 512 {
			if r.err == nil {
				t.Fatal("unbounded component")
			}
			continue
		}
		requireOK(t, r.done())
		if text != "[...]" {
			t.Fatal(text)
		}
	}
}

func TestRepeatedSignature(t *testing.T) {
	s, out := testSession()
	p := make(packet, 19)
	p[18] = 1
	p = append(p, make(packet, 256)...)
	p.str("hi")
	p = append(p, make(packet, 16)...)
	p = append(p, 0, 0, 0, 1, 8, 0, 1, 'X', 0)
	for range 2 {
		expectPacket(t, s, 67, p, Chat{Text: "hi", Component: "hi", Sender: "X", SenderComponent: "X"})
	}
	p[19] = 5
	requireOK(t, s.handle(67, &reader{b: p}))
	checkWrites(t, out, packet{6, 1}, packet{6, 1})
}

func TestDisplay(t *testing.T) {
	s, _ := testSession()
	check := func(id int32, data packet, want Event) { t.Helper(); expectPacket(t, s, id, data, want) }
	x := packet{8, 0, 1, 'X'}
	check(125, append(x, 0), Chat{Text: "X", Component: "X"})
	check(34, packet{8, 0, 1, 'X', 1, 8, 0, 1, 'a', 1, 8, 0, 1, 'z'}, Chat{Text: "X", Component: "X", Sender: "a", SenderComponent: "a", Target: "z"})
	check(15, packet{1}, Title{Action: "reset"})
	check(90, x, Title{Action: "actionbar", Text: "X"})
	check(115, x, Title{Action: "subtitle", Text: "X"})
	check(117, x, Title{Action: "title", Text: "X"})
	check(118, make(packet, 12), Title{Action: "times"})
	check(126, append(x, x...), TabList{"X", "X"})
	check(10, append(make(packet, 17), 8, 0, 1, 'X', 63, 128, 0, 0, 1, 2, 3), BossBar{Title: "X", Health: 1, Color: 1, Overlay: 2, Flags: 3})
	check(109, packet{1, 'x', 0, 8, 0, 1, 'X', 1, 1, 0}, Objective{Name: "x", Title: "X", Hearts: true, Format: &NumberFormat{}})
	check(101, packet{2, 1, 'x'}, DisplayObjective{2, "x"})
	check(113, packet{1, 'a', 1, 'x', 3, 0, 1, 2, 8, 0, 1, 'X'}, Score{Owner: "a", Objective: "x", Value: 3, Format: &NumberFormat{2, "X"}})
	check(81, packet{1, 'a', 0}, Score{Owner: "a", Reset: true})
	check(112, packet{1, 'x', 0, 8, 0, 0, 8, 0, 0, 8, 0, 0, 0, 1, 1, 5, 0, 1, 1, 'a'}, Team{Name: "x", Title: "", Prefix: "", Suffix: "", Collision: 1, Color: 5, Players: []string{"a"}})
	check(53, packet{1, 2, 1, 1, 1, 1, 2, 255, 1, 0, 2, 1, 4, 5, 2, 6, 7}, MapData{ID: 1, Scale: 2, Locked: true, Icons: []MapIcon{{Type: 1, X: 2, Y: -1, Rotation: 1}}, X: 4, Y: 5, Width: 2, Height: 1, Colors: []byte{6, 7}})
}

func TestCommands(t *testing.T) {
	s, out := testSession()
	low, high := float64(-1), float64(42)
	tree := Commands{Nodes: []CommandNode{
		{Children: []int32{1}, Redirect: -1},
		{Kind: 2, Children: []int32{}, Executable: true, Redirect: -1, Name: "x", Parser: "minecraft:integer", Min: &low, Max: &high, Flags: 3, Suggestions: "minecraft:literal", Literals: []string{"a"}},
	}}
	expectPacket(t, s, 17, packet{2, 0, 1, 1, 22, 0, 1, 'x', 24, 3, 255, 255, 255, 255, 0, 0, 0, 42, 4, 1, 1, 'a', 0}, tree)
	expectPacket(t, s, 16, packet{1, 1, 1, 1, 1, 'a', 1, 8, 0, 1, 'b'}, CommandSuggestions{1, 1, 1, []Suggestion{{"a", "b"}}})
	requireOK(t, s.CommandSuggestion(1, "/a"))
	checkWrites(t, out, packet{15, 1, 2, '/', 'a'})
}

func TestAdvancements(t *testing.T) {
	s, out := testSession()
	expectPacket(t, s, 4, packet{1, 1, 2, 3}, Statistics{[]Stat{{1, 2, 3}}})
	expectPacket(t, s, 88, packet{1, 1, 'x'}, AdvancementTab{"x"})
	p := packet{1, 1, 1, 'x', 0, 1, 8, 0, 1, 'A', 8, 0, 1, 'B', 2, 1, 0, 0, 0, 0, 0, 0, 2, 1, 1, 1, 'c', 0}
	p = append(p, make(packet, 8)...)
	p = append(p, 0, 1, 1, 'x', 1, 1, 'c', 1)
	p.long(9)
	p = append(p, 1)
	requireOK(t, s.handle(134, &reader{b: p}))
	got := (<-s.events).(Advancements)
	a := got.Added[0]
	if !got.Show || !got.Reset || a.Display.Icon.ID != 2 || a.Display.Icon.Count != 1 || a.Display.Title != "A" || !a.Display.ShowToast || a.Requirements[0][0] != "c" || *got.Progress["x"]["c"] != 9 {
		t.Fatal(got)
	}
	requireOK(t, s.RequestStatistics())
	requireOK(t, s.AdvancementTab("x"))
	requireOK(t, s.AdvancementTab(""))
	checkWrites(t, out, packet{12, 1}, packet{51, 0, 1, 'x'}, packet{51, 1})
}

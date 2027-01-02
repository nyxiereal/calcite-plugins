package session

import (
	"strings"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestAttackIndicator(t *testing.T) {
	for _, mode := range []int{0, 1, 2} {
		s := &session{ready: true}
		u := ui{forms: forms{session: s}, charge: attackIndicator{active: true, speed: 2, mode: mode, times: packet.SetTitle{RemainDuration: 30}}}
		var titles []*packet.SetTitle
		rules := bedrockRules{t: t}
		s.writePacket = func(pk packet.Packet) error {
			rules.check(pk)
			titles = append(titles, pk.(*packet.SetTitle))
			return nil
		}
		for range 12 {
			u.drawIndicator()
		}
		if u.charge.visible || u.charge.active {
			t.Fatal(mode)
		}
		switch mode {
		case 0:
			if len(titles) != 14 || titles[7].Text != "§8˙˙˙˙˙§7˙˙˙˙˙" || titles[13].RemainDuration != 30 {
				t.Fatal(titles)
			}
		case 1:
			if len(titles) != 11 || titles[0].ActionType != packet.TitleActionSetActionBar || titles[10].Text != " " {
				t.Fatal(titles)
			}
		case 2:
			if len(titles) != 0 {
				t.Fatal(titles)
			}
		}
	}
}

func TestServerTitlePriority(t *testing.T) {
	d := driveSession(t, new(java.Client))
	d.join()
	d.spawn()
	var titles []*packet.SetTitle
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		if v, ok := pk.(*packet.SetTitle); ok {
			titles = append(titles, v)
		}
		return nil
	}
	tickN := func(n int) {
		for range n {
			d.dispatch(tick{})
		}
	}
	expectQuiet := func() {
		t.Helper()
		if len(titles) > 0 {
			t.Fatalf("indicator interrupted server message with action %d %q", titles[0].ActionType, titles[0].Text)
		}
	}
	expectIndicator := func() {
		t.Helper()
		if len(titles) == 0 || titles[len(titles)-1].ActionType != packet.TitleActionSetSubtitle {
			t.Fatalf("indicator did not resume: %v", titles)
		}
		titles = nil
	}

	d.dispatch(heldChanged{})
	d.dispatch(java.Title{Action: "times", FadeIn: 5, Stay: 100, FadeOut: 10})
	d.dispatch(java.Title{Action: "title", Text: "Announcement"})
	d.dispatch(java.Title{Action: "subtitle", Text: "Read me"})
	if len(titles) != 3 || titles[1].Text != "Announcement" || titles[2].Text != "Read me" {
		t.Fatal(titles)
	}
	titles = nil
	tickN(55)
	d.inventory.player[36].stack = items.Stack{ID: 1, Count: 1}
	d.dispatch(heldChanged{})
	tickN(57)
	expectQuiet()
	d.dispatch(attackCharge{})
	tickN(3)
	expectQuiet()
	tickN(1)
	expectIndicator()
	if d.err != nil {
		t.Fatal(d.err)
	}

	// A server message arriving during a swing must be the last packet sent.
	d.dispatch(java.Chat{Overlay: true, Text: "First"})
	if len(titles) != 3 || titles[0].ActionType != packet.TitleActionClear || titles[1].RemainDuration != 100 || titles[2].Text != "First" {
		t.Fatal(titles)
	}
	titles = nil
	tickN(50)
	d.dispatch(java.Title{Action: "actionbar", Text: "Second"})
	if len(titles) != 1 || titles[0].Text != "Second" {
		t.Fatal(titles)
	}
	titles = nil
	tickN(55)
	d.dispatch(attackCharge{})
	tickN(5)
	expectQuiet()
	tickN(1)
	expectQuiet()
	d.dispatch(attackCharge{})
	tickN(1)
	expectIndicator()

	d.reset(false)
	if len(titles) != 2 || titles[0].ActionType != packet.TitleActionClear || titles[1].ActionType != packet.TitleActionSetDurations ||
		titles[1].FadeInDuration != 5 || titles[1].RemainDuration != 100 || titles[1].FadeOutDuration != 10 {
		t.Fatalf("world reset did not restore the server title times: %v", titles)
	}
}

func TestActionBarIndicatorAfterTitleReset(t *testing.T) {
	s := &session{ready: true}
	u := ui{forms: forms{session: s}, charge: attackIndicator{mode: 1, speed: 4, times: defaultTitleTimes()}}
	var titles []*packet.SetTitle
	rules := bedrockRules{t: t}
	s.writePacket = func(pk packet.Packet) error {
		rules.check(pk)
		titles = append(titles, pk.(*packet.SetTitle))
		return nil
	}
	u.serverTitle(java.Title{Action: "subtitle", Text: "Subtitle"})
	u.serverTitle(java.Title{Action: "times", FadeIn: -1, Stay: 100, FadeOut: -1})
	if u.charge.titleTicks != 130 {
		t.Fatal(u.charge.titleTicks)
	}
	u.serverTitle(java.Title{Action: "actionbar", Text: "Overlay"})
	u.serverTitle(java.Title{Action: "reset"})
	if u.charge.titleTicks != 0 || u.charge.titleDuration() != 100 {
		t.Fatal(u.charge)
	}
	titles = nil
	for range 58 {
		u.drawIndicator()
	}
	u.charge.active = true
	u.drawIndicator()
	u.drawIndicator()
	if len(titles) != 0 {
		t.Fatal("title reset interrupted the action bar")
	}
	u.drawIndicator()
	if len(titles) != 1 || titles[0].ActionType != packet.TitleActionSetActionBar || !strings.Contains(titles[0].Text, "˙") {
		t.Fatal(titles)
	}
}

func TestIndicatorSkipsUnchangedBar(t *testing.T) {
	s := &session{ready: true}
	u := ui{forms: forms{session: s}, charge: attackIndicator{active: true, speed: 1, mode: 1, lastBar: -1, times: defaultTitleTimes()}}
	var titles []*packet.SetTitle
	s.writePacket = func(pk packet.Packet) error {
		titles = append(titles, pk.(*packet.SetTitle))
		return nil
	}
	for range 22 {
		u.drawIndicator()
	}
	// 20 ticks at speed 1 yields 10 distinct bars (0..9) + 1 final clear = 11 packets instead of 21.
	if len(titles) != 11 {
		t.Fatalf("expected 11 packets (10 bars + clear), got %d", len(titles))
	}
}

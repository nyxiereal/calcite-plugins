package session

import (
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type attackIndicator struct {
	mode            int
	speed           float32
	held            int32
	age             int
	active, visible bool
	times           packet.SetTitle
}

func (u *ui) installIndicator() {
	reset := func(worldReset) {
		u.charge = attackIndicator{mode: u.charge.mode, speed: 4, held: -1, times: packet.SetTitle{ActionType: packet.TitleActionSetDurations, FadeInDuration: 10, RemainDuration: 70, FadeOutDuration: 20}}
	}
	reset(worldReset{})
	on(u.session, reset)
	on(u.session, func(v attackSpeed) { u.charge.speed = float32(v) })
	on(u.session, func(attackCharge) { u.charge.active = true; u.charge.age = 0 })
	on(u.session, func(heldChanged) {
		id := u.held(false).ID
		if u.charge.held >= 0 && id != u.charge.held {
			u.dispatch(attackCharge{})
		}
		u.charge.held = id
	})
	on(u.session, func(tick) { u.drawIndicator() })
	on(u.session, func(e java.Title) {
		// A server title always takes priority, including during a swing.
		u.clearIndicator()
		switch e.Action {
		case "times":
			u.charge.times = *u.titlePacket(e)
		case "reset":
			u.charge.times = packet.SetTitle{ActionType: packet.TitleActionSetDurations, FadeInDuration: 10, RemainDuration: 70, FadeOutDuration: 20}
		}
	})
}

func (u *ui) clearIndicator() {
	c := &u.charge
	c.active = false
	if !c.visible {
		return
	}
	c.visible = false
	if c.mode == 1 {
		u.send(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: " "})
	} else {
		times := c.times
		u.send(&packet.SetTitle{ActionType: packet.TitleActionClear, Text: " "}, &times)
	}
}

func (u *ui) drawIndicator() {
	c := &u.charge
	if !c.active {
		return
	}
	charge := float32(c.age) * c.speed / 20
	if !u.ready || u.dead || u.joined.GameMode == 3 || c.mode == 2 || c.speed <= 0 || c.speed > 20 || charge >= 1 {
		u.clearIndicator()
		return
	}
	c.age++
	n := int(charge * 10)
	t := &packet.SetTitle{ActionType: packet.TitleActionSetSubtitle, Text: "§8" + strings.Repeat("˙", n) + "§7" + strings.Repeat("˙", 10-n)}
	if c.mode == 1 {
		t.ActionType = packet.TitleActionSetActionBar
	} else if !c.visible {
		u.send(&packet.SetTitle{ActionType: packet.TitleActionSetDurations, RemainDuration: 1000}, &packet.SetTitle{ActionType: packet.TitleActionSetTitle, Text: " "})
	}
	c.visible = true
	u.send(t)
}

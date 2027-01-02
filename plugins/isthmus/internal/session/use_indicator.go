package session

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

var indicatorBars = func() [11]string {
	var bars [11]string
	for n := range bars {
		bars[n] = "§8" + strings.Repeat("˙", n) + "§7" + strings.Repeat("˙", 10-n)
	}
	return bars
}()

type attackIndicator struct {
	mode                       int
	speed                      float32
	held                       int32
	age                        int
	lastBar                    int
	active, visible            bool
	times                      packet.SetTitle
	titleTicks, actionBarTicks int64
}

func (u *ui) installIndicator() {
	reset := func(worldReset) {
		u.hideIndicator()
		u.charge = attackIndicator{mode: u.charge.mode, speed: 4, held: -1, lastBar: -1, times: defaultTitleTimes()}
	}
	reset(worldReset{})
	on(u.session, reset)
	on(u.session, func(v attackSpeed) { u.charge.speed = float32(v) })
	on(u.session, func(attackCharge) { u.charge.active = true; u.charge.age = 0; u.charge.lastBar = -1 })
	on(u.session, func(heldChanged) {
		id := u.held(false).ID
		if u.charge.held >= 0 && id != u.charge.held {
			u.dispatch(attackCharge{})
		}
		u.charge.held = id
	})
	on(u.session, func(tick) { u.drawIndicator() })
	on(u.session, u.serverTitle)
}

func (u *ui) clearIndicator() {
	u.charge.active = false
	u.hideIndicator()
}

func (u *ui) hideIndicator() {
	c := &u.charge
	c.lastBar = -1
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
	hidden := c.titleTicks > 0 || c.actionBarTicks > 0
	if hidden {
		c.titleTicks = max(0, c.titleTicks-1)
		c.actionBarTicks = max(0, c.actionBarTicks-1)
		c.lastBar = -1
	}
	if !c.active {
		return
	}
	charge := float32(c.age) * c.speed / 20
	if !u.ready || u.dead || u.joined.GameMode == 3 || c.mode == 2 || c.speed <= 0 || c.speed > 20 || charge >= 1 {
		u.clearIndicator()
		return
	}
	// A swing still charges behind a message. Never replay a completed charge.
	c.age++
	if hidden || u.backlogged() {
		return
	}
	n := int(charge * 10)
	if c.visible && n == c.lastBar {
		return
	}
	t := &packet.SetTitle{ActionType: packet.TitleActionSetSubtitle, Text: indicatorBars[n]}
	if c.mode == 1 {
		t.ActionType = packet.TitleActionSetActionBar
	} else if !c.visible {
		u.send(&packet.SetTitle{ActionType: packet.TitleActionSetDurations, RemainDuration: 1000}, &packet.SetTitle{ActionType: packet.TitleActionSetTitle, Text: " "})
	}
	c.visible = true
	c.lastBar = n
	u.send(t)
}

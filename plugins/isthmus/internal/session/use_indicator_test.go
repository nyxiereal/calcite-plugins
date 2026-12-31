package session

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"testing"
)

func TestAttackIndicator(t *testing.T) {
	for _, mode := range []int{0, 1, 2} {
		s := &session{ready: true}
		u := ui{forms: forms{session: s}, charge: attackIndicator{active: true, speed: 2, mode: mode, times: packet.SetTitle{RemainDuration: 30}}}
		var titles []*packet.SetTitle
		s.writePacket = func(pk packet.Packet) error { titles = append(titles, pk.(*packet.SetTitle)); return nil }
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

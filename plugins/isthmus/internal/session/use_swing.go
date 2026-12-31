package session

import (
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/entity"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

type attackSpeed float32
type attackCharge struct{}
type armSwing struct{ animate, miss, touch bool }
type swingQueue struct {
	pending             bool
	ignoreAnimate, next uint64
}

func piercingWeapon(s items.Stack) bool {
	for _, c := range s.Added {
		if items.ComponentName(c.Type) == "minecraft:piercing_weapon" {
			return true
		}
	}
	for _, id := range s.Removed {
		if items.ComponentName(id) == "minecraft:piercing_weapon" {
			return false
		}
	}
	return strings.HasSuffix(items.JavaName(s.ID), "_spear")
}

// Windows can send Animate first. Touch repeats it up to two ticks after a miss.
func (q *swingQueue) accept(now uint64, e armSwing) bool {
	if e.animate {
		q.pending = now >= q.ignoreAnimate
		return false
	}
	q.pending = false
	q.ignoreAnimate = now + 3
	if now < q.next {
		return false
	}
	q.next = now + 1
	return true
}

func (a *blockActions) swing(e armSwing) {
	if !a.swings.accept(a.clock, e) || a.dead || a.joined.GameMode == 3 {
		return
	}
	if a.using.shield {
		a.release(java.ReleaseUse)
	}
	duration := 6 + 2*int(a.effects[1].level)
	if haste := max(a.effects[0].level, a.effects[2].level); haste > 0 {
		duration = max(1, 6-int(haste))
	}
	a.shieldReady = max(a.shieldReady, a.clock+uint64(duration))
	a.forward(a.java.Swing())
	if e.miss && e.touch {
		a.send(entity.Swing(self, false))
	}
	a.dispatch(attackCharge{})
}

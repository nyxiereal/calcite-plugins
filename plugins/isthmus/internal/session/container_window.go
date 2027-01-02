package session

import (
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type inventoryOpening struct{}
type inventoryClosed struct{}

// A form sent before Bedrock confirms the close is rejected as busy.
func (i *inventory) closeForForm() bool {
	if i == nil || !i.ready {
		return false
	}
	if i.menu.id != 0 || i.menu.opened {
		i.forward(i.java.ContainerClose(i.menu.id))
		i.closeMenu(true)
	}
	return i.closing != nil
}

func (i *inventory) blocked() bool {
	return i.closing != nil || i.menu.id != 0 && !i.menu.opened
}

// A click sent before the client saw a window open arrives when Java already shows it. Java would answer
// by closing that window and opening it again. The time limit keeps clicks working if a window got lost.
const windowSettle = 2 * time.Second

func (i *inventory) settling() bool {
	return (i.menu.opened || i.blocked()) && time.Since(i.changed) < windowSettle
}

func (i *inventory) clientClose(e *packet.ContainerClose) {
	i.send(e)
	m := i.menu
	if old := i.closing; old != nil {
		if e.WindowID != old.WindowID && e.WindowID != 255 {
			return
		}
		i.closing = nil
		if m.id != 0 {
			i.showMenu()
		} else {
			i.dispatch(inventoryClosed{})
		}
		return
	}
	if e.WindowID == 255 {
		if !m.opened {
			return
		}
		if m != &i.own && m.layout.ContainerType != p.ContainerTypeTrade && m.retries < 7 {
			m.opened = false
			m.retries++
			m.retryAt = time.Now().Add(150 * time.Millisecond)
			return
		}
	} else if e.WindowID != m.window || e.ServerSide {
		return
	}
	i.forward(i.java.ContainerClose(m.id))
	i.closeMenu(false)
	i.dispatch(inventoryClosed{})
}

func (i *inventory) waitForBlock() {
	i.latency--
	i.menu.ping = i.latency * 1000000
	i.menu.retryAt = time.Now().Add(3 * time.Second)
	i.send(&packet.NetworkStackLatency{Timestamp: i.menu.ping, NeedsResponse: true})
}

func (i *inventory) windowTick(tick) {
	m := i.menu
	if !m.retryAt.IsZero() && !time.Now().Before(m.retryAt) {
		if m.ping != 0 {
			// A client that ignores latency probes must still be able to open its inventory.
			i.forward(i.java.ContainerClose(m.id))
			i.closeMenu(false)
			i.dispatch(inventoryClosed{})
			return
		}
		i.waitForBlock()
	}
}

func (i *inventory) windowReply(e *packet.NetworkStackLatency) {
	m := i.menu
	// Bedrock builds differ on whether the reply uses milliseconds or nanoseconds, and 1.26.71 echoes
	// NeedsResponse too.
	if m.ping == 0 || (e.Timestamp != m.ping && e.Timestamp != m.ping/1000000 && e.Timestamp != m.ping*1000000) {
		return
	}
	m.ping = 0
	m.retryAt = time.Time{}
	i.displayMenu()
}

func (i *inventory) displayMenu() {
	m := i.menu
	i.dispatch(inventoryOpening{})
	m.opened = true
	i.changed = time.Now()
	switch m.layout.ContainerType {
	case p.ContainerTypeTrade:
		if m.offers != nil {
			i.offers(*m.offers)
			m.offers = nil
		}
	case p.ContainerTypeHorse:
		i.mountEquip()
		i.send(&packet.ContainerOpen{WindowID: m.window, ContainerType: m.layout.ContainerType, ContainerEntityUniqueID: m.entity})
	case 255:
		i.send(&packet.ContainerOpen{ContainerType: 255, ContainerEntityUniqueID: self})
	default:
		if m.layout.ContainerType == p.ContainerTypeLectern {
			i.lectern()
		}
		i.send(&packet.ContainerOpen{WindowID: m.window, ContainerType: m.layout.ContainerType, ContainerPosition: m.holder, ContainerEntityUniqueID: -1})
	}
	if m.content || m == &i.own {
		i.sync()
	}
	for slot, value := range m.data {
		if m.properties&(1<<slot) != 0 {
			i.property(java.ContainerData{ContainerID: m.id, Slot: int16(slot), Value: value})
		}
	}
}

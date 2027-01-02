package session

import (
	"reflect"
	"testing"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func windowTest(t *testing.T) (*inventory, *[]packet.Packet) {
	t.Helper()
	i := testInventory()
	i.ready = true
	i.java = &java.Client{}
	i.handlers = make(map[reflect.Type][]func(any))
	var sent []packet.Packet
	rules := bedrockRules{t: t}
	rules.check(i.ctx.CreativeContent())
	i.writePacket = func(pk packet.Packet) error { rules.check(pk); sent = append(sent, pk); return nil }
	i.containers()
	i.listen()
	return i, &sent
}

func TestWindowConfirmation(t *testing.T) {
	i, sent := windowTest(t)
	horse, _ := items.Horse(0, -1)
	i.openMenu(horse, 1, "", 100)
	old := i.menu.window
	*sent = nil
	i.openMenu(horse, 2, "", 101)
	i.dispatch(java.ContainerContent{ContainerID: 2, Items: make([]items.Stack, horse.Len())})
	if len(*sent) != 1 || !(*sent)[0].(*packet.ContainerClose).ServerSide || !i.blocked() {
		t.Fatal(*sent)
	}
	i.clientClose(&packet.ContainerClose{WindowID: 89})
	if !i.blocked() {
		t.Fatal("unrelated acknowledgement opened pending window")
	}
	i.clientClose(&packet.ContainerClose{WindowID: old, ServerSide: true})
	if i.blocked() || len(*sent) < 6 || (*sent)[4].(*packet.ContainerOpen).WindowID != i.menu.window {
		t.Fatal(*sent)
	}
	closed := 0
	on(i.session, func(inventoryClosed) { closed++ })
	if !i.closeForForm() || closed != 0 {
		t.Fatal("form opened without confirmation")
	}
	i.clientClose(&packet.ContainerClose{WindowID: 2})
	if closed != 1 || i.closeForForm() {
		t.Fatal("form still blocked")
	}
}

func TestClose255(t *testing.T) {
	i, sent := windowTest(t)
	i.menu = &inventoryMenu{id: 2, window: 1, opened: true, layout: items.Layout{ContainerType: p.ContainerTypeTrade}}
	reject := &packet.ContainerClose{WindowID: 255}
	i.clientClose(reject)
	if i.menu != &i.own || len(*sent) != 1 || (*sent)[0] != reject {
		t.Fatal("trade was not closed and confirmed")
	}
	l, _ := items.Menu(2)
	m := i.makeMenu(l, 3)
	m.opened, m.window = true, 2
	i.menu = &m
	for range 7 {
		i.clientClose(reject)
		if m.opened || m.retryAt.IsZero() {
			t.Fatal("no retry")
		}
		m.retryAt = time.Now()
		i.windowTick(tick{})
		if m.ping == 0 || m.opened {
			t.Fatal("no latency wait")
		}
		i.windowReply(&packet.NetworkStackLatency{Timestamp: m.ping - 123})
		if m.opened {
			t.Fatal("stale reply")
		}
		i.windowReply(&packet.NetworkStackLatency{Timestamp: m.ping, NeedsResponse: true})
		if !m.opened {
			t.Fatal("no open after reply")
		}
	}
	i.clientClose(reject)
	if i.menu != &i.own || i.blocked() {
		t.Fatal("still blocked after seven retries")
	}
}

func TestReadingLectern(t *testing.T) {
	i, _ := windowTest(t)
	i.menu = &inventoryMenu{opened: true, holder: p.BlockPos{1, 1, 1}, layout: items.Layout{ContainerType: p.ContainerTypeLectern}}
	c := []model.BlockChange{{State: 1}, {Pos: javaPos(i.menu.holder), State: 2}, {State: 3}}
	if got := i.visibleChanges(c); len(got) != 2 || got[1].State != 3 || c[1].State != 2 {
		t.Fatal(got)
	}
	i.closeMenu(false)
	if len(i.visibleChanges(c)) != 3 {
		t.Fatal("lectern still hidden")
	}
}

func TestClosedSlots(t *testing.T) {
	i, sent := windowTest(t)
	l, _ := items.Menu(2)
	m := i.makeMenu(l, 4)
	i.menu = &m
	i.closeMenu(false)
	items := make([]items.Stack, l.Len())
	items[0], items[54] = testStack("diamond", 1), testStack("oak_planks", 12)
	i.dispatch(java.ContainerContent{ContainerID: 4, Items: items, Carried: items[0]})
	if len(*sent) != 1 || i.player[36].stack.Count != 12 || i.cursor.stack.Count != 0 {
		t.Fatal("did not isolate player inventory")
	}
	i.dispatch(java.ContainerSlot{ContainerID: 4, Slot: 54, Stack: items[0]})
	if len(*sent) != 2 || i.player[36].stack.Count != 1 {
		t.Fatal("missed late slot update")
	}
}

func TestOwnInventoryClose255(t *testing.T) {
	i, sent := windowTest(t)
	i.displayMenu()
	*sent = nil
	close := &packet.ContainerClose{WindowID: 255, ContainerType: 255}
	i.clientClose(close)
	if i.own.opened || !i.own.retryAt.IsZero() || len(*sent) != 1 || (*sent)[0] != close {
		t.Fatal("player inventory close became an open retry")
	}
}

func TestWindowProbeTimeout(t *testing.T) {
	i, sent := windowTest(t)
	layout, _ := items.Menu(2)
	m := i.makeMenu(layout, 3)
	i.menu = &m
	i.waitForBlock()
	if m.retryAt.IsZero() || !i.blocked() {
		t.Fatal("missing probe deadline")
	}
	m.retryAt = time.Now()
	i.windowTick(tick{})
	i.windowReply(&packet.NetworkStackLatency{Timestamp: m.ping, NeedsResponse: true})
	if i.blocked() || i.menu != &i.own || i.menu.opened || len(*sent) != 1 {
		t.Fatal("late probe reopened an abandoned screen")
	}
}

func TestSettling(t *testing.T) {
	i, _ := windowTest(t)
	horse, _ := items.Horse(0, -1)
	if i.settling() {
		t.Fatal("clicks ignored without a window")
	}
	i.openMenu(horse, 1, "", 100)
	if !i.menu.opened || !i.settling() {
		t.Fatal("a late click can reopen the window")
	}
	i.changed = time.Now().Add(-windowSettle)
	if i.settling() {
		t.Fatal("a lost window blocks clicks for good")
	}
	i.closeMenu(true)
	if !i.settling() {
		t.Fatal("a late click can open a window the client is still closing")
	}
	i.clientClose(&packet.ContainerClose{WindowID: i.closing.WindowID})
	if i.settling() {
		t.Fatal("the first click after a close is lost")
	}
}

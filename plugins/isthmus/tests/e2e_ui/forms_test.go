//go:build linux

package ui

import (
	"testing"

	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestFormsAndContainers(t *testing.T) {
	b := start(t, false, nil)
	b.until("commands", func(pk packet.Packet) bool { _, ok := pk.(*packet.AvailableCommands); return ok })
	b.command("tp @a 12.5 -60 0.5 0 0")
	b.until("teleport", func(pk packet.Packet) bool { v, ok := pk.(*packet.MovePlayer); return ok && v.Position[0] == 12.5 })
	pos := p.BlockPos{12, -60, 2}
	b.command("setblock 12 -60 2 chest")
	b.until("chest", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.UpdateBlock)
		return ok && v.Position == pos && v.Layer == 0
	})
	open := func() {
		b.send(&packet.InventoryTransaction{TransactionData: &p.UseItemTransactionData{ActionType: p.UseItemActionClickBlock, BlockPosition: pos, BlockFace: 2, ClickedPosition: [3]float32{.5, .5, 0}}})
	}
	open()
	var window byte
	b.until("open chest", func(pk packet.Packet) bool {
		v, ok := pk.(*packet.ContainerOpen)
		if ok {
			window = v.WindowID
		}
		return ok
	})
	b.client("/isthmus settings")
	b.until("close chest before settings", func(pk packet.Packet) bool {
		if _, ok := pk.(*packet.ModalFormRequest); ok {
			t.Fatal("form opened before inventory close")
		}
		v, ok := pk.(*packet.ContainerClose)
		return ok && v.WindowID == window && v.ServerSide
	})
	b.command(`title @a actionbar "Closing"`)
	b.until("waiting for client close", func(pk packet.Packet) bool {
		if _, ok := pk.(*packet.ModalFormRequest); ok {
			t.Fatal("form opened before the close acknowledgement")
		}
		v, ok := pk.(*packet.SetTitle)
		return ok && v.Text == "Closing"
	})
	b.send(&packet.ContainerClose{WindowID: window, ContainerType: p.ContainerTypeContainer})
	id := b.form("Isthmus settings")
	b.send(&packet.ModalFormResponse{FormID: id, CancelReason: p.Option(uint8(packet.ModalFormCancelReasonUserBusy))})
	if b.form("Isthmus settings") == id {
		t.Fatal("busy form reused its ID")
	}
	open()
	closed := false
	b.until("closed form before reopening chest", func(pk packet.Packet) bool {
		switch pk.(type) {
		case *packet.ClientBoundCloseForm:
			closed = true
		case *packet.ContainerOpen:
			if !closed {
				t.Fatal("active form overlapped the chest")
			}
			return true
		}
		return false
	})
}

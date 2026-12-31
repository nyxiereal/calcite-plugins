package session

import (
	"bytes"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestMatchedForms(t *testing.T) {
	for _, test := range []struct {
		id      uint32
		data    string
		expired bool
		want    int
	}{{4, "0", false, 0}, {3, "1", false, 1}, {3, "null", false, 0}, {3, "false", true, 0}, {3, "[]x", false, 0}, {3, string(make([]byte, 16385)), false, 0}} {
		calls := 0
		until := time.Now().Add(time.Minute)
		if test.expired {
			until = time.Time{}
		}
		f := forms{active: pendingForm{id: 3, until: until, submit: func(any) { calls++ }}}
		p := &packet.ModalFormResponse{FormID: test.id, ResponseData: protocol.Option([]byte(test.data))}
		f.response(p)
		f.response(p)
		if calls != test.want {
			t.Fatal(test.id, calls)
		}
	}
	for _, v := range []any{-1., 0.1, 2.0, "0", nil} {
		if _, ok := formIndex(v, 2); ok {
			t.Fatal(v)
		}
	}
}

func TestBusyForm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ids []uint32
		s := &session{ctx: t.Context(), handlers: make(map[reflect.Type][]func(any)), results: make(chan any, 1)}
		rules := bedrockRules{t: t}
		s.writePacket = func(pk packet.Packet) error {
			rules.check(pk)
			ids = append(ids, pk.(*packet.ModalFormRequest).FormID)
			return nil
		}
		f := forms{session: s}
		f.listen()
		calls, cancels := 0, 0
		show := func() { f.modal("Ready?", "", "Yes", "No", func(bool) { calls++ }, func() { cancels++ }) }
		busy := func() {
			s.dispatch(&packet.ModalFormResponse{FormID: f.active.id, CancelReason: protocol.Option(uint8(packet.ModalFormCancelReasonUserBusy))})
		}
		answer := func(id uint32) {
			s.dispatch(&packet.ModalFormResponse{FormID: id, ResponseData: protocol.Option([]byte("true"))})
		}
		show()
		busy()
		answer(ids[0])
		s.dispatch(<-s.results)
		if len(ids) != 2 || ids[0] == ids[1] || calls+cancels != 0 {
			t.Fatal(ids, calls, cancels)
		}
		answer(ids[0])
		answer(ids[1])
		if calls != 1 || cancels != 0 {
			t.Fatal(calls, cancels)
		}
		show()
		busy()
		f.close()
		s.dispatch(<-s.results)
		if len(ids) != 3 {
			t.Fatal("closed form came back")
		}
		show()
		for range 7 {
			busy()
			s.dispatch(<-s.results)
		}
		busy()
		if cancels != 1 || f.active.id != 0 || f.waiting.id != 0 {
			t.Fatal("unbounded retry")
		}
	})
}

func TestOneFormAfterInventoryClose(t *testing.T) {
	var packets []packet.Packet
	rules := bedrockRules{t: t}
	s := &session{ready: true, handlers: make(map[reflect.Type][]func(any)), writePacket: func(pk packet.Packet) error { rules.check(pk); packets = append(packets, pk); return nil }}
	i := &inventory{session: s, closing: &packet.ContainerClose{WindowID: 1, ServerSide: true}}
	s.inventory = i
	i.menu = &i.own
	f := forms{session: s}
	f.listen()
	f.modal("First", "", "Yes", "No", nil, nil)
	f.modal("Last", "", "Yes", "No", nil, nil)
	if len(packets) != 0 {
		t.Fatal("sent a form during inventory close")
	}
	i.closing = nil
	s.dispatch(inventoryClosed{})
	s.dispatch(inventoryClosed{})
	if len(packets) != 1 || !bytes.Contains(packets[0].(*packet.ModalFormRequest).FormData, []byte("Last")) {
		t.Fatal(packets)
	}
	s.dispatch(inventoryOpening{})
	if len(packets) != 2 || f.active.id != 0 {
		t.Fatal("form stayed open")
	}
	if _, ok := packets[1].(*packet.ClientBoundCloseForm); !ok {
		t.Fatal(packets[1])
	}
}

package java

import (
	"reflect"
	"strings"
	"testing"
)

func TestDialogs(t *testing.T) {
	s, out := testSession()
	expectPacket(t, s, 25, packet{1, 'x', 4}, CustomPayload{Channel: "x", Data: []byte{4}})
	expectPacket(t, s, 141, packet{1, 1, 3, 1, 'X'}, ServerLinks{Links: []ServerLink{{Kind: 3, URL: "X"}}})
	expectPacket(t, s, 144, packet{0, 8, 0, 1, 'X'}, Dialog{ID: -1, Data: "X"})
	expectPacket(t, s, 143, nil, Dialog{ID: -1, Clear: true})
	requireOK(t, s.CustomClick("a", map[string]any{"x": true}))
	requireOK(t, s.startConfig())
	checkWrites(t, out, packet{68, 1, 'a', 7, 10, 1, 0, 1, 'x', 1, 0}, packet{16}, packet{0})
	expectPacket(t, s, 1, packet{1, 'x', 5}, CustomPayload{Config: true, Channel: "x", Data: []byte{5}})
	expectPacket(t, s, 17, packet{1, 0, 8, 0, 1, 'a', 1, 'b'}, ServerLinks{Config: true, Links: []ServerLink{{Kind: -1, Name: "a", URL: "b"}}})
	expectPacket(t, s, 20, packet{1, 'x'}, CodeOfConduct{Config: true, Text: "x"})
	requireOK(t, s.AcceptCodeOfConduct())
	var registry packet
	registry.str("minecraft:dialog")
	registry = append(registry, 1, 1, 'x', 1, 8, 0, 1, 'a')
	requireOK(t, s.handle(7, &reader{b: registry}))
	expectPacket(t, s, 19, packet{1}, Dialog{Config: true, ID: 0, Data: "a"})
	expectPacket(t, s, 18, nil, Dialog{ID: -1, Clear: true, Config: true})
	requireOK(t, s.CustomClick("x", nil))
	requireOK(t, s.handle(3, &reader{}))
	checkWrites(t, out, packet{9}, packet{8, 1, 'x', 1, 0}, packet{3})
	if s.AcceptCodeOfConduct() == nil {
		t.Fatal("accepted after configuration")
	}
}

func TestClickTag(t *testing.T) {
	tag := clickTag{budget: 32768}
	v := map[string]any{"a": int32(3), "b": float32(2), "c": []any{"\x00", "\U0001F600"}}
	if !tag.write(v, 0) {
		t.Fatal("could not write tag")
	}
	r := reader{b: tag.packet}
	if got := r.nbt(true); !reflect.DeepEqual(got, v) {
		t.Fatal(got)
	}
	requireOK(t, r.done())
	cycle := map[string]any{}
	cycle["self"] = cycle
	for _, bad := range []any{cycle, strings.Repeat("x", 20000), []any{"a", 1}} {
		tag = clickTag{budget: 32768}
		if tag.write(bad, 0) {
			t.Fatal("accepted invalid click payload")
		}
	}
}

func FuzzClick(f *testing.F) {
	f.Add([]byte{10, 8, 0, 1, 'a', 0, 1, 'b', 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		r := reader{b: b}
		v := r.nbt(true)
		if r.done() != nil {
			return
		}
		tag := clickTag{budget: 32768}
		if !tag.write(v, 0) {
			return
		}
		other := reader{b: tag.packet}
		other.nbt(true)
		requireOK(t, other.done())
	})
}

func TestCustomPayload(t *testing.T) {
	s, out := testSession()
	requireOK(t, s.CustomPayload("a:b", []byte{1, 2}))
	checkWrites(t, out, packet{22, 3, 'a', ':', 'b', 1, 2})
	if s.CustomPayload("a:b", make([]byte, 32768)) == nil {
		t.Fatal("oversized plugin payload")
	}
}

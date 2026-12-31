package items

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestRegistries(t *testing.T) {
	if len(Registry()) != 2109 || len(table.Items) != 1686 || len(table.Components) != 123 {
		t.Fatal("wrong registry size")
	}
	c := Context{}
	for i, m := range table.Items {
		id, ok := JavaID(m.Name)
		if !ok || int(id) != i {
			t.Fatal(m.Name)
		}
		s := Stack{ID: id, Count: m.Max}
		if i == 0 {
			s.Count = 0
		}
		data, err := Encode(s)
		if err != nil {
			t.Fatal(m.Name, err)
		}
		decoded, n, err := Decode(append(data, 0xff))
		if err != nil || n != len(data) || !reflect.DeepEqual(decoded, s) {
			t.Fatal(m.Name, decoded, n, err)
		}
		item, err := c.Bedrock(s, 1)
		if err != nil || i != 0 && item.Stack.NetworkID == 0 {
			t.Fatal(m.Name, err)
		}
		if _, ok = c.Resolve(s, 1, item); !ok {
			t.Fatal(m.Name)
		}
	}
}
func TestPatch(t *testing.T) {
	data := []byte{1, 1, 2, 1, 3, 200, 1, 4, 11}
	s, n, err := Decode(data)
	if err != nil || n != len(data) {
		t.Fatal(n, err)
	}
	data[5] = 0
	out, err := Encode(s)
	if err != nil || !bytes.Equal(out, []byte{1, 1, 2, 1, 3, 200, 1, 4, 11}) {
		t.Fatal(out, err)
	}
	out, err = EncodeDelimited(s)
	if err != nil || !bytes.Equal(out, []byte{1, 1, 2, 1, 3, 2, 200, 1, 4, 0, 11}) {
		t.Fatal(out, err)
	}
	c := Context{}
	item, err := c.Bedrock(s, 2)
	if err != nil || item.Stack.NBTData["Damage"] != int32(200) {
		t.Fatal(item, err)
	}
	item.Stack.NBTData["Damage"] = int32(0)
	got, ok := c.Resolve(s, 2, item)
	if !ok || !reflect.DeepEqual(got, s) {
		t.Fatal("client changed server data")
	}
	item.Stack.Count++
	if _, ok := c.Resolve(s, 2, item); ok {
		t.Fatal("forged count")
	}
	if _, ok := c.Resolve(s, 2, protocol.ItemInstance{}); ok {
		t.Fatal("stale ID")
	}
}
func TestInvalid(t *testing.T) {
	for _, b := range [][]byte{{}, {1}, {1, 0, 0, 0}, {1, 1, 1, 0, 123}, {1, 1, 2, 0, 4, 4}, {1, 1, 1, 0, 6, 9, 10, 127, 255, 255, 255}, {255, 255, 255, 255, 16}} {
		if _, _, err := Decode(b); err == nil {
			t.Fatal(b)
		}
	}
}

func TestFullBookShulker(t *testing.T) {
	box, _ := JavaID("minecraft:shulker_box")
	book, _ := JavaID("minecraft:writable_book")
	page := appendVar(nil, 1000)
	page = append(page, bytes.Repeat([]byte{'a'}, 1000)...)
	page = append(page, 0)
	slot := appendVar([]byte{1}, book)
	slot = append(slot, 1, 1, 0, 57, 100)
	slot = append(slot, bytes.Repeat(page, 100)...)
	raw := appendVar([]byte{1}, box)
	raw = append(raw, 1, 0, 78, 27)
	raw = append(raw, bytes.Repeat(slot, 27)...)
	s, n, err := Decode(append(raw, 0xff))
	if err != nil || n != len(raw) || !s.PreviewOnly() {
		t.Fatal(n, err)
	}
	ctx := Context{}
	v, err := ctx.Bedrock(s, 9)
	if err != nil || v.StackNetworkID != 9 || !reflect.DeepEqual(v.Stack, ctx.base(s)) {
		t.Fatal("expected a plain shulker", err)
	}
	if _, err := ctx.Hash(s); err != ErrNoHash {
		t.Fatal("unexpected preview hash", err)
	}
	if _, err := EncodeDelimited(s); err == nil {
		t.Fatal("accepted oversized serverbound item")
	}
	b, err := Encode(s)
	if err != nil || !bytes.Equal(b, raw) {
		t.Fatal("lost Java components", err)
	}
	if _, _, err := Decode(raw[:len(raw)-1]); err == nil {
		t.Fatal("accepted truncated final page")
	}
}

func TestTemplateAndCost(t *testing.T) {
	for _, test := range []struct {
		decode func([]byte) (Stack, int, error)
		data   []byte
	}{
		{DecodeTemplate, []byte{2, 3, 1, 0, 4}},
		{DecodeCost, []byte{2, 3, 1, 4}},
	} {
		s, n, err := test.decode(append(test.data, 255))
		if err != nil || n != len(test.data) || s.ID != 2 || s.Count != 3 || len(s.Added) != 1 || s.Added[0].Type != 4 || s.PreviewOnly() {
			t.Fatal(s, n, err)
		}
		if _, _, err := test.decode([]byte{2, 0, 0, 0}); err == nil {
			t.Fatal("accepted zero count")
		}
	}
}

func TestRepairCost(t *testing.T) {
	for _, cost := range []byte{0, 7} {
		s, _, err := Decode([]byte{1, 1, 1, 0, 19, cost})
		if err != nil {
			t.Fatal(err)
		}
		v, err := (Context{}).Bedrock(s, 1)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		protocol.NewWriter(&buf, 0).ItemInstance(&v)
		var got protocol.ItemInstance
		protocol.NewReader(&buf, 0, true).ItemInstance(&got)
		value, ok := got.Stack.NBTData["RepairCost"]
		if ok != (cost != 0) || ok && value != int32(cost) {
			t.Fatalf("cost %d produced %v", cost, got.Stack.NBTData)
		}
	}
}

func TestStackSizeLimits(t *testing.T) {
	// custom_data compound with a byte array named x.
	const overhead = 10
	for _, test := range []struct {
		limit  int
		encode func(Stack) ([]byte, error)
		decode func([]byte) (Stack, int, error)
	}{
		{maxClientbound, Encode, Decode},
		{maxBytes, EncodeDelimited, DecodeDelimited},
	} {
		for _, extra := range []int{0, 1} {
			raw := []byte{1, 1, 1, 0, 0}
			if test.limit == maxBytes {
				// The payload length itself takes three bytes here.
				raw = appendVar(raw, int32(test.limit+extra-len(raw)-3))
			}
			start := len(raw)
			n := test.limit + extra - start - overhead
			raw = append(raw, 10, 7, 0, 1, 'x')
			raw = binary.BigEndian.AppendUint32(raw, uint32(n))
			raw = append(raw, make([]byte, n+1)...)
			_, consumed, err := test.decode(raw)
			if extra == 0 && (err != nil || consumed != test.limit) || extra != 0 && err == nil {
				t.Fatalf("decoded %d of %d bytes with limit %d: %v", consumed, len(raw), test.limit, err)
			}
			s := Stack{ID: 1, Count: 1, Added: []Component{{0, raw[start:]}}}
			got, err := test.encode(s)
			if extra == 0 && (err != nil || !bytes.Equal(raw, got)) || extra != 0 && err == nil {
				t.Fatalf("encoded %d bytes with limit %d: %v", len(got), test.limit, err)
			}
		}
	}
}

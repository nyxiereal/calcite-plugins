package session

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
)

func testStack(name string, count int32) items.Stack {
	id, ok := items.JavaID("minecraft:" + name)
	if !ok {
		panic(name)
	}
	return items.Stack{ID: id, Count: count}
}

// Replay raw Java buttons independently of the Bedrock request and plan.
func replay(t *testing.T, slots []items.Stack, k java.Click, lost map[int32]int32) {
	t.Helper()
	hand := &slots[len(slots)-1]
	dst := hand
	if k.Slot != outside {
		dst = &slots[k.Slot]
	}
	switch {
	case k.Input == throw || k.Slot == outside:
		n := int32(1)
		if k.Input == throw && k.Button == 1 || k.Input == pickup && k.Button == 0 {
			n = dst.Count
		}
		if dst.Count == 0 || k.Input == throw && hand.Count != 0 {
			t.Fatal("invalid throw")
		}
		lost[dst.ID] += n
		dst.Count -= n
	case k.Input != pickup:
		t.Fatal(k)
	case hand.Count == 0:
		n := dst.Count
		if k.Button == 1 {
			n = (n + 1) / 2
		}
		hand.ID, hand.Count = dst.ID, n
		dst.Count -= n
	case dst.Count == 0 || dst.ID == hand.ID:
		n := min(hand.Count, hand.MaxCount()-dst.Count)
		if k.Button == 1 {
			n = min(n, 1)
		}
		dst.ID = hand.ID
		dst.Count += n
		hand.Count -= n
	default:
		*dst, *hand = *hand, *dst
	}
	if dst.Count == 0 {
		*dst = items.Stack{}
	}
	if hand.Count == 0 {
		*hand = items.Stack{}
	}
	if k.Carried.ID != hand.ID || k.Carried.Count != hand.Count {
		t.Fatalf("bad cursor for %+v, got %+v", k, hand)
	}
	for _, change := range k.Changed {
		got := slots[change.Slot]
		if change.Stack.ID != got.ID || change.Stack.Count != got.Count {
			t.Fatalf("bad slot for %+v, got %+v", k, got)
		}
	}
}

func TestInventorySequences(t *testing.T) {
	r := rand.New(rand.NewPCG(865, 125))
	layout := items.Player()
	ctx := items.Context{}
	var accepted [3]int
	for range 2000 {
		slots := make([]items.Stack, 47)
		total, lost := map[int32]int32{}, map[int32]int32{}
		for j := 9; j < 36; j++ {
			s := testStack([]string{"stone", "dirt", "oak_planks"}[r.IntN(3)], int32(1+r.IntN(64)))
			slots[j] = s
			total[s.ID] += s.Count
		}
		for range 24 {
			c := clickPlan{layout: layout, ctx: &ctx, slots: slices.Clone(slots)}
			a, b := 9+r.IntN(36), 9+r.IntN(36)
			switch r.IntN(4) {
			case 0:
				a = 46
			case 1:
				b = 46
			}
			n := int32(1 + r.IntN(max(1, int(slots[a].Count))))
			operation := r.IntN(3)
			var ok bool
			switch operation {
			case 0:
				ok = c.move(a, b, n)
			case 1:
				ok = c.swap(a, b)
			case 2:
				ok = c.drop(a, n)
			}
			if !ok {
				continue
			}
			accepted[operation]++
			for _, k := range c.clicks {
				replay(t, slots, k, lost)
			}
			if !slices.EqualFunc(slots, c.slots, equalStack) {
				t.Fatal("prediction differs from Java replay")
			}
			for id, want := range total {
				got := lost[id]
				for _, s := range slots {
					if s.ID == id {
						got += s.Count
					}
				}
				if got != want {
					t.Fatalf("%d: have %d, want %d", id, got, want)
				}
			}
		}
	}
	for _, n := range accepted {
		if n < 1000 {
			t.Fatal(accepted)
		}
	}
	t.Log("accepted transfers, swaps, drops", accepted)
}

func TestInventoryBounds(t *testing.T) {
	c := clickPlan{layout: items.Player(), ctx: &items.Context{}, slots: make([]items.Stack, 47)}
	c.slots[9] = testStack("stone", 64)
	if c.move(9, 10, 65) || c.drop(9, 0) || c.move(9, 9, 1) {
		t.Fatal("invalid amount or slot")
	}
	if !c.move(9, 46, 32) || len(c.clicks) != 1 || c.clicks[0].Button != 1 {
		t.Fatal("expected half pickup")
	}
	if c.move(46, 5, 1) || c.move(46, 0, 1) {
		t.Fatal("invalid destination")
	}
	c.slots[10] = testStack("stone", 64)
	if c.move(46, 10, 1) {
		t.Fatal("overflow")
	}
}

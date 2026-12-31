package items

import (
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"testing"
)

func TestLayouts(t *testing.T) {
	verify := func(l Layout, n int) {
		t.Helper()
		if l.Len() != n {
			t.Fatalf("expected %d slots, got %d", n, l.Len())
		}
		for i := range n {
			s, ok := l.Bedrock(i)
			if !ok {
				t.Fatal(i)
			}
			if j, ok := l.Java(s); !ok || j != i {
				t.Fatal(i, s, j)
			}
		}
		if _, ok := l.Java(Slot{255, 0}); ok {
			t.Fatal("invalid container")
		}
	}
	verify(Player(), 46)
	sizes := []int{9, 18, 27, 36, 45, 54, 9, 10, 27, 3, 1, 3, 5, 10, 2, 3, 3, 5, 1, 4, 3, 27, 4, 3, 3, 2}
	for i, n := range sizes {
		l, ok := Menu(int32(i))
		if !ok {
			t.Fatal(i)
		}
		if i != 18 {
			n += 36
		}
		verify(l, n)
	}
	l, _ := Menu(7)
	if i, ok := l.Java(Slot{p.ContainerCrafterLevelEntity, 50}); !ok || i != 45 {
		t.Fatal(i)
	}
	horse, _ := Horse(0, -1)
	verify(horse, 38)
	llama, _ := Horse(3, 1)
	if _, ok := llama.Bedrock(0); ok {
		t.Fatal("invisible saddle")
	}
	if j, ok := llama.Java(Slot{p.ContainerLevelEntity, 1}); !ok || j != 2 {
		t.Fatal(j)
	}
	if _, ok := Menu(26); ok {
		t.Fatal("unexpected menu")
	}
}

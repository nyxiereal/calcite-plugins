package session

import (
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestEditPages(t *testing.T) {
	pages := []string{"one"}
	for _, p := range []packet.BookEdit{{PageNumber: 1, Text: "two"}, {ActionType: packet.BookActionSwapPages, SecondaryPageNumber: 1}, {ActionType: packet.BookActionAddPage, PageNumber: 1, Text: "three"}, {ActionType: packet.BookActionDeletePage, PageNumber: 2}} {
		var ok bool
		pages, _, ok = editPages(pages, &p)
		if !ok {
			t.Fatal(p)
		}
	}
	if strings.Join(pages, "/") != "two/three" {
		t.Fatal(pages)
	}
	for _, p := range []packet.BookEdit{{PageNumber: -1}, {PageNumber: 3}, {ActionType: packet.BookActionSwapPages, SecondaryPageNumber: 2}, {Text: strings.Repeat("𐐀", 513)}, {ActionType: packet.BookActionSign, Title: "\n"}, {Text: "§l"}} {
		if _, _, ok := editPages(pages, &p); ok {
			t.Fatal(p)
		}
	}
	if _, title, ok := editPages(pages, &packet.BookEdit{ActionType: packet.BookActionSign, Title: "Mine", Author: "someone else"}); !ok || *title != "Mine" {
		t.Fatal(title)
	}
}

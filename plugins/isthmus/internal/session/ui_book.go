package session

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/items"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

type bookEditor struct {
	*session
	limit *rate.Limiter
	pages []string
	slot  int32
}

func init() {
	register(func(s *session) {
		b := &bookEditor{session: s, limit: rate.NewLimiter(6, 16)}
		on(s, b.edit)
		on(s, func(heldChanged) { b.pages = nil })
		on(s, func(worldReset) { b.pages = nil })
	})
}

func (s *session) book(offhand bool) (string, []string) {
	stack := s.held(offhand)
	view, err := s.itemContext().Bedrock(stack, 1)
	if err != nil {
		return "", nil
	}
	tag := view.Stack.NBTData
	title, _ := tag["title"].(string)
	raw, _ := tag["pages"].([]map[string]any)
	pages := make([]string, min(len(raw), 100))
	for i, p := range raw[:len(pages)] {
		page, _ := p["text"].(string)
		pages[i] = page
	}
	return title, pages
}

// Bedrock opens held books itself. A Java plugin can also open a book without a use gesture.
func (f *forms) openBook(e java.OpenBook) {
	title, pages := f.book(e.Hand == 1)
	if len(pages) == 0 {
		return
	}
	var show func(int)
	show = func(n int) {
		labels := []string{"Close"}
		if n > 0 {
			labels = append(labels, "Previous page")
		}
		if n+1 < len(pages) {
			labels = append(labels, "Next page")
		}
		f.simple(fmt.Sprintf("%s  %d/%d", title, n+1, len(pages)), pages[n], labels, func(i int) {
			if labels[i] == "Previous page" {
				show(n - 1)
			} else if labels[i] == "Next page" {
				show(n + 1)
			}
		}, nil)
	}
	show(0)
}

func validBookText(s string, units int) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '§' || unicode.IsControl(r) && r != '\n' {
			return false
		}
		units--
		if r > 0xffff {
			units--
		}
	}
	return units >= 0
}

func editPages(pages []string, p *packet.BookEdit) ([]string, *string, bool) {
	n, m := int(p.PageNumber), int(p.SecondaryPageNumber)
	if n < 0 || n > len(pages) || len(pages) > 100 {
		return nil, nil, false
	}
	switch p.ActionType {
	case packet.BookActionReplacePage, packet.BookActionAddPage:
		if !validBookText(p.Text, 1024) || p.PhotoName != "" {
			return nil, nil, false
		}
		if p.ActionType == packet.BookActionAddPage || n == len(pages) {
			if len(pages) == 100 {
				return nil, nil, false
			}
			pages = slices.Insert(pages, n, p.Text)
		} else {
			pages[n] = p.Text
		}
	case packet.BookActionDeletePage:
		if n >= len(pages) {
			return nil, nil, false
		}
		pages = slices.Delete(pages, n, n+1)
	case packet.BookActionSwapPages:
		if n >= len(pages) || m < 0 || m >= len(pages) {
			return nil, nil, false
		}
		pages[n], pages[m] = pages[m], pages[n]
	case packet.BookActionSign:
		if !validBookText(p.Title, 32) || strings.TrimSpace(p.Title) == "" || strings.Contains(p.Title, "\n") {
			return nil, nil, false
		}
		title := p.Title
		return pages, &title, true
	default:
		return nil, nil, false
	}
	return pages, nil, true
}

func (b *bookEditor) edit(p *packet.BookEdit) {
	off := p.InventorySlot == 40
	if !b.limit.Allow() || !off && p.InventorySlot != b.heldSlot() {
		return
	}
	stack := b.held(off)
	if stack.Count != 1 || items.JavaName(stack.ID) != "minecraft:writable_book" {
		return
	}
	if b.pages == nil || b.slot != p.InventorySlot {
		b.slot = p.InventorySlot
		_, b.pages = b.book(off)
		if b.pages == nil {
			return
		}
	}
	pages, title, ok := editPages(b.pages, p)
	if !ok {
		return
	}
	b.pages = pages
	b.forward(b.java.EditBook(b.slot, pages, title))
	if title != nil {
		b.pages = nil
	}
}

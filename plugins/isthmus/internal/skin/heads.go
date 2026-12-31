package skin

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const faceBytes = 64 * 16 * 4

type headCache struct {
	slots [256]headSlot
	byID  map[uuid.UUID]byte
	next  byte
	queue chan byte
}

type headSlot struct {
	owner  uuid.UUID
	pixels string
	dirty  bool
}

func (c *Cache) headPath(i byte) string {
	return filepath.Join(c.dir, fmt.Sprintf("head-%02x.rgba", i))
}

func (c *Cache) openHeads() {
	h := &c.heads
	h.byID = make(map[uuid.UUID]byte)
	if c.dir == "" {
		return
	}
	for i := range h.slots {
		f, err := os.Open(c.headPath(byte(i)))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, 36+1+faceBytes+1))
		f.Close()
		if err != nil || len(b) != 36+1+faceBytes || b[36] != '\n' {
			continue
		}
		id, err := uuid.ParseBytes(b[:36])
		if err != nil || id == uuid.Nil {
			continue
		}
		h.slots[i] = headSlot{owner: id, pixels: string(b[37:])}
		h.byID[id] = byte(i)
		h.next = byte(i + 1)
	}
	// Each slot can have one queued write. No disk I/O runs on the session goroutine.
	h.queue = make(chan byte, len(h.slots))
	c.workers.Go(func() {
		for i := range h.queue {
			c.mu.Lock()
			slot := h.slots[i]
			h.slots[i].dirty = false
			c.mu.Unlock()
			if slot.owner == uuid.Nil {
				_ = os.Remove(c.headPath(i))
			} else {
				save(c.headPath(i), slot.owner.String(), []byte(slot.pixels))
			}
		}
	})
}

// RememberHead keeps only the two head layers of an authenticated Bedrock skin.
func (c *Cache) RememberHead(id uuid.UUID, s protocol.Skin) {
	if id == uuid.Nil || !valid(s) {
		return
	}
	// Persona atlases do not guarantee the classic face and hat coordinates.
	var face string
	if !s.PersonaSkin {
		var pixels [faceBytes]byte
		scale := int(s.SkinImageWidth) / 64
		for i := range 64 * 16 {
			src := ((i/64)*scale*64 + i%64) * scale * 4
			copy(pixels[i*4:i*4+4], s.SkinData[src:src+4])
		}
		face = string(pixels[:])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	h := &c.heads
	i, ok := h.byID[id]
	if s.PersonaSkin {
		if !ok {
			return
		}
		delete(h.byID, id)
		id = uuid.Nil
	} else if !ok {
		i = h.next
		h.next++
		delete(h.byID, h.slots[i].owner)
		h.byID[id] = i
	}
	slot := &h.slots[i]
	if ok && slot.pixels == face {
		return
	}
	slot.owner, slot.pixels = id, face
	if !slot.dirty && h.queue != nil {
		slot.dirty = true
		h.queue <- i
	}
}

// Head returns immutable 64x16 RGBA pixels or an empty string on a cache miss.
func (c *Cache) Head(id uuid.UUID) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i, ok := c.heads.byID[id]; ok && c.heads.slots[i].owner == id {
		return c.heads.slots[i].pixels
	}
	return ""
}

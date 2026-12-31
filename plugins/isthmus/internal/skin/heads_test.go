package skin

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestHeadCache(t *testing.T) {
	dir := t.TempDir()
	c := newCache(t, dir, nil)
	owner := uuid.New()
	s := protocol.Skin{SkinImageWidth: 128, SkinImageHeight: 128, SkinData: make([]byte, 128*128*4)}
	for i := range 256 {
		s.SkinData[(30*128+126)*4] = byte(i)
		c.RememberHead(owner, s)
	}
	s.SkinData[0] = 255
	c.RememberHead(uuid.Nil, s)
	c.RememberHead(owner, protocol.Skin{})
	want := c.Head(owner)
	if len(want) != faceBytes || want[0] != 0 || want[faceBytes-4] != 255 || c.Head(uuid.Nil) != "" {
		t.Fatal("wrong head pixels or owner")
	}
	c.Close()
	c.RememberHead(owner, s)
	if err := os.WriteFile(c.headPath(1), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	loaded := newCache(t, dir, nil)
	if loaded.Head(owner) != want || len(loaded.heads.byID) != 1 {
		t.Fatal("lost the last valid update on restart")
	}
	for i := range 256 {
		loaded.RememberHead(uuid.UUID{1, byte(i)}, s)
	}
	loaded.Close()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 256 || loaded.Head(owner) != "" {
		t.Fatal(err, len(entries), "eviction failed")
	}
	again := newCache(t, dir, nil)
	if len(again.heads.byID) != 256 || again.Head(owner) != "" || again.Head(uuid.UUID{1, 255})[0] != 255 {
		t.Fatal("eviction did not survive restart")
	}
}

func TestPersonaClearsCachedHead(t *testing.T) {
	dir := t.TempDir()
	c := newCache(t, dir, nil)
	id := uuid.New()
	s := Default()
	c.RememberHead(id, s)
	if c.Head(id) == "" {
		t.Fatal("missing classic face")
	}
	s.PersonaSkin = true
	c.RememberHead(id, s)
	if c.Head(id) != "" {
		t.Fatal("reused classic face on persona")
	}
	c.Close()
	if newCache(t, dir, nil).Head(id) != "" {
		t.Fatal("stale face survived restart")
	}
}

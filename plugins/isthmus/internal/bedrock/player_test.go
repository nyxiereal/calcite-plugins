package bedrock

import (
	"bytes"
	"errors"
	"testing"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

func TestReadLimits(t *testing.T) {
	small, err := new(Player).marshal(&packet.ClientCacheStatus{})
	if err != nil {
		t.Fatal(err)
	}
	flood := make([][]byte, maxBatchPackets+1)
	for i := range flood {
		flood[i] = small
	}
	for _, tc := range []struct {
		name    string
		packets [][]byte
		burst   int
		fail    bool
	}{
		{"valid", [][]byte{small}, 10, false},
		{"truncated", [][]byte{small[:len(small)-1]}, 10, true},
		{"rate", [][]byte{small, small, small}, 3, true},
		{"count", flood, 400, true},
		{"packet size", [][]byte{append(small, make([]byte, maxPacket)...)}, 400, true},
		{"decompressed", [][]byte{make([]byte, maxBatch+1)}, 400, true},
		{"repeat login", [][]byte{{packet.IDLogin}}, 400, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stream bytes.Buffer
			enc := packet.NewEncoder(&stream)
			enc.EnableCompression(packet.DefaultCompression, 1)
			if err := enc.Encode(tc.packets); err != nil {
				t.Fatal(err)
			}
			dec := packet.NewDecoder(&stream)
			dec.EnableCompression(packet.DefaultCompression, maxBatch)
			p := &Player{rate: rate.NewLimiter(0, tc.burst), dec: dec}
			_, err := p.read(false)
			if (err != nil) != tc.fail {
				t.Fatal("unexpected decode", err)
			}
			if (tc.name == "rate" || tc.name == "count" || tc.name == "packet size") && !errors.Is(err, errLimit) {
				t.Fatal(err)
			}
		})
	}
}

func TestStartPacket(t *testing.T) {
	d := minecraft.GameData{CustomBlocks: []protocol.BlockEntry{{Name: "test:block"}}, UseBlockNetworkIDHashes: true, PlayerMovementSettings: protocol.PlayerMovementSettings{RewindHistorySize: 30}}
	pk := startPacket(d)
	if !pk.UseBlockNetworkIDHashes || len(pk.Blocks) != 1 || pk.Blocks[0].Name != "test:block" || pk.PlayerMovementSettings.RewindHistorySize != 30 || !pk.PlayerMovementSettings.ServerAuthoritativeBlockBreaking {
		t.Fatal("lost start parameters")
	}
	if startPacket(minecraft.GameData{}).UseBlockNetworkIDHashes {
		t.Fatal("forced hashed IDs")
	}
}

func TestSkinUpdate(t *testing.T) {
	p := new(Player)
	p.Identity.UUID[0] = 1
	s := skin.Default()
	s.SkinData[0] = 120
	s.SkinGeometry = append(append([]byte{'{'}, bytes.Repeat([]byte{' '}, maxPacket)...), '}')
	data, err := p.marshal(&packet.PlayerSkin{Skin: s})
	if err != nil {
		t.Fatal(err)
	}
	s.PersonaSkin, s.PremiumSkin = true, true
	s.SkinImageWidth, s.SkinImageHeight = 256, 256
	s.SkinData = make([]byte, 256*256*4)
	s.SkinData[0] = 45
	s.SkinGeometry = []byte("{}")
	persona, err := p.marshal(&packet.PlayerSkin{Skin: s})
	if err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	enc := packet.NewEncoder(&stream)
	if err = enc.Encode([][]byte{data[:2], data, persona}); err != nil {
		t.Fatal(err)
	}
	p.dec = packet.NewDecoder(&stream)
	p.rate = rate.NewLimiter(0, 400)
	for _, want := range []byte{skin.Default().SkinData[0], 120, 45} {
		pk, err := p.read(false)
		if err != nil {
			t.Fatal(err)
		}
		update := pk.(*packet.PlayerSkin)
		if want == 45 {
			trusted, ok := update.Skin.Trusted.Value()
			if !update.Skin.PersonaSkin || !ok || trusted || update.Skin.PremiumSkin {
				t.Fatal("invalid persona trust")
			}
		}
		if update.UUID != p.Identity.UUID || update.Skin.SkinData[0] != want {
			t.Fatal("incorrect skin update")
		}
	}
}

func TestSkipSkinOnBackpressure(t *testing.T) {
	p := &Player{send: make(chan outgoing, maxSendPackets)}
	for range maxSendPackets * 3 / 4 {
		p.send <- outgoing{}
	}
	if err := p.WritePacket(&packet.PlayerSkin{Skin: skin.Default()}); err != nil || len(p.send) != maxSendPackets*3/4 {
		t.Fatal("cosmetic occupied reserved queue space", err)
	}
	p.send = make(chan outgoing, maxSendPackets)
	p.queued.Store(maxSendBytes * 3 / 4)
	if err := p.WritePacket(&packet.PlayerSkin{Skin: skin.Default()}); err != nil || len(p.send) != 0 {
		t.Fatal("cosmetic occupied reserved bytes", err)
	}
}

func TestNetherNetFrames(t *testing.T) {
	read := func(frames ...[]byte) ([]byte, error) {
		c := &peer{ctx: t.Context(), frames: make(chan []byte, len(frames))}
		for _, frame := range frames {
			c.frames <- frame
		}
		close(c.frames)
		return c.ReadPacket()
	}
	if data, err := read([]byte{2, 1, 2}, []byte{1, 3}, []byte{0, 4}); err != nil || !bytes.Equal(data, []byte{1, 2, 3, 4}) {
		t.Fatal(data, err)
	}
	for _, frames := range [][][]byte{
		{{0}}, {{255, 1}}, {{1, 1}, {1, 2}}, {{2, 1}, {0, 2}}, {make([]byte, frameSize+1)},
	} {
		if _, err := read(frames...); !errors.Is(err, errLimit) {
			t.Fatal("invalid framing accepted", err)
		}
	}
	frames := make([][]byte, maxBatch/(frameSize-1)+1)
	for i := range frames {
		frames[i] = make([]byte, frameSize)
		frames[i][0] = byte(len(frames) - 1 - i)
	}
	if _, err := read(frames...); !errors.Is(err, errLimit) {
		t.Fatal("oversized batch accepted", err)
	}
	c := &peer{segment: 1023}
	if _, err := c.Write(make([]byte, 255*c.segment+1)); !errors.Is(err, errLimit) {
		t.Fatal("too many outbound frames", err)
	}
}

func TestQueuePressure(t *testing.T) {
	var p *Player
	if p.Backlogged() {
		t.Fatal("no transport")
	}
	p = &Player{send: make(chan outgoing, maxSendPackets)}
	for range 127 {
		p.send <- outgoing{}
	}
	p.queued.Store(256<<10 - 1)
	if p.Backlogged() {
		t.Fatal("premature pressure")
	}
	p.queued.Add(1)
	if !p.Backlogged() {
		t.Fatal("missed byte pressure")
	}
	p.queued.Store(512)
	p.send <- outgoing{}
	if !p.Backlogged() {
		t.Fatal("missed packet pressure")
	}
	if count, size := p.SendQueue(); count != 128 || size != 512 {
		t.Fatal(count, size)
	}
	for range 128 {
		<-p.send
	}
	p.queued.Store(0)
	if p.Backlogged() {
		t.Fatal("drained queue stayed busy")
	}
}

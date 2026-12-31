package load

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Use a distinct, reproducible 16-colour atlas per player.
func personaData(id int) login.ClientData {
	encode := base64.StdEncoding.EncodeToString
	r := rand.New(rand.NewPCG(uint64(id), 2259))
	pixels := make([]byte, 256*256*4)
	for i := range 256 * 256 {
		c := byte(r.Uint32() % 16)
		copy(pixels[i*4:], []byte{byte(id), c * 16, c * 8, 255})
	}
	const cube = `{"origin":[0,0,0],"size":[4,4,4],"uv":{"up":{"uv":[10,2],"uv_size":[4,4]},"down":{"uv":[20,2],"uv_size":[4,4]},"east":{"uv":[30,2],"uv_size":[4,4]},"west":{"uv":[40,2],"uv_size":[4,4]},"north":{"uv":[50,2],"uv_size":[4,4]},"south":{"uv":[60,2],"uv_size":[4,4]}}}`
	var bones []string
	for i := range 106 {
		bones = append(bones, fmt.Sprintf(`{"name":"part%d","cubes":[%s,%s]}`, i, cube, cube))
	}
	geometry := `{"format_version":"1.12.0","minecraft:geometry":[{"description":{"identifier":"geometry.persona_test","texture_width":256,"texture_height":256},"bones":[` + strings.Join(bones, ",") + `]}]}`
	d := login.ClientData{SkinImageWidth: 256, SkinImageHeight: 256, SkinData: encode(pixels), PersonaSkin: true,
		SkinResourcePatch: encode([]byte(`{"geometry":{"default":"geometry.persona_test"}}`)), SkinGeometry: encode([]byte(geometry)),
		AnimatedImageData: []login.SkinAnimation{{ImageWidth: 32, ImageHeight: 64, Frames: 2, Type: 1, Image: encode(pixels[:32*64*4])}},
		PieceTintColours:  []login.PersonaPieceTintColour{{PieceType: "persona_eyes", Colours: [4]string{"#ff112233", "#0", "#0", "#0"}}},
	}
	for i, part := range []string{"skeleton", "body", "eyes", "mouth", "hair", "feet", "bottom", "top", "arms"} {
		d.PersonaPieces = append(d.PersonaPieces, login.PersonaPiece{PieceType: "persona_" + part, PieceID: fmt.Sprint(i), PackID: "00000000-0000-0000-0000-000000000001"})
	}
	return d
}

type personaTraffic struct {
	joins, lists, seen, invalid atomic.Int64
}

func (p *personaTraffic) count(h packet.Header, b []byte, _, _ net.Addr) {
	switch h.PacketID {
	case packet.IDLogin:
		p.joins.Add(int64(len(b)))
	case packet.IDPlayerList:
		p.lists.Add(int64(len(b)))
	}
}

func (p *personaTraffic) observe(seen *uint64, s protocol.Skin) {
	trusted, ok := s.Trusted.Value()
	if !ok || trusted || s.SkinImageWidth != 256 || s.SkinImageHeight != 256 || len(s.SkinData) != 256*256*4 || s.SkinData[0] >= 50 || len(s.SkinGeometry) < 57000 || len(s.PersonaPieces) != 9 || len(s.Animations) != 1 || len(s.PieceTintColours) != 1 {
		p.invalid.Add(1)
		return
	}
	bit := uint64(1) << s.SkinData[0]
	if *seen&bit == 0 {
		*seen |= bit
		p.seen.Add(1)
	}
}

func personaLoad(t *testing.T, s *server, pop *population) {
	traffic := pop.persona
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-s.done:
			t.Fatal("Calcite stopped")
		case e := <-pop.events:
			if e.kind != "join" {
				t.Fatalf("bot %d: %s", e.id, e.kind)
			}
		case <-timer.C:
			t.Logf("online %d, dropped %d datagrams, delivered %d/2500 unique appearances, malformed %d, login bytes %d, player list bytes %d", pop.online.Load(), pop.dropped.Load(), traffic.seen.Load(), traffic.invalid.Load(), traffic.joins.Load(), traffic.lists.Load())
			if pop.online.Load() != 50 || pop.joined.Load() != 50 || pop.errors.Load() != 0 || pop.dropped.Load() == 0 || traffic.seen.Load() != 2500 || traffic.invalid.Load() != 0 {
				t.Fatal("incomplete persona workload")
			}
			return
		}
	}
}

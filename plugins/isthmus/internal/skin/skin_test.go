package skin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func TestFromLogin(t *testing.T) {
	encode := base64.StdEncoding.EncodeToString
	pixels := bytes.Repeat([]byte{22, 33, 44, 255}, 256*256)
	const patch = `{"geometry":{"default":"geometry.persona_test","animated_face":"geometry.animated_face_test"}}`
	const geometry = `{"format_version":"1.12.0","minecraft:geometry":[{"description":{"identifier":"geometry.persona_test","texture_width":256,"texture_height":256},"bones":[{"name":"head","cubes":[{"origin":[0,0,0],"size":[8,8,8],"uv":[224,224]}]}]},{"description":{"identifier":"geometry.animated_face_test","texture_width":32,"texture_height":64},"bones":[{"name":"face"}]}]}`
	data := login.ClientData{
		SkinID: "client", SkinData: encode(pixels), SkinImageWidth: 256, SkinImageHeight: 256,
		SkinResourcePatch: encode([]byte(patch)), SkinGeometry: encode([]byte(geometry)),
		SkinColour: "#cda875", PersonaSkin: true,
		PersonaPieces:     []login.PersonaPiece{{PieceType: "persona_eyes", PieceID: "eyes", PackID: "00000000-0000-0000-0000-000000000001"}},
		PieceTintColours:  []login.PersonaPieceTintColour{{PieceType: "persona_eyes", Colours: [4]string{"#ffa12722", "#ff2f1f0f", "#ff3aafd9", "#0"}}},
		AnimatedImageData: []login.SkinAnimation{{ImageWidth: 32, ImageHeight: 64, Frames: 2, Type: 1, Image: encode(pixels[:32*64*4])}},
		CapeImageWidth:    64, CapeImageHeight: 32, CapeData: encode(pixels[:64*32*4]),
	}
	parse := func() protocol.Skin {
		payload, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return FromLogin(payload)
	}
	s := parse()
	if !s.PersonaSkin || !bytes.Equal(s.SkinData, pixels) || s.SkinID == "client" || s.CapeID == "" || len(s.Animations) != 1 || len(s.PersonaPieces) != 1 || s.PersonaPieces[0].PieceType != protocol.PieceTypeEyes || len(s.PieceTintColours) != 1 || s.PieceTintColours[0].Colours[0].R != 0xa1 {
		t.Fatal("lost persona or texture data")
	}
	var wire bytes.Buffer
	s.Marshal(protocol.NewWriter(&wire, 0))
	var decoded protocol.Skin
	decoded.Marshal(protocol.NewReader(&wire, 0, true))
	decoded.Trusted, decoded.PrimaryUser, decoded.PremiumSkin = protocol.Option(true), true, true
	decoded, err := FromBedrock(decoded)
	if err != nil || wire.Len() != 0 || decoded.SkinID != s.SkinID || !bytes.Equal(decoded.SkinResourcePatch, []byte(patch)) || !bytes.Equal(decoded.SkinGeometry, []byte(geometry)) || len(decoded.Animations) != 1 || !bytes.Equal(decoded.Animations[0].ImageData, pixels[:32*64*4]) {
		t.Fatal("persona did not round-trip", err)
	}
	if trusted, ok := decoded.Trusted.Value(); !ok || trusted || decoded.PremiumSkin || decoded.PrimaryUser {
		t.Fatal("inherited client trust")
	}
	data.PersonaSkin = false
	if parse().SkinID != Default().SkinID {
		t.Fatal("accepted oversized classic skin")
	}
	data.PersonaSkin = true
	data.PieceTintColours[0].Colours[0] = "#ff001122"
	if parse().SkinID == s.SkinID {
		t.Fatal("tint change did not invalidate appearance")
	}
	data.PieceTintColours[0].Colours[0] = "invalid"
	if parse().SkinID != Default().SkinID {
		t.Fatal("accepted invalid tint")
	}
	data.PieceTintColours = nil
	data.PersonaPieces = make([]login.PersonaPiece, 65)
	if parse().SkinID != Default().SkinID {
		t.Fatal("accepted oversized persona")
	}
	data.PersonaPieces = nil
	data.SkinData = "invalid!"
	if parse().SkinID != Default().SkinID {
		t.Fatal("accepted bad base64")
	}
}

func TestSkinBounds(t *testing.T) {
	for _, size := range [][2]uint32{{64, 32}, {64, 64}, {128, 128}} {
		s := Default()
		s.SkinImageWidth, s.SkinImageHeight = size[0], size[1]
		s.SkinData = make([]byte, size[0]*size[1]*4)
		if _, err := FromBedrock(s); err != nil {
			t.Fatal(size, err)
		}
	}
	for name, change := range map[string]func(*protocol.Skin){
		"overflow":     func(s *protocol.Skin) { s.SkinImageWidth = 1<<30 + 64 },
		"wrong length": func(s *protocol.Skin) { s.SkinData = s.SkinData[:2] },
		"cape":         func(s *protocol.Skin) { s.CapeImageWidth = 1 << 30 },
		"geometry":     func(s *protocol.Skin) { s.SkinGeometry = bytes.Repeat([]byte{' '}, maxGeometry) },
		"nested geometry": func(s *protocol.Skin) {
			s.SkinGeometry = []byte(`{"a":` + strings.Repeat("[", 40) + strings.Repeat("]", 40) + "}")
		},
		"patch":   func(s *protocol.Skin) { s.SkinResourcePatch = []byte("{}") },
		"persona": func(s *protocol.Skin) { s.PersonaPieces = make([]protocol.PersonaPiece, 65) },
		"animation": func(s *protocol.Skin) {
			s.Animations = []protocol.SkinAnimation{{AnimationType: 1, FrameCount: float32(math.NaN()), ImageWidth: 1, ImageHeight: 1, ImageData: make([]byte, 4)}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := Default()
			change(&s)
			if result, err := FromBedrock(s); err == nil || result.SkinID != Default().SkinID {
				t.Fatal("missing fallback")
			}
		})
	}
}

func TestGeometry(t *testing.T) {
	const box = `{"origin":[0,0,0],"size":[8,8,8],"uv":[0,0],"extra":1}`
	const file = `{"format_version":"1.12.0","extra":1,"minecraft:geometry":[{"description":{"identifier":"geometry.test","texture_width":64,"texture_height":64},"bones":[{"name":"head","parent":"body","cubes":[` + box + `]}, {"name":"body","extra":true}]}]}`
	s := Default()
	s.SkinResourcePatch = []byte(`{"geometry":{"default":"geometry.test","extra":true},"extra":2}`)
	s.SkinGeometry = []byte(file)
	got, err := FromBedrock(s)
	if err != nil || bytes.Contains(got.SkinResourcePatch, []byte("extra")) || bytes.Contains(got.SkinGeometry, []byte("extra")) {
		t.Fatal("failed to normalize", err)
	}
	if trusted, ok := got.Trusted.Value(); !ok || trusted {
		t.Fatal("trusted a client skin")
	}
	for _, bad := range []string{
		"{}", strings.Replace(file, "geometry.test", "geometry.other", 1),
		strings.Replace(file, `"parent":"body"`, `"parent":"missing"`, 1),
		strings.Replace(file, `"name":"body"`, `"name":"body","parent":"head"`, 1),
		strings.Replace(file, `"name":"body"`, `"name":"head"`, 1),
		strings.Replace(file, "1.12.0", "unstable", 1),
		strings.Replace(file, "8,8,8", "8,8,1e1000", 1),
		strings.Replace(file, "8,8,8", "8,8,100000", 1),
		strings.Replace(file, `"uv":[0,0]`, `"uv":[257,0]`, 1),
		strings.Replace(file, box, strings.Repeat(box+",", 256)+box, 1),
	} {
		s.SkinGeometry = []byte(bad)
		if _, err := FromBedrock(s); err == nil {
			t.Fatal("invalid geometry accepted")
		}
	}
	s.SkinGeometry = []byte(file)
	s.GeometryDataEngineVersion = []byte("bad")
	if _, err := FromBedrock(s); err == nil {
		t.Fatal("invalid engine version")
	}
}

func TestCombinedSkinLimit(t *testing.T) {
	s := Default()
	s.SkinImageWidth, s.SkinImageHeight = 128, 128
	s.SkinData = make([]byte, maxImage)
	s.CapeImageWidth, s.CapeImageHeight = 128, 64
	s.CapeData = make([]byte, 128*64*4)
	s.Animations = []protocol.SkinAnimation{{ImageWidth: 128, ImageHeight: 256, ImageData: make([]byte, maxFrames), AnimationType: 1, FrameCount: 2}}
	if _, err := FromBedrock(s); err != nil {
		t.Fatal("valid skin rejected", err)
	}
	s.SkinGeometry = append(append([]byte{'{'}, bytes.Repeat([]byte{' '}, 40<<10)...), '}')
	if _, err := FromBedrock(s); err == nil {
		t.Fatal("combined size limit ignored")
	}
}

func TestPersonaBounds(t *testing.T) {
	s := Default()
	s.PersonaSkin = true
	s.SkinImageWidth, s.SkinImageHeight = 256, 256
	s.SkinData = make([]byte, personaImage)
	s.SkinGeometry = append(append([]byte{'{'}, bytes.Repeat([]byte{' '}, 57293)...), '}')
	s.Animations = []protocol.SkinAnimation{{ImageWidth: 128, ImageHeight: 128, ImageData: make([]byte, 128*128*4), AnimationType: 3, FrameCount: 1}}
	if _, err := FromBedrock(s); err != nil {
		t.Fatal("256px persona with geometry and animation refused", err)
	}
	for name, change := range map[string]func(*protocol.Skin){
		"width":         func(s *protocol.Skin) { s.SkinImageWidth = 257 },
		"height":        func(s *protocol.Skin) { s.SkinImageHeight = 128 },
		"extra pixel":   func(s *protocol.Skin) { s.SkinData = append(s.SkinData, 0, 0, 0, 0) },
		"missing pixel": func(s *protocol.Skin) { s.SkinData = s.SkinData[:len(s.SkinData)-4] },
		"total": func(s *protocol.Skin) {
			s.CapeImageWidth, s.CapeImageHeight = 128, 64
			s.CapeData = make([]byte, 128*64*4)
		},
		"frames": func(s *protocol.Skin) {
			s.Animations = []protocol.SkinAnimation{{ImageWidth: 128, ImageHeight: 257, ImageData: make([]byte, 128*257*4), AnimationType: 3, FrameCount: 2}}
		},
		"missing animated face": func(s *protocol.Skin) {
			s.SkinResourcePatch = []byte(`{"geometry":{"default":"geometry.humanoid.custom","animated_face":"geometry.missing"}}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			input := s
			change(&input)
			if result, err := FromBedrock(input); err == nil || result.SkinID != Default().SkinID {
				t.Fatal("missing fallback")
			}
		})
	}
}

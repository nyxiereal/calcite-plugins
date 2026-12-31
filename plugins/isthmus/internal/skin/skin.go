// Package skin converts Bedrock appearances and Java texture properties into player list skins.
package skin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

const (
	maxSkin      = 256 << 10
	maxGeometry  = 160 << 10
	maxFrames    = 128 << 10
	maxImage     = 128 * 128 * 4
	personaImage = 256 * 256 * 4
	maxPersona   = personaImage + 128<<10
)

var errInvalid = errors.New("invalid player skin")

// Default returns an independent copy of the bridge's built-in fallback appearance.
func Default() protocol.Skin {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	fill := func(x, y, w, h int, r, g, b byte) {
		draw.Draw(img, image.Rect(x, y, x+w, y+h), image.NewUniform(color.NRGBA{r, g, b, 255}), image.Point{}, draw.Src)
	}
	fill(0, 0, 32, 16, 63, 46, 43)
	fill(8, 10, 8, 6, 193, 142, 107)
	for _, x := range []int{9, 13} {
		fill(x, 12, 2, 1, 242, 230, 197)
		fill(x+1, 12, 1, 1, 39, 58, 66)
	}
	fill(11, 14, 2, 1, 126, 77, 64)
	fill(16, 16, 24, 16, 38, 119, 111)
	fill(20, 25, 8, 2, 221, 158, 76)
	for _, arm := range []image.Point{{40, 16}, {32, 48}} {
		fill(arm.X, arm.Y, 16, 16, 38, 119, 111)
		fill(arm.X, arm.Y+12, 16, 4, 193, 142, 107)
	}
	for _, leg := range []image.Point{{0, 16}, {16, 48}} {
		fill(leg.X, leg.Y, 16, 16, 50, 67, 86)
		fill(leg.X, leg.Y+13, 16, 3, 44, 37, 35)
	}
	return classic(img, nil, false)
}

func classic(img, cape *image.NRGBA, slim bool) protocol.Skin {
	arm := uint8(protocol.ArmSizeWide)
	model := "geometry.humanoid.custom"
	if slim {
		arm = protocol.ArmSizeSlim
		model += "Slim"
	}
	s := protocol.Skin{
		SkinImageWidth: uint32(img.Rect.Dx()), SkinImageHeight: uint32(img.Rect.Dy()), SkinData: bytes.Clone(img.Pix),
		ArmSize: arm, SkinResourcePatch: []byte(`{"geometry":{"default":"` + model + `"}}`), SkinGeometry: []byte("{}"),
		GeometryDataEngineVersion: []byte(protocol.CurrentVersion),
	}
	if cape != nil {
		s.CapeImageWidth = 64
		s.CapeImageHeight = 32
		s.CapeData = bytes.Clone(cape.Pix)
	}
	out, _ := finish(s, true)
	return out
}

func largePersona(s protocol.Skin) bool {
	return s.PersonaSkin && s.SkinImageWidth == 256 && s.SkinImageHeight == 256
}

func skinLimit(s protocol.Skin) int {
	if largePersona(s) {
		return maxPersona
	}
	return maxSkin
}

func finish(s protocol.Skin, trusted bool) (protocol.Skin, error) {
	// Don't let a client poison the appearance cache by reusing somebody else's ID.
	s.SkinID, s.FullID, s.CapeID = "", "", ""
	s.ProfileHash = ""
	s.PrimaryUser = false
	s.PremiumSkin = false
	s.Trusted = protocol.Option(trusted)
	s.OverrideAppearance = true
	var b bytes.Buffer
	s.Marshal(protocol.NewWriter(&b, 0))
	// Reserve room for the generated IDs.
	if b.Len()+256 > skinLimit(s) {
		return Default(), errInvalid
	}
	sum := sha256.Sum256(b.Bytes())
	s.SkinID = hex.EncodeToString(sum[:])
	s.FullID = s.SkinID
	if len(s.CapeData) > 0 {
		s.CapeID = s.SkinID
	}
	return s, nil
}

// FromBedrock validates an appearance before relaying it. An error always comes
// with a usable default skin, so a bad cosmetic need not end a session.
func FromBedrock(s protocol.Skin) (protocol.Skin, error) {
	if !valid(s) {
		return Default(), errInvalid
	}
	if len(s.SkinGeometry) == 0 {
		s.SkinGeometry = []byte("{}")
	}
	if len(s.GeometryDataEngineVersion) == 0 {
		s.GeometryDataEngineVersion = []byte(protocol.CurrentVersion)
	}
	if !normalizeGeometry(&s) {
		return Default(), errInvalid
	}
	// Raw animation scripts and the client's trust flag are not transferable.
	s.AnimationData = nil
	return finish(s, false)
}

func valid(s protocol.Skin) bool {
	w, h := s.SkinImageWidth, s.SkinImageHeight
	if !(w == 64 && (h == 32 || h == 64) || w == 128 && h == 128 || largePersona(s)) || len(s.SkinData) != int(w*h*4) {
		return false
	}
	cw, ch := s.CapeImageWidth, s.CapeImageHeight
	if !(cw == 0 && ch == 0 || cw == 64 && ch == 32 || cw == 128 && ch == 64) || len(s.CapeData) != int(cw*ch*4) {
		return false
	}
	if s.ArmSize > protocol.ArmSizeWide || len(s.SkinID) > 256 || len(s.FullID) > 256 || len(s.CapeID) > 256 || len(s.ProfileHash) > 256 || !safeString(string(s.GeometryDataEngineVersion), 32) {
		return false
	}
	if len(s.SkinResourcePatch) > 4096 || len(s.SkinGeometry)+len(s.SkinResourcePatch) > maxGeometry || len(s.AnimationData) > 64<<10 {
		return false
	}
	if len(s.AnimationData) > 0 && !boundedJSON(s.AnimationData) {
		return false
	}
	if len(s.Animations) > 16 || len(s.PersonaPieces) > 64 || len(s.PieceTintColours) > 64 {
		return false
	}
	total := 0
	for _, a := range s.Animations {
		if a.ImageWidth == 0 || a.ImageWidth > 512 || a.ImageHeight == 0 || a.ImageHeight > 2048 || len(a.ImageData) != int(a.ImageWidth*a.ImageHeight*4) {
			return false
		}
		total += len(a.ImageData)
		if total > maxFrames || a.FrameCount < 1 || a.FrameCount > 256 || math.IsNaN(float64(a.FrameCount)) || a.AnimationType < 1 || a.AnimationType > 3 || a.ExpressionType > 1 {
			return false
		}
	}
	if total+len(s.SkinData)+len(s.CapeData)+len(s.SkinGeometry)+len(s.SkinResourcePatch)+len(s.AnimationData) > skinLimit(s) {
		return false
	}
	for _, piece := range s.PersonaPieces {
		if piece.PieceType == 0 || piece.PieceType >= protocol.PieceTypeUnsupported || piece.PieceID == "" || !safeString(piece.PieceID, 128) || !safeString(piece.ProductID, 128) {
			return false
		}
	}
	for _, tint := range s.PieceTintColours {
		if pieceTypes[tint.PieceType] == 0 {
			return false
		}
	}
	return true
}

func safeString(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Bound nesting and complexity separately from encoded size.
func boundedJSON(b []byte) bool {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' || !utf8.Valid(b) || !json.Valid(b) {
		return false
	}
	depth, tokens := 0, 0
	quoted, escaped := false, false
	for _, c := range b {
		if quoted {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			tokens++
		case '}', ']':
			depth--
		case ',':
			tokens++
		}
		if depth > 32 || tokens > 32768 {
			return false
		}
	}
	return true
}

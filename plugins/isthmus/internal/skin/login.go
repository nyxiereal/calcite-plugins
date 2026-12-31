package skin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

// Limit the number of records while decoding, before allocating slices for
// attacker-supplied arrays of tiny JSON objects.
type list[T any] []T

func (l *list[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('[') {
		return errInvalid
	}
	for d.More() {
		var v T
		if len(*l) >= 64 || d.Decode(&v) != nil {
			return errInvalid
		}
		*l = append(*l, v)
	}
	return nil
}

// FromLogin takes the signed client data payload after verification. No token or
// raw login data needs to be retained by the session.
func FromLogin(payload []byte) protocol.Skin {
	var data struct {
		login.ClientData
		AnimatedImageData list[login.SkinAnimation]
		PersonaPieces     list[login.PersonaPiece]
		PieceTintColours  list[login.PersonaPieceTintColour] `json:"PieceTintColors"`
	}
	if len(payload) > 2<<20 || json.Unmarshal(payload, &data) != nil || len(data.AnimatedImageData) > 16 {
		return Default()
	}
	bad := false
	decode := func(v string, n int) []byte {
		if len(v) > base64.StdEncoding.EncodedLen(n) {
			bad = true
			return nil
		}
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(b) > n {
			bad = true
			return nil
		}
		return b
	}
	dimension := func(v int) uint32 {
		if v < 0 || v > 2048 {
			bad = true
			return 0
		}
		return uint32(v)
	}
	s := protocol.Skin{
		SkinID:         data.SkinID,
		SkinImageWidth: dimension(data.SkinImageWidth), SkinImageHeight: dimension(data.SkinImageHeight),
		CapeID: data.CapeID, CapeData: decode(data.CapeData, 128*64*4), CapeImageWidth: dimension(data.CapeImageWidth), CapeImageHeight: dimension(data.CapeImageHeight),
		SkinResourcePatch: decode(data.SkinResourcePatch, 4096), SkinGeometry: decode(data.SkinGeometry, maxGeometry),
		GeometryDataEngineVersion: decode(data.SkinGeometryVersion, 32), AnimationData: decode(data.SkinAnimationData, 64<<10),
		PersonaSkin: data.PersonaSkin, PersonaCapeOnClassicSkin: data.CapeOnClassicSkin, ArmSize: protocol.ArmSizeWide,
	}
	imageLimit := maxImage
	if largePersona(s) {
		imageLimit = personaImage
	}
	s.SkinData = decode(data.SkinData, imageLimit)
	switch data.ArmSize {
	case "slim":
		s.ArmSize = protocol.ArmSizeSlim
	case "", "wide":
	default:
		return Default()
	}
	if data.SkinColour != "" {
		c, ok := colour(data.SkinColour)
		if !ok {
			return Default()
		}
		s.SkinColour = c
	}
	for _, a := range data.AnimatedImageData {
		s.Animations = append(s.Animations, protocol.SkinAnimation{
			ImageWidth: dimension(a.ImageWidth), ImageHeight: dimension(a.ImageHeight), ImageData: decode(a.Image, maxFrames),
			FrameCount: float32(a.Frames), AnimationType: dimension(a.Type), ExpressionType: dimension(a.AnimationExpression),
		})
	}
	for _, p := range data.PersonaPieces {
		id, err := uuid.Parse(p.PackID)
		if err != nil {
			return Default()
		}
		s.PersonaPieces = append(s.PersonaPieces, protocol.PersonaPiece{PieceID: p.PieceID, PieceType: pieceTypes[p.PieceType], PackID: id, Default: p.Default, ProductID: p.ProductID})
	}
	for _, p := range data.PieceTintColours {
		tint := protocol.PersonaPieceTintColour{PieceType: p.PieceType}
		for i, v := range p.Colours {
			c, ok := colour(v)
			if !ok {
				return Default()
			}
			tint.Colours[i] = c
		}
		s.PieceTintColours = append(s.PieceTintColours, tint)
	}
	if bad {
		return Default()
	}
	result, _ := FromBedrock(s)
	return result
}

func colour(value string) (color.RGBA, bool) {
	if value == "#0" || value == "" {
		return color.RGBA{}, true
	}
	if !strings.HasPrefix(value, "#") || (len(value) != 7 && len(value) != 9) {
		return color.RGBA{}, false
	}
	v, err := strconv.ParseUint(value[1:], 16, 32)
	if len(value) == 7 {
		v |= 0xff000000
	}
	return color.RGBA{R: byte(v >> 16), G: byte(v >> 8), B: byte(v), A: byte(v >> 24)}, err == nil
}

var pieceTypes = map[string]uint32{
	"persona_skeleton": protocol.PieceTypeSkeleton, "persona_body": protocol.PieceTypeBody, "persona_skin": protocol.PieceTypeSkin,
	"persona_bottom": protocol.PieceTypeBottom, "persona_feet": protocol.PieceTypeFeet, "persona_dress": protocol.PieceTypeDress,
	"persona_top": protocol.PieceTypeTop, "persona_high_pants": protocol.PieceTypeHighPants, "persona_hand": protocol.PieceTypeHands,
	"persona_outerwear": protocol.PieceTypeOuterwear, "persona_facial_hair": protocol.PieceTypeFacialHair, "persona_mouth": protocol.PieceTypeMouth,
	"persona_eyes": protocol.PieceTypeEyes, "persona_hair": protocol.PieceTypeHair, "persona_hood": protocol.PieceTypeHood,
	"persona_back": protocol.PieceTypeBack, "persona_face_accessory": protocol.PieceTypeFaceAccessory, "persona_head": protocol.PieceTypeHead,
	"persona_legs": protocol.PieceTypeLegs, "persona_left_leg": protocol.PieceTypeLeftLeg, "persona_right_leg": protocol.PieceTypeRightLeg,
	"persona_arms": protocol.PieceTypeArms, "persona_left_arm": protocol.PieceTypeLeftArm, "persona_right_arm": protocol.PieceTypeRightArm,
	"persona_capes": protocol.PieceTypeCapes, "persona_classic_skin": protocol.PieceTypeClassicSkin, "persona_emote": protocol.PieceTypeEmote,
}

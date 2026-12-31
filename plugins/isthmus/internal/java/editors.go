package java

import (
	"encoding/binary"
	"errors"
	"regexp"
	"strings"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

// ErrInvalidEdit rejects a single editor submission without closing the session.
var ErrInvalidEdit = errors.New("invalid block editor submission")

func (c *Client) CommandBlock(pos model.BlockPos, command string, mode byte, track, conditional, automatic bool) error {
	p := packet{55}
	if !p.blockPos(pos) || !validString(command, 32767) || mode > 2 {
		return ErrInvalidEdit
	}
	p.str(command)
	p.vi(int32(mode))
	var flags byte
	if track {
		flags |= 1
	}
	if conditional {
		flags |= 2
	}
	if automatic {
		flags |= 4
	}
	return c.send(append(p, flags))
}

func (c *Client) CommandMinecart(id int32, command string, track bool) error {
	if !validString(command, 32767) {
		return ErrInvalidEdit
	}
	p := packet{56}
	p.vi(id)
	p.str(command)
	p.bool(track)
	return c.send(p)
}

var editorKey = regexp.MustCompile(`^([a-z0-9_.-]+:)?[a-z0-9_./-]+$`)

func (c *Client) Jigsaw(pos model.BlockPos, name, target, pool, state, joint string) error {
	p := packet{59}
	if !p.blockPos(pos) || !validString(state, 32767) || joint != "aligned" && joint != "rollable" {
		return ErrInvalidEdit
	}
	for _, key := range []string{name, target, pool} {
		if len(key) > 32767 || !editorKey.MatchString(key) {
			return ErrInvalidEdit
		}
		p.str(key)
	}
	p.str(state)
	p.str(joint)
	return c.send(append(p, 0, 0)) // Bedrock has no selection or placement priority.
}

type StructureEdit struct {
	Pos, Offset, Size              model.BlockPos
	Action, Mode, Mirror, Rotation byte
	Name, Data                     string
	Integrity                      float32
	Seed                           int64
	IgnoreEntities, ShowBox        bool
}

func (c *Client) StructureBlock(e StructureEdit) error {
	p := packet{60}
	if !p.blockPos(e.Pos) || e.Action > 2 || e.Mode > 3 || e.Mirror > 2 || e.Rotation > 3 ||
		!validString(e.Data, 128) || !(e.Integrity >= 0 && e.Integrity <= 1) ||
		len(e.Name) > 32767 || (e.Name != "" || e.Action != 0) && (!editorKey.MatchString(e.Name) || strings.Contains(e.Name, "..")) {
		return ErrInvalidEdit
	}
	p = append(p, e.Action, e.Mode)
	p.str(e.Name)
	for _, n := range []int32{e.Offset.X, e.Offset.Y, e.Offset.Z} {
		if n < -48 || n > 48 {
			return ErrInvalidEdit
		}
		p = append(p, byte(n))
	}
	for _, n := range []int32{e.Size.X, e.Size.Y, e.Size.Z} {
		if n < 0 || n > 48 {
			return ErrInvalidEdit
		}
		p = append(p, byte(n))
	}
	p = append(p, e.Mirror, e.Rotation)
	p.str(e.Data)
	p.float(e.Integrity)
	p = binary.AppendUvarint(p, uint64(e.Seed))
	var flags byte
	if e.IgnoreEntities {
		flags |= 1
	}
	if e.ShowBox {
		flags |= 4
	}
	return c.send(append(p, flags))
}

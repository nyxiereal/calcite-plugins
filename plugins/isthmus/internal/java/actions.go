package java

import (
	"encoding/binary"
	"math"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func (p *packet) bool(b bool) {
	if b {
		*p = append(*p, 1)
	} else {
		*p = append(*p, 0)
	}
}
func (p *packet) short(v int16) { *p = binary.BigEndian.AppendUint16(*p, uint16(v)) }
func (p *packet) int(v int32)   { *p = binary.BigEndian.AppendUint32(*p, uint32(v)) }
func (p *packet) blockPos(pos model.BlockPos) bool {
	if pos.Y < -2048 || pos.Y > 2047 || pos.X < -33554432 || pos.X > 33554431 || pos.Z < -33554432 || pos.Z > 33554431 {
		return false
	}
	p.long(int64(pos.X)<<38 | int64(pos.Z&0x3ffffff)<<12 | int64(pos.Y&0xfff))
	return true
}
func (p *packet) motion(v model.Vec3) bool {
	scale := math.Ceil(max(math.Abs(v.X), math.Abs(v.Y), math.Abs(v.Z)))
	if !finite(v) || scale > 1<<32 {
		return false
	}
	if max(math.Abs(v.X), math.Abs(v.Y), math.Abs(v.Z)) < 1.0/32766 {
		*p = append(*p, 0)
		return true
	}
	pack := func(x float64) uint64 { return uint64(math.Round((x/scale + 1) * 16383)) }
	word := pack(v.X)<<3 | pack(v.Y)<<18 | pack(v.Z)<<33 | uint64(scale)&3
	if scale > 3 {
		word |= 4
	}
	*p = append(*p, byte(word), byte(word>>8))
	p.int(int32(word >> 16))
	if scale > 3 {
		p.vi(int32(uint64(scale) >> 2))
	}
	return true
}
func (c *Client) sendInts(id byte, values ...int32) error {
	p := packet{id}
	for _, v := range values {
		p.vi(v)
	}
	return c.send(p)
}

const (
	StartDestroy int32 = iota
	ChangeDestroyDirection
	AbortDestroy
	StopDestroy
	DropAll
	DropOne
	ReleaseUse
	CancelUse
	SwapHands
	Stab
)

func (c *Client) Dig(action int32, pos model.BlockPos, face byte, sequence int32) error {
	p := packet{41}
	p.vi(action)
	if action < 0 || action > Stab || face > 5 || sequence < 0 || !p.blockPos(pos) {
		return errInvalid
	}
	p = append(p, face)
	p.vi(sequence)
	return c.send(p)
}
func (c *Client) UseItem(hand, sequence int32, rot model.Rotation) error {
	if hand < 0 || hand > 1 || sequence < 0 || !(Position{Rotation: rot}).valid() {
		return errInvalid
	}
	p := packet{67}
	p.vi(hand)
	p.vi(sequence)
	p.rot(rot)
	return c.send(p)
}

type BlockHit struct {
	Pos            model.BlockPos
	Face           int32
	Cursor         model.Vec3
	Inside, Border bool
}

func (c *Client) UseItemOn(hand, sequence int32, hit BlockHit) error {
	p := packet{66}
	p.vi(hand)
	if hand < 0 || hand > 1 || sequence < 0 || hit.Face < 0 || hit.Face > 5 || !p.blockPos(hit.Pos) || !finite(hit.Cursor) {
		return errInvalid
	}
	p.vi(hit.Face)
	for _, x := range [...]float64{hit.Cursor.X, hit.Cursor.Y, hit.Cursor.Z} {
		if math.Abs(x) > 2 {
			return errInvalid
		}
		p.float(float32(x))
	}
	p.bool(hit.Inside)
	p.bool(hit.Border)
	p.vi(sequence)
	return c.send(p)
}
func (c *Client) Attack(id int32) error { return c.sendInts(1, id) }
func (c *Client) Interact(id, hand int32, at model.Vec3, sneaking bool) error {
	p := packet{26}
	p.vi(id)
	p.vi(hand)
	if hand < 0 || hand > 1 || !p.motion(at) {
		return errInvalid
	}
	p.bool(sneaking)
	return c.send(p)
}

// Swing sends protocol 779's empty punch packet.
func (c *Client) Swing() error { return c.send(packet{46}) }
func (c *Client) PickBlock(pos model.BlockPos, includeData bool) error {
	p := packet{36}
	if !p.blockPos(pos) {
		return errInvalid
	}
	p.bool(includeData)
	return c.send(p)
}
func (c *Client) PickEntity(id int32, includeData bool) error {
	p := packet{37}
	p.vi(id)
	p.bool(includeData)
	return c.send(p)
}
func (c *Client) MoveVehicle(pos model.Vec3, rot model.Rotation, onGround bool) error {
	if !(Position{Pos: pos, Rotation: rot}).valid() {
		return errInvalid
	}
	p := packet{34}
	p.vec(pos)
	p.rot(rot)
	p.bool(onGround)
	return c.send(p)
}
func (c *Client) Paddle(left, right bool) error {
	p := packet{35}
	p.bool(left)
	p.bool(right)
	return c.send(p)
}
func (c *Client) Spectate(id uuid.UUID) error { return c.send(append(packet{64}, id[:]...)) }
func (c *Client) SpectatorAction(id int32) error {
	if id < -1 || id == math.MaxInt32 {
		return errInvalid
	}
	return c.sendInts(63, id+1)
}
func (c *Client) StartRidingJump(power int32) error {
	if power < 0 || power > 100 {
		return errInvalid
	}
	return c.commandAction(3, power)
}
func (c *Client) StopRidingJump() error       { return c.commandAction(4, 0) }
func (c *Client) OpenVehicleInventory() error { return c.commandAction(5, 0) }

func (c *Client) ChangeGameMode(mode int32) error {
	if mode < 0 || mode > 3 {
		return errInvalid
	}
	return c.sendInts(5, mode)
}

// Package wire reads the Java values shared by particle options and entity data.
package wire

import (
	"errors"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"math"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid Java entity or particle data")

type Reader struct {
	B   []byte
	Err error
}

func (r *Reader) Check(ok bool) {
	if !ok {
		r.Err = ErrInvalid
	}
}
func (r *Reader) Take(n int) []byte {
	if r.Err != nil || n < 0 || n > len(r.B) {
		r.Err = ErrInvalid
		return nil
	}
	b := r.B[:n:n]
	r.B = r.B[n:]
	return b
}
func (r *Reader) Byte() byte {
	if b := r.Take(1); b != nil {
		return b[0]
	}
	return 0
}
func (r *Reader) Bool() bool { b := r.Byte(); r.Check(b <= 1); return b == 1 }
func (r *Reader) Uint(n int) uint64 {
	var x uint64
	for _, b := range r.Take(n) {
		x = x<<8 | uint64(b)
	}
	return x
}
func (r *Reader) Var(bits int) uint64 {
	var x uint64
	for shift := 0; shift < bits; shift += 7 {
		b := r.Byte()
		if shift+7 >= bits {
			r.Check(int(b) < 1<<(bits-shift))
		}
		x |= uint64(b&127) << shift
		if b < 128 {
			return x
		}
	}
	r.Err = ErrInvalid
	return 0
}
func (r *Reader) Int() int32 { return int32(r.Var(32)) }
func (r *Reader) Count(max int32) int32 {
	n := r.Int()
	if r.Err != nil || n < 0 || n > max {
		r.Err = ErrInvalid
		return 0
	}
	return n
}
func (r *Reader) Float() float32 {
	f := math.Float32frombits(uint32(r.Uint(4)))
	r.Check(f >= -1e9 && f <= 1e9)
	return f
}
func (r *Reader) Double() float64 {
	f := math.Float64frombits(r.Uint(8))
	r.Check(f >= -3.2e7 && f <= 3.2e7)
	return f
}
func (r *Reader) String(max int32) string {
	b := r.Take(int(r.Count(max)))
	r.Check(utf8.Valid(b))
	return string(b)
}
func (r *Reader) Pos() protocol.BlockPos {
	v := int64(r.Uint(8))
	return protocol.BlockPos{int32(v >> 38), int32(v << 52 >> 52), int32(v << 26 >> 38)}
}

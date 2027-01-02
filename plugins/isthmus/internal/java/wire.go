package java

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

const (
	maxFrame  = 1<<21 - 1
	maxPacket = 8 << 20
)

var errInvalid = errors.New("invalid Java packet")

// A failed read consumes no further input. Check err before publishing any result.
// Frame bytes are borrowed until the handler returns. Copy any bytes kept by an event.
type reader struct {
	render   func(any) string
	id       int32
	b        []byte
	err      error
	nodes    int
	retained int
	deep     bool
}

func (r *reader) check(ok bool) {
	if !ok && r.err == nil {
		r.err = errInvalid
	}
}

func (r *reader) done() error { r.check(len(r.b) == 0); return r.err }

func (r *reader) take(n int) []byte {
	r.check(n >= 0 && n <= len(r.b))
	if r.err != nil {
		return nil
	}
	b := r.b[:n]
	r.b = r.b[n:]
	return b
}

func (r *reader) u8() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) bool() bool { v := r.u8(); r.check(v <= 1); return v == 1 }

func (r *reader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

func (r *reader) i32() int32 {
	if b := r.take(4); b != nil {
		return int32(binary.BigEndian.Uint32(b))
	}
	return 0
}

func (r *reader) i64() int64 {
	if b := r.take(8); b != nil {
		return int64(binary.BigEndian.Uint64(b))
	}
	return 0
}

func (r *reader) f32() float32 {
	v := math.Float32frombits(uint32(r.i32()))
	r.check(v >= -math.MaxFloat32 && v <= math.MaxFloat32)
	return v
}

func (r *reader) f64() float64 {
	v := math.Float64frombits(uint64(r.i64()))
	r.check(v >= -math.MaxFloat64 && v <= math.MaxFloat64)
	return v
}

func (r *reader) vec() model.Vec3 { return model.Vec3{X: r.f64(), Y: r.f64(), Z: r.f64()} }

func (r *reader) rot() model.Rotation { return model.Rotation{Yaw: r.f32(), Pitch: r.f32()} }

func (r *reader) uuid() (id uuid.UUID) { copy(id[:], r.take(16)); return }

func (r *reader) variable(bits int) uint64 {
	var v uint64
	for shift := 0; shift < bits; shift += 7 {
		b := r.u8()
		if bits-shift < 7 {
			r.check(b < 1<<(bits-shift))
		}
		v |= uint64(b&127) << shift
		if b < 128 {
			return v
		}
	}
	r.check(false)
	return 0
}

func (r *reader) varint() int32 { return int32(r.variable(32)) }

func (r *reader) count(limit int) int {
	n := int(r.varint())
	r.check(n >= 0 && n <= limit && n <= len(r.b))
	if r.err != nil {
		return 0
	}
	return n
}

func (r *reader) blob(limit int) []byte { return r.take(r.count(limit)) }

func validString(s string, limit int) bool {
	if len(s) > limit*3 || !utf8.ValidString(s) {
		return false
	}
	for _, ch := range s {
		limit--
		if ch > 0xffff {
			limit--
		}
	}
	return limit >= 0
}

func (r *reader) str(limit int) string {
	s := string(r.blob(limit * 3))
	r.check(validString(s, limit))
	return s
}

func (r *reader) profile() (p PlayerInfo) {
	p.Name = r.str(16)
	for range r.count(16) {
		key, v := r.str(64), r.str(32767)
		var signature string
		if r.bool() {
			signature = r.str(1024)
		}
		if key == "textures" {
			p.Textures, p.TextureSignature = v, signature
		}
	}
	return p
}

type packet []byte

func (p *packet) vi(v int32) { *p = binary.AppendUvarint(*p, uint64(uint32(v))) }

func (p *packet) str(s string) { p.vi(int32(len(s))); *p = append(*p, s...) }

func (p *packet) long(v int64) { *p = binary.BigEndian.AppendUint64(*p, uint64(v)) }

func (p *packet) float(v float32) { *p = binary.BigEndian.AppendUint32(*p, math.Float32bits(v)) }

func (p *packet) vec(v model.Vec3) {
	for _, x := range [...]float64{v.X, v.Y, v.Z} {
		p.long(int64(math.Float64bits(x)))
	}
}

func (p *packet) rot(v model.Rotation) { p.float(v.Yaw); p.float(v.Pitch) }

type frameReader struct {
	wire, plain []byte
	compressed  bytes.Reader
	z           io.ReadCloser
}

func frameBuffer(buf *[]byte, n int) []byte {
	// Keep ordinary chunk buffers, not a connection's largest registry or pack.
	if n > 64<<10 {
		return make([]byte, n)
	}
	if cap(*buf) < n {
		*buf = make([]byte, n)
	}
	return (*buf)[:n]
}

func (f *frameReader) read(in *bufio.Reader, threshold int) ([]byte, error) {
	n := 0
	for shift := 0; shift < 21; shift += 7 {
		b, err := in.ReadByte()
		if err != nil {
			return nil, err
		}
		n |= int(b&127) << shift
		if b >= 128 {
			continue
		}
		if n == 0 {
			return nil, errInvalid
		}
		body := frameBuffer(&f.wire, n)
		if _, err = io.ReadFull(in, body); err != nil {
			return nil, err
		}
		if threshold < 0 {
			return body, nil
		}
		r := reader{b: body}
		size := int(r.varint())
		if r.err != nil || len(r.b) == 0 || size < 0 || size > maxPacket {
			return nil, errInvalid
		}
		if size == 0 {
			return r.b, nil
		}
		if size < threshold {
			return nil, errInvalid
		}
		f.compressed.Reset(r.b)
		if f.z == nil {
			f.z, err = zlib.NewReader(&f.compressed)
		} else {
			err = f.z.(zlib.Resetter).Reset(&f.compressed, nil)
		}
		if err != nil {
			return nil, err
		}
		// Read past the declared size to check the checksum and reject extra output.
		data := frameBuffer(&f.plain, size+1)
		n, err = io.ReadFull(f.z, data)
		closeErr := f.z.Close()
		remaining := f.compressed.Len()
		f.compressed.Reset(nil)
		if err != io.ErrUnexpectedEOF || n != size || closeErr != nil || remaining != 0 {
			return nil, errInvalid
		}
		return data[:size], nil
	}
	return nil, errInvalid
}

func appendFrame(dst []byte, body packet, threshold int) ([]byte, error) {
	if len(body) == 0 || len(body) > maxPacket {
		return nil, errInvalid
	}
	var prefixBuf [8]byte
	prefix := prefixBuf[:0]
	if threshold >= 0 {
		if len(body) >= threshold {
			prefix = binary.AppendUvarint(prefix, uint64(uint32(len(body))))
			var out bytes.Buffer
			z := zlib.NewWriter(&out)
			if _, err := z.Write(body); err != nil {
				return nil, err
			}
			if err := z.Close(); err != nil {
				return nil, err
			}
			body = out.Bytes()
		} else {
			prefix = append(prefix, 0)
		}
	}
	n := len(prefix) + len(body)
	if n > maxFrame {
		return nil, errInvalid
	}
	dst = binary.AppendUvarint(dst, uint64(uint32(n)))
	dst = append(dst, prefix...)
	return append(dst, body...), nil
}

func frame(body packet, threshold int) (packet, error) {
	out, err := appendFrame(make([]byte, 0, len(body)+4), body, threshold)
	return packet(out), err
}

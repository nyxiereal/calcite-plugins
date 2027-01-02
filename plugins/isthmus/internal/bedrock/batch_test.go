package bedrock

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type recorder struct {
	transport
	ctx    context.Context
	cancel context.CancelFunc
	wrote  chan []byte
}

func (r *recorder) Write(b []byte) (int, error) { r.wrote <- bytes.Clone(b); return len(b), nil }
func (r *recorder) Context() context.Context    { return r.ctx }
func (r *recorder) BatchHeader() []byte         { return nil }
func (r *recorder) DisableEncryption() bool     { return true }
func (r *recorder) Abort() error                { r.cancel(); return nil }

func TestTickTravelsTogether(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	r := &recorder{ctx: ctx, cancel: cancel, wrote: make(chan []byte, 16)}
	p := newPlayer(r)
	for range 100 {
		if err := p.enqueue(outgoing{data: bytes.Repeat([]byte{7}, 20)}); err != nil {
			t.Fatal(err)
		}
	}
	go p.writeLoop()
	first := <-r.wrote
	n := 0
	if err := packet.NewDecoder(batchReader{&reply{data: first}}).DecodeFunc(func(data []byte) error {
		n++
		if len(data) != 20 {
			t.Error(len(data))
		}
		return nil
	}); err != nil || n != 100 {
		t.Fatal(n, err)
	}
	select {
	case b := <-r.wrote:
		t.Fatalf("a second message with %d bytes", len(b))
	case <-time.After(50 * time.Millisecond):
	}
	if packets, size := p.SendQueue(); packets != 0 || size != 0 {
		t.Fatal(packets, size)
	}
}

type reply struct {
	transport
	data []byte
}

func (r *reply) ReadPacket() ([]byte, error) { return r.data, nil }
func (r *reply) BatchHeader() []byte         { return nil }
func (r *reply) DisableEncryption() bool     { return true }

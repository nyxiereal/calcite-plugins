package session

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// The fake peer runs in the test goroutine. Use the actual Java client so
// its phase, teleport sequence and outbound validators remain in the path.
func TestSessionJavaWire(t *testing.T) {
	var listener net.Listener
	for port := 27149; port >= 27100; port-- {
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			listener = l
			break
		}
	}
	if listener == nil {
		t.Fatal("no free local test port")
	}
	defer listener.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.UUID{1}
	d := driveSession(t, nil)
	d.bed.Identity = model.Identity{Name: "Test", UUID: id, Address: "127.0.0.1"}
	d.config.JavaAddress, d.config.VelocitySecret = listener.Addr().String(), "local test"
	must(d.dial())
	client := d.java
	defer client.Close()
	conn, err := listener.Accept()
	must(err)
	defer conn.Close()
	must(conn.SetDeadline(time.Now().Add(5 * time.Second)))
	in := bufio.NewReader(conn)
	read := func(want byte) []byte {
		t.Helper()
		n, err := binary.ReadUvarint(in)
		must(err)
		if n == 0 || n > 32767 {
			t.Fatalf("frame length %d", n)
		}
		body := make([]byte, n)
		_, err = io.ReadFull(in, body)
		must(err)
		if body[0] != want {
			t.Fatalf("unexpected Java packet %d, want %d", body[0], want)
		}
		return body[1:]
	}
	send := func(body []byte) {
		t.Helper()
		_, err := conn.Write(append(binary.AppendUvarint(nil, uint64(len(body))), body...))
		must(err)
	}
	next := func() java.Event {
		t.Helper()
		select {
		case e, ok := <-client.Events():
			if !ok {
				t.Fatal(client.Err())
			}
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no Java event")
		}
		return nil
	}
	read(0)
	read(0)
	send([]byte("\x04\x00\x14velocity:player_info\x04"))
	read(2)
	login := append([]byte{2}, id[:]...)
	login = append(login, "\x04Test\x00"...)
	send(append(login, make([]byte, 17)...))
	read(3)
	read(0)
	send([]byte("\x07\x18minecraft:dimension_type\x01\x05world\x01\x0a\x03\x00\x05min_y\xff\xff\xff\xc0\x03\x00\x06height\x00\x00\x01\x80\x00"))
	send([]byte{3})
	read(3)
	join := make([]byte, 13)
	join[0], join[4], join[8], join[9] = 51, 7, 3, 3
	join = append(join, "\x00\x05world"...)
	send(append(join, make([]byte, 8)...))
	d.handle(next().(java.Joined))
	read(13)
	// Inputs before terrain, even valid ones, must not reach the server.
	d.inputPacket(1, 1)
	d.inputPacket(3, 5)
	d.handle(java.Health{Health: 0})
	d.spawn()
	read(44)
	if data := read(22); string(data) != "\x12minecraft:registerfloodgate:form" {
		t.Fatalf("channel registration %q", data)
	}
	d.inputPacket(10, 0)
	if data := read(12); !bytes.Equal(data, []byte{0}) {
		t.Fatal("missing respawn request after zero-health join", data)
	}
	d.handle(java.Health{Health: 20})
	send(append([]byte("\x19\x0efloodgate:form\x01\x12\x34"), `{"type":"modal","title":"Ready","content":"Play?","button1":"Yes","button2":"No"}`...))
	d.handle(next().(java.CustomPayload))
	d.dispatch(&packet.ModalFormResponse{FormID: d.rules.formID, ResponseData: p.Option([]byte("true"))})
	if data := read(22); string(data) != "\x0efloodgate:form\x12\x34true" {
		t.Fatalf("form response %q", data)
	}
	var stamp int64
	d.writePacket = func(pk packet.Packet) error {
		d.rules.check(pk)
		if v, ok := pk.(*packet.NetworkStackLatency); ok {
			stamp = v.Timestamp
		}
		return nil
	}
	send([]byte("\x2eabcdefgh"))
	d.handle(next().(java.KeepAlive))
	d.dispatch(&packet.NetworkStackLatency{Timestamp: stamp})
	if data := read(28); string(data) != "abcdefgh" || stamp <= 0 {
		t.Fatal("keepalive", stamp, data)
	}
	// Non-finite movement, oversized text and invalid slots must not produce packets.
	for _, n := range []byte{3, 4, 5, 6} {
		d.inputPacket(0, n)
	}
	for _, n := range []byte{0, 4, 5, 7} {
		d.inputPacket(1, n)
	}
	d.inputPacket(3, 6)
	d.inputPacket(3, 5)
	if data := read(54); !bytes.Equal(data, []byte{0, 8}) {
		t.Fatalf("slot %x", data)
	}
	d.inputPacket(1, 1)
	if data := read(9); len(data) != 28 || !bytes.HasPrefix(data, []byte("\x05Hello")) {
		t.Fatalf("bad unsigned chat of length %d", len(data))
	}
	d.inputPacket(2, 3)
	if data := read(7); !bytes.Equal(data, []byte("\x04list")) {
		t.Fatalf("command %q", data)
	}
	d.inputPacket(0, 1)
	if data := read(31); len(data) != 33 || data[32] > 3 {
		t.Fatal("invalid position and rotation")
	}
	read(13)
	d.inputPacket(5, 0)
	if !d.rules.screen || !d.inventory.own.opened {
		t.Fatal("inventory did not open")
	}
	d.inputPacket(6, 6) // Bedrock closes a player inventory with window 255.
	if d.rules.screen || d.inventory.own.opened || !bytes.Equal(read(19), []byte{0}) {
		t.Fatal("window 255 did not close inventory")
	}
	d.dispatch(worldReset{})
	d.ready = false
	release := &packet.PlayerAuthInput{InputData: p.NewInputFlags(packet.InputFlagCount)}
	release.InputData.Set(packet.InputFlagStopSneaking)
	d.receive(release, d.moves)
	d.ready = true
	d.inputPacket(0, 0)
	if data := read(43); !bytes.Equal(data, []byte{0}) {
		t.Fatal("missing initial input after world change", data)
	}
	read(31)
	read(13)
	// A batch with nine columns still queued after a tick must wait for credit.
	send([]byte{13})
	for i := range int32(17) {
		pos := model.ChunkPos{X: i%5 - 2, Z: i/5 - 2}
		d.handle(java.Chunk{Column: &model.Column{Pos: pos, Sections: make([]model.Section, 24)}})
	}
	send([]byte{12, 17})
	d.handle(next().(java.ChunkBatch))
	d.drainTerrain()
	if d.terrain.batches != 1 || len(d.terrain.replay) != 9 {
		t.Fatal("released a batch while the terrain queue was full")
	}
	d.drainTerrain()
	if data := read(11); !bytes.Equal(data, []byte{0x3f, 0x80, 0, 0}) {
		t.Fatalf("expected one chunk per tick after congestion, got %x", data)
	}
	send([]byte{13})
	send([]byte{12, 0})
	d.handle(next().(java.ChunkBatch))
	send([]byte{121})
	d.handle(next().(java.Reconfiguring))
	if d.terrain.batches != 0 || len(d.terrain.replay) != 0 {
		t.Fatal("carried terrain credit across reconfiguration")
	}
	read(16)
	read(0)
	d.inputPacket(1, 1)
	d.inputPacket(0, 1)
	send([]byte{4, 1, 2, 3, 4, 5, 6, 7, 8})
	if data := read(4); !bytes.Equal(data, []byte{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatal("configuration keepalive")
	}
	must(d.err)
	must(client.Close())
	select {
	case _, ok := <-client.Events():
		if ok {
			t.Fatal("unexpected queued event")
		}
	case <-time.After(time.Second):
		t.Fatal("Java reader survived Close")
	}
}

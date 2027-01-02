package bedrock

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/time/rate"
)

const (
	maxBatch        = 2 << 20
	maxPacket       = 128 << 10
	maxSendBytes    = 8 << 20
	maxSendPackets  = 2048
	maxBatchPackets = 128

	batchDelay   = 4 * time.Millisecond
	batchBytes   = 64 << 10
	batchPackets = 512
)

var (
	clientPackets = packet.NewClientPool()
	errLimit      = errors.New("Bedrock packet limit exceeded")
)

// ClientData is untrusted. Never forward a client-supplied server address or identity.
type ClientData struct {
	LanguageCode     string
	CurrentInputMode int
	MaxViewDistance  int
	DeviceOS         protocol.DeviceOS
	DeviceModel      string
	Skin             protocol.Skin `json:"-"`
}

type transport interface {
	io.ReadWriteCloser
	Context() context.Context
	ReadPacket() ([]byte, error)
	BatchHeader() []byte
	DisableEncryption() bool
	Abort() error
	PublicKey() *ecdsa.PublicKey
}

type Player struct {
	Identity   model.Identity
	ClientData ClientData
	conn       transport
	dec        *packet.Decoder
	enc        *packet.Encoder
	rate       *rate.Limiter
	batch      [][]byte
	send       chan outgoing
	queued     atomic.Int64
	shield     atomic.Int32
	radius     atomic.Int32
	started    atomic.Bool
	runtimeID  uint64
	spawnMu    sync.Mutex
	spawned    bool
	spawnTimer *time.Timer
	cause      atomic.Pointer[error]
	rejected   atomic.Pointer[rejection]
}

// rejection is the last packet of ours that the game said it can't read.
type rejection struct {
	at   time.Time
	text string
}

// fail keeps the first reason, as closing makes every later read and write fail too.
func (p *Player) fail(err error) {
	if !errors.Is(err, net.ErrClosed) && p.Context().Err() == nil {
		p.cause.CompareAndSwap(nil, &err)
	}
}

// Ended says how the client's side of the connection went away, for the log.
func (p *Player) Ended() string {
	// Phones drop the connection when the player switches to another app, so the device helps to explain it.
	ended := fmt.Sprintf("%s, device %d", p.ended(), p.ClientData.DeviceOS)
	if r := p.rejected.Load(); r != nil {
		ended += fmt.Sprintf("; %s before that, its game rejected %s", time.Since(r.at).Round(100*time.Millisecond), r.text)
	}
	return ended
}

func (p *Player) ended() string {
	if err := p.cause.Load(); err != nil && errors.Is(*err, io.EOF) {
		return "the client said goodbye"
	}
	if c, ok := p.conn.(*peer); ok {
		if reason := c.reason.Load(); reason != nil {
			return *reason
		}
	}
	return "the connection ended"
}

// Cause says why the bridge ended the connection. It is nil if the client left or the network failed.
func (p *Player) Cause() error {
	if err := p.cause.Load(); err != nil && !errors.Is(*err, io.EOF) {
		return *err
	}
	return nil
}

type outgoing struct {
	data       []byte
	disconnect bool
}

// Limit wire size before decompression, including the first uncompressed batch.
type batchReader struct{ transport }

func (r batchReader) ReadPacket() ([]byte, error) {
	b, err := r.transport.ReadPacket()
	if len(b) > maxBatch {
		return nil, errLimit
	}
	return b, err
}

func newPlayer(c transport) *Player {
	return &Player{
		conn: c, dec: packet.NewDecoder(batchReader{c}), enc: packet.NewEncoder(c),
		rate: rate.NewLimiter(200, 400), send: make(chan outgoing, maxSendPackets),
	}
}

func (p *Player) Context() context.Context { return p.conn.Context() }
func (p *Player) Close() error             { return p.conn.Abort() }

// ChunkRadius returns the negotiated view distance after StartGame.
func (p *Player) ChunkRadius() int { return int(p.radius.Load()) }

// ReadPacket has one reader. Backpressure stops at one decoded batch.
func (p *Player) ReadPacket() (packet.Packet, error) {
	pk, err := p.read(false)
	if err != nil {
		p.fail(err)
		_ = p.Close()
		return nil, err
	}
	switch pk := pk.(type) {
	case *packet.PacketViolationWarning:
		p.rejected.Store(&rejection{time.Now(), fmt.Sprintf("packet %d, severity %d, %s", pk.PacketID, pk.Severity, quote(pk.ViolationContext))})
	case *packet.SetLocalPlayerAsInitialised:
		p.spawnMu.Lock()
		if p.spawned && pk.EntityRuntimeID == p.runtimeID {
			p.spawnTimer.Stop()
		}
		p.spawnMu.Unlock()
	}
	return pk, nil
}

func (p *Player) read(allowLogin bool) (pk packet.Packet, err error) {
	// gophertunnel readers signal malformed fields by panicking.
	defer func() {
		if recover() != nil {
			pk = nil
			err = errors.New("malformed Bedrock packet")
		}
	}()
	if len(p.batch) == 0 {
		if !p.rate.Allow() {
			return nil, errLimit
		}
		err = p.dec.DecodeFunc(func(data []byte) error {
			if len(data) == 0 || len(data) > maxBatch || len(p.batch) >= maxBatchPackets || !p.rate.AllowN(time.Now(), 1+len(data)/(8<<10)) {
				return errLimit
			}
			if len(data) > maxPacket && data[0] != packet.IDPlayerSkin && (!allowLogin || len(p.batch) > 0 || data[0] != packet.IDLogin) {
				return errLimit
			}
			p.batch = append(p.batch, bytes.Clone(data))
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(p.batch) == 0 {
			return nil, errLimit
		}
	}
	buf := bytes.NewBuffer(p.batch[0])
	p.batch[0] = nil
	p.batch = p.batch[1:]
	var header packet.Header
	if err := header.Read(buf); err != nil {
		return nil, err
	}
	if header.PacketID == packet.IDDisconnect {
		return nil, io.EOF
	}
	if header.PacketID == packet.IDLogin && !allowLogin {
		return nil, errLogin
	}
	factory := clientPackets[header.PacketID]
	if factory == nil || header.SenderSubClient != 0 || header.TargetSubClient != 0 {
		return nil, fmt.Errorf("unsupported Bedrock packet %d", header.PacketID)
	}
	if header.PacketID == packet.IDPlayerSkin {
		return p.skinUpdate(buf), nil
	}
	pk = factory()
	pk.Marshal(protocol.NewReader(buf, p.shield.Load(), true))
	if buf.Len() != 0 {
		return nil, errors.New("trailing packet data")
	}
	return pk, nil
}

// A malformed cosmetic must not terminate an otherwise valid login.
func (p *Player) skinUpdate(buf *bytes.Buffer) (out *packet.PlayerSkin) {
	out = &packet.PlayerSkin{UUID: p.Identity.UUID}
	defer func() {
		if recover() != nil {
			out.Skin = skin.Default()
		}
	}()
	var change packet.PlayerSkin
	change.Marshal(protocol.NewReader(buf, p.shield.Load(), true))
	if buf.Len() != 0 {
		out.Skin = skin.Default()
	} else {
		out.Skin, _ = skin.FromBedrock(change.Skin)
	}
	return out
}

func (p *Player) marshal(pk packet.Packet) (data []byte, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("cannot encode Bedrock packet %d", pk.ID())
		}
	}()
	var b bytes.Buffer
	h := packet.Header{PacketID: pk.ID()}
	if err = h.Write(&b); err != nil {
		return nil, err
	}
	pk.Marshal(protocol.NewWriter(&b, p.shield.Load()))
	if b.Len() > maxSendBytes {
		return nil, errLimit
	}
	return b.Bytes(), nil
}

// SendQueue counts pending packets and estimates the bytes still awaiting
// delivery, including the batch being written and unacknowledged SCTP data.
func (p *Player) SendQueue() (packets int, bytes int64) {
	if p == nil {
		return 0, 0
	}
	bytes = p.queued.Load()
	if c, ok := p.conn.(*peer); ok {
		bytes += int64(c.data.BufferedAmount())
	}
	return len(p.send), bytes
}

// Keep each batch short while a slow link drains. One packet can exceed this target.
func (p *Player) batchLimit() int {
	if p != nil {
		if c, ok := p.conn.(*peer); ok && c.slow.Load() {
			return 16 << 10
		}
	}
	return batchBytes
}

// Backlogged leaves room for corrections and control traffic after four batches.
func (p *Player) Backlogged() bool {
	packets, n := p.SendQueue()
	return packets >= 128 || n >= int64(4*p.batchLimit())
}

// WritePacket copies the packet before returning. Disconnect slow readers instead of
// letting one connection stall the caller or queue unlimited SCTP writes.
func (p *Player) WritePacket(pk packet.Packet) error {
	_, cosmetic := pk.(*packet.PlayerSkin)
	if cosmetic && p.Backlogged() {
		return nil
	}
	data, err := p.marshal(pk)
	if err != nil {
		return err
	}
	if err = p.enqueue(outgoing{data: data}); err != nil {
		if cosmetic && errors.Is(err, errLimit) {
			return nil
		}
		p.fail(err)
		_ = p.Close()
	}
	return err
}

func (p *Player) enqueue(out outgoing) error {
	if p.Context().Err() != nil {
		return net.ErrClosed
	}
	n := int64(len(out.data))
	if p.queued.Add(n) <= maxSendBytes {
		select {
		case <-p.Context().Done():
			p.queued.Add(-n)
			return net.ErrClosed
		case p.send <- out:
			return nil
		default:
		}
	}
	p.queued.Add(-n)
	return errLimit
}

func (p *Player) writeLoop() {
	defer p.Close()
	var batch [][]byte
	for {
		select {
		case <-p.Context().Done():
			return
		case out := <-p.send:
			// Java sends a tick in many small packets. Together they compress to a fraction, and need far fewer
			// network packets that can get lost and hold up everything after them.
			limit := p.batchLimit()
			if !out.disconnect && len(out.data) < limit {
				time.Sleep(batchDelay)
			}
			batch, size := append(batch[:0], out.data), len(out.data)
			for !out.disconnect && size < limit && len(batch) < batchPackets {
				select {
				case out = <-p.send:
					batch = append(batch, out.data)
					size += len(out.data)
					continue
				default:
				}
				break
			}
			err := p.enc.Encode(batch)
			clear(batch)
			p.queued.Add(-int64(size))
			if err != nil {
				return
			}
			if out.disconnect {
				_ = p.conn.Close()
				return
			}
		}
	}
}

func (p *Player) Disconnect(reason string) error {
	data, err := p.marshal(&packet.Disconnect{Message: reason, Reason: packet.DisconnectReasonKicked})
	if err == nil {
		err = p.enqueue(outgoing{data: data, disconnect: true})
	}
	if err != nil {
		_ = p.Close()
		return err
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-p.Context().Done():
		return nil
	case <-timer.C:
		return p.Close()
	}
}

// During login there is one writer and a deadline spanning ICE and resource packs.
func (p *Player) sendLogin(pks ...packet.Packet) error {
	var batch [][]byte
	for _, pk := range pks {
		data, err := p.marshal(pk)
		if err != nil {
			return err
		}
		batch = append(batch, data)
	}
	return p.enc.Encode(batch)
}

func (p *Player) login(ctx context.Context, auth *authenticator, address string) error {
	first, err := p.ReadPacket()
	if err != nil {
		return err
	}
	settings, ok := first.(*packet.RequestNetworkSettings)
	if !ok || settings.ClientProtocol != protocol.CurrentProtocol || len(p.batch) != 0 {
		return errLogin
	}
	compression := packet.DefaultCompression
	if err := p.sendLogin(&packet.NetworkSettings{CompressionAlgorithm: compression.EncodeCompression(), CompressionThreshold: 256}); err != nil {
		return err
	}
	p.enc.EnableCompression(compression, 256)
	p.dec.EnableCompression(compression, maxBatch)
	second, err := p.read(true)
	if err != nil {
		return err
	}
	login, ok := second.(*packet.Login)
	if !ok {
		return errLogin
	}
	p.Identity, p.ClientData, err = auth.login(ctx, login.ConnectionRequest, p.conn.PublicKey(), address)
	if err != nil {
		return err
	}
	if err := p.sendLogin(&packet.PlayStatus{Status: packet.PlayStatusLoginSuccess}, &packet.ResourcePacksInfo{}); err != nil {
		return err
	}
	for range 8 {
		pk, err := p.ReadPacket()
		if err != nil {
			return err
		}
		switch r := pk.(type) {
		case *packet.ClientCacheStatus:
			continue
		case *packet.ResourcePackClientResponse:
			switch r.Response {
			case packet.PackResponseCompleted:
				return nil
			case packet.PackResponseAllPacksDownloaded:
				if err := p.sendLogin(&packet.ResourcePackStack{BaseGameVersion: protocol.CurrentVersion}); err != nil {
					return err
				}
			default:
				return errLogin
			}
		default:
			return errLogin
		}
	}
	return errLimit
}

package java

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

const Protocol = 779

// Address is the Calcite host:port. Host overrides only the handshake host.
// Identity must already be verified. Secret is the shared Velocity secret.
type Options struct {
	// A non-nil cookie jar requests a transfer handshake, even when empty.
	Cookies       map[string][]byte
	Address, Host string
	Identity      model.Identity
	Secret        string
	ViewDistance  int
	Locale        string
	Render        func(any) string
	// ForwardPing hands play keepalives to the session. Configuration always replies locally.
	ForwardPing bool
	// ManualChunkAck transfers batch acknowledgements to the consumer of ChunkBatch.
	ManualChunkAck bool
}

// ErrNotPlaying means the player has not joined yet or is being reconfigured.
var ErrNotPlaying = errors.New("Java client outside play")

type Client struct {
	conn      net.Conn
	events    chan Event
	done      chan struct{}
	closeOnce sync.Once
	err       error

	// Writes, state transitions and the position used by relative teleports are atomic.
	mu          sync.Mutex
	writeBuf    []byte
	threshold   int
	playing     bool
	configuring bool
	position    Position
	entityID    int32
	sprint      bool
	settings    packet
}

// Dial starts login. Wait for Joined before sending play packets. ctx bounds dialing only.
func Dial(ctx context.Context, o Options) (*Client, error) {
	host, port, err := net.SplitHostPort(o.Address)
	if err != nil {
		return nil, err
	}
	if o.Host == "" {
		o.Host = host
	}
	if o.ViewDistance == 0 {
		o.ViewDistance = 8
	}
	if o.Locale == "" {
		o.Locale = "en_us"
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || !validString(o.Host, 1024) || o.Secret == "" {
		return nil, errors.New("invalid Java connection options")
	}
	if len(o.Identity.Properties) > 16 {
		return nil, errInvalid
	}
	total := 0
	for _, prop := range o.Identity.Properties {
		total += len(prop.Name) + len(prop.Value) + len(prop.Signature)
		if total > 1<<20-1024 || !validString(prop.Name, 64) || !validString(prop.Value, 32767) || !validString(prop.Signature, 1024) {
			return nil, errInvalid
		}
	}
	o.Identity.Properties = append([]model.Property(nil), o.Identity.Properties...)
	name := o.Identity.Name
	if net.ParseIP(o.Identity.Address) == nil || name == "" || !validString(name, 16) || strings.Contains(name, " ") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, errors.New("invalid forwarded identity")
	}
	// Calcite checks the hello for printable ASCII before asking Velocity for the real name.
	if strings.IndexFunc(name, func(ch rune) bool { return ch >= 127 }) >= 0 {
		name = fmt.Sprintf("%x", o.Identity.UUID[8:])
	}

	settings, err := clientSettings(o.Locale, o.ViewDistance)
	if err != nil {
		return nil, err
	}
	cookies, err := copyCookies(o.Cookies)
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", o.Address)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn, events: make(chan Event, 8192), done: make(chan struct{}), threshold: -1, settings: settings}
	p := packet{0}
	p.vi(Protocol)
	p.str(o.Host)
	intent := byte(2)
	if o.Cookies != nil {
		intent = 3
	}
	p = append(p, byte(n>>8), byte(n), intent)
	hello := packet{0}
	hello.str(name)
	hello = append(hello, o.Identity.UUID[:]...)
	if err = c.write(p, hello); err != nil {
		c.Close()
		return nil, err
	}
	s := session{Client: c, phase: login, cookies: cookies, identity: o.Identity, secret: o.Secret, requested: -1, forwardPing: o.ForwardPing, manualChunkAck: o.ManualChunkAck}
	go s.run(o.Render)
	return c, nil
}

// Events closes on disconnect or queue overflow. Check Err after draining it.
func (c *Client) Events() <-chan Event { return c.events }

// Err reports the terminal error once Events has closed.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() { close(c.done); err = c.conn.Close() })
	return err
}

// Only the reader sends events. len(events) tells us which charges are still
// pending, even when the consumer takes a value during this calculation.
const maxEventBytes = 64 << 20

var ErrEventQueueFull = errors.New("Java event queue full: consumer fell behind")

func (s *session) emit(e Event) error {
	if s.charges == nil {
		s.charges = make([]int, cap(s.events))
	}
	pending := len(s.events)
	if pending == cap(s.events) {
		return ErrEventQueueFull
	}
	for s.queued > pending {
		s.queuedBytes -= s.charges[s.head]
		s.head = (s.head + 1) % len(s.charges)
		s.queued--
	}
	// Charge decoded columns separately because air and solid sections have identical wire sizes.
	size := 256 + s.packetBytes*4
	s.packetBytes = 0
	switch v := e.(type) {
	case Chunk:
		size += len(v.Column.Sections)*32 + len(v.Column.BlockEntities)*48
		for _, section := range v.Column.Sections {
			size += section.Blocks.Bytes() + section.Biomes.Bytes()
		}
	case Joined:
		size += s.registryBytes + s.tagBytes
	case Commands:
		size += len(v.Nodes) * 192
	case Advancements:
		size += len(v.Added) * 128
	case EntityMetadata:
		size += len(v.Data)
	case PlayerInfo:
		size += len(v.Textures) + len(v.TextureSignature) + len(v.DisplayName)
	case Transfer:
		for k, data := range v.Cookies {
			size += len(k) + len(data)
		}
	}
	if size > maxEventBytes-s.queuedBytes {
		return ErrEventQueueFull
	}
	select {
	case s.events <- e:
		s.charges[(s.head+s.queued)%len(s.charges)] = size
		s.queued++
		s.queuedBytes += size
		return nil
	case <-s.done:
		return net.ErrClosed
	default:
		return ErrEventQueueFull
	}
}

func (c *Client) write(packets ...packet) error {
	if len(packets) == 0 {
		return nil
	}
	buf := c.writeBuf[:0]
	for _, p := range packets {
		var err error
		buf, err = appendFrame(buf, p, c.threshold)
		if err != nil {
			return err
		}
	}
	if cap(buf) <= 64<<10 {
		c.writeBuf = buf[:0]
	}
	err := c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err == nil {
		_, err = c.conn.Write(buf)
	}
	if err != nil {
		if c.err == nil && !errors.Is(err, net.ErrClosed) {
			c.err = err
		}
		c.Close()
		return err
	}
	return nil
}

func (c *Client) send(p ...packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.playing {
		return ErrNotPlaying
	}
	return c.write(p...)
}

func (s *session) run(render func(any) string) {
	defer close(s.events)
	defer s.Close()
	in := bufio.NewReader(s.conn)
	var frames frameReader
	for {
		deadline := 45 * time.Second
		if s.phase != play {
			deadline = 2 * time.Minute
		}
		err := s.conn.SetReadDeadline(time.Now().Add(deadline))
		var data []byte
		if err == nil {
			data, err = frames.read(in, s.threshold)
		}
		if err == nil {
			r := reader{b: data, render: render}
			id := r.varint()
			r.check(id >= 0)
			phase := s.phase
			if err = r.err; err == nil {
				err = s.handle(id, &r)
			}
			if err != nil {
				err = fmt.Errorf("Java %s packet %d: %w", phase, id, err)
			}
		}
		if err != nil {
			s.mu.Lock()
			s.playing, s.configuring = false, false
			if s.err == nil && !errors.Is(err, net.ErrClosed) {
				s.err = err
			}
			s.mu.Unlock()
			return
		}
	}
}

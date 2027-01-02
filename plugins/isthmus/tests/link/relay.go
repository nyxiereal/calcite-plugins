// Package link measures how the bridge behaves on the connections phones really have.
package link

import (
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// condition describes one simulated connection. Delay, jitter and loss apply to each direction.
type condition struct {
	name                 string
	ports                [2]uint16 // source ports of the client that gets this condition
	delay, jitter        time.Duration
	loss                 float64
	rate                 int // bytes per second towards the client, 0 for no limit
	pauseEvery, pauseFor time.Duration
	outageAt, outageFor  time.Duration // nothing arrives in either direction
	rebindAt             time.Duration // the client's public address changes, as from Wi-Fi to mobile data
}

// relay stands between all clients and the bridge's UDP port.
type relay struct {
	conn       *net.UDPConn
	target     *net.UDPAddr
	conditions []condition
	mu         sync.Mutex
	flows      map[string]*flow
}

type flow struct {
	condition
	relay    *relay
	client   *net.UDPAddr
	up       atomic.Pointer[net.UDPConn]
	start    time.Time // the scheduled events count from here
	armed    atomic.Bool
	armedAt  atomic.Int64
	lanes    [2]lane // to the bridge, to the client
	received atomic.Int64
}

type lane struct {
	mu   sync.Mutex
	rng  *rand.Rand
	free time.Time
	last time.Time
	q    chan delivery
}

type delivery struct {
	at   time.Time
	data []byte
}

func newRelay(listen, target string, conditions []condition) (*relay, error) {
	l, err := net.ResolveUDPAddr("udp4", listen)
	if err != nil {
		return nil, err
	}
	t, err := net.ResolveUDPAddr("udp4", target)
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP("udp4", l)
	if err != nil {
		return nil, err
	}
	_ = c.SetReadBuffer(4 << 20)
	r := &relay{conn: c, target: t, conditions: conditions, flows: make(map[string]*flow)}
	go r.serve()
	return r, nil
}

func (r *relay) serve() {
	b := make([]byte, 65536)
	for {
		n, from, err := r.conn.ReadFromUDP(b)
		if err != nil {
			return
		}
		r.mu.Lock()
		f := r.flows[from.String()]
		if f == nil {
			f = r.open(from)
			r.flows[from.String()] = f
		}
		r.mu.Unlock()
		if f != nil {
			f.pass(0, b[:n])
		}
	}
}

func (r *relay) open(from *net.UDPAddr) *flow {
	for i, c := range r.conditions {
		if uint16(from.Port) < c.ports[0] || uint16(from.Port) > c.ports[1] {
			continue
		}
		f := &flow{condition: c, relay: r, client: from, start: time.Now()}
		for n := range f.lanes {
			f.lanes[n].rng = rand.New(rand.NewPCG(uint64(i+1), uint64(n+1)))
			f.lanes[n].q = make(chan delivery, 1<<16)
		}
		if f.connect() != nil {
			return nil
		}
		go f.deliver(0, func(b []byte) { _, _ = f.up.Load().Write(b) })
		go f.deliver(1, func(b []byte) { f.received.Add(int64(len(b))); _, _ = r.conn.WriteToUDP(b, from) })
		return f
	}
	return nil
}

// connect gives the flow a new source address towards the bridge.
func (f *flow) connect() error {
	c, err := net.DialUDP("udp4", nil, f.relay.target)
	if err != nil {
		return err
	}
	_ = c.SetReadBuffer(4 << 20)
	old := f.up.Swap(c)
	go func() {
		b := make([]byte, 65536)
		for {
			n, err := c.Read(b)
			if err == nil {
				f.pass(1, b[:n])
			} else if f.up.Load() != c {
				return
			} else {
				time.Sleep(20 * time.Millisecond) // ICMP refusals during a restart
			}
		}
	}()
	if old != nil {
		_ = old.Close() // what the bridge still sends to the old address is lost
	}
	return nil
}

// arm starts the clock of outages and address changes, once the client has settled.
func (r *relay) arm(port uint16) *flow {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *flow
	for _, f := range r.flows {
		if f != nil && f.ports[0] <= port && port <= f.ports[1] && (found == nil || f.received.Load() > found.received.Load()) {
			found = f
		}
	}
	if found != nil && !found.armed.Swap(true) {
		found.armedAt.Store(time.Now().UnixNano())
		if found.rebindAt > 0 {
			time.AfterFunc(found.rebindAt, func() { _ = found.connect() })
		}
	}
	return found
}

func (f *flow) pass(direction int, b []byte) {
	l := &f.lanes[direction]
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if f.outageFor > 0 && f.armed.Load() {
		if since := now.Sub(time.Unix(0, f.armedAt.Load())); since >= f.outageAt && since < f.outageAt+f.outageFor {
			return
		}
	}
	if l.rng.Float64() < f.loss {
		return
	}
	at := now
	if direction == 1 && f.rate > 0 {
		if l.free.Before(now) {
			l.free = now
		}
		if l.free.Sub(now) > 300*time.Millisecond {
			return // the router's buffer is full
		}
		l.free = l.free.Add(time.Duration(float64(len(b)) / float64(f.rate) * float64(time.Second)))
		at = l.free
	}
	at = at.Add(f.delay)
	if f.jitter > 0 {
		at = at.Add(time.Duration(l.rng.Int64N(int64(f.jitter))))
	}
	if f.pauseEvery > 0 {
		// The radio sleeps. Everything arrives together when it wakes up.
		if in := at.Sub(f.start) % f.pauseEvery; in >= f.pauseEvery-f.pauseFor {
			at = at.Add(f.pauseEvery - in)
		}
	}
	if at.Before(l.last) {
		at = l.last // mobile networks keep the order
	}
	l.last = at
	select {
	case l.q <- delivery{at, append([]byte(nil), b...)}:
	default:
	}
}

func (f *flow) deliver(direction int, send func([]byte)) {
	for d := range f.lanes[direction].q {
		time.Sleep(time.Until(d.at))
		send(d.data)
	}
}

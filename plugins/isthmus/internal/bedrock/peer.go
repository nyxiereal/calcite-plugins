package bedrock

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/pion/ice/v5"
	"github.com/pion/logging"
	"github.com/pion/stun/v5"
	"github.com/pion/webrtc/v5"
)

// Pion calls check serially after verifying both ICE fragments and MESSAGE-INTEGRITY.
type icePath struct {
	remote ice.Candidate
}

func (p *icePath) check(msg *stun.Message, _, remote ice.Candidate, _ *ice.CandidatePair) bool {
	var nomination ice.NominationAttribute
	if msg.Contains(stun.AttrUseCandidate) || nomination.GetFrom(msg) == nil {
		p.remote = remote // Pion handles explicit nominations.
		return false
	}
	// A phone can keep probing other paths while the nominated one still works.
	if p.remote == nil || p.remote.Equal(remote) || time.Since(p.remote.LastReceived()) < 250*time.Millisecond {
		return false
	}
	// Consent checks after a NAT change need not repeat USE-CANDIDATE.
	p.remote = remote
	return true
}

// go-nethernet's listener allocates all three transports before answering
// and holds one of 64 negotiation slots until Accept. Start the same Pion
// transports here so a waiting trust prompt only needs an offerState.
func (l *Listener) connect(id uint64, a *attempt, o *offerState) {
	settings := nethernet.NewSettingEngine()
	settings.SetICECredentials(o.local.UsernameFragment, o.local.Password)
	settings.SetICEUDPMux(l.mux)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetLite(true)
	settings.SetICEBindingRequestHandler(new(icePath).check)
	settings.EnableDataChannelBlockWrite(true)
	settings.SetSCTPMaxMessageSize(frameSize)
	// Phones lose packets without being congested. Pion would answer each loss by falling back to about 5 KB per
	// round trip, less than terrain or a busy base needs, and the player would see everything late.
	settings.SetSCTPMinCwnd(minWindow)
	settings.SetSCTPCwndCAStep(windowStep)
	// Repair several missing fragments per fast retransmit. Pion otherwise sends one MTU.
	settings.SetSCTPFastRtxWnd(4 << 10)
	// Pion applies the cap after its one-second floor, including on repeated loss.
	settings.SetSCTPRTOMax(500 * time.Millisecond)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	var streamEnd atomic.Pointer[string]
	settings.LoggerFactory = streamLogs{logging.NewDefaultLoggerFactory(), &streamEnd}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
	gatherer, err := api.NewICEGatherer(webrtc.ICEGatherOptions{})
	if err != nil {
		return
	}
	defer gatherer.Close()
	transport := api.NewICETransport(gatherer)
	defer transport.Stop()
	dtls, err := api.NewDTLSTransport(transport, []webrtc.Certificate{*o.cert})
	if err != nil {
		return
	}
	defer dtls.Stop()
	sctp := api.NewSCTPTransport(dtls)
	defer sctp.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &peer{ctx: ctx, cancel: cancel, key: o.key, frames: make(chan []byte), drained: make(chan struct{}, 1)}
	transport.OnConnectionStateChange(func(state webrtc.ICETransportState) {
		if state == webrtc.ICETransportStateFailed || state == webrtc.ICETransportStateClosed {
			c.end("no answer from the client's network (ICE " + state.String() + ")")
		}
	})
	dtls.OnStateChange(func(state webrtc.DTLSTransportState) {
		if state == webrtc.DTLSTransportStateFailed || state == webrtc.DTLSTransportStateClosed {
			c.end("the client closed the connection (DTLS " + state.String() + ")")
		}
	})
	sctp.OnClose(func(err error) {
		reason := fmt.Sprint(err)
		if cause := streamEnd.Load(); cause != nil {
			reason = *cause
		}
		c.end("the data stream closed (" + reason + ")")
	})
	opened := make(chan *webrtc.DataChannel, 2)
	var channels atomic.Int32
	sctp.OnDataChannel(func(ch *webrtc.DataChannel) {
		if channels.Add(1) > 2 {
			cancel()
			return
		}
		switch {
		case nethernet.MessageReliabilityReliable.Valid(ch):
			ch.OnMessage(func(m webrtc.DataChannelMessage) {
				select {
				case c.frames <- m.Data:
				case <-ctx.Done():
				}
			})
			ch.OnBufferedAmountLow(func() {
				select {
				case c.drained <- struct{}{}:
				default:
				}
			})
		case nethernet.MessageReliabilityUnreliable.Valid(ch):
		default:
			cancel()
			return
		}
		ch.OnClose(func() { c.end("the client closed the data channel") })
		ch.OnError(func(err error) { c.end(fmt.Sprintf("data channel error: %v", err)) })
		ch.OnOpen(func() {
			select {
			case opened <- ch:
			default:
				cancel()
			}
		})
	})
	start, stop := context.WithDeadline(a.ctx, a.handshake)
	defer stop()
	role := webrtc.ICERoleControlled
	if gatherer.Gather() != nil || transport.StartContext(start, nil, o.remote, &role) != nil || dtls.StartContext(start, o.dtls) != nil || sctp.StartContext(start, o.sctp) != nil {
		return
	}
	c.segment = min(frameSize, int(sctp.GetCapabilities().MaxMessageSize)) - 1
	if c.segment < 1 {
		return
	}
	for range 2 {
		select {
		case <-start.Done():
			return
		case <-ctx.Done():
			return
		case ch := <-opened:
			if nethernet.MessageReliabilityReliable.Valid(ch) {
				if c.data != nil {
					return
				}
				c.data = ch
			}
		}
	}
	if c.data == nil || l.signal.establish(id) == nil {
		return
	}
	stop()
	// A login may be blocked sending a response when its deadline expires.
	context.AfterFunc(ctx, func() { _ = c.data.SetWriteDeadline(time.Now()) })
	l.login(c, id, a)
}

const (
	minWindow  = 32 << 10
	windowStep = 8 << 10
)

// Pion reports why a data stream stopped only in this debug line, which it writes before it closes anything.
const streamEndFormat = "[%s] readLoop exited %s"

type streamLogs struct {
	logging.LoggerFactory
	end *atomic.Pointer[string]
}

func (f streamLogs) NewLogger(scope string) logging.LeveledLogger {
	log := f.LoggerFactory.NewLogger(scope)
	if scope == "sctp" {
		return streamLog{log, f.end}
	}
	return log
}

type streamLog struct {
	logging.LeveledLogger
	end *atomic.Pointer[string]
}

func (l streamLog) Debugf(format string, args ...any) {
	if format == streamEndFormat && len(args) == 2 {
		cause := quote(fmt.Sprint(args[1]))
		l.end.Store(&cause)
	}
	l.LeveledLogger.Debugf(format, args...)
}

// quote makes text from a client safe to log.
func quote(s string) string { return strconv.Quote(s[:min(len(s), 300)]) }

type peer struct {
	ctx        context.Context
	cancel     context.CancelFunc
	key        *ecdsa.PublicKey
	frames     chan []byte
	drained    chan struct{}
	segment    int
	baseRTT    float64
	nextSample time.Time
	slow       atomic.Bool
	data       *webrtc.DataChannel
	reason     atomic.Pointer[string]
}

// end closes the connection and keeps the first reason, as each layer reports the one below it.
func (c *peer) end(reason string) {
	if c.ctx.Err() == nil {
		c.reason.CompareAndSwap(nil, &reason)
	}
	c.cancel()
}

func (c *peer) Context() context.Context    { return c.ctx }
func (c *peer) PublicKey() *ecdsa.PublicKey { return c.key }
func (c *peer) BatchHeader() []byte         { return nil }
func (c *peer) DisableEncryption() bool     { return true }
func (c *peer) Abort() error                { c.cancel(); return nil }
func (c *peer) Close() error {
	if c.data.BufferedAmount() != 0 {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for c.data.BufferedAmount() != 0 {
			select {
			case <-c.ctx.Done():
				return nil
			case <-timer.C:
				return c.Abort()
			case <-c.drained:
			}
		}
	}
	return c.Abort()
}

// NetherNet prefixes each reliable frame with the count of frames still to come.
func (c *peer) ReadPacket() ([]byte, error) {
	var data []byte
	remaining := -1
	for {
		select {
		case <-c.ctx.Done():
			return nil, net.ErrClosed
		case frame := <-c.frames:
			if len(frame) < 2 || frame[0] == 255 || len(frame) > frameSize || len(data)+len(frame)-1 > maxBatch || remaining >= 0 && int(frame[0]) != remaining {
				return nil, errLimit
			}
			if data == nil && frame[0] == 0 {
				return frame[1:], nil
			}
			data = append(data, frame[1:]...)
			if frame[0] == 0 {
				return data, nil
			}
			remaining = int(frame[0]) - 1
		}
	}
}

const (
	pacedSegment = 4 << 10
	// Leave room for another segment within one 16 KiB frame.
	lowWater = frameSize - pacedSegment
)

// Only the writer samples RTT. A tick of extra delay suggests a queue on the path.
func (c *peer) sampleRTT(seconds float64, now time.Time) {
	if seconds <= 0 {
		return
	}
	due := now.After(c.nextSample)
	if due {
		c.nextSample = now.Add(time.Second)
	}
	if c.baseRTT == 0 || seconds < c.baseRTT {
		c.baseRTT = seconds
	} else if due {
		// The phone can move to a longer path for good. Follow it within a minute, slower than a queue drains.
		c.baseRTT += (seconds - c.baseRTT) / 64
	}
	c.slow.Store(seconds > c.baseRTT+0.05)
}

func (c *peer) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if (len(b)-1)/c.segment >= 255 {
		return 0, errLimit
	}
	bulk := len(b) > pacedSegment
	if now := time.Now(); bulk || c.slow.Load() && now.After(c.nextSample) {
		c.sampleRTT(c.data.Transport().Stats().SmoothedRoundTripTime, now)
	}
	return c.sendFrames(c.data, b, bulk && c.slow.Load())
}

type frameSender interface {
	BufferedAmount() uint64
	SetBufferedAmountLowThreshold(uint64)
	Send([]byte) error
}

func (c *peer) sendFrames(ch frameSender, b []byte, pace bool) (int, error) {
	segment := c.segment
	if pace {
		// Increase the segment size for batches that would otherwise exceed NetherNet's 255 frames.
		segment = min(segment, max(pacedSegment, (len(b)+254)/255))
		ch.SetBufferedAmountLowThreshold(lowWater)
		defer ch.SetBufferedAmountLowThreshold(0)
	}
	remaining := (len(b) - 1) / segment
	frame := make([]byte, 1, min(len(b), segment)+1)
	sent := 0
	for remaining >= 0 {
		n := min(len(b)-sent, segment)
		for pace && ch.BufferedAmount() > lowWater {
			select {
			case <-c.ctx.Done():
				return sent, net.ErrClosed
			case <-c.drained:
			}
		}
		frame[0] = byte(remaining)
		if err := ch.Send(append(frame, b[sent:sent+n]...)); err != nil {
			return sent, err
		}
		sent += n
		remaining--
	}
	return sent, nil
}

// Gophertunnel uses ReadPacket for message-oriented transports.
func (c *peer) Read(b []byte) (int, error) {
	packet, err := c.ReadPacket()
	if len(packet) > len(b) {
		return 0, io.ErrShortBuffer
	}
	return copy(b, packet), err
}

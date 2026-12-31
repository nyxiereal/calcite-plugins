package bedrock

import (
	"context"
	"crypto/ecdsa"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
)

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
	settings.EnableDataChannelBlockWrite(true)
	settings.SetSCTPMaxMessageSize(frameSize)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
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
			cancel()
		}
	})
	dtls.OnStateChange(func(state webrtc.DTLSTransportState) {
		if state == webrtc.DTLSTransportStateFailed || state == webrtc.DTLSTransportStateClosed {
			cancel()
		}
	})
	sctp.OnClose(func(error) { cancel() })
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
		ch.OnClose(cancel)
		ch.OnError(func(error) { cancel() })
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

type peer struct {
	ctx     context.Context
	cancel  context.CancelFunc
	key     *ecdsa.PublicKey
	frames  chan []byte
	drained chan struct{}
	segment int
	data    *webrtc.DataChannel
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

func (c *peer) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	remaining := (len(b) - 1) / c.segment
	if remaining >= 255 {
		return 0, errLimit
	}
	frame := make([]byte, 1, min(len(b), c.segment)+1)
	sent := 0
	for remaining >= 0 {
		n := min(len(b)-sent, c.segment)
		frame[0] = byte(remaining)
		if err := c.data.Send(append(frame, b[sent:sent+n]...)); err != nil {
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

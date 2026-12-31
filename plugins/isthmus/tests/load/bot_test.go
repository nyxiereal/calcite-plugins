package load

import (
	"context"
	"fmt"
	"math"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Drop every hundredth inbound datagram on selected clients. PacketConn
// keeps Pion on ReadFrom, including when it supports the netip fast path.
type lossy struct {
	net.PacketConn
	n       int
	dropped *atomic.Int64
	pause   <-chan time.Duration
}

func (c *lossy) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		select {
		case delay := <-c.pause:
			<-time.After(delay)
		default:
		}
		n, addr, err := c.PacketConn.ReadFrom(b)
		c.n++
		if err != nil || c.n%100 != 0 {
			return n, addr, err
		}
		c.dropped.Add(1)
	}
}

type population struct {
	persona                                         *personaTraffic
	pause                                           chan time.Duration
	fly                                             bool
	online, chats, inputs, chunks, centers, dropped atomic.Int64
	joined, departed, errors                        atomic.Int64
	observerChats, observerCenters                  atomic.Int64
	events                                          chan event
}

type event struct {
	id       int
	kind     string
	duration time.Duration
}

func (pop *population) run(ctx context.Context, id int) {
	for ctx.Err() == nil {
		err := pop.visit(ctx, id)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			pop.errors.Add(1)
			pop.events <- event{id, err.Error(), 0}
		} else {
			pop.departed.Add(1)
			pop.events <- event{id, "leave", 0}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (pop *population) visit(ctx context.Context, id int) error {
	socket, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", 28110+id))
	if err != nil {
		return fmt.Errorf("bind")
	}
	if pop.persona != nil || id%10 == 9 || pop.pause != nil && id == 4 {
		socket = &lossy{PacketConn: socket, dropped: &pop.dropped, pause: pop.pause}
	}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: socket})
	defer mux.Close()
	settings := nethernet.NewSettingEngine()
	settings.SetICEUDPMux(mux)
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.IsLoopback() })
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: fmt.Sprintf("Walker%02d", id)}}
	if pop.persona != nil {
		d.ClientData = personaData(id)
		d.PacketFunc = pop.persona.count
	}
	join, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	start := time.Now()
	c, err := d.DialContextNetwork(join, network, endpointURL)
	if err != nil {
		return fmt.Errorf("dial")
	}
	if err := c.DoSpawnContext(join); err != nil {
		c.Close()
		return fmt.Errorf("spawn")
	}
	cancel()
	data := c.GameData()
	if data.ChunkRadius != 16 {
		c.Close()
		return fmt.Errorf("radius-%d", data.ChunkRadius)
	}
	pop.joined.Add(1)
	pop.online.Add(1)
	defer pop.online.Add(-1)
	pop.events <- event{id, "join", time.Since(start)}

	correction := make(chan mgl32.Vec3, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var last protocol.BlockPos
		var seen uint64
		for {
			pk, err := c.ReadPacket()
			if err != nil {
				return
			}
			switch p := pk.(type) {
			case *packet.PlayerList:
				if pop.persona != nil {
					for _, e := range p.Entries {
						if e.ActionType == protocol.PlayerListActionAdd && e.Skin.PersonaSkin {
							pop.persona.observe(&seen, e.Skin)
						}
					}
				}
			case *packet.LevelChunk:
				pop.chunks.Add(1)
			case *packet.NetworkChunkPublisherUpdate:
				if last != p.Position {
					pop.centers.Add(1)
					if id == 0 {
						pop.observerCenters.Add(1)
					}
					last = p.Position
				}
			case *packet.Text:
				if strings.Contains(p.Message, "walk-") {
					pop.chats.Add(1)
					if id == 0 {
						pop.observerChats.Add(1)
					}
				}
			case *packet.MovePlayer:
				if p.EntityRuntimeID == data.EntityRuntimeID {
					select {
					case correction <- p.Position:
					default:
					}
				}
			}
		}
	}()
	defer func() { c.Close(); <-done }()
	pos := data.PlayerPosition
	angle := float64(id%8) * math.Pi / 4
	dx, dz := float32(math.Sin(angle)*0.18), float32(math.Cos(angle)*0.18)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var leave <-chan time.Time
	if id%10 == 7 && pop.persona == nil {
		leave = time.After(time.Duration(42+id%17) * time.Second)
	}
	flags := protocol.NewInputFlags(packet.InputFlagCount)
	if pop.fly {
		flags.Set(packet.InputFlagStartFlying)
	} else {
		flags.Set(packet.InputFlagVerticalCollision)
	}
	flags.Set(packet.InputFlagUp)
	yaw := float32(-angle * 180 / math.Pi)
	input := packet.PlayerAuthInput{Position: pos, InputMode: packet.InputModeMouse, InputData: flags, Yaw: yaw, HeadYaw: yaw, MoveVector: mgl32.Vec2{0, 1}}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			return fmt.Errorf("disconnected")
		case <-leave:
			return nil
		case v := <-correction:
			input.Position = v
			input.InputData.Set(packet.InputFlagHandledTeleport)
		case <-tick.C:
			input.Tick++
			if pop.fly && input.Position[1] < 180 {
				input.Position[1] += .25
			}
			input.Position[0] += dx
			input.Position[2] += dz
			if err := c.WritePacket(&input); err != nil {
				return fmt.Errorf("move")
			}
			input.InputData.Unset(packet.InputFlagHandledTeleport)
			input.InputData.Unset(packet.InputFlagStartFlying)
			pop.inputs.Add(1)
			if input.Tick%500 == uint64(1+(id*73)%500) {
				if err := c.WritePacket(&packet.Text{TextType: packet.TextTypeChat, Message: fmt.Sprintf("walk-%d-%d", id, input.Tick)}); err != nil {
					return fmt.Errorf("chat")
				}
			}
		}
	}
}

type counter struct {
	net.PacketConn
	value byte
}

func (c *counter) ReadFrom(b []byte) (int, net.Addr, error) {
	c.value++
	b[0] = c.value
	return 1, nil, nil
}

func TestLoss(t *testing.T) {
	var n atomic.Int64
	c := lossy{PacketConn: &counter{}, dropped: &n}
	var b [1]byte
	for i := range 199 {
		_, _, err := c.ReadFrom(b[:])
		if err != nil || b[0] == 100 || b[0] == 200 {
			t.Fatalf("incorrect datagram %d at read %d", b[0], i)
		}
	}
	if n.Load() != 2 || b[0] != 201 {
		t.Fatal("expected exactly two drops")
	}
}

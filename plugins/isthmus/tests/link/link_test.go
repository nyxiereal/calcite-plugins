package link

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/google/uuid"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// TestLink joins one client per connection, all at once, and prints what each of them would feel.
// It takes about a minute and a half. Run it on an otherwise idle machine and compare several runs.
//
//	SERVER=/path/to/calcite BUNDLE=/path/to/isthmus.calcite go test -count=1 -v ./tests/link
//
// LINK_PORT moves it to other ports, so that two checkouts can run it at the same time.
func TestLink(t *testing.T) {
	ms := time.Millisecond
	conditions := []condition{
		{name: "clean"},
		{name: "mobile", delay: 45 * ms, jitter: 30 * ms, loss: .01},
		{name: "lossy", delay: 60 * ms, jitter: 20 * ms, loss: .04},
		{name: "pauses", delay: 45 * ms, loss: .005, pauseEvery: 1500 * ms, pauseFor: 300 * ms},
		{name: "slow", delay: 60 * ms, loss: .002, rate: 60_000},
		{name: "outage", delay: 45 * ms, loss: .005, outageAt: 8 * time.Second, outageFor: 6 * time.Second},
		{name: "switch", delay: 45 * ms, loss: .005, rebindAt: 8 * time.Second},
	}
	base := 27900
	if v := os.Getenv("LINK_PORT"); v != "" {
		var err error
		base, err = strconv.Atoi(v)
		check(t, err)
	}
	for i := range conditions {
		conditions[i].ports = [2]uint16{uint16(base + 10 + i*5), uint16(base + 14 + i*5)}
	}
	s := start(t, base)
	r, err := newRelay(fmt.Sprintf("127.0.0.2:%d", base+1), fmt.Sprintf("127.0.0.1:%d", base+1), conditions)
	check(t, err)
	defer r.conn.Close()

	// The first client makes the server generate the terrain, so that it doesn't count for the others.
	warm := conditions[0]
	w, err := join(base, "Warm", warm.ports)
	check(t, err)
	s.command("gamerule mob_griefing false")
	s.command("difficulty easy")
	s.command("time set noon")
	for i := range 90 {
		kind := []string{"cow", "sheep", "chicken", "pig", "zombified_piglin", "bat"}[i%6]
		s.command(fmt.Sprintf("execute at @p run summon %s ~%d ~4 ~%d {PersistenceRequired:1b}", kind, i%15*3-21, i/15*6-18))
	}
	time.Sleep(12 * time.Second)
	_ = w.Close()
	time.Sleep(2 * time.Second)

	results := make([]*result, len(conditions))
	var wg sync.WaitGroup
	for i, c := range conditions {
		wg.Go(func() { results[i] = play(r, base, c) })
	}
	wg.Wait()
	t.Logf("%-8s %9s %7s %7s %7s %7s %8s %8s %8s %8s", "link", "terrain", "KB/s", "gap99", "gapmax", "frozen", "reply50", "reply95", "lost", "survived")
	for i, c := range conditions {
		v := results[i]
		t.Logf("%-8s %8.1fs %7.1f %5.0fms %5.0fms %6.1f%% %6.0fms %6.0fms %8d %8v", c.name, v.terrain.Seconds(), v.rate, v.gap99, v.gapMax, v.frozen, v.reply50, v.reply95, v.unanswered, v.err == nil)
		if v.err != nil {
			t.Errorf("%s: %v", c.name, v.err)
		}
	}
}

// result is what a player feels. A gap is the time without any packet from the bridge. Something should arrive every
// 50 ms. A player sees a freeze from about 250 ms. A reply is the round trip of a command, so it covers both directions.
type result struct {
	terrain          time.Duration
	rate             float64
	gap99, gapMax    float64
	frozen           float64
	reply50, reply95 float64
	unanswered       int
	err              error
}

const (
	settle = 24 * time.Second
	played = 30 * time.Second
)

func play(r *relay, port int, c condition) *result {
	out := &result{}
	conn, err := join(port, "L"+c.name, c.ports)
	if err != nil {
		out.err = err
		return out
	}
	defer conn.Close()
	var mu sync.Mutex
	var asked []time.Time
	var replies []float64
	var at atomic.Pointer[mgl32.Vec3]
	pos := conn.GameData().PlayerPosition
	at.Store(&pos)
	var teleported atomic.Bool
	joined := time.Now()
	measure := joined.Add(settle)
	end := measure.Add(played)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for n := uint64(1); ; n++ {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			in := &packet.PlayerAuthInput{Position: *at.Load(), Tick: n, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
			if teleported.Swap(false) {
				in.InputData.Set(packet.InputFlagHandledTeleport)
			}
			_ = conn.WritePacket(in)
			if now := time.Now(); n%24 == 0 && now.After(measure) && now.Before(end.Add(-3*time.Second)) {
				mu.Lock()
				asked = append(asked, now)
				mu.Unlock()
				// Java kicks for more than about one command a second.
				_ = conn.WritePacket(&packet.CommandRequest{CommandLine: "/linkprobe", CommandOrigin: protocol.CommandOrigin{UUID: uuid.New()}})
			}
			_ = conn.Flush()
		}
	}()
	timer := time.AfterFunc(time.Until(end), func() { _ = conn.Close() })
	defer timer.Stop()
	var gaps []float64
	var f *flow
	var before int64
	last, frozen := time.Now(), 0.0
	for {
		pk, err := conn.ReadPacket()
		now := time.Now()
		if now.After(end.Add(-100 * time.Millisecond)) {
			if quiet := now.Sub(last); quiet > 3*time.Second {
				out.err = fmt.Errorf("nothing arrived in the last %s", quiet.Round(time.Second))
				frozen += float64(quiet.Milliseconds())
				gaps = append(gaps, float64(quiet.Milliseconds()))
			}
			break
		}
		if err != nil {
			out.err = fmt.Errorf("lost the connection after %s: %w", now.Sub(joined).Round(time.Second), err)
			break
		}
		switch v := pk.(type) {
		case *packet.LevelChunk:
			out.terrain = now.Sub(joined)
		case *packet.MovePlayer:
			if v.EntityRuntimeID == conn.GameData().EntityRuntimeID {
				p := v.Position
				at.Store(&p)
				teleported.Store(true)
			}
		case *packet.Text:
			mu.Lock()
			if strings.Contains(v.Message, "Unknown") && len(asked) > 0 {
				replies = append(replies, float64(now.Sub(asked[0]))/1e6)
				asked = asked[1:]
			}
			mu.Unlock()
		}
		if now.After(measure) {
			if f == nil {
				if f = r.arm(c.ports[0]); f != nil {
					before = f.received.Load()
				}
				last = now
			}
			if gap := float64(now.Sub(last)) / 1e6; gap > 15 {
				gaps = append(gaps, gap)
				if gap > 250 {
					frozen += gap
				}
			}
		}
		last = now
	}
	if f != nil {
		out.rate = float64(f.received.Load()-before) / 1000 / played.Seconds()
	}
	out.gap99, out.gapMax = quantile(gaps, .99), quantile(gaps, 1)
	out.frozen = frozen / float64(played.Milliseconds()) * 100
	mu.Lock()
	out.reply50, out.reply95, out.unanswered = quantile(replies, .5), quantile(replies, .95), len(asked)
	mu.Unlock()
	return out
}

func quantile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[int(q*float64(len(v)-1))]
}

func join(port int, name string, ports [2]uint16) (*minecraft.Conn, error) {
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	if err := settings.SetEphemeralUDPPortRange(ports[0], ports[1]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: name}}
	c, err := d.DialContextNetwork(ctx, minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}, fmt.Sprintf("http://127.0.0.1:%d", port+1))
	if err != nil {
		return nil, err
	}
	if err := c.DoSpawnContext(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

type server struct {
	console io.Writer
}

func (s *server) command(line string) { fmt.Fprintln(s.console, line) }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, port int) *server {
	t.Helper()
	bin, bundle := os.Getenv("SERVER"), os.Getenv("BUNDLE")
	if bin == "" || bundle == "" {
		t.Skip("set SERVER and BUNDLE to measure the connection")
	}
	dir := t.TempDir()
	check(t, os.MkdirAll(filepath.Join(dir, "plugins/isthmus"), 0700))
	packed, err := os.ReadFile(bundle)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "plugins/isthmus.calcite"), packed, 0600))
	var token [32]byte
	_, err = rand.Read(token[:])
	check(t, err)
	for name, data := range map[string]string{
		"server.properties":           fmt.Sprintf("server-ip=127.0.0.1\nserver-port=%d\nonline-mode=false\nenforce-secure-profile=false\nlevel-seed=isthmus\nview-distance=8\nsimulation-distance=5\npause-when-empty-seconds=0\nmax-players=20\n", port),
		"calcite.properties":          fmt.Sprintf("heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=%x\n", token),
		"plugins/isthmus/config.toml": fmt.Sprintf("bind='127.0.0.1'\nport=%d\nadvertised=['127.0.0.2']\nrelays=['127.0.0.1/32']\nview_distance=8\nplayer_limit=20\nunverified=true\n", port+1),
		"eula.txt":                    "eula=true\n",
	} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0600))
	}
	cmd := exec.Command(bin, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	check(t, err)
	out, err := cmd.StdoutPipe()
	check(t, err)
	cmd.Stderr = cmd.Stdout
	check(t, cmd.Start())
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		scan := bufio.NewScanner(out)
		open := false
		for scan.Scan() {
			line := scan.Text()
			if !open && strings.Contains(line, "Isthmus is accepting Bedrock players") {
				open = true
				close(ready)
			}
			if os.Getenv("LINK_LOG") != "" || strings.Contains(line, "Bedrock client left") || strings.Contains(line, "Bedrock connection closed") || strings.Contains(line, "ERROR") {
				fmt.Println(line)
			}
		}
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		fmt.Fprintln(in, "stop")
		select {
		case <-done:
		case <-time.After(15 * time.Second):
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	})
	select {
	case <-ready:
	case <-done:
		t.Fatal("the server stopped early")
	case <-time.After(40 * time.Second):
		t.Fatal("the server did not start")
	}
	return &server{in}
}

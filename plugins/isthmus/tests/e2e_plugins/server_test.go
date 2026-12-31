//go:build linux

package plugins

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
	"regexp"
	"strconv"
	"strings"
	"syscall"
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

var pluginIDs = []string{"calcentials", "timber", "hitch", "ridgeline", "touchstone", "vivecraft", "voicechat", "refract", "isthmus"}

type server struct {
	t           *testing.T
	dir, secret string
	proc        *exec.Cmd
	console     io.WriteCloser
	loaded      map[string]int
	lines       chan string
	done        chan error
}

func start(t *testing.T) *server {
	t.Helper()
	bin, bundle := os.Getenv("SERVER"), os.Getenv("BUNDLE")
	plugins := os.Getenv("PLUGINS")
	if bin == "" || bundle == "" || plugins == "" {
		t.Skip("set SERVER, BUNDLE and PLUGINS for the local plugin suite")
	}
	check(t, os.MkdirAll("../../build", 0755))
	dir, err := os.MkdirTemp("../../build", "plugins-")
	check(t, err)
	dir, err = filepath.Abs(dir)
	check(t, err)
	t.Cleanup(func() { check(t, os.RemoveAll(dir)) })
	check(t, os.MkdirAll(filepath.Join(dir, "plugins/isthmus"), 0700))
	packed, err := os.ReadFile(bundle)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "plugins/isthmus.calcite"), packed, 0600))
	for _, id := range pluginIDs {
		if id == "isthmus" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(plugins, id+".calcite"))
		check(t, err)
		check(t, os.WriteFile(filepath.Join(dir, "plugins", id+".calcite"), b, 0600))
		check(t, os.MkdirAll(filepath.Join(dir, "plugins", id), 0700))
	}
	var token [32]byte
	_, err = rand.Read(token[:])
	check(t, err)
	s := &server{loaded: make(map[string]int), t: t, dir: dir, secret: fmt.Sprintf("%x", token), lines: make(chan string, 2048), done: make(chan error, 1)}
	for name, data := range map[string]string{
		"plugins/refract/config.toml":    "newer_textures=false\nnewer_sounds=false\n",
		"plugins/voicechat/config.toml":  "port = 28302\nbind_address = \"127.0.0.1\"\n",
		"plugins/touchstone/config.toml": "skip_bedrock=false\nrefuse=true\nplayer_alerts_only=false\n",
		"plugins/capabilities.toml": `[plugins.refract]
deny = ["net_http"]
[plugins.timber]
grant = ["virtual", "persistence", "mine_as_player", "mine_from_origin"]
mining-origin-radius = 64
[plugins.touchstone]
grant = ["world_write", "mine_as_player", "dynamic_worlds", "raw_packets"]
`,
		"server.properties":           "server-ip=127.0.0.1\nserver-port=28300\nonline-mode=false\naccepts-transfers=true\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nspawn-protection=0\ndifficulty=peaceful\nview-distance=3\nsimulation-distance=3\npause-when-empty-seconds=0\nmax-players=40\n",
		"calcite.properties":          "language=en\nconsole-style=vanilla\nheartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + s.secret + "\ncrash-guard=true\ncrash-keep-players=true\n",
		"plugins/isthmus/config.toml": "bind='127.0.0.1'\nglobal_linking=false\nport=28301\nrelays=['127.0.0.1/32']\nview_distance=3\nplayer_limit=32\nunverified=true\n",
		"eula.txt":                    "eula=true\n",
	} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0600))
	}
	cmd := exec.Command(bin, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	s.proc = cmd
	s.console, err = cmd.StdinPipe()
	check(t, err)
	out, err := cmd.StdoutPipe()
	check(t, err)
	cmd.Stderr = cmd.Stdout
	log, err := os.Create("../../build/" + t.Name() + ".log")
	check(t, err)
	if err := cmd.Start(); err != nil {
		log.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = fmt.Fprintln(s.console, "stop")
		select {
		case err := <-s.done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			t.Error("server stop timed out")
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-s.done
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	})
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			line := strings.ReplaceAll(scan.Text(), s.secret, "[redacted]")
			fmt.Fprintln(log, line)
			select {
			case s.lines <- line:
			default:
				t.Error("test log buffer full")
			}
		}
		if err := scan.Err(); err != nil {
			t.Error(err)
		}
		log.Close()
		close(s.lines)
		s.done <- cmd.Wait()
	}()
	s.wait("Isthmus is accepting Bedrock players")
	s.verifyLoads(1)
	return s
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func (s *server) command(line string) {
	s.t.Helper()
	_, err := fmt.Fprintln(s.console, line)
	check(s.t, err)
}

func (s *server) wait(part string) string {
	s.t.Helper()
	end := time.After(30 * time.Second)
	var last string
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				s.t.Fatalf("server exited waiting for %s (%s)", part, last)
			}
			if _, rest, ok := strings.Cut(line, "Loaded plugin "); ok {
				id, _, _ := strings.Cut(rest, " ")
				s.loaded[id]++
			}
			if strings.Contains(line, "didn't load") {
				s.t.Fatal(line)
			}
			if strings.Contains(line, part) {
				return line
			}
			last = line
		case <-end:
			s.t.Fatalf("timeout waiting for %s (%s)", part, last)
		}
	}
}

func dial(t *testing.T, name string) (*minecraft.Conn, error) {
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	if err := settings.SetEphemeralUDPPortRange(28310, 28349); err != nil {
		return nil, err
	}
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: name}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, err := d.DialContextNetwork(ctx, network, "http://127.0.0.1:28301")
	if err != nil {
		return nil, err
	}
	if err = c.DoSpawnTimeout(20 * time.Second); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

type bot struct {
	tick          uint64
	pos           mgl32.Vec3
	pitch, yaw    float32
	ack, sneaking bool
	hand          protocol.ItemInstance
	stage         string

	*minecraft.Conn
	name string
	t    *testing.T
}

func join(t *testing.T, name string) *bot {
	t.Helper()
	c, err := dial(t, name)
	check(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return &bot{Conn: c, name: name, t: t, pos: c.GameData().PlayerPosition}
}

func (b *bot) write(p packet.Packet) {
	b.t.Helper()
	check(b.t, b.WritePacket(p))
	check(b.t, b.Flush())
}

func until[T packet.Packet](b *bot, accept func(T) bool) T {
	b.t.Helper()
	check(b.t, b.SetReadDeadline(time.Now().Add(15*time.Second)))
	defer b.SetReadDeadline(time.Time{})
	var last packet.Packet
	for {
		p, err := b.ReadPacket()
		if err != nil {
			b.t.Fatalf("%s waiting for %T after %T: %v", b.name, *new(T), last, err)
		}
		if v, ok := p.(T); ok && accept(v) {
			return v
		}
		if m, ok := p.(*packet.MovePlayer); ok && m.EntityRuntimeID == 1 && b.stage != "" {
			b.t.Errorf("%s unexpected pullback at tick %d to %v", b.stage, b.tick, m.Position)
		}
		last = p
	}
}

func (b *bot) text(want string) {
	b.t.Helper()
	until(b, func(p *packet.Text) bool { return strings.Contains(p.Message, want) })
}

func (b *bot) see(name string) uint64 {
	b.t.Helper()
	return until(b, func(p *packet.AddPlayer) bool { return p.Username == name }).EntityRuntimeID
}

func input(pos mgl32.Vec3, tick uint64) *packet.PlayerAuthInput {
	flags := protocol.NewInputFlags(packet.InputFlagCount)
	flags.Set(packet.InputFlagVerticalCollision)
	return &packet.PlayerAuthInput{Position: pos, Tick: tick, InputMode: packet.InputModeMouse, InputData: flags}
}

func (s *server) restart() int {
	s.t.Helper()
	s.command("restart")
	line := s.wait(") is running")
	m := regexp.MustCompile(`The new process \(([0-9]+)\) is running`).FindStringSubmatch(line)
	if len(m) != 2 {
		s.t.Fatalf("unexpected restart line %s", line)
	}
	pid, err := strconv.Atoi(m[1])
	check(s.t, err)
	s.t.Log("hot handoff to child", pid)
	return pid
}

func (s *server) crash(pid int) {
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	check(s.t, err)
	own, err := os.Stat(s.dir)
	check(s.t, err)
	if pid <= 1 || pid == s.proc.Process.Pid || !os.SameFile(cwd, own) {
		s.t.Fatal("wrong child")
	}
	check(s.t, syscall.Kill(pid, syscall.SIGKILL))
	s.t.Log("killed child", pid)
}

func (s *server) verifyLoads(count int) {
	s.t.Helper()
	for _, id := range pluginIDs {
		if s.loaded[id] != count {
			s.t.Errorf("%s loaded %d times, want %d", id, s.loaded[id], count)
		}
	}
}

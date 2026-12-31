//go:build linux

package e2e_entities

import (
	"bufio"
	"context"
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
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/session"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type server struct {
	proc     *exec.Cmd
	t        *testing.T
	console  io.WriteCloser
	lines    chan string
	packets  chan packet.Packet
	bed      *minecraft.Conn
	identity model.Identity
	config   control.Settings
	done     chan error
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T) *server {
	t.Helper()
	bin := os.Getenv("CALCITE")
	if bin == "" {
		t.Skip("set CALCITE to a local 26.4.1 executable")
	}
	bin, err := filepath.Abs(bin)
	check(t, err)
	dir := t.TempDir()
	secret := uuid.NewString()
	for name, body := range map[string]string{
		"server.properties":  "server-ip=127.0.0.1\nserver-port=27850\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nspawn-protection=0\npause-when-empty-seconds=0\n",
		"calcite.properties": "velocity-forwarding=true\nvelocity-secret=" + secret + "\ncrash-guard=true\ncrash-keep-players=true\nhot-restart=true\nheartbeat=false\nauto-update=off\nprofile-upload=false\nconsole-style=vanilla\nlanguage=en\nchunk-workers=2\n",
		"eula.txt":           "eula=true\n",
	} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	cmd := exec.Command(bin, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	check(t, err)
	out, err := cmd.StdoutPipe()
	check(t, err)
	cmd.Stderr = cmd.Stdout
	s := &server{proc: cmd, t: t, console: stdin, lines: make(chan string, 4096), packets: make(chan packet.Packet, 8192), done: make(chan error, 1)}
	check(t, cmd.Start())
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			line := strings.ReplaceAll(scan.Text(), secret, "[redacted]")
			select {
			case s.lines <- line:
			default:
			}
		}
		close(s.lines)
		s.done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		s.command("stop")
		stdin.Close()
		select {
		case err := <-s.done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-s.done
			t.Error("server stop timed out")
		}
	})
	s.wait("Done (")
	s.config = control.Settings{JavaAddress: "127.0.0.1:27850", VelocitySecret: secret, ViewDistance: 3, Unverified: true, PlayerLimit: 8}
	listener, err := bedrock.Listen(bedrock.Config{Bind: "127.0.0.1", Port: 27851, Unverified: true, Status: func() bedrock.Status { return bedrock.Status{MOTD: "Entity test", Level: "flat", MaxPlayers: 8} }})
	check(t, err)
	t.Cleanup(func() { listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	skins, err := skin.New(t.TempDir())
	check(t, err)
	t.Cleanup(func() { skins.Close() })
	accepted := make(chan model.Identity, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		player, err := listener.Accept()
		if err != nil {
			return
		}
		accepted <- player.Identity
		session.Run(t.Context(), player, s.config, skins, func(line string) { t.Log(line) })
	}()
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	check(t, settings.SetEphemeralUDPPortRange(27852, 27899))
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "EntityTest"}}
	s.bed, err = d.DialContextNetwork(ctx, network, "http://127.0.0.1:27851")
	check(t, err)
	t.Cleanup(func() {
		s.bed.Close()
		listener.Close()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("bridge did not close")
		}
	})
	check(t, s.bed.DoSpawnTimeout(20*time.Second))
	select {
	case s.identity = <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() {
		defer close(s.packets)
		for {
			pk, err := s.bed.ReadPacket()
			if err != nil {
				if t.Context().Err() == nil {
					t.Log("reader:", err)
				}
				return
			}
			select {
			case s.packets <- pk:
			case <-t.Context().Done():
				return
			}
		}
	}()
	s.command("gamerule spawn_mobs false")
	s.command("time set midnight")
	return s
}

func (s *server) command(command string) { fmt.Fprintln(s.console, command) }

func (s *server) wait(text string) string {
	s.t.Helper()
	end := time.After(25 * time.Second)
	var last string
	for {
		select {
		case line, ok := <-s.lines:
			if !ok {
				s.t.Fatal("server stopped", last)
			}
			last = line
			if strings.Contains(line, text) {
				return line
			}
		case <-end:
			s.t.Fatalf("timeout waiting for %s: %s", text, last)
		}
	}
}

func (s *server) until(what string, accept func(packet.Packet) bool) {
	s.t.Helper()
	end := time.After(12 * time.Second)
	var last string
	counts := map[string]int{}
	for {
		select {
		case pk, ok := <-s.packets:
			if !ok {
				s.t.Fatalf("connection closed waiting for %s, last server line %s", what, last)
			}
			counts[fmt.Sprintf("%T", pk)]++
			if accept(pk) {
				return
			}
		case line, ok := <-s.lines:
			if !ok {
				s.t.Fatal("server stopped", last)
			}
			last = line
			if strings.Contains(line, "Unknown") || strings.Contains(line, "Incorrect") || strings.Contains(line, "failed") {
				s.t.Log(line)
			}
		case <-end:
			s.t.Fatalf("timeout waiting for %s, last server line %s, packets %v", what, last, counts)
		}
	}
}

func (s *server) javaPlayer() <-chan java.EntityMove {
	moves := make(chan java.EntityMove, 128)
	id := model.Identity{Name: "JavaFighter", UUID: uuid.New(), Address: "127.0.0.1"}
	c, err := java.Dial(s.t.Context(), java.Options{Address: s.config.JavaAddress, Identity: id, Secret: s.config.VelocitySecret, ViewDistance: 3})
	check(s.t, err)
	s.t.Cleanup(func() { c.Close() })
	go func() {
		for e := range c.Events() {
			if m, ok := e.(java.EntityMove); ok {
				select {
				case moves <- m:
				default:
				}
			}
			if _, ok := e.(java.Position); ok {
				_ = c.PlayerLoaded()
			}
		}
	}()
	return moves
}

func TestActorRecovery(t *testing.T) {
	s := start(t)
	pig := s.spawn("pig")
	s.command("restart")
	line := s.wait(") is running")
	match := regexp.MustCompile(`The new process \(([0-9]+)\) is running`).FindStringSubmatch(line)
	if len(match) != 2 {
		t.Fatal("missing local child PID")
	}
	pid, err := strconv.Atoi(match[1])
	check(t, err)
	removed := false
	s.until("pig after restart", func(pk packet.Packet) bool {
		switch e := pk.(type) {
		case *packet.RemoveActor:
			if e.EntityUniqueID == int64(pig) {
				removed = true
			}
		case *packet.AddActor:
			if e.EntityType == "minecraft:pig" && removed {
				pig = e.EntityRuntimeID
				return true
			}
		}
		return false
	})
	s.attack(pig)
	// Only stop a child in this test's disposable world.
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	check(t, err)
	dir, err := os.Stat(s.proc.Dir)
	check(t, err)
	if pid <= 1 || pid == s.proc.Process.Pid || !os.SameFile(cwd, dir) {
		t.Fatal("wrong process")
	}
	check(t, syscall.Kill(pid, syscall.SIGKILL))
	s.until("stale pig removal", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.RemoveActor)
		return ok && e.EntityUniqueID == int64(pig)
	})
	s.until("spawn after recovery", func(pk packet.Packet) bool {
		e, ok := pk.(*packet.PlayStatus)
		return ok && e.Status == packet.PlayStatusPlayerSpawn
	})
	s.attack(s.spawn("cow"))
}

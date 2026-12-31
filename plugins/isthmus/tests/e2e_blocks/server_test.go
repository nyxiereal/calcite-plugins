//go:build linux

package blocks

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/bedrock"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/session"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	p "github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type bot struct {
	*testing.T
	*minecraft.Conn
	console      io.Writer
	lines        chan string
	hand         p.ItemInstance
	titleVisible bool
}

func (b *bot) check(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}
func (b *bot) command(cmd string, args ...any) {
	b.Helper()
	_, err := fmt.Fprintf(b.console, cmd+"\n", args...)
	b.check(err)
}
func (b *bot) wait(part string) {
	b.Helper()
	timeout := time.After(12 * time.Second)
	var last string
	for {
		select {
		case line, ok := <-b.lines:
			if !ok {
				b.Fatalf("server exited waiting for %s (%s)", part, last)
			}
			if strings.Contains(line, part) {
				return
			}
			last = line
		case <-timeout:
			b.Fatalf("waiting for %s (%s)", part, last)
		}
	}
}

func start(t *testing.T, port int) *bot {
	t.Helper()
	bin := os.Getenv("CALCITE")
	if bin == "" {
		t.Skip("set CALCITE to the local Calcite executable")
	}
	b := &bot{T: t, lines: make(chan string, 1024)}
	secret := uuid.NewString()
	dir := t.TempDir()
	for file, body := range map[string]string{
		"server.properties":  fmt.Sprintf("server-ip=127.0.0.1\nserver-port=%d\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nspawn-protection=4\npause-when-empty-seconds=0\n", port),
		"calcite.properties": "heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + secret + "\nconsole-style=vanilla\nlanguage=en\nchunk-workers=2\n",
		"eula.txt":           "eula=true\n",
		"ops.json":           `[{"uuid":"613c661c-8df4-4af6-b987-58165903f18f","name":"OtherOp","level":4,"bypassesPlayerLimit":false}]`,
	} {
		b.check(os.WriteFile(filepath.Join(dir, file), []byte(body), 0600))
	}
	bin, err := filepath.Abs(bin)
	b.check(err)
	cmd := exec.Command(bin, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	b.console, err = cmd.StdinPipe()
	b.check(err)
	out, err := cmd.StdoutPipe()
	b.check(err)
	cmd.Stderr = cmd.Stdout
	b.check(cmd.Start())
	done := make(chan error, 1)
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			line := strings.ReplaceAll(scan.Text(), secret, "[redacted]")
			select {
			case b.lines <- line:
			default:
			}
		}
		close(b.lines)
		done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		fmt.Fprintln(b.console, "stop")
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Error("Calcite stop timed out")
		}
	})
	b.wait("Done (")
	b.command("setworldspawn 0 -60 0")
	l, err := bedrock.Listen(bedrock.Config{Bind: "127.0.0.1", Port: port + 1, Unverified: true, Status: func() bedrock.Status { return bedrock.Status{MOTD: "blocks", MaxPlayers: 2} }})
	b.check(err)
	ctx, cancel := context.WithCancel(t.Context())
	skins, err := skin.New("")
	b.check(err)
	t.Cleanup(func() { skins.Close() })
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		player, err := l.Accept()
		if err == nil {
			session.Run(ctx, player, control.Settings{Unverified: true, Bind: "127.0.0.1", JavaAddress: fmt.Sprintf("127.0.0.1:%d", port), VelocitySecret: secret, MOTD: "blocks", ViewDistance: 3}, skins, func(line string) { t.Log(line) })
		}
	}()
	t.Cleanup(func() { cancel(); l.Close(); <-joined })
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	b.check(settings.SetEphemeralUDPPortRange(27756, 27799))
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Miner"}}
	b.Conn, err = d.DialContextNetwork(ctx, network, fmt.Sprintf("http://127.0.0.1:%d", port+1))
	b.check(err)
	t.Cleanup(func() { b.Close() })
	b.check(b.DoSpawnTimeout(20 * time.Second))
	return b
}

func (b *bot) send(pk packet.Packet) { b.Helper(); b.check(b.WritePacket(pk)); b.check(b.Flush()) }

func (b *bot) until(what string, accept func(packet.Packet) bool) {
	b.Helper()
	b.check(b.SetReadDeadline(time.Now().Add(6 * time.Second)))
	var last packet.Packet
	for {
		pk, err := b.ReadPacket()
		if err != nil {
			b.Fatalf("waiting for %s after %T: %v", what, last, err)
		}
		if title, ok := pk.(*packet.SetTitle); ok && b.titleVisible {
			b.Fatalf("unexpected title action %d %q while waiting for %s", title.ActionType, title.Text, what)
		}
		last = pk
		if accept(pk) {
			return
		}
	}
}

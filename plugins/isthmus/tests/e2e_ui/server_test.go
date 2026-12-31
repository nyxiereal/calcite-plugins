//go:build linux

package ui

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
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/text"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"

	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type bot struct {
	*testing.T
	*minecraft.Conn
	console    io.Writer
	lines      chan string
	supervisor int
	dir        string
	scores     map[int64]string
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
func (b *bot) wait(part string) string {
	b.Helper()
	timeout := time.After(35 * time.Second)
	var last string
	for {
		select {
		case line, ok := <-b.lines:
			if !ok {
				b.Fatalf("server exited waiting for %s (%s)", part, last)
			}
			if strings.Contains(line, part) {
				return line
			}
			last = line
		case <-timeout:
			b.Fatalf("waiting for %s (%s)", part, last)
		}
	}
}

func start(t *testing.T, conduct bool, english []byte) *bot {
	t.Helper()
	bin := os.Getenv("CALCITE")
	if bin == "" {
		t.Skip("set CALCITE to the local Calcite executable")
	}
	b := &bot{T: t, lines: make(chan string, 1024)}
	secret := uuid.NewString()
	dir := t.TempDir()
	b.dir = dir
	b.scores = map[int64]string{}
	if conduct {
		b.check(os.Mkdir(filepath.Join(dir, "codeofconduct"), 0700))
		b.check(os.WriteFile(filepath.Join(dir, "codeofconduct/en_us.txt"), []byte("Read the server rules"), 0600))
	}
	for file, body := range map[string]string{
		"server.properties":  fmt.Sprintf("enable-code-of-conduct=%t\nserver-ip=127.0.0.1\nserver-port=27800\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nspawn-protection=4\npause-when-empty-seconds=0\n", conduct),
		"calcite.properties": "heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + secret + "\nconsole-style=vanilla\nlanguage=en\nchunk-workers=2\ncrash-guard=true\ncrash-keep-players=true\nhot-restart=true\n",
		"eula.txt":           "eula=true\n",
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
	b.supervisor = cmd.Process.Pid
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
	l, err := bedrock.Listen(bedrock.Config{Bind: "127.0.0.1", Port: 27801, Unverified: true, Status: func() bedrock.Status { return bedrock.Status{MOTD: "ui", MaxPlayers: 2} }})
	b.check(err)
	ctx, cancel := context.WithCancel(t.Context())
	if english != nil {
		cache := t.TempDir()
		b.check(os.WriteFile(filepath.Join(cache, "en_us.json"), english, 0600))
		ctx = text.WithLanguages(ctx, cache, func(line string) { t.Error(line) })
	}
	skins, err := skin.New("")
	b.check(err)
	t.Cleanup(func() { skins.Close() })
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		player, err := l.Accept()
		if err == nil {
			session.Run(ctx, player, control.Settings{Unverified: true, Bind: "127.0.0.1", JavaAddress: "127.0.0.1:27800", VelocitySecret: secret, MOTD: "ui", ViewDistance: 3}, skins, func(line string) { t.Log(line) })
		}
	}()
	t.Cleanup(func() { cancel(); l.Close(); <-joined })
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	b.check(settings.SetEphemeralUDPPortRange(27802, 27849))
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Viewer"}, ClientData: login.ClientData{LanguageCode: "en_US"}}
	b.Conn, err = d.DialContextNetwork(ctx, network, "http://127.0.0.1:27801")
	b.check(err)
	t.Cleanup(func() { b.Close() })
	b.check(b.DoSpawnTimeout(20 * time.Second))
	return b
}

func (b *bot) send(pk packet.Packet) { b.Helper(); b.check(b.WritePacket(pk)); b.check(b.Flush()) }

func (b *bot) until(what string, accept func(packet.Packet) bool) {
	b.Helper()
	b.check(b.SetReadDeadline(time.Now().Add(15 * time.Second)))
	var last packet.Packet
	for {
		pk, err := b.ReadPacket()
		if err != nil {
			for len(b.lines) > 0 {
				b.Log(<-b.lines)
			}
			b.Fatalf("waiting for %s after %T: %v", what, last, err)
		}
		last = pk
		switch e := pk.(type) {
		case *packet.RemoveObjective:
			if e.ObjectiveName == "sidebar" {
				clear(b.scores)
			}
		case *packet.SetScore:
			for _, row := range e.Entries {
				if row.ObjectiveName != "sidebar" {
					continue
				}
				if row.IdentityType == 0 {
					delete(b.scores, row.EntryID)
					continue
				}
				b.scores[row.EntryID] = row.DisplayName
				if len(b.scores) > 1 {
					b.Fatalf("duplicate sidebar rows %v", b.scores)
				}
			}
		}

		if accept(pk) {
			b.Log(what)
			return
		}
	}
}

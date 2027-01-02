//go:build linux

package inventory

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
	dir            string
	supervisor     int
	console        io.Writer
	lines          chan string
	slots          [36]p.ItemInstance
	cursor         p.ItemInstance
	request        int32
	recipe, sticks uint32
	book           map[int32]uint32
	cutting        []p.ShapelessRecipe // what the stonecutter makes of polished deepslate
	screen         bool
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
	timeout := time.After(20 * time.Second)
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

func startCalcite(t *testing.T) (*bot, string) {
	t.Helper()
	bin := os.Getenv("CALCITE")
	if bin == "" {
		t.Skip("set CALCITE to the local Calcite executable")
	}
	b := &bot{T: t, lines: make(chan string, 1024)}
	secret := uuid.NewString()
	dir := t.TempDir()
	b.dir = dir
	for file, body := range map[string]string{
		"server.properties":  "server-ip=127.0.0.1\nserver-port=27700\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nspawn-protection=4\npause-when-empty-seconds=0\n",
		"calcite.properties": "heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + secret + "\ncrash-guard=true\ncrash-keep-players=true\nhot-restart=true\nconsole-style=vanilla\nlanguage=en\nchunk-workers=2\n",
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
	// Place the test blocks in the initial chunk so their changes always arrive as updates.
	b.command("setworldspawn 8 -60 8")
	b.command("gamerule respawn_radius 0")
	return b, secret
}

func start(t *testing.T) *bot {
	t.Helper()
	b, secret := startCalcite(t)
	l, err := bedrock.Listen(bedrock.Config{Bind: "127.0.0.1", Port: 27701, Unverified: true, Status: func() bedrock.Status { return bedrock.Status{MOTD: "inventory", MaxPlayers: 2} }})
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
			session.Run(ctx, player, control.Settings{Unverified: true, Bind: "127.0.0.1", JavaAddress: "127.0.0.1:27700", VelocitySecret: secret, MOTD: "inventory", ViewDistance: 3}, skins, func(line string) { t.Log(line) })
		}
	}()
	t.Cleanup(func() { cancel(); l.Close(); <-joined })
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	b.check(settings.SetEphemeralUDPPortRange(27702, 27749))
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Trader"}}
	b.Conn, err = d.DialContextNetwork(ctx, network, "http://127.0.0.1:27701")
	b.check(err)
	t.Cleanup(func() { b.Close() })
	b.check(b.DoSpawnTimeout(20 * time.Second))
	return b
}

func (b *bot) send(pk packet.Packet) { b.Helper(); b.check(b.WritePacket(pk)); b.check(b.Flush()) }

func (b *bot) until(what string, accept func(packet.Packet) bool) {
	b.Helper()
	b.check(b.SetReadDeadline(time.Now().Add(12 * time.Second)))
	var last packet.Packet
	for {
		pk, err := b.ReadPacket()
		if err != nil {
			b.Fatalf("waiting for %s after %T: %v", what, last, err)
		}
		last = pk
		switch v := pk.(type) {
		case *packet.ContainerOpen, *packet.UpdateTrade:
			b.screen = true
		case *packet.ContainerClose:
			b.screen = false
		case *packet.CraftingData:
			if v.ClearRecipes {
				b.cutting = nil
			}
			for _, r := range v.ShapelessRecipes {
				if in, ok := r.Input[0].Descriptor.(*p.DefaultItemDescriptor); ok && r.Block == "stonecutter" && in.Name == "minecraft:polished_deepslate" {
					b.cutting = append(b.cutting, r)
				}
			}
			if v.ClearRecipes && b.screen {
				b.Fatal("recipe clear while screen is open")
			}
			if v.ClearRecipes {
				furnace := false
				for _, r := range v.ShapelessRecipes {
					if r.Block == "furnace" {
						furnace = true
						break
					}
				}
				if !furnace {
					b.Fatal("recipe clear without furnace")
				}
			}
		case *packet.UnlockedRecipes:
			if len(v.Recipes) == 0 {
				b.Fatal("empty recipe unlock")
			}
		}
		if accept(pk) {
			return
		}
	}
}

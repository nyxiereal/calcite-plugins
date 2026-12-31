package e2e

import (
	"bufio"
	"crypto/rand"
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
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type server struct {
	t           *testing.T
	dir, secret string
	proc        *exec.Cmd
	console     io.WriteCloser
	lines       chan string
	done        chan error
}

func start(t *testing.T) *server {
	t.Helper()
	bin, bundle := os.Getenv("SERVER"), os.Getenv("BUNDLE")
	if bin == "" || bundle == "" {
		t.Skip("use make e2e to start the packed plugin")
	}
	dir, err := os.MkdirTemp("../../build", "e2e-")
	check(t, err)
	dir, err = filepath.Abs(dir)
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	check(t, os.MkdirAll(filepath.Join(dir, "plugins/isthmus"), 0700))
	packed, err := os.ReadFile(bundle)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "plugins/isthmus.calcite"), packed, 0600))
	var token [32]byte
	_, err = rand.Read(token[:])
	check(t, err)
	s := &server{t: t, dir: dir, secret: fmt.Sprintf("%x", token), lines: make(chan string, 2048), done: make(chan error, 1)}
	for name, data := range map[string]string{
		"server.properties":           "server-ip=127.0.0.1\nserver-port=27500\nonline-mode=false\naccepts-transfers=true\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\npause-when-empty-seconds=0\nmax-players=40\n",
		"calcite.properties":          "heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + s.secret + "\ncrash-guard=true\ncrash-keep-players=true\n",
		"plugins/isthmus/config.toml": "bind='127.0.0.1'\nport=27501\nrelays=['127.0.0.1/32']\nview_distance=3\nplayer_limit=32\nunverified=true\n",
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
	log, err := os.Create("../../build/e2e.log")
	check(t, err)
	check(t, cmd.Start())
	t.Cleanup(func() {
		s.command("stop")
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
			}
		}
		log.Close()
		close(s.lines)
		s.done <- cmd.Wait()
	}()
	s.wait("Isthmus is accepting Bedrock players")
	return s
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func (s *server) command(line string) { fmt.Fprintln(s.console, line) }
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
	if err := settings.SetEphemeralUDPPortRange(27510, 27549); err != nil {
		return nil, err
	}
	network := minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: name}}
	c, err := d.DialContextNetwork(t.Context(), network, "http://127.0.0.1:27501")
	if err != nil {
		return nil, err
	}
	if err = c.DoSpawnTimeout(20 * time.Second); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func TestJoin(t *testing.T) {
	start(t)
	c, err := dial(t, "IsthmusOne")
	check(t, err)
	defer c.Close()
	d := c.GameData()
	t.Log("spawn", d.PlayerPosition, "items", len(d.Items), "radius", d.ChunkRadius)
	if len(d.Items) < 1000 || d.ChunkRadius != 6 {
		t.Fatal("missing registry or wrong radius")
	}
	check(t, c.WritePacket(&packet.Text{TextType: packet.TextTypeChat, Message: "ready"}))
}

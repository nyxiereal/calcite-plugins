package bedrock

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/df-mc/go-nethernet/endpoint"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
	"github.com/pion/ice/v5"
	"github.com/pion/webrtc/v5"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func testListener(t *testing.T, port int, configure func(*Config)) *Listener {
	t.Helper()
	cfg := Config{Bind: "127.0.0.1", Port: port, Unverified: true, LoginTimeout: 5 * time.Second}
	if configure != nil {
		configure(&cfg)
	}
	l, err := Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func clientNetwork(t *testing.T) minecraft.NetherNet {
	t.Helper()
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIPFilter(func(i webrtc.IPFilterInfo) bool { return i.IP.Equal(net.IPv4(127, 0, 0, 1)) })
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	if err := settings.SetEphemeralUDPPortRange(27230, 27249); err != nil {
		t.Fatal(err)
	}
	return minecraft.NetherNet{Dialer: nethernet.Dialer{API: webrtc.NewAPI(webrtc.WithSettingEngine(settings))}}
}

func spawnTestPlayer(t *testing.T, l *Listener, expectRadius bool) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		p, err := l.Accept()
		if err != nil {
			result <- err
			return
		}
		if p.Identity.Verified || p.Identity.Address != "127.0.0.1" || p.Identity.Name != ".Local_Test" || p.Identity.XUID == 0 {
			result <- fmt.Errorf("unexpected identity %+v", p.Identity)
			return
		}
		if len(p.ClientData.Skin.SkinData) == 0 || (expectRadius && p.ClientData.Skin.SkinImageHeight != 32) {
			result <- fmt.Errorf("unexpected skin dimensions %dx%d", p.ClientData.Skin.SkinImageWidth, p.ClientData.Skin.SkinImageHeight)
			return
		}
		if p.Spawn() == nil {
			result <- fmt.Errorf("spawn before start succeeded")
			return
		}
		err = p.StartGame(minecraft.GameData{
			EntityRuntimeID: 1, EntityUniqueID: 1, WorldName: "Flat",
			PlayerPosition: [3]float32{0, 1.62, 0}, ChunkRadius: 4,
			UseBlockNetworkIDHashes: world.UseBlockNetworkIDHashes, CustomBlocks: world.StartGameBlocks(),
		})
		if err == nil && p.ChunkRadius() != 4 {
			err = fmt.Errorf("unexpected chunk radius %d", p.ChunkRadius())
		}
		if err == nil {
			err = p.WritePacket(&packet.CreativeContent{})
		}
		if err == nil {
			err = p.WritePacket(&packet.NetworkChunkPublisherUpdate{Radius: 64})
		}
		if err == nil {
			err = p.WritePacket(flatChunk())
		}
		if err == nil {
			err = p.Spawn()
		}
		if err == nil {
			// Repeated calls must not send a second spawn status.
			err = p.Spawn()
		}
		if err == nil {
			ack := false
			for !ack || expectRadius {
				pk, e := p.ReadPacket()
				if e != nil {
					err = e
					break
				}
				switch v := pk.(type) {
				case *packet.SetLocalPlayerAsInitialised:
					ack = v.EntityRuntimeID == 1
				case *packet.RequestChunkRadius:
					if v.ChunkRadius == 7 {
						expectRadius = false
					}
				}
			}
		}
		result <- err
	}()
	return result
}

func flatChunk() *packet.LevelChunk {
	section := model.Section{Blocks: model.Uniform(1)}
	col := model.Column{Sections: []model.Section{section, section, section, section}}
	return world.Encode(col, model.Dimension{Name: "minecraft:overworld", MinY: -64, Height: 384}, model.Registries{Biomes: []string{"minecraft:plains"}})
}

func TestGoSpawnAndShutdown(t *testing.T) {
	l := testListener(t, 27200, func(c *Config) {
		c.Status = func() Status { return Status{MOTD: "Test MOTD", Players: 3, MaxPlayers: 42} }
	})
	network := clientNetwork(t)
	timeout := 10 * time.Second
	if os.Getenv("BEDROCK_TRUST_PAUSE") == "1" {
		timeout += 30 * time.Second
		network.Signaling = endpoint.ClientConfig{HTTPClient: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err == nil && req.Method == http.MethodPost && resp.StatusCode == http.StatusOK {
				select {
				case <-req.Context().Done():
				case <-time.After(30 * time.Second):
				}
			}
			return resp, err
		})}}.New()
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	url := "http://" + l.Addr().String()
	status, err := endpoint.NewClient().Status(ctx, url)
	if err != nil || status.ServerName != "Test MOTD" || status.PlayerCount != 3 || status.MaxPlayerCount != 42 || status.Protocol != 2259 {
		t.Fatal(status, err)
	}
	result := spawnTestPlayer(t, l, true)
	d := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "Local Test"}}
	c, err := d.DialContextNetwork(ctx, network, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.WritePacket(&packet.RequestChunkRadius{ChunkRadius: 7, MaxChunkRadius: 7}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Accept(); err == nil {
		t.Fatal("accepted after close")
	}
	select {
	case <-c.Context().Done():
	case <-ctx.Done():
		t.Fatal("client still connected")
	}
}

func TestNodeSpawn(t *testing.T) {
	source := os.Getenv("BEDROCK_BOT")
	if source == "" {
		t.Skip("set BEDROCK_BOT to a directory with join.js and node_modules")
	}
	script, err := os.ReadFile(filepath.Join(source, "join.js"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "join.js")
	if err := os.WriteFile(path, script, 0600); err != nil {
		t.Fatal(err)
	}
	l := testListener(t, 27201, nil)
	result := spawnTestPlayer(t, l, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", path, "127.0.0.1", "Local Test", "4")
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(source, "node_modules"), "PORT=27201")
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil || !strings.Contains(string(out), " spawn") || !strings.Contains(string(out), "level_chunk") || !strings.Contains(string(out), `"play_status":2`) || !strings.Contains(string(out), `"creative_content":1`) {
		t.Fatal("bot failed to spawn", err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

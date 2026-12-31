//go:build linux

package java

import (
	"bufio"
	"fmt"
	"math"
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

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
)

func testPort(t *testing.T) int {
	for port := 27100; port < 27150; port++ {
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			l.Close()
			return port
		}
	}
	t.Fatal("no free integration port")
	return 0
}

func TestCalcite(t *testing.T) {
	binary := os.Getenv("CALCITE")
	if binary == "" {
		t.Skip("set CALCITE to a local Calcite executable")
	}
	binary, err := filepath.Abs(binary)
	requireOK(t, err)
	root := "../../build/java-test"
	requireOK(t, os.MkdirAll(root, 0700))
	dir, err := os.MkdirTemp(root, "server-")
	requireOK(t, err)
	defer func() { requireOK(t, os.RemoveAll(dir)) }()
	port := testPort(t)
	secret := uuid.NewString()
	for name, body := range map[string]string{
		"eula.txt":           "eula=true\n",
		"server.properties":  fmt.Sprintf("server-ip=127.0.0.1\nserver-port=%d\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nnetwork-compression-threshold=256\n", port),
		"calcite.properties": "velocity-forwarding=true\nvelocity-secret=" + secret + "\ncrash-guard=true\ncrash-keep-players=true\nhot-restart=true\nconsole-style=vanilla\nlanguage=en\nheartbeat=false\nauto-update=off\nchunk-workers=2\n",
	} {
		requireOK(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	cmd := exec.Command(binary, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	requireOK(t, err)
	stdout, err := cmd.StdoutPipe()
	requireOK(t, err)
	cmd.Stderr = cmd.Stdout
	requireOK(t, cmd.Start())
	t.Logf("supervisor %d, port %d", cmd.Process.Pid, port)
	lines := make(chan string, 256)
	done := make(chan error, 1)
	stop := make(chan struct{})
	go func() {
		scan := bufio.NewScanner(stdout)
		for scan.Scan() {
			line := strings.ReplaceAll(scan.Text(), secret, "[redacted]")
			select {
			case lines <- line:
			case <-stop:
			}
		}
		close(lines)
		done <- cmd.Wait()
	}()
	defer func() {
		close(stop)
		fmt.Fprintln(stdin, "stop")
		stdin.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Calcite stopped with %v", err)
			}
		case <-time.After(15 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Error("Calcite did not stop on request")
		}
	}()
	var events <-chan Event
	var c *Client
	var lastLine string
	wait := func(what string, accept func(Event, string) bool) {
		t.Helper()
		timeout := time.NewTimer(45 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case <-timeout.C:
				t.Fatalf("waiting for %s, last line %s", what, lastLine)
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("server exited waiting for %s, last line %s", what, lastLine)
				}
				lastLine = line
				if strings.Contains(line, "RESTART FAILED") {
					t.Fatal(line)
				}
				if accept(nil, line) {
					return
				}
			case e, ok := <-events:
				if !ok {
					t.Fatalf("Java connection ended waiting for %s: %v, last line %s", what, c.Err(), lastLine)
				}
				switch x := e.(type) {
				case Disconnect:
					t.Fatal(x.Reason)
				case Transfer:
					t.Fatal("unexpected transfer")
				case Reconfiguring:
					t.Log("server requested reconfiguration")
				case Joined:
					t.Logf("joined as %d, dimension %+v, %d biomes", x.EntityID, x.Dimension, len(x.Registries.Biomes))
				case Position:
					t.Logf("position %+v", x.Pos)
				}
				if accept(e, "") {
					return
				}
			}
		}
	}
	wait("boot", func(_ Event, line string) bool { return strings.Contains(line, "Done (") })
	identity := model.Identity{Name: ".BrïdgeTest", Address: "127.0.0.1", UUID: uuid.MustParse("00000000-0000-0000-0000-000000000123")}
	c, err = Dial(t.Context(), Options{Address: fmt.Sprintf("127.0.0.1:%d", port), Identity: identity, Secret: secret, ViewDistance: 3})
	requireOK(t, err)
	defer c.Close()
	events = c.Events()
	var sign model.BlockEntity
	load := func(recovery bool) Position {
		joined, chunk, placed, configured := false, false, false, !recovery
		var pos Position
		wait("play and terrain", func(e Event, _ string) bool {
			switch x := e.(type) {
			case Reconfiguring:
				configured = true
			case Joined:
				joined = configured && len(x.Registries.Biomes) > 0 && x.Dimension.Skybox == "overworld" && len(x.Registries.Names) > 0 && len(x.Registries.Tags) > 0
			case Chunk:
				if !recovery {
					chunk = joined && len(x.Column.Sections) > 0
					break
				}
				for _, be := range x.Column.BlockEntities {
					if be.Pos == sign.Pos && be.Type == sign.Type && len(be.NBT) > 1 {
						chunk = joined
						t.Log("sign present in recovered chunk")
					}
				}
			case Position:
				placed = joined
				pos = x
			}
			return joined && chunk && placed
		})
		requireOK(t, c.PlayerLoaded())
		return pos
	}
	chat := func(text string) {
		requireOK(t, c.Chat(text))
		wait(text, func(e Event, _ string) bool { x, ok := e.(Chat); return ok && strings.Contains(x.Text, text) })
		t.Logf("received %q", text)
	}
	p := load(false)
	p.Pos.X += 0.125
	requireOK(t, c.MoveAndEndTick(p.Sequence, &p.Pos, &p.Rotation, true, false))
	stale := p.Pos
	stale.X += 1
	requireOK(t, c.MoveAndEndTick(p.Sequence-1, &stale, nil, true, false))
	chat("before restart")
	x, z := int(math.Floor(p.Pos.X)), int(math.Floor(p.Pos.Z))
	_, err = fmt.Fprintf(stdin, "setblock %d -60 %d oak_sign\n", x, z)
	requireOK(t, err)
	wait("sign update", func(e Event, _ string) bool {
		update, ok := e.(BlockEntityUpdate)
		if !ok {
			return false
		}
		sign = update.Entity
		return sign.Type == 7 && int(sign.Pos.X) == x && int(sign.Pos.Z) == z && len(sign.NBT) > 1
	})
	_, err = fmt.Fprintln(stdin, "restart")
	requireOK(t, err)
	ready := regexp.MustCompile(`The new process \(([0-9]+)\) is running`)
	var pid int
	wait("hot restart", func(_ Event, line string) bool {
		match := ready.FindStringSubmatch(line)
		if match == nil {
			return false
		}
		pid, err = strconv.Atoi(match[1])
		requireOK(t, err)
		t.Log(line)
		return true
	})
	chat("after hot restart")
	// Only kill a child operating in our own disposable world.
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	requireOK(t, err)
	expected, err := os.Stat(dir)
	requireOK(t, err)
	if pid <= 1 || pid == cmd.Process.Pid || !os.SameFile(cwd, expected) {
		t.Fatal("unexpected Calcite child")
	}
	requireOK(t, syscall.Kill(pid, syscall.SIGKILL))
	t.Logf("killed child %d", pid)
	recovered := load(true)
	if recovered.Pos.X != p.Pos.X {
		t.Fatalf("walk lost: wanted X=%v, got %v", p.Pos.X, recovered.Pos.X)
	}
	requireOK(t, cmd.Process.Signal(syscall.Signal(0)))
	chat("after crash recovery")
	requireOK(t, c.Command("/list"))
	wait("command response", func(e Event, _ string) bool { x, ok := e.(Chat); return ok && strings.Contains(x.Text, identity.Name) })
	_, err = fmt.Fprintln(stdin, "kill @a")
	requireOK(t, err)
	wait("death", func(e Event, _ string) bool { _, ok := e.(Death); return ok })
	requireOK(t, c.Respawn())
	wait("respawn", func(e Event, _ string) bool { _, ok := e.(Respawn); return ok })
	wait("respawn position", func(e Event, _ string) bool { _, ok := e.(Position); return ok })
	requireOK(t, c.PlayerLoaded())
	chat("after respawn")

	// Use the recovered connection to observe a second player.
	observer := c
	other := model.Identity{Name: ".Walker", Address: "127.0.0.1", UUID: uuid.MustParse("00000000-0000-0000-0000-000000000456")}
	other.Properties = []model.Property{{Name: "textures", Value: "e30=", Signature: "c2ln"}}
	c, err = Dial(t.Context(), Options{Address: fmt.Sprintf("127.0.0.1:%d", port), Identity: other, Secret: secret, ViewDistance: 3})
	requireOK(t, err)
	walker := c
	defer walker.Close()
	events = walker.Events()
	walk := load(false)
	c = observer
	events = c.Events()
	var entity int32
	listed := false
	wait("second player", func(e Event, _ string) bool {
		switch x := e.(type) {
		case PlayerInfo:
			if x.UUID == other.UUID && x.Name == other.Name {
				if x.Textures != other.Properties[0].Value || x.TextureSignature != other.Properties[0].Signature {
					t.Fatal("forwarded texture property not preserved")
				}
				listed = true
			}
		case PlayerSpawn:
			if x.UUID == other.UUID {
				entity = x.EntityID
			}
		}
		return listed && entity != 0
	})
	walk.Pos.Z += 0.25
	requireOK(t, walker.MoveAndEndTick(walk.Sequence, &walk.Pos, nil, true, false))
	wait("visible movement", func(e Event, _ string) bool {
		x, ok := e.(PlayerMove)
		return ok && x.EntityID == entity && x.Pos.Z == walk.Pos.Z
	})
	requireOK(t, walker.Close())
	removed, unlisted := false, false
	wait("player removal", func(e Event, _ string) bool {
		switch x := e.(type) {
		case PlayerRemove:
			unlisted = unlisted || x.UUID == other.UUID
		case EntityRemove:
			removed = removed || x.EntityID == entity
		}
		return removed && unlisted
	})
	t.Log("observed second player join, walk and leave")
	_, err = fmt.Fprintln(stdin, "execute at @a run summon pig ~1 ~ ~")
	requireOK(t, err)

	wait("entity spawn", func(e Event, _ string) bool {
		x, ok := e.(EntitySpawn)
		return ok && x.Type == 103
	})
	_, err = fmt.Fprintln(stdin, "effect give @a minecraft:speed 20")
	requireOK(t, err)
	wait("mob effect", func(e Event, _ string) bool { x, ok := e.(MobEffect); return ok && x.EntityID == observer.entityID })
	_, err = fmt.Fprintln(stdin, "damage @a[limit=1] 1")
	requireOK(t, err)
	wait("damage", func(e Event, _ string) bool { x, ok := e.(Damage); return ok && x.EntityID == observer.entityID })

	command := func(line string, accept func(Event) bool) {
		t.Helper()
		_, err := fmt.Fprintln(stdin, line)
		requireOK(t, err)
		wait(line, func(e Event, _ string) bool { return accept(e) })
	}
	command("give @a stone 3", func(e Event) bool { x, ok := e.(ContainerSlot); return ok && x.Stack.Count == 3 })
	command("recipe give @a *", func(e Event) bool { x, ok := e.(RecipeUpdate); return ok && x.Operation == RecipeAdd })
	command("execute at @a run particle minecraft:angry_villager ~ ~ ~", func(e Event) bool { _, ok := e.(Particles); return ok })
	command("execute at @a run playsound minecraft:block.note_block.harp master @a", func(e Event) bool { _, ok := e.(Sound); return ok })
	command("stopsound @a", func(e Event) bool { _, ok := e.(StopSound); return ok })

	command("title @a title \"Test\"", func(e Event) bool { x, ok := e.(Title); return ok && x.Action == "title" && plain(x.Text) == "Test" })
	_, err = fmt.Fprintln(stdin, "scoreboard objectives add test dummy")
	requireOK(t, err)
	command("scoreboard objectives setdisplay sidebar test", func(e Event) bool { x, ok := e.(DisplayObjective); return ok && x.Name == "test" })
	command("scoreboard players set @a test 42", func(e Event) bool { x, ok := e.(Score); return ok && x.Value == 42 })
	command("team add blue", func(e Event) bool { x, ok := e.(Team); return ok && x.Name == "blue" })
	_, err = fmt.Fprintln(stdin, "bossbar add test \"Test\"")
	requireOK(t, err)
	command("bossbar set test players @a", func(e Event) bool { x, ok := e.(BossBar); return ok && x.Action == 0 })
	requireOK(t, c.CommandSuggestion(2, "/list "))
	wait("suggestions", func(e Event, _ string) bool { x, ok := e.(CommandSuggestions); return ok && x.Request == 2 })

	requireOK(t, c.RequestStatistics())
	wait("statistics", func(e Event, _ string) bool { _, ok := e.(Statistics); return ok })
	command("advancement grant @a everything", func(e Event) bool { x, ok := e.(Advancements); return ok && len(x.Added) > 0 })
	requireOK(t, c.AdvancementTab("minecraft:story/root"))
	wait("advancement tab", func(e Event, _ string) bool { x, ok := e.(AdvancementTab); return ok && x.ID == "minecraft:story/root" })

	command("worldborder set 256", func(e Event) bool { x, ok := e.(Border); return ok && x.Size == 256 })
	command("difficulty hard", func(e Event) bool { x, ok := e.(Difficulty); return ok && x.Level == 3 })
	command("tick rate 21", func(e Event) bool { x, ok := e.(TickingState); return ok && x.Rate == 21 })
	command("setworldspawn 7 -60 7", func(e Event) bool { x, ok := e.(SpawnPosition); return ok && x.Pos.Y == -60 })
	command("dialog show @a {type:'minecraft:notice',title:'Test'}", func(e Event) bool { x, ok := e.(Dialog); return ok && x.Data != nil })
	command("dialog clear @a", func(e Event) bool { x, ok := e.(Dialog); return ok && x.Clear })
	requireOK(t, c.CustomClick("test:dialog", map[string]any{"input": "hi"}))
	chat("after dialog")
}

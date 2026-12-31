//go:build linux

package collision

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/java"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/world"
)

// TestCalciteCourse reuses one lane. Strict placement keeps unsupported blocks
// and multipart shapes in the exact states from the generated table.
func TestCalciteCourse(t *testing.T) {
	binary := os.Getenv("CALCITE")
	if binary == "" {
		t.Skip("set CALCITE to the local executable")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	binary, err := filepath.Abs(binary)
	check(err)
	var addr string
	for port := 27900; port < 27950; port++ {
		l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			addr = l.Addr().String()
			check(l.Close())
			break
		}
	}
	if addr == "" {
		t.Fatal("no free course port")
	}
	dir := t.TempDir()
	secret := uuid.NewString()
	for name, value := range map[string]string{
		"eula.txt":           "eula=true\n",
		"server.properties":  "server-ip=127.0.0.1\nserver-port=" + strings.TrimPrefix(addr, "127.0.0.1:") + "\nonline-mode=false\nenforce-secure-profile=false\nlevel-type=minecraft:flat\nview-distance=3\nsimulation-distance=3\nspawn-protection=0\ndifficulty=peaceful\n",
		"calcite.properties": "velocity-forwarding=true\nvelocity-secret=" + secret + "\ncrash-guard=false\nhot-restart=false\nconsole-style=vanilla\nlanguage=en\nheartbeat=false\nauto-update=off\nchunk-workers=2\n",
	} {
		check(os.WriteFile(filepath.Join(dir, name), []byte(value), 0600))
	}
	cmd := exec.Command(binary, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	cmd.Stderr = cmd.Stdout
	check(cmd.Start())
	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "Done (") {
				ready <- struct{}{}
			}
		}
		done <- cmd.Wait()
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Calcite exited: %v", err)
	case <-time.After(35 * time.Second):
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		t.Fatal("Calcite failed to start")
	}
	defer func() {
		fmt.Fprintln(in, "stop")
		in.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			t.Error("Calcite failed to stop")
		}
	}()
	bot, err := java.Dial(t.Context(), java.Options{Address: addr, Secret: secret, ViewDistance: 3, Identity: model.Identity{UUID: uuid.New(), Name: ".Course", Address: "127.0.0.1"}})
	check(err)
	defer bot.Close()
	var pos java.Position
	var state uint32
	corrections := 0
	wait := func(what string, accept func(java.Event) bool) {
		t.Helper()
		timer := time.NewTimer(12 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				t.Fatal("timeout waiting for", what)
			case e, ok := <-bot.Events():
				if !ok {
					t.Fatalf("connection ended during %s: %v", what, bot.Err())
				}
				switch v := e.(type) {
				case java.Position:
					pos = v
				case java.Disconnect:
					t.Fatal(v.Reason)
				case java.Blocks:
					for _, change := range v.Changes {
						if change.Pos == (model.BlockPos{}) {
							state = change.State
						}
					}
				}
				if accept(e) {
					return
				}
				if p, ok := e.(java.Position); ok {
					corrections++
					t.Logf("correction during %s to %v", what, p.Pos)
				}
			}
		}
	}
	wait("spawn", func(e java.Event) bool { _, ok := e.(java.Position); return ok })
	check(bot.PlayerLoaded())
	command := func(line string) { _, err := fmt.Fprintln(in, line); check(err) }
	command("forceload add -3 -3 3 3")
	command("fill -3 -1 -3 3 -1 3 stone")
	command("tp @a -0.75 0 0.5")
	wait("course", func(e java.Event) bool {
		p, ok := e.(java.Position)
		return ok && p.Pos == (model.Vec3{X: -.75, Z: .5})
	})
	marker := model.BlockPos{X: 3, Y: 1, Z: 3}
	sync := func(what string) {
		wait(what, func(e java.Event) bool {
			if b, ok := e.(java.Blocks); ok {
				for _, change := range b.Changes {
					if change.Pos == marker {
						return true
					}
				}
			}
			return false
		})
	}
	shapes := course(t)
	steps, adjustments := 0, 0
	for i, o := range shapes {
		command("setblock 0 0 0 " + o.command + " strict")
		command("setblock 3 1 3 " + []string{"stone", "dirt"}[i%2])
		sync(o.command)
		if state != o.id {
			t.Fatalf("placed %s as %d, want %d", o.command, state, o.id)
		}
		shape, known := o.bedrock()
		if !known {
			shape = []world.Box{{0, 0, 0, 1, 1, 1}}
		}
		o.walk(t, i%2 != 0, shape, true, func(last model.Vec3, r Result) {
			if last != pos.Pos {
				t.Fatalf("course discontinuity %s: %v vs %v", o.command, last, pos.Pos)
			}
			steps++
			if r.Correct {
				adjustments++
			}
			check(bot.MoveAndEndTick(pos.Sequence, &r.Pos, nil, r.OnGround, r.Horizontal))
			pos.Pos = r.Pos
		})
	}
	check(bot.Chat("course complete"))
	wait("finish", func(e java.Event) bool {
		v, ok := e.(java.Chat)
		return ok && strings.Contains(v.Text, "course complete")
	})
	// Confirm the server actually moved the player before counting a clean run.
	command(fmt.Sprintf("execute positioned %f %f %f if entity @a[distance=..0.01] run setblock 3 1 3 gold_block", pos.Pos.X, pos.Pos.Y, pos.Pos.Z))
	sync("Calcite position at finish")
	t.Logf("%s: %d obstacles, %d moves, %d local adjustments, %d server corrections", addr, len(shapes), steps, adjustments, corrections)
	if corrections != 0 {
		t.Fail()
	}
}

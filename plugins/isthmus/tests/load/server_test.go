package load

import (
	"bufio"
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
)

const endpointURL = "http://127.0.0.1:28101"

type server struct {
	dir       string
	pid       int
	console   io.WriteCloser
	ready     chan struct{}
	newWorker chan int
	done      chan error
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ports(t *testing.T) {
	for _, port := range []int{28100, 28101} {
		tcp, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		check(t, err)
		check(t, tcp.Close())
	}
	for port := 28101; port <= 28159; port++ {
		if port > 28101 && port < 28110 {
			continue
		}
		udp, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", port))
		check(t, err)
		check(t, udp.Close())
	}
}

func start(t *testing.T, bin, bundle, results string, normal bool) *server {
	t.Helper()
	ports(t)
	dir, err := os.MkdirTemp(filepath.Dir(results), "world-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	check(t, os.MkdirAll(filepath.Join(dir, "plugins/isthmus"), 0700))
	packed, err := os.ReadFile(bundle)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "plugins/isthmus.calcite"), packed, 0600))
	var token [32]byte
	_, err = rand.Read(token[:])
	check(t, err)
	secret := fmt.Sprintf("%x", token)
	limit := 64
	preset := "level-type=minecraft:flat\ngenerate-structures=false"
	if normal {
		limit = 50
		preset = "level-type=minecraft:normal\nlevel-seed=2259\ngamemode=creative\nallow-flight=true"
	}
	for name, text := range map[string]string{
		"server.properties":           "server-ip=127.0.0.1\nserver-port=28100\nonline-mode=false\nenforce-secure-profile=false\n" + preset + "\ndifficulty=peaceful\nview-distance=10\nsimulation-distance=3\npause-when-empty-seconds=0\nmax-players=64\n",
		"calcite.properties":          "heartbeat=false\nauto-update=off\nprofile-upload=false\nvelocity-forwarding=true\nvelocity-secret=" + secret + "\ncrash-guard=true\ncrash-keep-players=true\n",
		"plugins/isthmus/config.toml": "bind='127.0.0.1'\nport=28101\nrelays=['127.0.0.1/32']\nview_distance=10\nplayer_limit=" + strconv.Itoa(limit) + "\nunverified=true\nglobal_linking=false\n",
		"eula.txt":                    "eula=true\n",
	} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0600))
	}
	cmd := exec.Command(bin, "--nogui")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	console, err := cmd.StdinPipe()
	check(t, err)
	pipe, err := cmd.StdoutPipe()
	check(t, err)
	cmd.Stderr = cmd.Stdout
	log, err := os.OpenFile(filepath.Join(results, "calcite.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	check(t, err)
	check(t, cmd.Start())
	s := &server{dir: dir, pid: cmd.Process.Pid, console: console, ready: make(chan struct{}, 1), newWorker: make(chan int, 1), done: make(chan error, 1)}
	go func() {
		handoff := regexp.MustCompile(`The new process \(([0-9]+)\) is running`)
		ansi := regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			line := ansi.ReplaceAllString(strings.ReplaceAll(scanner.Text(), secret, "[redacted]"), "")
			fmt.Fprintln(log, time.Now().Unix(), line)
			if strings.Contains(line, "Isthmus is accepting Bedrock players") {
				select {
				case s.ready <- struct{}{}:
				default:
				}
			}
			if match := handoff.FindStringSubmatch(line); match != nil {
				pid, _ := strconv.Atoi(match[1])
				select {
				case s.newWorker <- pid:
				default:
				}
			}
		}
		log.Close()
		s.done <- cmd.Wait()
		close(s.done)
	}()
	t.Cleanup(func() {
		fmt.Fprintln(console, "stop")
		select {
		case err := <-s.done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(30 * time.Second):
			t.Error("Calcite did not stop in 30 seconds")
			_ = syscall.Kill(-s.pid, syscall.SIGKILL)
			<-s.done
		}
		_ = syscall.Kill(-s.pid, syscall.SIGKILL)
		for _, pattern := range []string{"metrics.csv", "*.pprof"} {
			paths, _ := filepath.Glob(filepath.Join(dir, pattern))
			for _, path := range paths {
				if err := os.Rename(path, filepath.Join(results, filepath.Base(path))); err != nil {
					t.Error(err)
				}
			}
		}
	})
	select {
	case <-s.ready:
	case <-s.done:
		t.Fatal("Calcite stopped during startup")
	case <-time.After(60 * time.Second):
		t.Fatal("listener did not start")
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics.csv")); err != nil {
		t.Fatal("test overlay missing", err)
	}
	return s
}

// Only the worker identified by this server's completed handoff may be killed.
func (s *server) crash(t *testing.T) {
	select {
	case pid := <-s.newWorker:
		group, err := syscall.Getpgid(pid)
		check(t, err)
		cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
		check(t, err)
		world, err := os.Stat(s.dir)
		check(t, err)
		if pid <= 1 || pid == s.pid || group != s.pid || !os.SameFile(cwd, world) {
			t.Fatalf("unexpected Calcite worker %d, group %d, want %d, same world %t", pid, group, s.pid, os.SameFile(cwd, world))
		}
		check(t, syscall.Kill(pid, syscall.SIGKILL))
	default:
		t.Fatal("no completed hot restart")
	}
}

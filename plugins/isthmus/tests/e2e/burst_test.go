package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/df-mc/go-nethernet/endpoint"
	"github.com/sandertv/gophertunnel/minecraft"
)

type sample struct {
	pid, goroutines, heap int
}

func (s *server) sample() sample {
	s.t.Helper()
	dir := filepath.Join(s.dir, ".isthmus")
	data, err := os.ReadFile(filepath.Join(dir, "test-pid"))
	check(s.t, err)
	pid, err := strconv.Atoi(string(data))
	check(s.t, err)
	group, err := syscall.Getpgid(pid)
	check(s.t, err)
	if pid <= 1 || group != s.proc.Process.Pid {
		s.t.Fatalf("unexpected bridge group %d", group)
	}
	path := filepath.Join(dir, "sample")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	check(s.t, syscall.Kill(pid, syscall.SIGUSR1))
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	end := time.After(5 * time.Second)
	for {
		select {
		case <-end:
			s.t.Fatal("no sample from bridge")
		case <-tick.C:
			data, err = os.ReadFile(path)
			if os.IsNotExist(err) {
				continue
			}
			check(s.t, err)
			var m sample
			_, err = fmt.Sscan(string(data), &m.pid, &m.goroutines, &m.heap)
			check(s.t, err)
			if m.pid != pid {
				s.t.Fatal("bridge changed while sampling")
			}
			return m
		}
	}
}

func (s *server) count(n int) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 10*time.Second)
	defer cancel()
	client := endpoint.NewClient()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		status, err := client.Status(ctx, "http://127.0.0.1:27501")
		check(s.t, err)
		if int(status.PlayerCount) == n {
			return
		}
		select {
		case <-ctx.Done():
			s.t.Fatalf("online %d, want %d", status.PlayerCount, n)
		case <-tick.C:
		}
	}
}

func TestBurst(t *testing.T) {
	s := start(t)
	warm := join(t, "Warmup")
	warm.Close()
	s.count(0)
	before := s.sample()
	t.Log("warm baseline", before)
	const n = 20
	type result struct {
		conn *minecraft.Conn
		err  error
	}
	joined := make(chan result, n)
	for i := range n {
		go func() {
			c, err := dial(t, fmt.Sprintf("Burst%02d", i))
			joined <- result{c, err}
		}()
	}
	clients := make([]*minecraft.Conn, 0, n)
	for range n {
		r := <-joined
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		clients = append(clients, r.conn)
		go func() {
			for {
				if _, err := r.conn.ReadPacket(); err != nil {
					return
				}
			}
		}()
	}
	if len(clients) == n {
		s.count(n)
		t.Log("20 online", s.sample())
	}
	for _, c := range clients {
		c.Close()
	}
	s.count(0)
	end := time.Now().Add(20 * time.Second)
	for {
		after := s.sample()
		if after.pid != before.pid {
			t.Fatal("bridge restarted")
		}
		if after.goroutines <= before.goroutines+3 && after.heap <= before.heap+8<<20 {
			t.Log("empty after burst", after)
			return
		}
		if time.Now().After(end) {
			t.Fatalf("resources after disconnect %+v, before %+v", after, before)
		}
		<-time.After(500 * time.Millisecond)
	}
}

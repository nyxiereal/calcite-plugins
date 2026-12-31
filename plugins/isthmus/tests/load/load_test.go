package load

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Opt in only through run.sh. Other integration suites also use SERVER and BUNDLE.
func TestEndurance(t *testing.T) {
	mode := os.Getenv("ISTHMUS_LOAD")
	normal := mode == "terrain"
	if mode != "1" && mode != "smoke" && mode != "recovery" && mode != "persona" && !normal {
		t.Skip("run tests/load/run.sh on an idle host")
	}
	bin, bundle := os.Getenv("SERVER"), os.Getenv("BUNDLE")
	prefix := "results-"
	steps, ramp := 60, 12
	if normal {
		prefix = "terrain-"
		steps, ramp = 18, 4
	}
	results, err := os.MkdirTemp(filepath.Dir(bundle), prefix)
	check(t, err)
	t.Log("results", results)
	s := start(t, bin, bundle, results, normal)
	metrics, err := os.Create(filepath.Join(results, "players.csv"))
	check(t, err)
	defer metrics.Close()
	events, err := os.Create(filepath.Join(results, "events.csv"))
	check(t, err)
	defer events.Close()
	fmt.Fprintln(metrics, "unix,elapsed,online,joined,left,errors,inputs,chunks,centers,chat_received,dropped,observer_chat,observer_centers")
	fmt.Fprintln(events, "unix,elapsed,id,event,join_ms")
	ctx, cancel := context.WithCancel(t.Context())
	pop := &population{fly: normal, events: make(chan event, 512)}
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	start := time.Now()
	elapsed := func() int { return int(time.Since(start).Seconds()) }
	launch := func(first, last int) {
		for id := first; id < last; id++ {
			workers.Go(func() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(id-first) * 250 * time.Millisecond):
					pop.run(ctx, id)
				}
			})
		}
	}
	if mode == "persona" {
		pop.persona = new(personaTraffic)
		launch(0, 50)
		personaLoad(t, s, pop)
		return
	}
	if mode == "smoke" || mode == "recovery" {
		if mode == "recovery" {
			pop.pause = make(chan time.Duration, 1)
		}
		launch(0, 5)
		smoke(t, s, pop)
		return
	}
	launch(0, 20)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var firstPeak, secondPeak int64
	var lastCenter, lastChat int64
	var stalls, continuous int
	for step := 1; step <= steps; {
		select {
		case <-s.done:
			t.Fatal("Calcite stopped during the run")
		case e := <-pop.events:
			fmt.Fprintf(events, "%d,%d,%d,%s,%d\n", time.Now().Unix(), elapsed(), e.id, e.kind, e.duration.Milliseconds())
			if e.id == 0 && e.kind != "join" {
				t.Errorf("observer lost its connection at %d s", elapsed())
			}
		case now := <-ticker.C:
			online := pop.online.Load()
			if step <= ramp {
				firstPeak = max(firstPeak, online)
			} else {
				secondPeak = max(secondPeak, online)
			}
			centers, chats := pop.observerCenters.Load(), pop.observerChats.Load()
			fmt.Fprintf(metrics, "%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d\n", now.Unix(), elapsed(), online, pop.joined.Load(), pop.departed.Load(), pop.errors.Load(), pop.inputs.Load(), pop.chunks.Load(), pop.centers.Load(), pop.chats.Load(), pop.dropped.Load(), chats, centers)
			fmt.Fprintln(s.console, "tps")
			if step > 1 && (centers == lastCenter || chats == lastChat) {
				stalls++
				continuous++
				if continuous == 3 {
					t.Errorf("observer made no progress for 30 seconds at %d s", elapsed())
				}
			} else {
				continuous = 0
			}
			lastCenter, lastChat = centers, chats
			if step%6 == 0 {
				t.Logf("%ds: online %d, joins %d, errors %d, observer centers %d, chats %d", elapsed(), online, pop.joined.Load(), pop.errors.Load(), centers, chats)
			}
			switch step {
			case 3:
				if online == 0 {
					t.Fatal("no successful joins in 30 seconds")
				}
			case ramp:
				launch(20, 50)
			case 30:
				fmt.Fprintln(s.console, "restart")
			case 45:
				s.crash(t)
			}
			step++
		}
	}
	cancel()
	workers.Wait()
	t.Log("peak players", firstPeak, secondPeak, "observer windows without a center change or chat", stalls)
	if firstPeak != 20 || secondPeak != 50 || pop.dropped.Load() == 0 || pop.departed.Load() == 0 || lastCenter < int64(steps*5/6) || lastChat < 50 {
		t.Error("workload incomplete")
	}
	if pop.errors.Load() != 0 {
		t.Errorf("%d unexpected disconnects or join failures", pop.errors.Load())
	}
	if normal {
		return
	}
	// Allow the server to release the last connections and sample the empty bridge.
	<-time.After(22 * time.Second)
}

// Exercise both worker transitions before committing to the full run.
func smoke(t *testing.T, s *server, pop *population) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var centers int64
	for phase := range 3 {
		select {
		case <-s.done:
			t.Fatal("Calcite stopped")
		case <-ticker.C:
		}
		if pop.online.Load() != 5 || pop.joined.Load() != 5 || pop.errors.Load() != 0 || pop.observerCenters.Load() <= centers {
			t.Fatalf("phase %d: online %d, joins %d, errors %d, centers %d", phase, pop.online.Load(), pop.joined.Load(), pop.errors.Load(), pop.observerCenters.Load())
		}
		centers = pop.observerCenters.Load()
		t.Logf("phase %d, five connected, observer centers %d, chats %d", phase, centers, pop.observerChats.Load())
		if pop.pause != nil && phase < 2 {
			select {
			case pop.pause <- 2 * time.Second:
			default:
				t.Fatal("lossy player did not consume the previous pause")
			}
		}
		switch phase {
		case 0:
			fmt.Fprintln(s.console, "restart")
		case 1:
			s.crash(t)
		}
	}
	if pop.pause != nil && (len(pop.pause) != 0 || pop.dropped.Load() == 0) {
		t.Fatal("loss profile not exercised")
	}
	t.Log("dropped datagrams", pop.dropped.Load())
}

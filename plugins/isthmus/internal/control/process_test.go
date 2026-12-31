package control

import (
	"runtime"
	"strings"
	"testing"
)

func TestGCPressure(t *testing.T) {
	b := &Bridge{settings: Settings{MemoryLimitMiB: 512, MemoryCapMiB: 768}, lines: make(chan string, 10)}
	var p gcPressure
	var sample cpuTime
	for i, gc := range []float64{4, 5, 3, 4, 4, 4, 5, 5, 0, 6, 6, 6} {
		sample.busy += 10
		sample.gc += gc
		p.observe(b, sample)
		logs := b.status().Logs
		if i == 5 || i == 11 {
			if len(logs) != 1 || !strings.HasPrefix(logs[0], "Warning: ") || !strings.Contains(logs[0], "memory_limit_mib=512") || !strings.Contains(logs[0], "memory_cap_mib=768") {
				t.Fatalf("interval %d: %v", i, logs)
			}
		} else if len(logs) != 0 {
			t.Fatalf("unexpected warning at interval %d: %v", i, logs)
		}
	}
}

func TestRuntimeCPUClasses(t *testing.T) {
	before := readCPU()
	runtime.GC()
	after := readCPU()
	if after.gc <= before.gc || after.busy <= before.busy {
		t.Fatalf("forced collection did not advance CPU counters: %+v to %+v", before, after)
	}
}

func TestLegacyMemoryDefaults(t *testing.T) {
	for _, tc := range []struct{ players, distance, limit, cap int }{
		{20, 8, 512, 768},
		{50, 10, 1328, 1992},
		{64, 10, 1664, 2496},
		{65, 8, 1233, 1850},
		{10000, 32, 2048, 3072},
	} {
		s := Settings{PlayerLimit: tc.players, ViewDistance: tc.distance}
		s.defaultMemory()
		if s.MemoryLimitMiB != tc.limit || s.MemoryCapMiB != tc.cap {
			t.Errorf("%d players at view %d: got %d/%d, want %d/%d", tc.players, tc.distance, s.MemoryLimitMiB, s.MemoryCapMiB, tc.limit, tc.cap)
		}
	}
	s := Settings{PlayerLimit: 64, ViewDistance: 10, MemoryLimitMiB: 4096, MemoryCapMiB: 5120}
	s.defaultMemory()
	if s.MemoryLimitMiB != 4096 || s.MemoryCapMiB != 5120 {
		t.Fatal("overrode explicit memory limits")
	}
}

func TestLowerMemoryCap(t *testing.T) {
	b := &Bridge{lines: make(chan string, 8)}
	s := Settings{PlayerLimit: 50, ViewDistance: 10}
	s.defaultMemory()
	b.update(s, false)
	lower := Settings{PlayerLimit: 20, ViewDistance: 8}
	lower.defaultMemory()
	b.update(lower, false)
	if now := b.Settings(); now.MemoryLimitMiB != 512 || now.MemoryCapMiB != 1992 {
		t.Fatal("reload did not lower just the target")
	}
	for i, rss := range []int64{1000, 750, 700} {
		if err := b.checkMemory(rss<<20, 768, i == 0); err != nil || b.Settings().MemoryCapMiB != 1992 {
			t.Fatalf("lower cap applied at %d MiB: %v", rss, err)
		}
	}
	if logs := b.status().Logs; len(logs) != 1 || !strings.Contains(logs[0], "memory_cap_mib=768") {
		t.Fatal("missing or repeated cap warning", logs)
	}
	if err := b.checkMemory(1992<<20, 768, false); err == nil {
		t.Fatal("old cap stopped protecting the server")
	}
	b.update(s, false)
	if err := b.checkMemory(600<<20, 768, false); err != nil || b.Settings().MemoryCapMiB != 1992 {
		t.Fatal("superseded cap took effect")
	}
	b.update(lower, false)
	if err := b.checkMemory(600<<20, 768, true); err != nil || b.Settings().MemoryCapMiB != 768 {
		t.Fatal("lower cap did not take effect")
	}
	if err := b.checkMemory(768<<20, 0, false); err == nil {
		t.Fatal("lower cap not enforced")
	}
}

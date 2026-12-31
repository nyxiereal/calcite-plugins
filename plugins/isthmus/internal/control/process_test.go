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

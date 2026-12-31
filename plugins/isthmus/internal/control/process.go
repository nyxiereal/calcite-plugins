package control

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	initialLimitMiB = 512
	initialCapMiB   = initialLimitMiB * 3 / 2
)

// Older plugins omit both memory settings. Match plugin/src/config.rs for them.
func (s *Settings) defaultMemory() {
	if s.MemoryLimitMiB != 0 || s.MemoryCapMiB != 0 {
		return
	}
	perPlayer := 4 + (s.ViewDistance*s.ViewDistance+4)/5
	s.MemoryLimitMiB = min(2048, max(initialLimitMiB, 128+s.PlayerLimit*perPlayer))
	s.MemoryCapMiB = (s.MemoryLimitMiB*3 + 1) / 2
}

// Prepare runs once in the packed, CGO-free bridge, before accepting any secrets.
func Prepare() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	// Limit stderr even if the runtime crashes before control starts.
	var files unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &files); err != nil {
		return err
	}
	files.Cur = min(files.Cur, 8<<20)
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &files); err != nil {
		return err
	}
	debug.SetMemoryLimit(initialLimitMiB << 20)
	// Go may already own epoll and eventfd descriptors. Anything that survived
	// exec lacks FD_CLOEXEC, unlike descriptors opened by the runtime.
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		fd, err := strconv.Atoi(entry.Name())
		if err != nil || fd < 3 {
			continue
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err == unix.EBADF {
			continue
		}
		if err != nil {
			return err
		}
		if flags&unix.FD_CLOEXEC == 0 {
			if err := unix.Close(fd); err != nil {
				return err
			}
		}
	}
	var empty uint64
	if _, _, errno := syscall.AllThreadsSyscall6(unix.SYS_RT_SIGPROCMASK, unix.SIG_SETMASK, uintptr(unsafe.Pointer(&empty)), 0, unsafe.Sizeof(empty), 0, 0); errno != 0 {
		return fmt.Errorf("reset signal mask: %w", errno)
	}
	return nil
}

type cpuTime struct{ gc, busy float64 }

func readCPU() cpuTime {
	samples := [...]metrics.Sample{
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/idle:cpu-seconds"},
	}
	metrics.Read(samples[:])
	// The runtime counts all available processors. Exclude unused capacity.
	return cpuTime{gc: samples[0].Value.Float64(), busy: samples[1].Value.Float64() - samples[2].Value.Float64()}
}

type gcPressure struct {
	previous cpuTime
	high     int
}

func (p *gcPressure) observe(b *Bridge, now cpuTime) {
	gc, busy := now.gc-p.previous.gc, now.busy-p.previous.busy
	p.previous = now
	if busy <= 0 || gc <= 0.3*busy {
		p.high = 0
		return
	}
	p.high++
	// Warn once per sustained episode, even across a Calcite restart.
	if p.high == 3 {
		s := b.Settings()
		b.Log(fmt.Sprintf("Warning: Garbage collection has used over 30%% of bridge CPU for 30 seconds. Check memory_limit_mib=%d and memory_cap_mib=%d or reduce view_distance.", s.MemoryLimitMiB, s.MemoryCapMiB))
	}
}

func (b *Bridge) guardMemory(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	gc := time.NewTicker(10 * time.Second)
	defer gc.Stop()
	pressure := gcPressure{previous: readCPU()}
	for {
		select {
		case <-ctx.Done():
			return
		case <-gc.C:
			pressure.observe(b, readCPU())
		case <-ticker.C:
			b.mu.RLock()
			capMiB := b.settings.MemoryCapMiB
			b.mu.RUnlock()
			if capMiB == 0 {
				capMiB = initialCapMiB
			}
			if err := checkMemory(capMiB); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
	}
}

func checkMemory(capMiB int) error {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return err
	}
	fields := bytes.Fields(data)
	if len(fields) < 2 {
		return fmt.Errorf("cannot read bridge RSS")
	}
	pages, err := strconv.ParseInt(string(fields[1]), 10, 64)
	if err != nil {
		return err
	}
	if rss := pages * int64(os.Getpagesize()); rss >= int64(capMiB)<<20 {
		return fmt.Errorf("bridge RSS reached %d MiB, exiting at memory_cap_mib=%d", rss>>20, capMiB)
	}
	return nil
}

// The restart fixture holds a real TCP socket without logging in.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/control"
)

func serve(ctx context.Context, s control.Settings, b *control.Bridge) error {
	if s.MOTD == "bind test" {
		l, err := net.Listen("tcp", net.JoinHostPort(s.Bind, strconv.Itoa(s.Port)))
		if err != nil {
			return fmt.Errorf("%s: %w", s.VelocitySecret, err)
		}
		defer l.Close()
	}
	if s.MOTD == "memory test" {
		buf := make([]byte, 48<<20)
		for n := 0; n < len(buf); n += 4096 {
			buf[n] = 1
		}
		defer runtime.KeepAlive(buf)
	}
	var conn net.Conn
	var err error
	for ctx.Err() == nil {
		conn, err = net.DialTimeout("tcp", s.JavaAddress, time.Second)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	if conn == nil {
		return nil
	}
	defer conn.Close()
	if !b.Admit() {
		return nil
	}
	defer b.Leave()
	// PR_SET_DUMPABLE blocks even our parent from reading /proc/pid/fd.
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	var sockets []string
	for _, fd := range fds {
		link, _ := os.Readlink("/proc/self/fd/" + fd.Name())
		if strings.HasPrefix(link, "socket:") {
			sockets = append(sockets, link)
		}
	}
	if err = os.WriteFile("sockets", []byte(strings.Join(sockets, " ")), 0600); err != nil {
		return err
	}
	var core unix.Rlimit
	dump, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || dump != 0 || unix.Getrlimit(unix.RLIMIT_CORE, &core) != nil || core.Max != 0 || len(os.Environ()) != 0 || len(os.Args) != 1 || debug.SetMemoryLimit(-1) != int64(s.MemoryLimitMiB)<<20 {
		return fmt.Errorf("unsafe bridge process settings")
	}

	if err = os.WriteFile("fixture", []byte(strconv.Itoa(os.Getpid())+" "+conn.LocalAddr().String()), 0600); err != nil {
		return err
	}
	b.Log("Test connection open")
	if s.MOTD == "sleep test" {
		// An unfinished login keeps the server awake.
		_ = conn.Close()
	}
	for ctx.Err() == nil && b.Settings().MOTD != "updated" {
		if s.MOTD == "heartbeat" && os.Remove("warn") == nil {
			b.Log("Warning: Test heartbeat")
		}
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	if ctx.Err() == nil {
		updated := fmt.Sprintf("%d %d %d", os.Getpid(), debug.SetMemoryLimit(-1)>>20, b.Settings().MemoryCapMiB)
		if err = os.WriteFile("updated.tmp", []byte(updated), 0600); err != nil {
			return err
		}
		if err = os.Rename("updated.tmp", "updated"); err != nil {
			return err
		}
		<-ctx.Done()
	}
	return os.WriteFile("stopped", []byte(strconv.Itoa(os.Getpid())), 0600)
}

func main() {
	if err := control.Prepare(); err != nil {
		fmt.Fprintln(os.Stderr, "Bridge startup:", err)
		os.Exit(1)
	}
	if len(os.Args) == 3 && os.Args[1] == "check" {
		fd, err := strconv.Atoi(os.Args[2])
		if err != nil {
			panic(err)
		}
		if _, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE); err == nil {
			panic("inherited socket")
		}
		var mask unix.Sigset_t
		if unix.PthreadSigmask(unix.SIG_SETMASK, nil, &mask) != nil || mask.Val[0]&(1<<(unix.SIGUSR2-1)) != 0 {
			panic("inherited signal mask")
		}
		_, _ = os.Stderr.Write(make([]byte, 9<<20))
		return
	}
	if err := control.Run(context.Background(), serve); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

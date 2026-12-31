"""Exercise the bundled fixture against local Calcite supervisors only."""

import contextlib
import os
from pathlib import Path
import re
import secrets
import select
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time

BUILD = Path("build").resolve()
BUNDLE = Path(os.environ.get("ISTHMUS_FIXTURE", BUILD / "restart.calcite"))
ATTACHED = r"Bedrock bridge .* connected with"
SECRET = secrets.token_hex(32)


def processes(folder, session):
    for p in Path("/proc").glob("[0-9]*"):
        try:
            if os.getsid(int(p.name)) == session or (p / "cwd").readlink() == folder:
                yield int(p.name), (p / "cmdline").read_bytes().split(b"\0")
        except OSError:
            continue


def sockets(pid):
    held = set()
    for fd in Path(f"/proc/{pid}/fd").iterdir():
        # A descriptor can close between listing the directory and reading the link.
        with contextlib.suppress(FileNotFoundError):
            link = os.readlink(fd)
            if link.startswith("socket:"):
                held.add(link)
    return held


class Server:
    def __init__(self, path, port, config="", forwarding=True, stale=False, pause=0, deep_sleep=False):
        self.path = path
        self.port = port
        self.lines = []
        self.cv = threading.Condition()
        plugins = path / "plugins"
        (plugins / "isthmus").mkdir(parents=True)
        shutil.copy(BUNDLE, plugins / "isthmus.calcite")
        if config:
            (plugins / "isthmus/config.toml").write_text(config)
        if stale:
            work = path / ".isthmus"
            work.mkdir(mode=0o700)
            (work / "bridge.lock").touch(mode=0o600)
            with socket.socket(socket.AF_UNIX) as sock:
                sock.bind(str(work / "control.sock"))
        (path / "eula.txt").write_text("eula=true\n")
        settings = path / "calcite.properties"
        settings.touch(mode=0o600)
        settings.write_text("heartbeat=false\nauto-update=off\nprofile-upload=false\n"
                            f"deep-sleep={str(deep_sleep).lower()}\ndeep-sleep-after-seconds=3\n"
                            "crash-guard=true\ncrash-keep-players=true\n"
                            f"velocity-forwarding={str(forwarding).lower()}\nvelocity-secret={SECRET}\n")
        (path / "server.properties").write_text(
            f"server-ip=127.0.0.1\nserver-port={port}\nonline-mode=false\n"
            "level-type=minecraft\\:flat\nview-distance=3\nsimulation-distance=3\n"
            f"enforce-secure-profile=false\npause-when-empty-seconds={pause}\n")
        self.proc = subprocess.Popen([os.environ["CALCITE"], "--nogui"], cwd=path,
                                     stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     stderr=subprocess.STDOUT, start_new_session=True)
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        for raw in self.proc.stdout:
            line = re.sub(r"\x1b\[[0-9;?]*[A-Za-z]", "", raw.decode(errors="replace")).strip()
            with self.cv:
                self.lines.append(line)
                self.cv.notify_all()

    def wait(self, pattern, start=0, timeout=25):
        with self.cv:
            found = self.cv.wait_for(lambda: any(re.search(pattern, l) for l in self.lines[start:]), timeout)
            if not found:
                raise AssertionError(f"Missing {pattern}\n" + "\n".join(self.lines[-30:]).replace(SECRET, "[redacted]"))

    def command(self, command):
        self.proc.stdin.write((command + "\n").encode())
        self.proc.stdin.flush()

    def child(self):
        children = [pid for pid, args in processes(self.path, self.proc.pid) if b"--gated" in args]
        assert len(children) == 1, children
        return children[0]

    def failed_handoff(self):
        properties = self.path / "server.properties"
        original = properties.read_text()
        properties.write_text(original + "management-server-enabled=true\nmanagement-server-host=127.0.0.1\n"
                              "management-server-port=27311\nmanagement-server-secret=too-short\n"
                              "management-server-tls-enabled=false\n")
        child = self.child()
        self.command("restart")
        self.wait("RESTART FAILED")
        properties.write_text(original)
        assert self.child() == child

    def fixture(self):
        pid, address = (self.path / "fixture").read_text().split()
        pid = int(pid)
        assert [p for p, args in processes(self.path, self.proc.pid) if args[0] == b"isthmus"] == [pid]
        assert Path(f"/proc/{pid}/oom_score_adj").read_text().strip() == "1000"
        assert (self.path / "plugins/isthmus").stat().st_mode & 0o777 == 0o700
        assert (self.path / ".isthmus/bridge.log").stat().st_mode & 0o777 == 0o600
        held = set((self.path / "sockets").read_text().split())
        assert held.isdisjoint(sockets(self.child()) | sockets(self.proc.pid))
        local = int(address.split(":")[-1])
        connections = [row.split() for row in Path("/proc/net/tcp").read_text().splitlines()[1:]]
        states = [row[3] for row in connections if row[1] == f"0100007F:{local:04X}"
                  and row[2] == f"0100007F:{self.port:04X}" and f"socket:[{row[9]}]" in held]
        assert states in (["01"], ["08"]), f"TCP state {states} for {address}"
        assert not any(SECRET in line for line in self.lines)
        return pid, address, states[0]

    def stop(self):
        if self.proc.poll() is None:
            self.command("stop")
            assert self.proc.wait(timeout=20) == 0
        self.wait_empty()

    def wait_empty(self):
        end = time.monotonic() + 10
        while any(processes(self.path, self.proc.pid)):
            assert time.monotonic() < end, "Calcite or bridge lingered"
            threading.Event().wait(0.05)
        if (self.path / "fixture").exists():
            assert (self.path / "stopped").read_text() == (self.path / "fixture").read_text().split()[0]


@contextlib.contextmanager
def server(port, **kwargs):
    with tempfile.TemporaryDirectory(dir=BUILD, prefix="r-") as folder:
        s = Server(Path(folder), port, **kwargs)
        try:
            s.wait(r"Done \(", timeout=60)
            yield s
        finally:
            if s.proc.poll() is None:
                with contextlib.suppress(BrokenPipeError, subprocess.TimeoutExpired):
                    s.command("stop")
                    s.proc.wait(timeout=12)
            for pid, _ in processes(s.path, s.proc.pid):
                with contextlib.suppress(ProcessLookupError):
                    os.kill(pid, signal.SIGKILL)
            s.proc.wait(timeout=5)
            (BUILD / f"restart-{port}.log").write_text("\n".join(s.lines).replace(SECRET, "[redacted]"))


def process_limits():
    with socket.socket() as sock, tempfile.TemporaryFile() as log:
        assert os.readlink(f"/proc/self/fd/{sock.fileno()}") in sockets(os.getpid())
        mask = signal.pthread_sigmask(signal.SIG_BLOCK, {signal.SIGUSR2})
        try:
            subprocess.run([f"{BUNDLE}.bridge", "check", str(sock.fileno())],
                           pass_fds=(sock.fileno(),), stderr=log, check=True, timeout=5)
        finally:
            signal.pthread_sigmask(signal.SIG_SETMASK, mask)
        assert os.fstat(log.fileno()).st_size == 8 << 20
    print("Inherited socket closed, signal mask cleared and stderr capped")


def paused_reload():
    with server(27306, config="grace_seconds=5", pause=2) as s:
        s.wait("Test connection open")
        s.wait("Server empty for 2 seconds, pausing")
        first = s.fixture()
        s.failed_handoff()
        pidfd = os.pidfd_open(first[0])
        try:
            assert not select.select([pidfd], [], [], 6)[0], "failed restart lost the bridge"
        finally:
            os.close(pidfd)
        print("Paused server recovered after a failed handoff")
        config = s.path / "plugins/isthmus/config.toml"
        config.write_text("bad_name=true")
        image = s.path / ".isthmus/bridge"
        image.unlink()
        image.mkdir()
        s.command("plugin reload isthmus")
        s.wait("Reloaded plugin")
        pidfd = os.pidfd_open(first[0])
        try:
            assert not select.select([pidfd], [], [], 6)[0], "paused reload lost the bridge"
        finally:
            os.close(pidfd)
        assert s.fixture()[:2] == first[:2]
        config.write_text('grace_seconds=5\nmotd="updated"\nplayer_limit=64\nview_distance=10')
        # A settings retry must reach the same fixture without a tick or a second reload.
        end = time.monotonic() + 12
        while not (s.path / "updated").exists():
            assert time.monotonic() < end, "did not apply repaired settings"
            threading.Event().wait(0.1)
        pid, limit, cap = map(int, (s.path / "updated").read_text().split())
        assert (pid, limit, cap) == (first[0], 1664, 2496)
        s.stop()
        print("Paused reload kept the bridge and retried invalid settings")


def heartbeat_logs():
    with server(27313, config='motd="heartbeat"') as s:
        s.wait("Test connection open")
        first = s.fixture()
        s.failed_handoff()
        (s.path / "warn").touch()
        s.wait("Warning: Test heartbeat", timeout=5)
        (s.path / "plugins/isthmus/config.toml").write_text("bad_name=true")
        s.command("plugin reload isthmus")
        s.wait("Keeping current Bedrock settings")
        start = len(s.lines)
        (s.path / "warn").touch()
        s.wait("Warning: Test heartbeat", start, timeout=5)
        assert s.fixture()[:2] == first[:2]
        s.stop()
        print("Resumed control and forwarded logs during invalid settings")


def failures():
    with socket.socket() as busy:
        busy.bind(("127.0.0.1", 27310))
        busy.listen()
        with server(27307, config='motd="bind test"\nport=27310') as s:
            s.wait("Bedrock stderr: .*address already in use")
            log = (s.path / ".isthmus/bridge.log").read_text()
            assert SECRET not in log and "[redacted]" in log and "27310" in log
            assert not any(SECRET in line for line in s.lines)
            busy.close()
            s.wait("Test connection open")
            s.stop()
            print("Redacted listener error and recovery")
    with server(27312, config='motd="memory test"\nmemory_limit_mib=96\nmemory_cap_mib=128') as s:
        s.wait("Test connection open")
        first = s.fixture()
        config = s.path / "plugins/isthmus/config.toml"
        config.write_text('motd="updated"\nmemory_limit_mib=16\nmemory_cap_mib=32')
        s.command("plugin reload isthmus")
        s.wait("Reloaded plugin")
        pidfd = os.pidfd_open(first[0])
        try:
            assert not select.select([pidfd], [], [], 2)[0], "lowering the cap killed the bridge"
        finally:
            os.close(pidfd)
        s.wait("Warning: .*memory_cap_mib=32", timeout=5)
        assert s.fixture()[:2] == first[:2]
        assert (s.path / "updated").read_text() == f"{first[0]} 16 128"
        s.stop()
        print("Memory target dropped without killing the occupied bridge")
    with server(27308, config='motd="memory test"\nmemory_limit_mib=16\nmemory_cap_mib=32') as s:
        s.wait("Bedrock stderr: .*memory_cap_mib=32")
        assert s.proc.poll() is None
        (s.path / "plugins/isthmus/config.toml").write_text("memory_limit_mib=128")
        s.wait("Test connection open", len(s.lines))
        s.stop()
        print("Memory cap stopped only the bridge")


def deep_sleep():
    with server(27309, deep_sleep=True, pause=2, config='motd="sleep test"') as s:
        s.wait("Test connection open")
        pid = int((s.path / "fixture").read_text().split()[0])
        s.wait("The server is asleep", timeout=12)
        assert (s.path / "stopped").read_text() == str(pid)
        assert not any(p == pid for p, _ in processes(s.path, s.proc.pid))
        s.proc.terminate()
        s.proc.wait(timeout=10)
        s.wait_empty()
        print("Deep sleep stopped the bridge")


def documented_downloads():
    guide = Path("README.md").read_text()
    for path in Path("internal").rglob("*.go"):
        if not path.name.endswith("_test.go"):
            for host in re.findall(r'"https://([a-z0-9.-]+)', path.read_text()):
                assert f"`{host}`" in guide, f"Document {host} from {path} in README.md"


def run():
    documented_downloads()
    process_limits()
    deep_sleep()
    paused_reload()
    heartbeat_logs()
    failures()
    with server(27300, stale=True) as a:
        a.wait("Test connection open", timeout=5)
        first = a.fixture()
        assert first[2] == "01"
        print("Stale socket and lock", first)
        with server(27301) as b:
            b.wait("Test connection open")
            assert first != b.fixture()
            print("Independent second server", b.fixture())
            b.stop()
        for operation in ("restart", "restart", "crash", "reload"):
            child = a.child()
            at = len(a.lines)
            pidfd = os.pidfd_open(child)
            if operation == "crash":
                os.kill(child, signal.SIGKILL)
            else:
                a.command("plugin reload isthmus" if operation == "reload" else operation)
            a.wait(ATTACHED, at)
            if operation != "reload":
                assert select.select([pidfd], [], [], 10)[0], "old server still active"
            os.close(pidfd)
            assert a.fixture()[:2] == first[:2]
            assert (a.child() == child) == (operation == "reload")
            print(operation, child, a.child(), a.fixture())
        at = len(a.lines)
        os.kill(first[0], signal.SIGKILL)
        a.wait("Test connection open", at)
        assert a.fixture()[0] != first[0]
        print("Bridge recovered", a.fixture())
        a.stop()
        print("Normal stop passed")
    with server(27302) as s:
        s.wait("Test connection open")
        s.proc.kill()
        s.proc.wait(timeout=5)
        s.wait_empty()
        print("Supervisor death stopped the bridge")
    with server(27305, config="grace_seconds=5") as s:
        s.wait("Test connection open")
        child = s.child()
        os.kill(s.proc.pid, signal.SIGSTOP)
        os.kill(child, signal.SIGKILL)
        s.proc.kill()
        s.proc.wait(timeout=5)
        s.wait_empty()
        print("Orphan exited after grace period")
    for port, kwargs, message in [
            (27303, {"config": "bind='0.0.0.0'\nunverified=true"}, "require a loopback bind"),
            (27304, {"forwarding": False}, "Bedrock is off")]:
        with server(port, **kwargs) as s:
            s.wait(message)
            assert not (s.path / ".isthmus").exists()
            s.stop()
            print(message)


if __name__ == "__main__":
    run()

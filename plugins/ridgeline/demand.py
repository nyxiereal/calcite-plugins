"""Bake requested Distant Horizons sections from the local server's saved Overworld."""
import argparse
import fcntl
import logging
import os
import shutil
import signal
import struct
import subprocess
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from flight import BAKE, MIN_FREE, key, saved_chunks


MAX_BATCH = 9 + 17 * 8


def requests(data, now):
    if not 26 <= len(data) <= MAX_BATCH or (len(data) - 9) % 17:
        return
    stamp, caves = struct.unpack_from('>QB', data)
    if caves > 1 or not 0 <= now - stamp <= 1000:
        return
    for slot, order, pos in struct.iter_unpack('>BQQ', data[9:]):
        x = ((pos >> 8 & 0xfffffff) ^ 0x8000000) - 0x8000000
        z = ((pos >> 36) ^ 0x8000000) - 0x8000000
        if pos == key(x, z) and -468750 <= x < 468750 and -468750 <= z < 468750:
            yield slot, order, stamp, caves, x, z


def revision(path):
    try:
        stat = path.stat()
    except FileNotFoundError:
        return None
    return stat.st_dev, stat.st_ino, stat.st_size, stat.st_mtime_ns, stat.st_ctime_ns


def bake(region, replies, slot, order, stamp, caves, x, z):
    if time.time_ns() // 1000000 - stamp > 1000:
        return
    suffix = 'arag' if region.name == 'aragonite' else 'mca'
    source = region / f'r.{x >> 3}.{z >> 3}.{suffix}'
    try:
        before = revision(source)
        if not before or before[-1] > stamp * 1000000:
            return
        env = dict(os.environ, BAKE_SINCE=str(stamp // 1000), BAKE_COPIED=str(stamp // 1000))
        env.pop('BAKE_CAVES', None)
        if caves:
            env['BAKE_CAVES'] = '1'
        with tempfile.TemporaryDirectory(dir=replies) as stage:
            result = subprocess.run([BAKE, stage, source, str(x), str(z)], env=env, timeout=2)
            if result.returncode not in (0, 1):
                logging.warning('Baker exited with status %d for %s', result.returncode, source)
            if result.returncode or revision(source) != before:
                return
            # A rename publishes the request identity and the complete section together.
            tmp = Path(stage) / 'reply'
            with tmp.open('xb') as out, (Path(stage) / f'{key(x, z):016x}').open('rb') as section:
                out.write(struct.pack('>QQ', stamp, order))
                shutil.copyfileobj(section, out)
            tmp.replace(replies / f'{slot:02x}')
    except (OSError, subprocess.TimeoutExpired) as error:
        logging.warning('Cannot bake section %d,%d: %s', x, z, error)


def run(server, workers):
    files = server / 'plugins/ridgeline/files'
    replies = files / 'replies'
    replies.mkdir(parents=True, exist_ok=True)
    if not os.access(BAKE, os.X_OK):
        raise SystemExit('Run make build/bake first')
    pending = set()
    low = False
    with (replies / 'lock').open('a') as lock, ThreadPoolExecutor(max_workers=workers) as pool:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise SystemExit('Another demand helper is running for this server')
        with subprocess.Popen(['inotifywait', '-mq', '-e', 'moved_to', '--format', '%f', files],
                              text=True, stdout=subprocess.PIPE) as events:
            try:
                for name in events.stdout:
                    if name.strip() != 'demand':
                        continue
                    for future in tuple(pending):
                        if future.done():
                            pending.remove(future)
                            future.result()
                    if shutil.disk_usage(replies).free < MIN_FREE:
                        if not low:
                            logging.warning('Baking paused with less than 12 GiB free')
                        low = True
                        continue
                    low = False
                    with (files / 'demand').open('rb') as batch:
                        data = batch.read(MAX_BATCH + 1)
                    region = saved_chunks(server)
                    for job in requests(data, time.time_ns() // 1000000):
                        if len(pending) >= workers * 4:
                            break
                        pending.add(pool.submit(bake, region, replies, *job))
                raise SystemExit('The demand file watcher stopped')
            finally:
                events.terminate()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('server', type=Path)
    parser.add_argument('--workers', type=int, choices=range(1, 9), default=min(8, max(1, len(os.sched_getaffinity(0)) // 2)))
    args = parser.parse_args()
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    try:
        run(args.server.resolve(), args.workers)
    except KeyboardInterrupt:
        pass

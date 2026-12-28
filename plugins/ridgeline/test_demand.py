import struct
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

from demand import bake, requests
from flight import key


class DemandTest(unittest.TestCase):
    def test_batch(self):
        row = struct.pack('>BQQ', 255, 7, key(-1, 1))
        batch = struct.pack('>QB', 2000, 1) + row
        self.assertEqual(list(requests(batch, 2001)), [(255, 7, 2000, 1, -1, 1)])
        for data in [batch[:8], batch[:-1], batch + row * 16, batch[:8] + b'\x02' + row,
                     batch[:-1] + b'\x07', batch[:-8] + struct.pack('>Q', key(468750, 0))]:
            self.assertFalse(list(requests(data, 2001)))
        for now in [1999, 3001]:
            self.assertFalse(list(requests(batch, now)))

    def test_only_complete_stable_sections_replace_the_slot(self):
        region = Path(__file__).resolve().parent / 'build/region'
        with tempfile.TemporaryDirectory() as directory:
            replies = Path(directory)
            slot = replies / 'ff'
            stamp = time.time_ns() // 1000000 + 1
            args = (region, replies, 255, 42, stamp, 1, -1, 1)
            bake(*args)
            data = slot.read_bytes()
            self.assertEqual(struct.unpack_from('>QQQ', data), (stamp, 42, key(-1, 1)))
            self.assertEqual(struct.unpack_from('>QQ', data, -16), (stamp // 1000 * 1000,) * 2)
            self.assertEqual(data[-20], 4)
            slot.write_bytes(b'old')
            with patch('demand.revision', side_effect=[(1, 0), (2, 0)]):
                bake(*args)
            bake(region, replies, 255, 43, stamp, 1, 1, 1)
            self.assertEqual(slot.read_bytes(), b'old')
            self.assertEqual(list(replies.iterdir()), [slot])


if __name__ == '__main__':
    unittest.main()

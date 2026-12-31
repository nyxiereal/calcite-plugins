"""Tests of the release tools, against a stand-in for the store."""

import base64
import hashlib
import io
import json
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest import mock

import plugins
import store
from PIL import Image


class FakeStore:
    """Keeps projects, releases and media as the store does. `log` has the calls that change it."""

    def __init__(self):
        self.projects, self.releases, self.media, self.log, self.files = {}, [], [], [], {}

    def __call__(self, name, /, **a):
        if not name.startswith(("list_", "get_")):
            self.log.append(name)
        return getattr(self, name)(**a)

    def list_projects(self):
        return [{"id": id_, "revision": p["revision"]} for id_, p in self.projects.items()]

    def create_project(self, project, **fields):
        assert project not in self.projects
        self.projects[project] = {**fields, "id": project, "revision": 1}
        return self.projects[project]

    def update_project(self, project, revision, **fields):
        assert self.projects[project]["revision"] == revision
        self.projects[project] |= fields | {"revision": revision + 1}
        return self.projects[project]

    def list_releases(self, project):
        return [r for r in self.releases if r["id"] == project]

    def upload_release(self, project, revision, bundle, notes, tag):
        assert self.projects[project]["revision"] == revision
        data = base64.b64decode(bundle)
        self.add(project, tag.split("-v")[1], hashlib.sha256(data).hexdigest(), "pending")

    def add(self, project, version, digest, state):
        self.releases.append({"id": project, "version": version, "sha256": digest, "state": state, "feedback": "no"})

    def withdraw_release(self, sha256):
        self.releases = [r for r in self.releases if r["sha256"] != sha256]

    def list_media(self, project):
        return {"id": project, "media": self.media}

    def upload_media(self, project, kind, alt, base64):
        data = store.base64.b64decode(base64)
        self.put(kind, alt, data, "pending")

    def put(self, kind, alt, data, state):
        digest = hashlib.sha256(data + state.encode() + str(len(self.media)).encode()).hexdigest()
        self.files[digest] = data
        self.media.append({"kind": kind, "alt": alt, "state": state, "sha256": digest, "url": digest if state != "rejected" else None, "reason": "blurry"})
        return digest

    def delete_media(self, project, sha256):
        self.media = [m for m in self.media if m["sha256"] != sha256]

    def order_media(self, project, gallery):
        self.media.sort(key=lambda m: gallery.index(m["sha256"]) if m["sha256"] in gallery else -1)

    def approve(self):
        for m in self.media:
            m["state"] = "approved"


def png(colour, size=(64, 36)):
    out = io.BytesIO()
    Image.new("RGB", size, colour).save(out, "PNG")
    return out.getvalue()


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        self.store = FakeStore()
        self.version = plugins.manifests()["timber"]["version"]
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.bundle = Path(folder.name) / "timber.calcite"
        self.bundle.write_bytes(b"one")

    def submit(self):
        return store.release(self.store, "timber", self.bundle)

    def test_first_release_makes_the_project(self):
        self.assertIn("submitted, pending", self.submit())
        self.assertEqual(self.store.log, ["create_project", "upload_release"])
        self.assertEqual(self.store.projects["timber"]["name"], "Timberline")

    def test_running_again_sends_nothing(self):
        self.submit()
        self.store.log.clear()
        self.assertIn("already", self.submit())
        self.assertEqual(self.store.log, [])

    def test_a_new_build_replaces_one_in_review(self):
        self.submit()
        self.bundle.write_bytes(b"two")
        self.submit()
        self.assertEqual([r["sha256"] for r in self.store.releases], [hashlib.sha256(b"two").hexdigest()])

    def test_an_approved_version_is_never_replaced(self):
        self.store.add("timber", self.version, "0" * 64, "approved")
        with self.assertRaisesRegex(store.StoreError, "new version"):
            self.submit()
        self.assertEqual(self.store.log, [])

    def test_a_rejection_is_told(self):
        self.store.add("timber", self.version, hashlib.sha256(b"one").hexdigest(), "rejected")
        with self.assertRaisesRegex(store.StoreError, "rejected: no"):
            self.submit()

    def test_a_plugin_held_back_is_not_sent(self):
        for plugin in ("aragonite", "isthmus"):
            self.assertIn("held back", store.release(self.store, plugin, self.bundle))
        self.assertEqual(self.store.log, [])


class MediaTest(unittest.TestCase):
    def setUp(self):
        self.store = FakeStore()
        self.store.add("timber", "0.1.0", "0" * 64, "approved")

    def sync(self):
        return store.media(self.store, "timber", self.store.files.__getitem__)

    def gallery(self):
        return [m for m in self.store.media if m["kind"] == "gallery"]

    def test_images_wait_for_a_first_release(self):
        self.store.releases.clear()
        self.assertIn("wait", self.sync()[0])
        self.assertEqual(self.store.log, [])

    def test_sends_once(self):
        self.sync()
        self.assertEqual(self.store.log, ["upload_media", "upload_media"])
        self.assertEqual(self.sync(), [])
        self.store.approve()
        self.assertEqual(self.sync(), [])

    def test_old_banner_stays_until_the_new_one_is_approved(self):
        old = self.store.put("gallery", plugins.settings()["timber"]["banner"], png("red"), "approved")
        self.sync()
        self.sync()
        self.assertIn(old, [m["sha256"] for m in self.gallery()])
        self.store.approve()
        self.sync()
        self.assertEqual(len(self.gallery()), 1)
        self.assertNotIn(old, [m["sha256"] for m in self.gallery()])

    def test_images_from_elsewhere_stay_behind_ours(self):
        other = self.store.put("gallery", "A photo from Creator Studio", png("red"), "approved")
        self.sync()
        self.store.approve()
        self.sync()
        self.assertEqual([m["sha256"] for m in self.gallery()].index(other), 1)
        self.assertNotIn("delete_media", self.store.log)
        self.store.log.clear()
        self.assertEqual((self.sync(), self.store.log), ([], []))

    def test_a_rejected_image_is_not_sent_again(self):
        self.store.put("gallery", plugins.settings()["timber"]["banner"], png("red"), "rejected")
        self.assertTrue(any("blurry" in line for line in self.sync()))
        self.assertEqual(self.store.log, ["upload_media"])

    def test_alike(self):
        art = store.pixels((plugins.ROOT / "plugins/timber/art/banner.png").read_bytes())
        self.assertTrue(store.alike(art, art.copy()))
        self.assertFalse(store.alike(art, Image.new("RGB", art.size, "white")))
        self.assertFalse(store.alike(art, Image.new("RGB", (64, 64))))


class CallTest(unittest.TestCase):
    """The requests themselves, to a server on this machine."""

    def serve(self, *answers):
        seen, left = [], list(answers)

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                seen.append((self.headers["Authorization"], json.loads(self.rfile.read(int(self.headers["Content-Length"])))))
                code, body = left.pop(0)
                data = json.dumps(body).encode()
                self.send_response(code)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *_):
                pass

        server = HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return store.Store("secret", f"http://127.0.0.1:{server.server_port}/mcp"), seen

    def test_call(self):
        call, seen = self.serve((200, {"result": {"content": [], "structuredContent": {"data": [1]}}}))
        self.assertEqual(call("list_releases", project="timber"), [1])
        self.assertEqual(seen[0][0], "Bearer secret")
        self.assertEqual(seen[0][1]["params"], {"name": "list_releases", "arguments": {"project": "timber"}})

    def test_errors_never_show_the_key(self):
        call, _ = self.serve((200, {"result": {"isError": True, "content": [{"type": "text", "text": "revision_conflict"}]}}), (401, {}))
        for _ in range(2):
            with self.assertRaises(store.StoreError) as caught:
                call("update_project")
            self.assertNotIn("secret", str(caught.exception))

    def test_only_reading_is_tried_again(self):
        good = (200, {"result": {"content": [{"type": "text", "text": "[]"}]}})
        call, seen = self.serve((503, {}), good, (503, {}))
        with mock.patch("time.sleep"):
            self.assertEqual(call("list_projects"), [])
            with self.assertRaises(store.StoreError):
                call("upload_release")
        self.assertEqual(len(seen), 3)


class PluginsTest(unittest.TestCase):
    def test_affected(self):
        every = sorted(plugins.manifests())
        self.assertEqual(plugins.affected(["versions.env"]), every)
        self.assertEqual(plugins.affected(["plugins/LICENSE"]), every)
        self.assertEqual(plugins.affected(["plugins/NOTICE"]), every)
        self.assertEqual(plugins.affected(["crates/nbt/src/lib.rs"]), ["discord_bridge", "voicechat"])
        self.assertEqual(plugins.affected(["Cargo.lock"]), ["discord_bridge", "isthmus", "voicechat"])
        for name in ("go.mod", "go.sum", "cmd/bridge/main.go", "internal/control/bridge.go"):
            self.assertEqual(plugins.affected([f"plugins/isthmus/{name}"]), ["isthmus"])
        self.assertEqual(plugins.affected(["testing/mc.py"]), ["discord_bridge", "hitch", "voicechat"])
        self.assertEqual(plugins.affected(["plugins/aragonite/src/store.c"]), ["aragonite", "ridgeline"])
        self.assertEqual(plugins.affected(["plugins/timber/timber.calx", "README.md"]), ["timber"])
        self.assertEqual(plugins.affected(["plugins/timber/README.md", "plugins/timber/art/icon.png", "tools/store.py"]), [])

    def test_plan_releases_what_has_no_tag(self):
        versions = {id_: m["version"] for id_, m in plugins.manifests().items()}
        tags = [plugins.tag(id_, v) for id_, v in versions.items() if id_ not in ("timber", "aragonite", "isthmus")]
        with mock.patch.object(plugins, "git", lambda *a: tags if a[0] == "tag" else ["plugins/isthmus/go.mod"]):
            self.assertEqual(plugins.plan("HEAD"), {"test": ["isthmus", "timber"], "release": ["timber"]})


if __name__ == "__main__":
    unittest.main()

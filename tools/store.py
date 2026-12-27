"""Publishes to Calcite's plugin store over its MCP endpoint.

    tools/store.py release PLUGIN BUNDLE    submits a bundle, with its listing
    tools/store.py media [PLUGIN ...]       brings the icons, banners and screenshots up to date
    tools/store.py status                   says what the store has, and changes nothing

CALCITE_STORE_KEY has a creator key, or CALCITE_STORE_KEY_FILE names a file with one. Every command
can be run again after it failed: what the store has already isn't sent twice.
"""

import base64
import hashlib
import io
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

from plugins import ROOT, manifests, settings, tag

URL = os.environ.get("CALCITE_STORE_URL", "https://calcitemc.com/mcp")
LIVE = ("approved", "pending")


class StoreError(Exception):
    pass


class Store:
    def __init__(self, key, url=URL):
        self.key, self.url, self.calls = key, url, 0

    def __call__(self, name, /, **arguments):
        """What a tool answers. Reading is tried again when the store is busy, writing isn't."""
        self.calls += 1
        body = json.dumps({"jsonrpc": "2.0", "id": self.calls, "method": "tools/call", "params": {"name": name, "arguments": arguments}})
        headers = {"Authorization": f"Bearer {self.key}", "Content-Type": "application/json", "Accept": "application/json", "User-Agent": "calcite-plugins"}
        request = urllib.request.Request(self.url, body.encode(), headers)
        tries = 4 if name.startswith(("list_", "get_")) else 1
        for left in reversed(range(tries)):
            try:
                with urllib.request.urlopen(request, timeout=120) as reply:
                    answer = json.load(reply)
                break
            except urllib.error.HTTPError as error:
                if error.code not in (429, 500, 502, 503, 504) or not left:
                    raise StoreError(f"{name}: HTTP {error.code} {error.read(500).decode(errors='replace')}") from None
            except (urllib.error.URLError, TimeoutError) as error:
                if not left:
                    raise StoreError(f"{name}: {error}") from None
            time.sleep(5 * (tries - left))
        if "error" in answer:
            raise StoreError(f"{name}: {answer['error'].get('message')}")
        result = answer["result"]
        text = "".join(part.get("text", "") for part in result.get("content", []))
        if result.get("isError"):
            raise StoreError(f"{name}: {text}")
        if "structuredContent" in result:
            return result["structuredContent"].get("data")
        try:
            return json.loads(text)
        except ValueError:
            return text


def listing(id_, manifest):
    """A draft's fields, from the manifest that the release's own entry is made from."""
    told = manifest["directory"]
    return {
        "kind": "plugin",
        "name": manifest["name"],
        "summary": told["summary"],
        "description": (ROOT / "plugins" / id_ / told["description_file"]).read_text(),
        "category": told["category"],
        "tags": told.get("tags", []),
        "repository": told["source"],
        "homepage": told["homepage"],
        "issues": told["issues"],
        "license": told["license"],
        "commands": told.get("commands", []),
        "calcite": told["compatibility"][0]["calcite_version"],
    }


def release(store, id_, bundle):
    """Submits a bundle, unless the store has it. Gives what came of it."""
    manifest = manifests()[id_]
    if not settings()[id_].get("store", True):
        return f"{id_}: not for the store. {settings()[id_].get('why', '')}".strip()
    version, data = manifest["version"], bundle.read_bytes()
    digest = hashlib.sha256(data).hexdigest()
    ours = [r for r in store("list_releases", project=id_) if r["version"] == version]
    for old in ours:
        if old["sha256"] == digest and old["state"] in LIVE:
            return f"{id_} {version}: the store has it already, {old['state']}"
        if old["state"] == "approved":
            raise StoreError(f"{id_} {version} is approved with other bytes. Give the plugin a new version.")
        if old["state"] == "rejected" and old["sha256"] == digest:
            raise StoreError(f"{id_} {version} was rejected: {old.get('feedback')}")

    fields = listing(id_, manifest)
    drafts = {draft["id"]: draft for draft in store("list_projects")}
    if id_ in drafts:
        draft = store("update_project", project=id_, revision=drafts[id_]["revision"], **fields)
    else:
        draft = store("create_project", project=id_, **fields)
    for old in ours:
        if old["state"] == "pending":
            store("withdraw_release", sha256=old["sha256"])
    store("upload_release", project=id_, revision=draft["revision"], bundle=base64.b64encode(data).decode(),
          notes=manifest["directory"]["notes"], tag=tag(id_, version))
    now = next((r["state"] for r in store("list_releases", project=id_) if r["sha256"] == digest), None)
    if now is None:
        raise StoreError(f"{id_} {version}: the store took it and doesn't list it")
    return f"{id_} {version}: submitted, {now}"


# ---- media ----

def pixels(data):
    from PIL import Image

    return Image.open(io.BytesIO(data)).convert("RGB")


def alike(ours, theirs):
    """Whether two images show the same, as the store encodes them again and shrinks big ones."""
    from PIL import ImageChops, ImageStat

    if abs(ours.width * theirs.height - ours.height * theirs.width) > 2 * max(ours.size):
        return False
    if ours.size != theirs.size:
        ours = ours.resize(theirs.size)
        return max(ImageStat.Stat(ImageChops.difference(ours, theirs)).mean) < 4
    return ImageChops.difference(ours, theirs).getbbox() is None


def fetch(url):
    request = urllib.request.Request(urllib.parse.urljoin(URL, url), headers={"User-Agent": "calcite-plugins"})
    with urllib.request.urlopen(request, timeout=60) as reply:
        return reply.read()


def media(store, id_, get=fetch):
    """Brings a plugin's images up to date. Gives a line for each thing it did or can't do yet."""
    how, folder = settings()[id_], ROOT / "plugins" / id_
    if not how.get("store", True):
        return []
    if not any(r["state"] == "approved" and not r.get("revoked_at") for r in store("list_releases", project=id_)):
        return [f"{id_}: its images wait for the store to approve a first release"]
    there, said = store("list_media", project=id_)["media"], []
    live = [item for item in there if item["state"] in LIVE]
    images = {item["sha256"]: pixels(get(item["url"])) for item in live if item["kind"] != "trailer" and item["url"]}
    wanted = [("icon", "art/icon.png", f"The icon of {manifests()[id_]['name']}")]
    wanted += [("gallery", file, alt) for file, alt in [["art/banner.png", how["banner"]], *how.get("gallery", [])]]

    order, waiting = [], False
    for kind, file, alt in wanted:
        data = (folder / file).read_bytes()
        same = [i for i in live if i["kind"] == kind and i["sha256"] in images and alike(pixels(data), images[i["sha256"]])]
        approved = [i for i in same if i["state"] == "approved"]
        if kind == "gallery":
            order += [i["sha256"] for i in approved[:1]]
            waiting |= not approved
        if same:
            continue
        refused = [i for i in there if i["kind"] == kind and i["state"] == "rejected" and i["alt"] == alt]
        if refused:
            said.append(f"{id_}: the store rejected {file}: {refused[-1]['reason']}. Remove it in Creator Studio to send it again.")
            continue
        store("upload_media", project=id_, kind=kind, alt=alt, base64=base64.b64encode(data).decode())
        said.append(f"{id_}: sent {file}")

    # An image goes once the one in its place is up, so the page is never without a banner. One that
    # somebody added in Creator Studio, with a description of its own, is left alone.
    shown = [i for i in live if i["kind"] == "gallery" and i["state"] == "approved"]
    others = [i for i in shown if i["sha256"] not in order]
    if not waiting:
        ours = {alt for kind, _, alt in wanted if kind == "gallery"}
        for old in [i for i in others if i["alt"] in ours]:
            store("delete_media", project=id_, sha256=old["sha256"])
            others.remove(old)
            said.append(f"{id_}: removed an image that was replaced, {old['sha256'][:12]}")
        order += [i["sha256"] for i in others]
        if [i["sha256"] for i in shown if i["sha256"] in order] != order:
            store("order_media", project=id_, gallery=order)
            said.append(f"{id_}: put its images in order")
    return said


def status(store):
    for id_, manifest in manifests().items():
        there = store("list_releases", project=id_)
        states = ", ".join(f"{r['version']} {r['state']}" for r in there) or "nothing"
        print(f"{id_}: here {manifest['version']}, in the store {states}")


def main(args):
    file = os.environ.get("CALCITE_STORE_KEY_FILE")
    key = Path(file).read_text().strip() if file else os.environ.get("CALCITE_STORE_KEY", "").strip()
    if not key:
        raise SystemExit("CALCITE_STORE_KEY has no key for the store")
    store, failed = Store(key), False
    match args:
        case ["release", id_, bundle]:
            print(release(store, id_, Path(bundle)))
        case ["media", *ids]:
            for id_ in ids or manifests():
                try:
                    print("\n".join(media(store, id_) or [f"{id_}: its images are up to date"]))
                except (StoreError, OSError) as error:
                    print(f"{id_}: {error}", file=sys.stderr)
                    failed = True
        case ["status"]:
            status(store)
        case _:
            raise SystemExit(__doc__)
    return failed


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except StoreError as error:
        sys.exit(f"The store refused: {error}")

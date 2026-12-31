"""What the plugins are and which of them CI has to build or release.

    tools/plugins.py check                       checks every manifest against its sources
    tools/plugins.py plan [BASE]                 what changed since BASE, and what has no release yet
    tools/plugins.py bump timber 0.3.0 NOTES     sets a version everywhere, and what's new in it
"""

import json
import re
import subprocess
import sys
import tomllib
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
REPO = "https://github.com/nyxiereal/calcite-plugins"
# A change to one of these can change every plugin's build. The tools that only draw or publish,
# the workflows and the documentation can't.
SHARED = ("common.mk", "plugins/LICENSE", "plugins/NOTICE", "versions.env", "tools/setup.sh")
RUST = ("Cargo.toml", "Cargo.lock", ".cargo/", "rust-toolchain.toml", "tools/third_party.py", "tools/licences/")
CATEGORIES = {"admin", "chat", "economy", "gameplay", "library", "minigames", "protection", "utility", "world", "other"}


def load(path):
    return tomllib.loads(path.read_text())


def manifests():
    """Each plugin's manifest, by its ID."""
    return {path.parent.name: load(path) for path in sorted((ROOT / "plugins").glob("*/plugin.toml"))}


def settings():
    """How each plugin is released, from plugins.toml."""
    return load(ROOT / "plugins.toml")


def tag(id_, version):
    return f"{id_}-v{version}"


def versioned(id_):
    """Every place besides plugin.toml that has a plugin's version, as a file and a pattern."""
    folder = ROOT / "plugins" / id_
    for file in (folder / "calx.toml", folder / "src/calx.toml", folder / "Cargo.toml"):
        if file.exists():
            yield file, r'(?m)(^version = ")([^"]+)'
    for file in sorted([*folder.glob("*.calx"), *folder.glob("src/*.calx")]):
        text = file.read_text()
        for pattern in (r'(@plugin\([^)]*version: ")([^"]+)', r'(const NAME: str = "[^"]* )(\d+\.\d+\.\d+)'):
            if re.search(pattern, text):
                yield file, pattern


def problems():
    """What's wrong with the manifests, one line each."""
    found, how = [], settings()
    for id_, manifest in manifests().items():
        folder, listing = ROOT / "plugins" / id_, manifest.get("directory", {})

        def wrong(text):
            found.append(f"{id_}: {text}")

        if manifest["id"] != id_:
            wrong(f"its folder isn't named for its ID, {manifest['id']}")
        if not re.fullmatch(r"\d+\.\d+\.\d+", manifest["version"]):
            wrong(f"{manifest['version']} isn't a version such as 1.2.3")
        for file, pattern in versioned(id_):
            has = re.search(pattern, file.read_text())[2]
            if has != manifest["version"]:
                wrong(f"{file.relative_to(folder)} has version {has}, and plugin.toml {manifest['version']}")
        for key in ("summary", "category", "license", "notes", "description_file", "homepage", "source", "issues"):
            if not listing.get(key):
                wrong(f"[directory] has no {key}")
        if len(listing.get("summary", "")) > 256 or len(listing.get("notes", "")) > 2000:
            wrong("its summary is over 256 characters or its notes are over 2000")
        if listing.get("category") not in CATEGORIES:
            wrong(f"the store has no category {listing.get('category')}")
        tags = listing.get("tags", [])
        if len(tags) > 5 or len(set(tags)) < len(tags) or not all(re.fullmatch(r"[a-z0-9-]{1,24}", t) for t in tags):
            wrong("it can have five different tags of up to 24 letters, digits and hyphens")
        if listing.get("source") != f"{REPO}/tree/main/plugins/{id_}":
            wrong("its source link isn't its folder")
        for file in ("LICENSE", "README.md", "assets/description.md", "art/icon.png", "art/banner.png"):
            if not (folder / file).is_file():
                wrong(f"it has no {file}")
        if id_ not in how:
            wrong("plugins.toml doesn't say how to release it")
            continue
        for image, alt in [["art/banner.png", how[id_].get("banner", "")], *how[id_].get("gallery", [])]:
            if not (folder / image).is_file() or not 0 < len(alt) <= 200:
                wrong(f"{image} is missing, or its description is empty or over 200 characters")
    found += [f"{id_}: plugins.toml has it, and there's no such plugin" for id_ in how if id_ not in manifests()]
    return found


def affected(files):
    """The plugins whose build or tests a change to these files can change."""
    every, hit = manifests(), set()
    for file in files:
        if file.startswith(SHARED):
            return sorted(every)
        if file == "testing/mc.py":
            hit.update(("discord_bridge", "hitch", "voicechat"))
        if file.startswith("crates/nbt/"):
            hit.update(("discord_bridge", "voicechat"))
        if file.startswith(RUST):
            hit |= {id_ for id_ in every if (ROOT / "plugins" / id_ / "Cargo.toml").exists()}
        parts = file.split("/")
        if parts[0] == "plugins" and len(parts) > 2 and parts[1] in every and not (parts[2] == "art" or file.endswith("README.md")):
            hit.add(parts[1])
    if "aragonite" in hit:
        # Its baker reads Aragonite's files with Aragonite's own code.
        hit.add("ridgeline")
    return sorted(hit)


def git(*args):
    return subprocess.run(["git", *args], cwd=ROOT, capture_output=True, text=True, check=True).stdout.split("\n")[:-1]


def plan(base=None):
    """The plugins to test, and of those the ones to release, whose version has no tag yet."""
    every, how = manifests(), settings()
    known = base and subprocess.run(["git", "cat-file", "-e", f"{base}^{{commit}}"], cwd=ROOT, capture_output=True).returncode == 0
    changed = affected(git("diff", "--name-only", base, "HEAD")) if known else sorted(every)
    tags = set(git("tag"))
    release = [id_ for id_, manifest in every.items() if how[id_].get("release", True) and tag(id_, manifest["version"]) not in tags]
    return {"test": sorted({*changed, *release}), "release": release}


def bump(id_, version, notes):
    """Sets a plugin's version wherever it's written, and what's new in it."""
    if id_ not in manifests() or not re.fullmatch(r"\d+\.\d+\.\d+", version) or not notes.strip() or len(notes) > 2000:
        raise SystemExit("usage: tools/plugins.py bump PLUGIN 1.2.3 'What is new, in up to 2000 characters'")
    for file, pattern in versioned(id_):
        file.write_text(re.sub(pattern, lambda m: m[1] + version, file.read_text(), count=1))
    file = ROOT / "plugins" / id_ / "plugin.toml"
    text = re.sub(r'(?m)^version = ".*"', f'version = "{version}"', file.read_text(), count=1)
    # JSON's strings are TOML's too.
    file.write_text(re.sub(r"(?m)^notes = .*", lambda _: f"notes = {json.dumps(notes, ensure_ascii=False)}", text, count=1))
    if (file.parent / "Cargo.toml").exists():
        subprocess.run(["cargo", "metadata", "--format-version", "1", "--offline"], cwd=ROOT, capture_output=True, check=True)


def main(args):
    match args:
        case ["check"]:
            found = problems()
            print("\n".join(found) or "The manifests are in order.")
            return bool(found)
        case ["plan", *base] if len(base) < 2:
            for name, plugins in plan(*base).items():
                print(f"{name}={json.dumps(plugins)}")
        case ["bump", id_, version, notes]:
            bump(id_, version, notes)
        case _:
            print(__doc__)
            return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

"""Writes the THIRD_PARTY.md of each Rust plugin: the licences of the crates that end up in it."""

import json
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PLUGINS = {"discord_bridge": "wasm32-unknown-unknown", "voicechat": "all"}


def cargo(*args):
    return subprocess.run(["cargo", *args], cwd=ROOT, capture_output=True, text=True, check=True).stdout


def write(plugin, target, packages):
    tree = cargo("tree", "-p", plugin, "--target", target, "-e", "normal,no-proc-macro", "--prefix", "none", "--format", "{p}")
    used = {tuple(line.split()[:2]) for line in tree.splitlines()}
    texts, missing = {}, []
    for package in sorted(packages, key=lambda p: (p["name"], p["version"])):
        # The crates of this repository have no source.
        if (package["name"], "v" + package["version"]) not in used or package["source"] is None:
            continue
        files = sorted(Path(package["manifest_path"]).parent.glob("LICEN[SC]E*"))
        # Of a choice of licences, the plugins take MIT.
        chosen = next((file for file in files if "MIT" in file.name), files[0] if files else None)
        if chosen is None and package["name"].startswith("twilight-"):
            # Its crates leave out the licence of their repository.
            chosen = ROOT / "tools/licences/twilight.txt"
        name = f"[{package['name']} {package['version']}]({package['repository']}), {package['license']}"
        if chosen:
            texts.setdefault(chosen.read_text().strip(), []).append(name)
        else:
            missing.append(name)

    out = ["# Third-party licences", "", "The plugin contains Rust's standard library, with the crates inside it, and these crates."]
    rust = (ROOT / "tools/licences/rust.txt").read_text().strip()
    out += ["", "- [Rust's standard library](https://github.com/rust-lang/rust), MIT OR Apache-2.0", "", "```text", rust, "```"]
    for text, names in texts.items():
        out += ["", *(f"- {name}" for name in names), "", "```text", text, "```"]
    if missing:
        out += ["", "These crates come without a licence file. Their manifests state the licence.", "", *(f"- {name}" for name in missing)]
    (ROOT / "plugins" / plugin / "THIRD_PARTY.md").write_text("\n".join(out) + "\n")
    print(f"{plugin}: {len(texts)} licences, {len(missing)} crates without a file")


if __name__ == "__main__":
    every = json.loads(cargo("metadata", "--format-version", "1"))["packages"]
    for plugin, target in PLUGINS.items():
        write(plugin, target, every)

"""Write the notices for Rust plugins, including the Go bridge in Isthmus."""

import argparse
import json
import os
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PLUGINS = {"discord_bridge": "wasm32-unknown-unknown", "voicechat": "all", "isthmus": "x86_64-unknown-linux-gnu"}


def cargo(*args):
    return subprocess.run(["cargo", *args], cwd=ROOT, capture_output=True, text=True, check=True).stdout


def bridge():
    folder = ROOT / "plugins/isthmus"
    licences = ROOT / "tools/licences"
    geyser = (licences / "geyser.txt").read_text().strip()
    out = [(licences / "isthmus.md").read_text().strip(), "", "## Geyser and game data", "",
           "Isthmus adapts Geyser's double chest pairing and trade NBT conventions.",
           "Geyser also informed how Isthmus handles block use.", "", "```text", geyser, "```"]
    for tool in ("mappings", "items", "entities"):
        notice = (folder / "tools" / tool / "THIRD_PARTY").read_text().replace(geyser, "").strip()
        out += ["", f"### {tool.capitalize()}", "", "```text", notice, "```"]

    def go(*args):
        return subprocess.check_output(["go", *args], cwd=folder, text=True,
                                       env={**os.environ, "CGO_ENABLED": "0"}).strip()

    licence = Path(go("env", "GOROOT")) / "LICENSE"
    if not licence.exists():  # Arch packages the notice separately.
        licence = Path("/usr/share/licenses/go/LICENSE")
    texts = {licence.read_text().strip(): ["Go standard library"]}
    template = "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}"
    modules = go("list", "-deps", "-f", template, "./cmd/bridge")
    for line in sorted(set(modules.splitlines())):
        name, version, directory = line.split(maxsplit=2)
        root = Path(directory)
        files = sorted(p for p in root.glob("LICEN[SC]E*") if p.is_file())
        if not files:
            raise ValueError(f"No licence for {name} {version}")
        for path in files + sorted(root.glob("NOTICE*")):
            texts.setdefault(path.read_text().strip(), []).append(f"{name} {version}")
    out += ["", "## Go bridge"]
    for text, names in texts.items():
        out += ["", *(f"- {name}" for name in names), "", "```text", text, "```"]
    return out + ["", "## Rust plugin"]


def write(plugin, target, packages, check):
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
    if plugin == "isthmus":
        out = bridge()
    rust = (ROOT / "tools/licences/rust.txt").read_text().strip()
    out += ["", "- [Rust's standard library](https://github.com/rust-lang/rust), MIT OR Apache-2.0", "", "```text", rust, "```"]
    for text, names in texts.items():
        out += ["", *(f"- {name}" for name in names), "", "```text", text, "```"]
    if missing:
        out += ["", "These crates come without a licence file. Their manifests state the licence.", "", *(f"- {name}" for name in missing)]
    path = ROOT / "plugins" / plugin / "THIRD_PARTY.md"
    content = "\n".join(line.rstrip() for line in "\n".join(out).splitlines()) + "\n"
    if check:
        if path.read_text() != content:
            raise SystemExit(f"Run python3 tools/third_party.py {plugin} to update notices")
    else:
        path.write_text(content)
    print(f"{plugin}: {len(texts)} licences, {len(missing)} crates without a file")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("plugin", nargs="?", choices=PLUGINS)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    every = json.loads(cargo("metadata", "--format-version", "1"))["packages"]
    for plugin in [args.plugin] if args.plugin else PLUGINS:
        write(plugin, PLUGINS[plugin], every, args.check)

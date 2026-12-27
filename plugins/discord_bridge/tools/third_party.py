"""Writes THIRD_PARTY.md: the licences of the crates that end up in the plugin."""

import json
import subprocess
from pathlib import Path

root = Path(__file__).parent.parent
tree = subprocess.run(["cargo", "tree", "--target", "wasm32-unknown-unknown", "-e", "normal,no-proc-macro", "--prefix", "none", "--format", "{p}"], cwd=root, capture_output=True, text=True, check=True).stdout
used = {tuple(line.split()[:2]) for line in tree.splitlines()}
packages = json.loads(subprocess.run(["cargo", "metadata", "--format-version", "1"], cwd=root, capture_output=True, text=True, check=True).stdout)["packages"]

texts, missing = {}, []
for package in sorted(packages, key=lambda p: p["name"]):
    if (package["name"], "v" + package["version"]) not in used or package["name"] == "discord_bridge":
        continue
    files = sorted(Path(package["manifest_path"]).parent.glob("LICEN[SC]E*"))
    # Of a choice of licences, the bridge takes MIT.
    chosen = next((file for file in files if "MIT" in file.name), files[0] if files else None)
    if chosen is None and package["name"].startswith("twilight-"):
        # Its crates leave out the licence of their repository.
        chosen = root / "tools/twilight-license.txt"
    name = f"[{package['name']} {package['version']}]({package['repository']}), {package['license']}"
    if chosen:
        texts.setdefault(chosen.read_text().strip(), []).append(name)
    else:
        missing.append(name)

out = ["# Third-party licences", "", "The plugin contains Rust's standard library, with the crates inside it, and these crates."]
rust = (root / "tools/rust-license.txt").read_text().strip()
out += ["", "- [Rust's standard library](https://github.com/rust-lang/rust), MIT OR Apache-2.0", "", "```text", rust, "```"]
for text, names in texts.items():
    out += ["", *(f"- {name}" for name in names), "", "```text", text, "```"]
if missing:
    out += ["", "These crates come without a licence file. Their manifests state the licence.", "", *(f"- {name}" for name in missing)]
(root / "THIRD_PARTY.md").write_text("\n".join(out) + "\n")
print(len(texts), "licences,", len(missing), "crates without a file:", missing)

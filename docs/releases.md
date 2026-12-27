# Release a plugin

Each plugin has its own version and Git tag. A change to a guide needs no version bump. To read the guide shipped with a particular release, select its tag on GitHub or read it from Git.

```sh
git fetch origin --tags
git show timber-v0.2.1:plugins/timber/README.md
```

## Where to edit

| Change | File |
| --- | --- |
| Installation, permissions, settings and examples | The plugin's `README.md` |
| Text that appears on the store page | The plugin's `assets/description.md`, included in the bundle |
| Name, version, API, capabilities, compatibility, summary and release notes | The plugin's `plugin.toml` |
| Release hold, banner text and screenshot order and captions | [plugins.toml](../plugins.toml) at the root |
| Icons and banners | [Drawing code](../tools/art/draw.py) and the resulting PNGs in each plugin's `art/` |
| Screenshots | The plugin's `docs/` folder. Link the same file in its guide and gallery |

Keep the ID stable when renaming a plugin. The store, install command, folder and release tags all use it. Update the guide alongside the change it describes. After changing Rust dependencies, run `python3 tools/third_party.py` and include the updated licence files.

## Prepare a release

Run `make setup` at the repository root and install Pillow for `make check`. For Rust plugins, run `cargo fetch` first on a fresh checkout. The version command uses Cargo offline to update the lockfile.

Choose a new version and write the notes for server owners. For example, a Timberline release might look like this.

```sh
python3 tools/plugins.py bump timber 0.3.0 "Replace this with the release notes."
make check
make test-timber
git diff
```

The [bump command](../tools/plugins.py) updates the manifest, release notes and version declarations in the plugin. `make check` validates the manifests and tests the publishing tools against a fake store.

Commit the changes. With tags up to date, preview what CI would do before merging into `main`.

```sh
python3 tools/plugins.py plan origin/main
```

The plan compares commits, so it skips uncommitted edits. It includes **every enabled plugin missing its version tag**, even on a docs change. Running the workflow manually tests all plugins and can publish missing releases on `main`.

## What CI publishes

[CI](../.github/workflows/ci.yml) tests affected plugins and every release candidate. An Aragonite change also tests Ridgeline because the terrain baker reads Aragonite files. [Each plugin job](../.github/workflows/plugin.yml) runs its tests, packs its target platforms and uploads the bundle. Doublespar combines separate Linux x64 and arm64 builds.

On `main`, CI submits each successful bundle to the store, then creates the GitHub release and tag, such as `timber-v0.3.0`. A failing plugin cannot supply a bundle but the others can still publish. GitHub availability and store approval are separate.

Aragonite stays in CI with `release = false`. Before enabling it, verify that a released Calcite supports its storage API, test conversion on a disposable world, update the compatibility entry and restore the store inspection step in the plugin workflow. See [Aragonite's requirements](../plugins/aragonite/README.md).

## If a release stops halfway

- Check the job summary for the bundle's SHA-256 and submission result. With a configured creator key, `python3 tools/store.py status` reads the store's release states. CI gets its key from the `store` environment.
- If submission succeeded but the tag is missing, rerun the workflow. [The publisher](../tools/store.py) skips identical pending or approved bundles. A different build of the same version replaces a pending submission. An approved build needs a new version.
- If the store rejected a build, read the feedback and fix the issue. Once the GitHub tag exists, use a new version to submit the fix through CI.

## Update store images

After `make setup`, install Pillow and NumPy. Run `python3 tools/art/draw.py timber` for one plugin or `make art` for all of them. Commit the PNGs with the artwork changes.

[Store media](../.github/workflows/store-media.yml) runs daily and on changes to the images or [plugins.toml](../plugins.toml) on `main`. It waits for the first approved release. An image update needs no version bump. A store description change goes out with the next bundle.

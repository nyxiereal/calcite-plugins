# Packed plugin tests

Run these tests on Linux x64 with disposable local bundles. The tests use loopback TCP ports 28300 and 28301 and UDP ports 28301, 28302 and 28310 through 28349. Leave them free. Each test creates a fresh flat world under `build/`, enables Velocity forwarding with a random local secret, then stops the server and removes the world. The recovery test kills its own replacement child after a console restart.

Set `SERVER` to an absolute path to a local Calcite 26.4.1 executable. Keep `libwasmtime.so` beside it. Export `SERVER` and `PLUGINS`. Point `PLUGINS` at a directory with these packed files.

```text
calcentials.calcite
hitch.calcite
refract.calcite
ridgeline.calcite
timber.calcite
touchstone.calcite
vivecraft.calcite
voicechat.calcite
```

The test copies only these files and Isthmus. Adjust the `BUNDLE` filename below if you pack another version. It makes fresh configs, denies Refract HTTP access, and leaves out the Discord bridge. Touchstone checks Bedrock players with enforcement enabled. The tests read the cumulative violation counts so that a single incident below the staff alert threshold still fails a test.

```sh
make pack SERVER="$SERVER"
export BUNDLE="$PWD/build/isthmus-0.1.0.calcite"
go test -race -v -count=1 -timeout=4m ./tests/e2e_plugins
```

To repeat both delayed input tests, add `-run '^TestTouchstone(Lag|Stall)$'`. The first sends eight groups of four movement inputs. The second holds back two seconds of movement and keeps walking after sending the backlog. Both check the position on Calcite, the corrections the bot received and Touchstone's history.

The recovery test checks that the supervisor holds the same Java connection through the crash. Calcite marks connections with a packet translator as translated and excludes them from crash recovery. A successful hold with Refract loaded shows that Isthmus joined as a native client.

The bots use NetherNet and the local test identity mode. A separate Java peer negotiates Vivecraft and Simple Voice Chat channels. The tests check protocol events, including the block displays for Timberline. They cannot establish how the displays look on a physical Bedrock client or whether a headset or microphone works.

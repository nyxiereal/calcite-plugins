# make            builds the plugin and packs it (needs Rust with the wasm32-unknown-unknown target)
# make test       unit tests, then a real server against a fake Discord
# make ticks      measures tick times under a flood of chat
# make soak       many players joining at once, then 11 minutes of chat and failures
#
# CALCITE is the server's binary, which packs the bundle and runs the tests.

CALCITE ?= calcite
WASM := target/wasm32-unknown-unknown/release/discord_bridge.wasm
BUNDLE := build/discord_bridge.calcite
SOURCES := $(wildcard src/*.rs assets/*) Cargo.toml Cargo.lock

export CALCITE
export LAB := $(CURDIR)/build/lab

.PHONY: all unit test ticks soak clean
all: $(BUNDLE)

$(WASM): $(SOURCES)
	RUSTFLAGS='--remap-path-prefix=$(HOME)=/home --remap-path-prefix=$(CURDIR)=.' cargo build --release --locked --target wasm32-unknown-unknown

$(BUNDLE): $(WASM) plugin.toml LICENSE THIRD_PARTY.md
	rm -rf build/package
	mkdir -p build/package/assets
	cp plugin.toml build/package/
	cp LICENSE build/package/assets/LICENSE.txt
	cp assets/icon.png assets/description.md THIRD_PARTY.md build/package/assets/
	cp $(WASM) build/package/plugin.wasm
	cd build && $(abspath $(shell command -v $(CALCITE))) --pack-plugin package
	mv build/package.calcite $@

unit:
	cargo test --locked

# Each scenario has a server and ports of its own, from 25800 to 25999, so they run side by side.
SCENARIOS := chat.chat chat.commands chat.bundle outages.gateway outages.down outages.fallbacks reload.reload reload.lag reload.stop ticks.paused
SCENARIOS += $(addprefix stress.,slow_message invalid_sessions short_sessions big_guild missed_messages heavy_replay thread_webhook reload_in_flight empty_presence many_players odd_frames hostile_text fault_loses_queue)
test: unit
	$(MAKE) -j4 --output-sync=target $(SCENARIOS)

.PHONY: $(SCENARIOS)
$(SCENARIOS): $(BUNDLE)
	timeout 170 python3 tests/test_$(basename $@).py $(subst .,,$(suffix $@))

ticks: $(BUNDLE)
	timeout 110 python3 tests/test_ticks.py ticks

soak: $(BUNDLE)
	python3 tests/test_burst.py joins
	python3 tests/test_soak.py

clean:
	rm -rf build
	cargo clean

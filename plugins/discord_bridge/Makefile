# `make ticks` measures tick times under a flood of chat. `make soak` has many players join at
# once, then 11 minutes of chat and failures.
include ../../common.mk

SOURCES := $(wildcard src/*.rs src/*.s assets/*) build.rs Cargo.toml $(ROOT)/Cargo.toml $(ROOT)/Cargo.lock $(ROOT)/crates/nbt/src/lib.rs
export WASM := $(ROOT)/target/wasm32-unknown-unknown/release/discord_bridge.wasm
export LAB := $(CURDIR)/build/lab

pack all: $(BUNDLE)
$(BUNDLE): $(WASM) $(PACKED) THIRD_PARTY.md
	$(call pack,$<:plugin.wasm THIRD_PARTY.md:assets/THIRD_PARTY.md)

$(WASM): $(SOURCES)
	RUSTFLAGS='--remap-path-prefix=$(HOME)=/home --remap-path-prefix=$(ROOT)=.' cargo build --release --locked --target wasm32-unknown-unknown -p discord_bridge

unit:
	cargo test --locked -p discord_bridge -p calcite_nbt

# Each scenario has a server and ports of its own, from 25800 to 25999, so they run side by side.
SCENARIOS := chat.chat chat.commands chat.whitelist chat.bundle outages.gateway outages.down outages.fallbacks reload.reload reload.backlog reload.lag reload.late reload.stop ticks.paused
SCENARIOS += $(addprefix stress.,slow_message invalid_sessions short_sessions big_guild missed_messages heavy_replay thread_webhook reload_in_flight empty_presence many_players odd_frames hostile_text fault_loses_queue)
JOBS ?= 4
test: unit
	$(MAKE) -j$(JOBS) --output-sync=target $(SCENARIOS)

.PHONY: $(SCENARIOS) ticks soak
$(SCENARIOS): $(BUNDLE)
	timeout 170 python3 tests/test_$(basename $@).py $(subst .,,$(suffix $@))

ticks: $(BUNDLE)
	timeout 110 python3 tests/test_ticks.py ticks

soak: $(BUNDLE)
	python3 tests/test_burst.py joins
	python3 tests/test_soak.py

# `make load` measures how much voice the server carries.
include ../../common.mk

SOURCES := $(wildcard src/*.rs src/hub/*.rs) assets/config.toml Cargo.toml $(ROOT)/Cargo.toml $(ROOT)/Cargo.lock $(ROOT)/.cargo/config.toml $(ROOT)/crates/nbt/src/lib.rs
TARGET := $(ROOT)/target
X64 := $(TARGET)/x86_64-unknown-linux-gnu/release/libvoicechat.so
ARM64 := $(TARGET)/aarch64-unknown-linux-gnu/release/libvoicechat.so
WINDOWS := $(TARGET)/x86_64-pc-windows-gnu/release/voicechat.dll

export LAB := $(CURDIR)/build/lab
export RUSTFLAGS := --remap-path-prefix=$(HOME)=/home --remap-path-prefix=$(ROOT)=.

THIRD := THIRD_PARTY.md:assets/THIRD_PARTY.md
pack: $(if $(filter arm64,$(ARCH)),$(ARM64),$(X64)) $(PACKED) THIRD_PARTY.md
	$(call pack,$<:native/linux-$(ARCH).so $(THIRD))
all: $(X64) $(ARM64) $(WINDOWS) $(PACKED) THIRD_PARTY.md
	$(call pack,$(X64):native/linux-x64.so $(ARM64):native/linux-arm64.so $(WINDOWS):native/windows-x64.dll $(THIRD))

$(X64) $(ARM64): $(TARGET)/%/release/libvoicechat.so: $(SOURCES)
	cargo build --release --locked --target $*

$(WINDOWS): $(TARGET)/%/release/voicechat.dll: $(SOURCES)
	cargo build --release --locked --target $*

unit:
	cargo test --locked -p voicechat -p calcite_nbt

# Each scenario has a server and ports of its own, from 26100 to 26271, so they run side by side.
SCENARIOS := vibrations persistent switches mixed activations talking spectators groups commands versions late_channels timeouts reloads restart fresh port_in_use hostile denied
JOBS ?= 6
test: unit
	$(MAKE) pack
	$(MAKE) -j$(JOBS) --output-sync=target $(SCENARIOS)

.PHONY: $(SCENARIOS)
$(SCENARIOS):
	timeout 120 python3 tests/test_voice.py $@

.PHONY: load
load:
	cargo build --release --locked --example load
	for sizes in "20 5" "100 10" "100 20" "200 10"; do $(TARGET)/release/examples/load $$sizes || exit 1; done

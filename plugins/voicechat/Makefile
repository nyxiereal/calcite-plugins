# make         builds the plugin for this machine and packs it
# make all     builds it for every platform it's released for, and packs that
# make test    unit tests, then a real server with clients made for the test
# make load    measures how much voice the server carries
#
# CALCITE is the server's binary, which packs the bundle and runs the tests.

CALCITE ?= calcite
SERVER := $(abspath $(shell command -v $(CALCITE)))
SOURCES := $(wildcard src/*.rs) assets/config.toml Cargo.toml Cargo.lock .cargo/config.toml
VERSION := $(shell sed -n 's/^version = "\(.*\)"/\1/p' plugin.toml)
BUNDLE := build/voicechat-$(VERSION).calcite

X64 := target/x86_64-unknown-linux-gnu/release/libvoicechat.so
ARM64 := target/aarch64-unknown-linux-gnu/release/libvoicechat.so
WINDOWS := target/x86_64-pc-windows-gnu/release/voicechat.dll
LOCAL := $(if $(filter arm64 aarch64,$(shell uname -m)),$(ARM64),$(X64))

export CALCITE := $(SERVER)
export LAB := $(CURDIR)/build/lab
export RUSTFLAGS := --remap-path-prefix=$(HOME)=/home --remap-path-prefix=$(CURDIR)=.

.PHONY: pack all unit test load clean
pack: $(LOCAL)
all: $(X64) $(ARM64) $(WINDOWS)
pack all: plugin.toml LICENSE THIRD_PARTY.md assets/description.md
	rm -rf build/package
	mkdir -p build/package/native build/package/assets
	cp plugin.toml build/package/
	cp LICENSE build/package/assets/LICENSE.txt
	cp assets/description.md THIRD_PARTY.md build/package/assets/
	$(if $(filter $(X64),$^),cp $(X64) build/package/native/linux-x64.so)
	$(if $(filter $(ARM64),$^),cp $(ARM64) build/package/native/linux-arm64.so)
	$(if $(filter $(WINDOWS),$^),cp $(WINDOWS) build/package/native/windows-x64.dll)
	cd build && $(SERVER) --pack-plugin package
	mv build/package.calcite $(BUNDLE)

target/%/release/libvoicechat.so target/%/release/voicechat.dll: $(SOURCES)
	cargo build --release --locked --target $*

unit:
	cargo test --locked

# Each scenario has a server and ports of its own, from 26100 to 26210, so they run side by side.
SCENARIOS := talking spectators groups commands versions late_channels timeouts reloads restart fresh port_in_use hostile
test: unit
	$(MAKE) pack
	$(MAKE) -j6 --output-sync=target $(SCENARIOS)

.PHONY: $(SCENARIOS)
$(SCENARIOS):
	timeout 120 python3 tests/test_voice.py $@

load:
	cargo build --release --locked --example load
	for sizes in "20 5" "100 10" "100 20" "200 10"; do target/release/examples/load $$sizes || exit 1; done

clean:
	rm -rf build
	cargo clean

# Needs Calx, and a Calcite checkout beside this one or at CALCITE. `make` packs the plugin for this
# machine and `make test` runs it on a server.
CALCITE ?= $(abspath ../calcite)
SERVER ?= $(firstword $(wildcard $(CALCITE)/build/calcite $(CALCITE)/build/server/calcite))
VERSION := $(shell sed -n 's/^version = "\(.*\)"/\1/p' plugin.toml)
BUNDLE := build/Vivecraft-$(VERSION).calcite

UNAME_S := $(shell uname -s)
UNAME_M := $(shell uname -m)
ARCH := $(if $(filter arm64 aarch64,$(UNAME_M)),arm64,x64)
OS := $(if $(filter Darwin,$(UNAME_S)),macos,linux)
EXT := $(if $(filter Darwin,$(UNAME_S)),dylib,so)
# Runs on processors without AVX2 too.
CPU := $(if $(filter x64,$(ARCH)),--cpu x86-64-v2)
LIBRARY := build/$(OS)-$(ARCH).$(EXT)

$(BUNDLE): $(LIBRARY) plugin.toml LICENSE COPYING
	rm -rf build/Vivecraft-$(VERSION)
	mkdir -p build/Vivecraft-$(VERSION)/native build/Vivecraft-$(VERSION)/assets
	cp plugin.toml build/Vivecraft-$(VERSION)/
	cp LICENSE COPYING build/Vivecraft-$(VERSION)/assets/
	cp $(LIBRARY) build/Vivecraft-$(VERSION)/native/
	$(SERVER) --pack-plugin build/Vivecraft-$(VERSION)

$(LIBRARY): vivecraft.calx wire.calx space.calx calx.toml $(wildcard $(CALCITE)/plugins/sdk/*.calx)
	mkdir -p build
	calx build --plugin --plugin-interrupt --release $(CPU) vivecraft.calx -o $@

build/integration: integration.calx
	mkdir -p build/rig
	cp -R $(CALCITE)/src $(CALCITE)/calx.toml build/rig/
	ln -sfn $(CALCITE)/bench build/rig/bench
	cp $< build/rig/src/test/vivecraft_local.calx
	cd build/rig && calx build --release src/test/vivecraft_local.calx -o ../integration

.PHONY: test
test: $(BUNDLE) build/integration
	calx test space.calx
	calx test wire.calx
	@set -eu; tmp=$$(mktemp -d "$(CURDIR)/build/test.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	mkdir -p "$$tmp/plugins"; \
	cp $(BUNDLE) "$$tmp/plugins/vivecraft.calcite"; \
	cd "$(CALCITE)"; VIVECRAFT_TEST_DIR="$$tmp" "$(CURDIR)/build/integration"

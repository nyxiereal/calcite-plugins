# What every plugin's Makefile shares. A plugin's folder is named for its ID.
#
#   make            builds the plugin for this machine and packs it
#   make all        builds it for every platform it's released for, and packs that
#   make test       its unit tests, then the packed plugin on a real server
#
# `make setup` in the root folder downloads the Calcite and Calx that versions.env names. To use a
# Calcite of your own, set CALCITE to its checkout and SERVER to its binary.
ROOT := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))
CALCITE ?= $(ROOT)/.toolchain/calcite
SERVER ?= $(ROOT)/.toolchain/server/calcite
SDK ?= $(CALCITE)/plugins/sdk
export SERVER
# The Calx plugins' tests are servers of their own, which look for this library beside themselves.
export CALCITE_WASMTIME ?= $(dir $(SERVER))libwasmtime.$(if $(filter Darwin,$(shell uname -s)),dylib,so)
export PATH := $(ROOT)/.toolchain/calx/bin:$(PATH)
export PYTHONPATH := $(ROOT)/testing
export PYTHONDONTWRITEBYTECODE := 1

ID := $(notdir $(CURDIR))
VERSION := $(shell sed -n 's/^version = "\(.*\)"/\1/p' plugin.toml)
export BUNDLE := $(CURDIR)/build/$(ID)-$(VERSION).calcite

UNAME_M := $(shell uname -m)
ARCH := $(if $(filter arm64 aarch64,$(UNAME_M)),arm64,x64)
OS := $(if $(filter Darwin,$(shell uname -s)),macos,linux)
EXT := $(if $(filter macos,$(OS)),dylib,so)

# $(call pack,FILE:PLACE ...) puts each file at its place in the package and makes the bundle. The
# manifest, the licence and the store's description are in every one.
define pack
rm -rf build/package
mkdir -p build/package/assets
cp plugin.toml build/package/
cp LICENSE build/package/assets/LICENSE.txt
cat ../NOTICE > build/package/assets/NOTICE.txt
printf "\nSource and build scripts for this version\nhttps://github.com/nyxiereal/calcite-plugins/tree/$(shell git rev-parse HEAD 2>/dev/null || echo $(ID)-v$(VERSION))\n" >> build/package/assets/NOTICE.txt
cp $(CALCITE)/plugins/LICENSE build/package/assets/Calcite-LICENSE.txt
$(if $(wildcard $(CURDIR)/calx.toml $(CURDIR)/src/calx.toml),cp $(ROOT)/.toolchain/calx/LICENSE build/package/assets/Calx-LICENSE.txt)
$(if $(filter discord_bridge voicechat,$(ID)),cp $(ROOT)/LICENSE build/package/assets/nbt-LICENSE.txt)
cp assets/description.md build/package/assets/
set -e; for f in $(1); do mkdir -p "build/package/$$(dirname "$${f#*:}")"; cp "$${f%%:*}" "build/package/$${f#*:}"; done
"$(SERVER)" --pack-plugin build/package
mv build/package.calcite $(BUNDLE)
endef
PACKED := plugin.toml LICENSE ../NOTICE assets/description.md

.DEFAULT_GOAL := pack
.DELETE_ON_ERROR:
.PHONY: pack all unit test clean FORCE
clean:
	rm -rf build

# Asks the store's own code whether it would take the bundle.
INSPECT := $(ROOT)/.toolchain/inspect
$(INSPECT)/inspect: $(ROOT)/tools/inspect.calx $(ROOT)/versions.env
	mkdir -p $(INSPECT)/rig
	cp -R $(CALCITE)/src $(CALCITE)/calx.toml $(INSPECT)/rig/
	ln -sfn $(CALCITE)/bench $(INSPECT)/rig/bench
	cp $< $(INSPECT)/rig/src/test/inspect_bundles.calx
	cd $(INSPECT)/rig && calx build --release src/test/inspect_bundles.calx -o ../inspect
.PHONY: inspect
inspect: $(INSPECT)/inspect
	$< $(BUNDLE)

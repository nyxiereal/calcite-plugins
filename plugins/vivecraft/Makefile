include ../../common.mk

# It's native, as WebAssembly plugins can't change a player's height, and Calx builds only for the
# system it runs on. `make all` packs what's in build/native, where CI puts each system's build.
SOURCES := vivecraft.calx wire.calx space.calx calx.toml $(wildcard $(SDK)/*.calx)
LIBRARY := build/native/$(OS)-$(ARCH).$(EXT)
LICENCES := LICENSE:assets/LICENSE COPYING:assets/COPYING

pack: $(LIBRARY) $(PACKED) COPYING
	$(call pack,$<:native/$(notdir $<) $(LICENCES))
all: $(LIBRARY) $(PACKED) COPYING
	$(call pack,$(foreach f,$(sort $(LIBRARY) $(wildcard build/native/*.so build/native/*.dll build/native/*.dylib)),$(f):native/$(notdir $(f))) $(LICENCES))

.PHONY: library
library: $(LIBRARY)
# x86-64-v2 also runs on processors without AVX2.
$(LIBRARY): $(SOURCES)
	@mkdir -p build/native
	calx build --plugin --plugin-interrupt --release $(if $(filter x64,$(ARCH)),--cpu x86-64-v2) vivecraft.calx -o $@

build/integration: integration.calx
	rm -rf build/rig && mkdir -p build/rig
	cp -R $(CALCITE)/src $(CALCITE)/calx.toml build/rig/
	ln -sfn $(CALCITE)/bench build/rig/bench
	cp $< build/rig/src/test/vivecraft_local.calx
	cd build/rig && calx build --release src/test/vivecraft_local.calx -o ../integration

unit:
	calx test space.calx
	calx test wire.calx
test: unit pack build/integration
	@set -eu; tmp=$$(mktemp -d "$(CURDIR)/build/test.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	mkdir -p "$$tmp/plugins"; \
	cp $(BUNDLE) "$$tmp/plugins/vivecraft.calcite"; \
	cd "$(CALCITE)"; VIVECRAFT_TEST_DIR="$$tmp" "$(CURDIR)/build/integration"

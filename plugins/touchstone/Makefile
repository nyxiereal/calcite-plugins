# make         builds the plugin for WebAssembly, which runs on every system, and packs it
# make test    unit tests, then a real server that a fair player and a cheat join, on both runtimes
# make bench   what a move costs the server, for real numbers with LABFLAGS=--release
#
# CALCITE is a checkout of Calcite, for the SDK and the server the tests run. SERVER is its built
# binary, which packs the bundle.
CALCITE ?= ../calcite
SERVER ?= $(CALCITE)/build/calcite
LAB := build/lab
SOURCES := $(wildcard src/*.calx) src/calx.toml
SDK := $(wildcard $(CALCITE)/plugins/sdk/*.calx)

.PHONY: all unit test bench lab clean
all: build/touchstone.calcite

build/plugin/touchstone.wasm: $(SOURCES) $(SDK)
	@mkdir -p build/plugin
	cd src && calx build --release --target wasm32 touchstone.calx -o ../$@

build/plugin/touchstone.so: $(SOURCES) $(SDK)
	@mkdir -p build/plugin
	cd src && calx build --release --plugin touchstone.calx -o ../$@

build/plugin/touchstone.toml: plugin.toml
	@mkdir -p build/plugin
	cp $< $@

build/touchstone.calcite: build/plugin/touchstone.wasm plugin.toml LICENSE assets/description.md
	rm -rf build/package
	mkdir -p build/package/assets
	cp plugin.toml build/package/
	cp LICENSE build/package/assets/LICENSE.txt
	cp assets/* build/package/assets/
	cp $< build/package/plugin.wasm
	cd build && $(abspath $(SERVER)) --pack-plugin package
	mv build/package.calcite $@

unit:
	cd src && for f in motion sight gear; do calx test $$f.calx || exit 1; done

# The rig's modules only import from their own tree, so the test is built in a copy of it made of
# links, which leaves the checkout alone.
lab:
	@rm -rf $(LAB) && mkdir -p $(LAB)/src/test
	@ln -s $(abspath $(CALCITE))/src/test/* $(LAB)/src/test/
	@for d in $(abspath $(CALCITE))/src/*; do [ "$$(basename $$d)" = test ] || ln -s $$d $(LAB)/src/; done
	@for d in calx.toml bench plugins oracle cache expected; do [ ! -e $(CALCITE)/$$d ] || ln -s $(abspath $(CALCITE))/$$d $(LAB)/; done
	@cp tests/*.calx $(LAB)/src/test/

$(LAB)/touchstone: lab tests/touchstone.calx
	cd $(LAB) && calx build $(LABFLAGS) src/test/touchstone.calx -o touchstone

test: unit $(LAB)/touchstone build/plugin/touchstone.wasm build/plugin/touchstone.so build/plugin/touchstone.toml
	cd $(LAB) && failed=0; jobs=; \
	for r in native wasm; do for c in play timer; do \
		TOUCHSTONE=$(abspath build/plugin) RUNTIME=$$r CASE=$$c timeout 600 ./touchstone > $$r-$$c.log 2>&1 & jobs="$$jobs $$!"; \
	done; done; \
	for j in $$jobs; do wait $$j || failed=1; done; \
	tail -n +1 *.log; exit $$failed

bench: $(LAB)/touchstone build/plugin/touchstone.wasm build/plugin/touchstone.so build/plugin/touchstone.toml
	cd $(LAB) && for r in native wasm; do echo "$$r"; TOUCHSTONE=$(abspath build/plugin) RUNTIME=$$r CASE=bench ./touchstone; done

clean:
	rm -rf build

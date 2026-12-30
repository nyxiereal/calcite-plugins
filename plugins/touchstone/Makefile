# `make bench LABFLAGS=--release` measures what a move costs the server.
include ../../common.mk

LAB := build/lab
SOURCES := $(wildcard src/*.calx) src/calx.toml $(wildcard $(SDK)/*.calx)

pack all: build/plugin/touchstone.wasm $(PACKED) GRIM.txt
	$(call pack,$<:plugin.wasm GRIM.txt:assets/GRIM.txt)

build/plugin/touchstone.wasm: $(SOURCES)
	@mkdir -p build/plugin
	cd src && calx build --release --target wasm32 touchstone.calx -o ../$@

build/plugin/touchstone.$(EXT): $(SOURCES)
	@mkdir -p build/plugin
	cd src && calx build --release --plugin touchstone.calx -o ../$@

build/plugin/touchstone.toml: plugin.toml
	@mkdir -p build/plugin
	cp $< $@

# Stands in for the other plugins the tests need. It's never packed.
build/plugin/helper.wasm: $(wildcard tests/helper/*) $(wildcard $(SDK)/*.calx)
	@mkdir -p build/plugin
	cp tests/helper/plugin.toml build/plugin/helper.toml
	cd tests/helper && calx build --release --target wasm32 helper.calx -o ../../$@

unit:
	cd src && for f in motion sight gear packets; do calx test $$f.calx || exit 1; done

# The rig's modules only import from their own tree, so the test is built in a copy of it made of
# links, which leaves the checkout alone.
$(LAB)/touchstone: tests/touchstone.calx
	rm -rf $(LAB) && mkdir -p $(LAB)/src/test
	ln -s $(abspath $(CALCITE))/src/test/* $(LAB)/src/test/
	for d in $(abspath $(CALCITE))/src/*; do [ "$$(basename $$d)" = test ] || ln -s $$d $(LAB)/src/; done
	for d in calx.toml bench plugins oracle cache expected; do [ ! -e $(CALCITE)/$$d ] || ln -s $(abspath $(CALCITE))/$$d $(LAB)/; done
	cp tests/*.calx $(LAB)/src/test/
	cd $(LAB) && calx build $(LABFLAGS) src/test/touchstone.calx -o touchstone

READY := $(LAB)/touchstone build/plugin/touchstone.wasm build/plugin/touchstone.$(EXT) build/plugin/touchstone.toml build/plugin/helper.wasm
test: unit $(READY)
	cd $(LAB) && failed=0; jobs=; \
	for r in native wasm; do for c in play timer alerts shadow combat others release; do \
		TOUCHSTONE=$(abspath build/plugin) RUNTIME=$$r CASE=$$c timeout 600 ./touchstone > $$r-$$c.log 2>&1 & jobs="$$jobs $$!"; \
	done; done; \
	for j in $$jobs; do wait $$j || failed=1; done; \
	tail -n +1 *.log; exit $$failed

.PHONY: bench
bench: $(READY)
	cd $(LAB) && for r in native wasm; do echo "$$r"; TOUCHSTONE=$(abspath build/plugin) RUNTIME=$$r CASE=bench ./touchstone; done

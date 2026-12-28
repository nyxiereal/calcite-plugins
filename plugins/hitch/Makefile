include ../../common.mk

SOURCES := hitch.calx calx.toml $(wildcard $(SDK)/*.calx)

pack all: build/hitch.wasm $(PACKED)
	$(call pack,$<:plugin.wasm)

build/hitch.wasm: $(SOURCES)
	@mkdir -p build
	calx build --release --target wasm32 hitch.calx -o $@

unit:
test: pack
	python3 test_hitch.py

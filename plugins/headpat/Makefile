include ../../common.mk

SOURCES := headpat.calx calx.toml $(wildcard $(SDK)/*.calx)

pack all: build/headpat.wasm $(PACKED)
	$(call pack,$<:plugin.wasm)

build/headpat.wasm: $(SOURCES)
	@mkdir -p build
	calx build --release --target wasm32 headpat.calx -o $@

unit:
	calx test headpat.calx

test: unit pack
	python3 test_headpat.py

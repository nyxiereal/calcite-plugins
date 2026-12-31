include ../../common.mk

SOURCES := turn.calx calx.toml $(wildcard $(SDK)/*.calx)

pack all: build/turn.wasm $(PACKED)
	$(call pack,$<:plugin.wasm)

build/turn.wasm: $(SOURCES)
	@mkdir -p build
	calx build --release --target wasm32 turn.calx -o $@

unit:
	calx test turn.calx

test: unit pack
	python3 test_turn.py

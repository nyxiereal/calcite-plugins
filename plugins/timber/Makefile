include ../../common.mk

SOURCES := timber.calx calx.toml $(wildcard $(SDK)/*.calx)

pack all: build/timber.wasm $(PACKED)
	$(call pack,$<:plugin.wasm)

build/timber.wasm: $(SOURCES)
	@mkdir -p build
	calx build --release --target wasm32 timber.calx -o $@

# The server's modules only import from their own tree, so the test is built in a copy of it.
build/integration: integration.calx
	rm -rf build/rig && mkdir -p build/rig
	cp -R $(CALCITE)/src $(CALCITE)/calx.toml build/rig/
	ln -sfn $(CALCITE)/bench build/rig/bench
	cp $< build/rig/src/test/timber_local.calx
	cd build/rig && calx build --release src/test/timber_local.calx -o ../integration

# Each case starts a server with the settings after the colon, in a folder of its own.
unit:
test: pack build/integration
	@set -eu; tmp=$$(mktemp -d "$(CURDIR)/build/test.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT; \
	mkdir -p "$$tmp/plugins/timber" "$$tmp/cache"; \
	cp $(BUNDLE) "$$tmp/plugins/timber.calcite"; \
	cp capabilities.example.toml "$$tmp/plugins/capabilities.toml"; \
	cd "$(CALCITE)"; \
	run() { echo "timber: $$1 $$2"; if [ -n "$$2" ]; then echo "$$2" > "$$tmp/plugins/timber/config.toml"; fi; \
	  env $$1 TIMBER_TEST_DIR="$$tmp" "$(CURDIR)/build/integration"; }; \
	run DEFAULTS=1 ''; \
	run OVERRUN=1 ''; \
	run INTERRUPT=1 ''; \
	run TOOLS=1 'require_axe = false'; \
	run MAXIMUM=1 'max_logs = 1024'; \
	run APPLES=1 'apple_percent = 100'; \
	run LIMIT=1 'max_logs = 5'; \
	run RESERVE=1 'reserve_durability = 1559'; \
	run OFF=1 'preview = false'; \
	run DENIAL=1 'preview = true'

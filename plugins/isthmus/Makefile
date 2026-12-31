include ../../common.mk

export RUSTFLAGS := --remap-path-prefix=$(HOME)=/home --remap-path-prefix=$(ROOT)=.
PACKAGE := $(shell go list -m)/internal/control
LIB := $(ROOT)/target/release/libisthmus.so
BRIDGE := cmd/bridge
FIXTURE := $(CURDIR)/build/tests/restart.calcite
STATS := $(CURDIR)/build/tests/e2e.calcite

# The native library embeds a Linux x64 executable. Keep test bundles out of CI's release glob.
all: pack
pack: $(PACKED) THIRD_PARTY.md
	test "$$(uname -sm)" = "Linux x86_64"
	mkdir -p $(dir $(BUNDLE))
	CGO_ENABLED=0 go build -trimpath $(TAGS) -ldflags="-s -w -X $(PACKAGE).version=$(VERSION)" -o $(BUNDLE).bridge ./$(BRIDGE)
	ISTHMUS_BRIDGE=$(BUNDLE).bridge cargo build --locked --release -p isthmus
	$(call pack,$(LIB):native/linux-x64.so THIRD_PARTY.md:assets/THIRD_PARTY.md)

.PHONY: notices check-notices restart-pack e2e-pack plugins
notices:
	python3 $(ROOT)/tools/third_party.py isthmus
check-notices:
	python3 $(ROOT)/tools/third_party.py isthmus --check

# Both builds use Cargo's same output and common.mk's staging folder.
restart-pack e2e-pack:
	mkdir -p build
	+flock build/pack.lock $(MAKE) pack $(if $(filter restart-pack,$@),BRIDGE=tests/restart BUNDLE=$(FIXTURE),TAGS=-tags=isthmus_stats BUNDLE=$(STATS))

unit:
	CALCITE= go test -race ./cmd/bridge ./internal/... ./tools/... ./tests/restart
	cargo test --locked -p isthmus

# Each suite has a separate range of loopback ports. Only e2e needs the stats build.
SCENARIOS := java collision restart e2e blocks entities inventory ui
JOBS ?= 2
test: unit check-notices
	$(MAKE) -j$(JOBS) --output-sync=target $(SCENARIOS)

.PHONY: $(SCENARIOS)
restart: restart-pack
	CALCITE="$(SERVER)" ISTHMUS_FIXTURE="$(FIXTURE)" python3 tests/restart.py
e2e: e2e-pack
	BUNDLE="$(STATS)" go test -count=1 -timeout=6m -v ./tests/e2e
java collision:
	CALCITE="$(SERVER)" go test -count=1 -timeout=4m -v -run '^TestCalcite' ./internal/$@
blocks entities inventory ui:
	CALCITE="$(SERVER)" go test -count=1 -timeout=6m -v ./tests/e2e_$@

# The plugin mix also needs local bundles from outside this repository.
plugins: pack
	test -n "$(PLUGINS)"
	PLUGINS="$(PLUGINS)" go test -race -count=1 -timeout=4m -v ./tests/e2e_plugins

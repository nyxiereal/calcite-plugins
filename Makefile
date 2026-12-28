# `make setup` once, then `make test-timber` or `make test` for every plugin. Each plugin's folder
# has a Makefile of its own with the same targets.
PLUGINS := $(patsubst plugins/%/plugin.toml,%,$(wildcard plugins/*/plugin.toml))

JOBS ?= $(shell nproc 2>/dev/null || sysctl -n hw.ncpu)

.PHONY: help setup check art $(PLUGINS) $(addprefix test-,$(PLUGINS)) test clean
help:
	@echo "make setup            downloads the Calcite and Calx in versions.env"
	@echo "make <plugin>         packs a plugin for this machine: $(PLUGINS)"
	@echo "make test-<plugin>    runs its tests"
	@echo "make check            checks the manifests and the tools"
	@echo "make art              draws the icons and banners again"

setup:
	tools/setup.sh vanilla
check:
	python3 tools/plugins.py check
	python3 -m unittest discover -s tools -p 'test_*.py'
art:
	python3 tools/art/draw.py
$(PLUGINS):
	$(MAKE) -C plugins/$@
$(addprefix test-,$(PLUGINS)): test-%:
	$(MAKE) -j$(JOBS) -C plugins/$* test
test: $(addprefix test-,$(PLUGINS))
clean:
	for p in $(PLUGINS); do $(MAKE) -C plugins/$$p clean; done
	rm -rf target

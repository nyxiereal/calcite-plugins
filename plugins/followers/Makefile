include ../../common.mk

SOURCES := followers.calx calx.toml $(wildcard $(SDK)/*.calx)
LIBRARY := build/native/$(OS)-$(ARCH).$(EXT)

pack: $(LIBRARY) $(PACKED)
	$(call pack,$<:native/$(notdir $<))
all: $(LIBRARY) $(PACKED)
	$(call pack,$(foreach f,$(sort $(LIBRARY) $(wildcard build/native/*.so build/native/*.dll build/native/*.dylib)),$(f):native/$(notdir $(f))))

.PHONY: library
library: $(LIBRARY)
# x86-64-v2 also runs on processors without AVX2.
$(LIBRARY): $(SOURCES)
	@mkdir -p build/native
	calx build --plugin --plugin-interrupt --release $(if $(filter x64,$(ARCH)),--cpu x86-64-v2) followers.calx -o $@

unit:
	calx test followers.calx
test: unit pack
	python3 test_followers.py

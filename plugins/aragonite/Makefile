# `make` builds the plugin for this machine, `make all` for every platform there's a compiler for,
# `make pack` makes the .calcite file, and `make test` runs the tests.
SDK ?= ../calcite/plugins/sdk
CC = clang
CFLAGS = -O3 -Wall -Wextra -Werror -Wno-psabi
# gcc doesn't see that `dict_find` sets its last argument whenever it finds nothing.
GCC = -Wno-maybe-uninitialized
# gcc can't align AVX values on the stack of Windows, so there the codec has its plain build only.
# What a processor needs for the second build of the codec; `ag_codec_new` looks for the same.
NEWER = -mavx2 -mbmi -mbmi2 -mfma -DAG_NEWER
# zstd's assembly has no Windows or arm64 form.
ZSTD = -DZSTD_DISABLE_ASM -DZSTD_LEGACY_SUPPORT=0 -w
SRC = src/plugin.c src/store.c src/codec.c $(SDK)/native/calcite_v1_native.c
DEPS = $(SRC) src/codec.h src/store.h src/dictionary.h src/exports.map vendor/zstd.c $(SDK)/include/calcite_v1.h Makefile
SHARED = -std=gnu11 -shared -fvisibility=hidden -I$(SDK)/include

.PHONY: native all pack tool test clean
native: build/linux-x64.so
all: build/linux-x64.so build/linux-arm64.so build/windows-x64.dll

build/linux-x64.so: $(DEPS)
	@mkdir -p build
	$(CC) $(CFLAGS) $(ZSTD) -fPIC -c vendor/zstd.c -o build/zstd-x64.o
	$(CC) $(CFLAGS) $(NEWER) -fPIC -c src/codec.c -o build/newer-x64.o
	$(CC) $(CFLAGS) -DAG_TWICE $(SHARED) -fPIC $(SRC) build/newer-x64.o build/zstd-x64.o -Wl,--version-script=src/exports.map -Wl,-Bsymbolic -Wl,--no-undefined -lpthread -o $@
build/linux-arm64.so: $(DEPS)
	@mkdir -p build
	aarch64-linux-gnu-gcc -O3 $(ZSTD) -fPIC -c vendor/zstd.c -o build/zstd-arm64.o
	aarch64-linux-gnu-gcc $(CFLAGS) $(GCC) $(SHARED) -fPIC $(SRC) build/zstd-arm64.o -Wl,--version-script=src/exports.map -Wl,-Bsymbolic -lpthread -o $@
build/windows-x64.dll: $(DEPS)
	@mkdir -p build
	x86_64-w64-mingw32-gcc -O3 $(ZSTD) -c vendor/zstd.c -o build/zstd-win.o
	x86_64-w64-mingw32-gcc $(CFLAGS) $(GCC) $(SHARED) $(SRC) build/zstd-win.o -static -lpthread -o $@

# The tool that checks and packs a stopped server's worlds.
tool: build/aragonite
build/aragonite: tools/aragonite.c tools/files.h src/store.c src/codec.c src/store.h src/codec.h src/dictionary.h vendor/zstd.c
	@mkdir -p build
	$(CC) $(CFLAGS) $(ZSTD) -c vendor/zstd.c -o build/zstd-tool.o
	$(CC) $(CFLAGS) -D_GNU_SOURCE tools/aragonite.c src/store.c src/codec.c build/zstd-tool.o -o $@

CALCITE ?= ../calcite/build/calcite
pack: all
	mkdir -p build/package/native build/package/assets
	cp plugin.toml build/package/
	cp LICENSE build/package/assets/LICENSE.txt
	cp vendor/zstd-LICENSE build/package/assets/zstd-LICENSE.txt
	cp icon.png build/package/assets/
	cp build/linux-x64.so build/linux-arm64.so build/windows-x64.dll build/package/native/
	$(CALCITE) --pack-plugin build/package
	mv build/package.calcite build/aragonite.calcite

SAN = -std=gnu11 -O1 -g -Wall -Wextra -Wno-psabi -fsanitize=address,undefined -fno-sanitize-recover=undefined
SEEDS = 1 2 3 4
# What the sample's packs hash to on every platform. If it changes, worlds packed before can't be read.
DIGEST = 11 packs 9ddf12f07d521ee6
test: $(DEPS) tests/store.c tests/fuzz.c tests/twin.c tests/digest.c tests/sample.bin.zst
	@mkdir -p build/test
	zstd -qdf tests/sample.bin.zst -o build/test/sample.bin
	$(CC) -O2 $(ZSTD) -c vendor/zstd.c -o build/test/zstd.o
	$(CC) $(SAN) src/store.c src/codec.c tests/store.c build/test/zstd.o -o build/test/store
	$(CC) $(SAN) src/store.c src/codec.c tests/fuzz.c build/test/zstd.o -o build/test/fuzz
	$(CC) $(CFLAGS) $(NEWER) -c src/codec.c -o build/test/newer.o
	$(CC) $(CFLAGS) src/codec.c build/test/newer.o tests/twin.c -o build/test/twin
	build/test/twin build/test/sample.bin
	$(CC) $(CFLAGS) src/codec.c tests/digest.c -o build/test/digest
	test "$$(build/test/digest build/test/sample.bin)" = "$(DIGEST)"
	@for s in $(SEEDS); do ASAN_OPTIONS=detect_leaks=0 build/test/store 40 $$s & p="$$p $$!"; done; \
	for s in 0 3 6; do build/test/fuzz build/test/sample.bin $$s 900 & p="$$p $$!"; done; \
	bad=0; for i in $$p; do wait $$i || bad=1; done; exit $$bad

clean:
	rm -rf build

include ../../common.mk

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

X64 := build/linux-x64.so
ARM64 := build/linux-arm64.so
WINDOWS := build/windows-x64.dll
ZSTD_LICENCE := vendor/zstd-LICENSE:assets/zstd-LICENSE.txt
pack: build/linux-$(ARCH).so $(PACKED)
	$(call pack,$<:native/$(notdir $<) $(ZSTD_LICENCE))
all: $(X64) $(ARM64) $(WINDOWS) $(PACKED)
	$(call pack,$(foreach f,$(X64) $(ARM64) $(WINDOWS),$(f):native/$(notdir $(f))) $(ZSTD_LICENCE))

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
.PHONY: tool
tool: build/aragonite
build/aragonite: tools/aragonite.c tools/files.h src/store.c src/codec.c src/store.h src/codec.h src/dictionary.h vendor/zstd.c
	@mkdir -p build
	$(CC) $(CFLAGS) $(ZSTD) -c vendor/zstd.c -o build/zstd-tool.o
ifeq ($(ARCH),x64)
	$(CC) $(CFLAGS) $(NEWER) -c src/codec.c -o build/newer-tool.o
	$(CC) $(CFLAGS) -DAG_TWICE -D_GNU_SOURCE tools/aragonite.c src/store.c src/codec.c build/newer-tool.o build/zstd-tool.o -o $@
else
	$(CC) $(CFLAGS) -D_GNU_SOURCE tools/aragonite.c src/store.c src/codec.c build/zstd-tool.o -o $@
endif

SAN = -std=gnu11 -O1 -g -Wall -Wextra -Wno-psabi -fsanitize=address,undefined -fno-sanitize-recover=undefined
SEEDS = 1 2 3 4
# What the sample's packs hash to on every platform. If it changes, worlds packed before can't be read.
DIGEST = 11 packs 7c4ca6dfc8f397e1
T := build/test
CODEC := src/codec.c src/codec.h src/dictionary.h
$(T)/sample.bin: tests/sample.bin.zst
	@mkdir -p $(T)
	zstd -qdf $< -o $@
$(T)/zstd.o: vendor/zstd.c
	@mkdir -p $(T)
	$(CC) -O2 $(ZSTD) -c $< -o $@
$(T)/store $(T)/fuzz $(T)/regress: $(T)/%: tests/%.c tests/disk.h src/store.c src/store.h $(CODEC) $(T)/zstd.o
	$(CC) $(SAN) src/store.c src/codec.c $< $(T)/zstd.o -o $@
$(T)/store-wbuf: tests/store.c tests/disk.h src/store.c src/store.h $(CODEC) $(T)/zstd.o
	$(CC) $(SAN) -DAG_WBUF_FLUSH=256 -DAG_LIST_WBUF_FLUSH=32 src/store.c src/codec.c $< $(T)/zstd.o -o $@
$(T)/newer.o: $(CODEC)
	@mkdir -p $(T)
	$(CC) $(CFLAGS) $(NEWER) -c src/codec.c -o $@
$(T)/newer-san.o: $(CODEC)
	@mkdir -p $(T)
	$(CC) $(SAN) $(NEWER) -c src/codec.c -o $@
$(T)/fuzz-avx2: tests/fuzz.c tests/disk.h src/store.c src/store.h $(CODEC) $(T)/newer-san.o $(T)/zstd.o
	$(CC) $(SAN) -DAG_TWICE src/store.c src/codec.c $(T)/newer-san.o $< $(T)/zstd.o -o $@
$(T)/twin: tests/twin.c $(CODEC) $(T)/newer.o $(T)/zstd.o
	$(CC) $(CFLAGS) src/codec.c $(T)/newer.o $< $(T)/zstd.o -o $@
$(T)/digest: tests/digest.c $(CODEC) $(T)/zstd.o
	@mkdir -p $(T)
	$(CC) $(CFLAGS) src/codec.c $< $(T)/zstd.o -o $@

ifeq ($(ARCH),x64)
unit: $(T)/twin $(T)/digest $(T)/regress $(T)/sample.bin
	$(T)/twin $(T)/sample.bin
	test "$$($(T)/digest $(T)/sample.bin)" = "$(DIGEST)"
	ASAN_OPTIONS=detect_leaks=0 $(T)/regress
else
unit: $(T)/digest $(T)/regress $(T)/sample.bin
	test "$$($(T)/digest $(T)/sample.bin)" = "$(DIGEST)"
	ASAN_OPTIONS=detect_leaks=0 $(T)/regress
endif

STORE_RUNS := $(addprefix store-,$(SEEDS)) store-wbuf
FUZZ_RUNS := fuzz-0 fuzz-3 fuzz-6
ifeq ($(ARCH),x64)
FUZZ_RUNS += fuzz-avx2-0
endif
.PHONY: $(STORE_RUNS) $(FUZZ_RUNS)
$(filter-out store-wbuf,$(STORE_RUNS)): store-%: $(T)/store
	ASAN_OPTIONS=detect_leaks=0 $< 40 $*
store-wbuf: $(T)/store-wbuf
	ASAN_OPTIONS=detect_leaks=0 $< 40 7
$(filter fuzz-avx2-%,$(FUZZ_RUNS)): fuzz-avx2-%: $(T)/fuzz-avx2 $(T)/sample.bin
	$< $(T)/sample.bin $* 900
$(filter-out fuzz-avx2-%,$(FUZZ_RUNS)): fuzz-%: $(T)/fuzz $(T)/sample.bin
	$< $(T)/sample.bin $* 900
test: unit $(STORE_RUNS) $(FUZZ_RUNS)

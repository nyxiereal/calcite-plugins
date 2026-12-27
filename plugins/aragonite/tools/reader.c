#include "files.h"
#include "reader.h"

int ag_read_chunks(const char *path, const uint8_t *wanted, void (*take)(void *of, int place, const uint8_t *nbt, size_t len), void *of) {
    const char *slash = strrchr(path, '/'), *name = slash ? slash + 1 : path;
    char dir[3072];
    int x, z;
    if (!ag_region_name(name, &x, &z) || access(path, R_OK)) return -1;
    if (snprintf(dir, sizeof dir, "%.*s", slash ? (int)(slash - path) : 1, slash ? path : ".") >= (int)sizeof dir) return -1;
    Folder at;
    AgStore *s = folder_open(&at, dir, 0, 1);
    if (!s) return -1;
    for (int i = 0; i < 1024; i++) {
        uint8_t revision[16];
        AgBytes nbt;
        if ((!wanted || wanted[i]) && !ag_store_load(s, 0, x * 32 + i % 32, z * 32 + i / 32, revision, &nbt, NULL) && nbt.len) take(of, i, nbt.data, nbt.len);
    }
    ag_store_free(s);
    return 0;
}

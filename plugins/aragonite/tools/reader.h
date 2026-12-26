/* For other programs that read a world: every chunk of a region file, even as the server writes to it. */
#ifndef ARAGONITE_READER_H
#define ARAGONITE_READER_H
#include <stddef.h>
#include <stdint.h>
/* Calls `take` with each chunk's place, z * 32 + x, and its NBT, which stays until it returns. With `wanted`, 1024
 * bytes, it gives only those that aren't 0 there. One that's damaged or half written is left out. Gives 0, or below
 * 0 where `path` isn't a region file. */
int ag_read_chunks(const char *path, const uint8_t *wanted, void (*take)(void *of, int place, const uint8_t *nbt, size_t len), void *of);
#endif

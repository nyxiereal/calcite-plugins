/* aragonite check DIR...  reads every record in a dimension's `storage/aragonite` folder
 * aragonite pack DIR...   packs everything that is still waiting to be
 * The server must be stopped for either: it moves records as they are read.
 * Each region is a process's work, on as many as the machine has processors. */
#include "files.h"
#include <dirent.h>
#include <limits.h>
#include <sys/file.h>
#include <sys/wait.h>

typedef struct { uint64_t records, before, after; int bad; } Did;

static Did one(const char *dir, int x, int z, int pack) {
    static Folder at;
    AgStore *s = folder_open(&at, dir, pack, 0);
    Did did = {0};
    char name[64];
    snprintf(name, sizeof name, "r.%d.%d.arag", x, z);
    did.before = (uint64_t)folder_size(&at, name);
    if (!s) { did.bad = 1; return did; }
    if (pack && ag_store_settle_region(s, x, z)) { fprintf(stderr, "%s/%s: %s\n", dir, name, ag_store_error(s)); did.bad = 1; }
    if (pack && ag_store_flush(s)) { fprintf(stderr, "%s/%s: %s\n", dir, name, ag_store_error(s)); did.bad = 1; }
    int bad = ag_store_check_region(s, x, z, &did.records);
    if (bad) { fprintf(stderr, "%s/%s: %d bad records, the last: %s\n", dir, name, bad < 0 ? 1 : bad, ag_store_error(s)); did.bad += bad < 0 ? 1 : bad; }
    ag_store_free(s);
    did.after = (uint64_t)folder_size(&at, name);
    return did;
}

/* Takes the lock of the world `dir` is in, as a server does, until this process ends. A folder outside any
 * world, such as a copy, has none to take. */
static int lock_world(const char *dir, int pack) {
    enum { MOST = 256 };
    static char held[MOST][PATH_MAX];
    static int n;
    char at[PATH_MAX - 16], file[PATH_MAX], *real = realpath(dir, NULL);
    if (!real) return 1; /* Opening the folder says why. */
    snprintf(at, sizeof at, "%s", real);
    free(real);
    for (char *end; (end = strrchr(at, '/')); *end = 0) {
        snprintf(file, sizeof file, "%s/session.lock", at);
        for (int i = 0; i < n; i++) if (!strcmp(held[i], file)) return 1;
        int f = open(file, O_RDWR | O_CLOEXEC);
        if (f < 0 && errno == ENOENT) continue;
        if (f < 0 && !pack) return 1; /* A copy that can only be read. */
        if (f < 0 || n == MOST) return 0;
        /* The kernel's two sorts of lock don't see each other, and a server may use either. */
        struct flock whole = {.l_type = F_WRLCK, .l_whence = SEEK_SET};
        if (fcntl(f, F_SETLK, &whole) || flock(f, LOCK_EX | LOCK_NB)) return 0;
        strcpy(held[n++], file);
        return 1;
    }
    return 1;
}

int main(int argc, char **argv) {
    int pack = argc > 2 && !strcmp(argv[1], "pack");
    if (argc < 3 || (!pack && strcmp(argv[1], "check"))) return fprintf(stderr, "usage: aragonite check|pack DIR...\nDIR is a dimension's storage/aragonite folder\n"), 2;
    long most = sysconf(_SC_NPROCESSORS_ONLN), regions = 0;
    int running = 0, bad = 0, out[2];
    if (pipe(out)) return perror("pipe"), 1;
    for (int d = 2; d < argc; d++) {
        if (!lock_world(argv[d], pack)) return fprintf(stderr, "%s: its world can't be locked. Stop the server that has it open first\n", argv[d]), 1;
    }
    for (int d = 2; d < argc; d++) {
        DIR *dir = opendir(argv[d]);
        if (!dir) { perror(argv[d]); bad = 1; continue; }
        for (struct dirent *e; (e = readdir(dir));) {
            int x, z;
            if (!ag_region_name(e->d_name, &x, &z)) continue;
            /* A process's result is far under what the pipe takes at once, but thousands of regions aren't. */
            fcntl(out[1], F_SETPIPE_SZ, 1 << 20);
            if (running == most) { wait(NULL); running--; }
            if (regions * (long)sizeof(Did) >= (1 << 20) - 4096) { fprintf(stderr, "too many regions for one go: give fewer folders\n"); return 1; }
            fflush(NULL);
            pid_t p = fork();
            if (p < 0) return perror("fork"), 1;
            if (!p) { Did did = one(argv[d], x, z, pack); _exit(write(out[1], &did, sizeof did) != sizeof did); }
            running++;
            regions++;
        }
        closedir(dir);
    }
    while (wait(NULL) > 0) {}
    close(out[1]);
    Did all = {0}, did;
    long heard = 0;
    while (read(out[0], &did, sizeof did) == sizeof did) { all.records += did.records; all.before += did.before; all.after += did.after; all.bad += did.bad; heard++; }
    if (heard != regions) { fprintf(stderr, "%ld regions had no answer\n", regions - heard); bad = 1; }
    printf("%ld regions, %llu records, %d bad, %.1f MB", regions, (unsigned long long)all.records, all.bad, (double)all.before / 1e6);
    if (pack) printf(" before and %.1f MB now", (double)all.after / 1e6);
    puts("");
    return bad || all.bad;
}

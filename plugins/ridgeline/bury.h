// Caves and ores nobody can see from afar are most of a section. Keeps each column down to where
// sky light or water ends, or to its lowest neighbour's end so that cliffs stay whole, and fills
// the rest with one run of the rock there.
#define EDGE 32 // The columns of the next section aren't known, so its side goes this much deeper.
#define DEEPER 2

static uint8_t kinds[4096]; // By name: 0 not looked at yet, 1 rock, 2 seen through.

static int seen_through(unsigned id) {
    static const Text clear[] = {(Text){TEXT("AIR")},           (Text){TEXT("minecraft:water_")},
                                 (Text){TEXT("bubble_column")}, (Text){TEXT("kelp")},
                                 (Text){TEXT("seagrass")},      (Text){TEXT("minecraft:ice")},
                                 (Text){TEXT("glass")},         (Text){TEXT("coral")},
                                 (Text){TEXT("sea_pickle")},    (Text){TEXT("leaves")},
                                 (Text){TEXT("vine")},          (Text){TEXT("glow_lichen")}};
    if (kinds[id])
        return kinds[id] - 1;
    Name *name = &mapping[id];
    unsigned from = 0;
    while (from + 8 < name->n && !IS(((Text){name->data + from, 8}), "_DH-BSW_"))
        from++;
    from += 8;
    int found = 0;
    for (unsigned k = 0; !found && k < sizeof clear / sizeof *clear; k++)
        for (unsigned i = from; !found && i + clear[k].n <= name->n; i++)
            found = name->data[i] == clear[k].p[0] && equal((Text){name->data + i, clear[k].n}, clear[k]);
    kinds[id] = found + 1;
    return found;
}

static void bury(void) {
    static uint16_t ends[4096], renamed[4096];
    memset(kinds, 0, sizeof kinds);
    for (unsigned i = 0; i < 4096; i++) {
        Column *c = &columns[i];
        unsigned last = 0;
        for (unsigned k = 0; k < c->n; k++)
            if (c->runs[k].light & 15)
                last = k;
        // Deep water is dark, and its floor still shows.
        while (last + 1 < c->n && seen_through(c->runs[last].id))
            last++;
        ends[i] = c->n ? c->runs[last].bottom : 0;
    }
    memset(renamed, 0, sizeof renamed);
    for (unsigned i = 0; i < 4096; i++) {
        Column *c = &columns[i];
        unsigned x = i / 64, z = i % 64, end = ends[i];
        if (x && ends[i - 64] < end)
            end = ends[i - 64];
        if (x < 63 && ends[i + 64] < end)
            end = ends[i + 64];
        if (z && ends[i - 1] < end)
            end = ends[i - 1];
        if (z < 63 && ends[i + 1] < end)
            end = ends[i + 1];
        unsigned deeper = x && z && x < 63 && z < 63 ? DEEPER : EDGE;
        end = end > deeper ? end - deeper : 0;
        unsigned k = 0;
        while (k < c->n && c->runs[k].bottom >= end)
            k++;
        // The rock at the cut, past thin veins and caves. Without any, the column stays as it is.
        unsigned rock = k;
        while (rock < c->n && (seen_through(c->runs[rock].id) || c->runs[rock].height < 3))
            rock++;
        if (end && rock < c->n && c->n - k > 1) {
            Run cut = c->runs[k];
            unsigned top = cut.bottom + cut.height;
            if (cut.id != c->runs[rock].id && top > end) {
                // Keep the part of this run above the cut.
                c->runs[k].bottom = end;
                c->runs[k].height = top - end;
                k++;
                top = end;
            }
            c->runs[k] = (Run){c->runs[rock].id, top, 0, cut.id == c->runs[rock].id ? cut.light : 0};
            c->n = k + 1;
        }
        for (unsigned m = 0; m < c->n; m++)
            renamed[c->runs[m].id] = 1;
    }
    // Names only the buried part used go too. The others move down in order.
    unsigned used = 0;
    for (unsigned id = 0; id < count; id++)
        if (renamed[id]) {
            if (used != id)
                mapping[used] = mapping[id];
            renamed[id] = used++;
        }
    for (unsigned i = 0; i < 4096; i++)
        for (unsigned m = 0; m < columns[i].n; m++)
            columns[i].runs[m].id = renamed[columns[i].runs[m].id];
    count = used;
}

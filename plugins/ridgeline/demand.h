// A worker can only answer for unloaded terrain untouched since this server started.
// Hash collisions cost a live read. Never clear a bit on eviction or a background save.
// Pace bursts so the worker queue does not fill before the first replies arrive.
#define BAKE_BATCH 4
static uint32_t changed_sections[32768];
static uint64_t demand_world;
static int caught_up;

static unsigned section_bit(uint64_t pos) {
    return mix(pos, pos >> 32, 0) % (32 * 32768);
}

static void start_demand(uint64_t ctx) {
    // A replacement instance has lost the dirty set. Keep sampling live until a server restart.
    uint8_t prior[16], level[6];
    if (calcite_v1_server_level_name(ctx, level, sizeof level) != 5 || !IS(((Text){level, 5}), "world"))
        return;
    if (calcite_v1_data_read(ctx, CALCITE_V1_DATA_OWNER_GLOBAL, 0, CALCITE_V1_LIFETIME_SESSION,
                             TEXT("demand"), prior, sizeof prior) != 0 ||
        keep(ctx, CALCITE_V1_DATA_OWNER_GLOBAL, 0, (Text){TEXT("demand")}, "1", 1))
        return;
    for (unsigned i = 0; i < 32; i++)
        if (worlds[i].watched && IS(world_text(&worlds[i]), "minecraft:overworld"))
            demand_world = worlds[i].id;
}

static int can_bake(const Pending *q, Config c) {
    unsigned bit = section_bit(q->job.pos);
    return c.demand && c.generation && !c.mask && !q->job.sync && q->job.type == REQUEST &&
           caught_up && demand_world && q->world == demand_world &&
           !(changed_sections[bit / 32] & (1u << (bit % 32)));
}

static int unloaded(uint64_t ctx, const Pending *q) {
    int x = coordinate(q->job.pos >> 8) * 4, z = coordinate(q->job.pos >> 36) * 4;
    for (int k = 0; k < 16; k++)
        if (calcite_v1_chunk_loaded(ctx, q->world, x + k / 4, z + k % 4))
            return 0;
    return 1;
}

// Other clients can use the same memory entry once this worker replies.
static int baking(uint64_t pos) {
    for (unsigned i = 0; i < JOBS; i++) {
        Pending *q = &queue[i];
        if (q->job.player && q->job.pos == pos && q->bake && (q->checked < NO_FILE || q->version))
            return 1;
    }
    return 0;
}

// One batch per tick. The helper replaces a bounded set of slots. An old reply must
// match both the request time and queue serial before it can enter the memory cache.
static void demand(uint64_t ctx, int64_t tick) {
    Config c = config(ctx);
    if (!c.demand || !demand_world || !caught_up)
        return;
    int64_t now;
    if (calcite_v1_server_now_millis(ctx, &now) || now <= 0)
        return;
    start(0);
    end = 0;
    put(now, 8);
    put(c.caves, 1);
    static unsigned cursor;
    unsigned count = 0;
    for (unsigned k = 0; k < JOBS && count < BAKE_BATCH; k++) {
        unsigned i = JOBS - 1 - (cursor++ % JOBS);
        Pending *q = &queue[i];
        if (!q->job.player || !q->worker || !q->retry || q->bake || q->checked || q->version || q->started ||
            !can_bake(q, c) || baking(q->job.pos))
            continue;
        count++;
        if (!unloaded(ctx, q)) {
            q->checked = NO_FILE;
            continue;
        }
        put(i, 1);
        put(q->order, 8);
        put(q->job.pos, 8);
        q->bake = now;
        q->retry = tick + 3;
    }
    uint64_t op;
    if (end > 9)
        calcite_v1_async_file(ctx, CALCITE_V1_FILE_OP_WRITE, TEXT("demand"), packet, end, UINT32_MAX, &op);
}

static int read_bake(uint64_t ctx, unsigned i, uint64_t *op) {
    uint8_t path[] = "replies/00";
    const char *hex = "0123456789abcdef";
    path[8] = hex[i >> 4];
    path[9] = hex[i & 15];
    return calcite_v1_async_file(ctx, CALCITE_V1_FILE_OP_READ, path, sizeof path - 1, NULL, 0, i, op);
}

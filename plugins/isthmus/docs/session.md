# Add a session feature

Add a file under `internal/session` in package `session`. Register an installer at package initialisation. It runs once per player. Keep your state in that file and register bound methods for the types you need.

```go
type example struct {
    *session
    count int
}

func init() {
    register(func(s *session) {
        f := &example{session: s}
        on(s, f.receive)
        on(s, func(worldReset) { f.count = 0 })
    })
}

func (f *example) receive(p *packet.PlayerAction) {
    if p.ActionType == protocol.PlayerActionJump {
        f.count++
    }
}
```

Java emits **values** such as `java.Blocks`. Bedrock delivers **pointers** such as `*packet.PlayerAuthInput`. Multiple handlers can observe one type. Treat input as read-only. Filter the action you handle and avoid depending on registration order. Remove the matching temporary refusal when implementing an action.

## Ownership and timing

One goroutine owns a player's feature state and runs handlers synchronously. Keep handlers short. Do not retain decoded packets, start a goroutine per packet, call a transport reader or wait for network lookups in a handler. For optional background work, copy only the required fields into a bounded job, observe `s.ctx` and return a small immutable value with `s.post(result)`. Its 16 slots can fill. Drop optional results on false. Register a handler for the result type and reject stale IDs or world generations.

`java.Joined` supplies the entity ID and registries. Wait for `spawned` before sending packets that require terrain. The first `java.Position` starts the game. The session queues up to 4,096 early events or 16 MiB and releases them after the world opens. `tick` runs at 20 Hz while ready. A Java reconfiguration or respawn emits `worldReset` before new terrain. Clear old entities, pending actions and container state. Java can keep its terrain for a same-world respawn. The session replays local attributes when Java sets the low bit of `Respawn.KeepData`. Finishing terrain delivery does not revive a player with zero health. A hot handoff can pass without a reset. During recovery the Java client can change. Read `s.java` when you send a packet. The session retries connection failures and Calcite's default restart or update notices for up to a minute during login and configuration. It passes other refusals, custom restart messages and play kicks straight to the player. Only transfers to the configured Java address can carry cookies into a new login.

The session accepts 20 moves per second and saves up to three seconds of unused movement credit. It catches up at up to 40 moves per second in bursts of four. It carries the latest sneak, swim, crawl, flight and glide changes into the next input when it skips movement during loading or runs out of credit. Java events and session ticks continue. Each accepted `*packet.PlayerAuthInput` keeps its own input flags, rotation and position. The bridge sends one Java move and its end-of-tick packet together before processing the next input. Listen for `blockInput` if you also need the Java input flags for that tick. Java discards a movement based on an old teleport sequence.

## Sending

Use `s.send(pk, ...)` for Bedrock and `s.forward(s.java.Method(...))` for Java. These record the first transport failure. Java can leave play during recovery. The session ignores `java.ErrNotPlaying` and waits for reconfiguration. The Java reader queues at most 8,192 events or 64 MiB. Bedrock input queues 16 packets and its writer closes a slow connection at 2,048 packets or 8 MiB. Bound fan-out and batch changes. Never introduce an unlimited retry queue.

Use `s.runtimeID(javaID)` to map actors and `self` for the local player. Positions in `s.pos` are Java feet. `eyes` adds the Bedrock network offset. Read the loaded Java block state with `s.block(pos)`. A missing column is unknown. Use `world.NetworkID` for Bedrock block IDs. Never apply client-predicted inventory or world changes as server state.

Placed player heads use the same positive ID for the Bedrock runtime ID and unique ID. The head manager reserves IDs starting at `1 << 52`. Session actors use at most `1 << 32` plus one, player list entries use negative IDs until remote players spawn and boss bars start at `1 << 48`. Keep synthetic IDs in separate ranges. The head manager never reuses IDs during a session.

"""Run Turn on a disposable flat world with one player keeping the arena loaded."""

import os
import shutil
import socket

from mc import Bot, Server, wait


def entity(server, kind, tag, timeout=5):
    target = f"@e[type={kind},tag={tag}]"

    def found():
        line = server.run(f"execute if entity {target}", "Test passed|Test failed")
        if "Test passed" in line:
            assert line.endswith("Count: 1"), line
            return server.run(f"data get entity {target[:-1]},limit=1]", "following entity data")

    return wait(found, timeout=timeout, why=f"Missing {target}")


def check(server):
    run = server.run
    run("tp Birch 0 -58 0", "Teleported")
    run("gamerule spawn_mobs false", "spawn_mobs")
    run("time set midnight")
    run('summon oak_boat 2 -60 2 {Passengers:[{id:zombie,Tags:[hunter],PersistenceRequired:1b},'
        '{id:villager,Tags:[seller],CustomName:"Aster",PersistenceRequired:1b,'
        'VillagerData:{profession:librarian,level:3,type:plains},Xp:88,'
        'Offers:{Recipes:[{buy:{id:emerald,count:10},sell:{id:bread,count:6},maxUses:12,uses:3}]}}]}', "Summoned")
    infected = entity(server, "zombie_villager", "seller", timeout=20)
    run("kill @e[tag=hunter]", "Killed")
    run("execute if entity @e[type=villager,tag=seller]", "Test failed")
    run("data merge entity @e[tag=seller,limit=1] {ConversionTime:1}", "Modified")
    cured = entity(server, "villager", "seller")
    for record in (infected, cured):
        for field in ('Aster', 'minecraft:librarian', 'level: 3', 'Xp: 88', 'minecraft:bread',
                      'count: 6', 'uses: 3', 'minor_negative', 'Health: 20.0f'):
            assert field in record, (field, record)
    print("Easy zombie attack and cure kept the librarian's offers, gossip and XP")

    run("summon minecart 8 -60 3 {Tags:[cart],Passengers:[{id:villager,NoAI:1b,Tags:[rider]}]}", "Summoned")
    run("summon husk 8 -60 4 {NoAI:1b,Tags:[guard]}", "Summoned")
    run("damage @e[tag=rider,limit=1] 99 mob_attack by @e[tag=guard,limit=1]", "Applied")
    entity(server, "zombie_villager", "rider")
    run("execute if entity @e[type=minecart,tag=cart]", "Test passed")
    run("execute if entity @e[type=villager,tag=rider]", "Test failed")

    for difficulty in ("easy", "normal", "hard"):
        run(f"difficulty {difficulty}", difficulty.title())
        if difficulty != "easy":
            run(f"summon villager -5 -60 3 {{Health:1f,NoAI:1b,Tags:[{difficulty}]}}", "Summoned")
            run("summon zombie -5 -60 4 {Tags:[hunter],PersistenceRequired:1b}", "Summoned")
            entity(server, "zombie_villager", difficulty)
            run("kill @e[tag=hunter]", "Killed")
        for mob in ("zombie", "husk", "drowned", "frostbite", "zombie_villager", "zombified_piglin"):
            tag = f"{difficulty}_{mob}"
            run(f"summon {mob} 4 -60 4 {{NoAI:1b,Tags:[killer]}}", "Summoned")
            run(f"summon villager 5 -60 4 {{NoAI:1b,Age:-1000,Tags:[{tag}]}}", "Summoned")
            run(f"damage @e[tag={tag},limit=1] 99 mob_attack by @e[tag=killer,limit=1]", "Applied")
            baby = entity(server, "zombie_villager", tag)
            assert "IsBaby: 1b" in baby, baby
            run("kill @e[tag=killer]", "Killed")
        print(f"{difficulty} converted one baby per zombie variant")

    run("summon zombie 6 -60 6 {NoAI:1b,Tags:[weak]}", "Summoned")
    run("summon skeleton 7 -60 7 {NoAI:1b,Tags:[other]}", "Summoned")
    run("summon villager 7 -60 6 {NoAI:1b,Tags:[spared]}", "Summoned")
    run("damage @e[tag=spared,limit=1] 1 mob_attack by @e[tag=weak,limit=1]", "Applied")
    assert "Health: 19.0f" in entity(server, "villager", "spared")
    run("damage @e[tag=spared,limit=1] 99 mob_attack by @e[tag=other,limit=1]", "Applied")
    run("summon villager 8 -60 8 {NoAI:1b,Tags:[fall]}", "Summoned")
    run("damage @e[tag=fall,limit=1] 99 fall", "Applied")
    wait(lambda: "Test failed" in run("execute if entity @e[type=villager,tag=fall]", "Test passed|Test failed"))
    for tag in ("spared", "fall"):
        run(f"execute if entity @e[type=zombie_villager,tag={tag}]", "Test failed")
    print("Nonlethal hits, skeleton kills and falls did not convert")
    run("difficulty peaceful", "Peaceful")
    run("summon zombie 2 -60 2", "peaceful|Peaceful|Unable to summon")
    run("execute if entity @e[type=villager,tag=seller]", "Test passed")


def main():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    flat = '{"layers":[{"block":"minecraft:stone","height":4}],"biome":"minecraft:plains"}'
    server = Server("build/lab", port, properties={"difficulty": "easy", "gamemode": "creative",
                    "generator-settings": flat, "generate-structures": "false"},
                    calcite={"require-trusted-plugins": "true", "wasm-plugins": "turn"})
    try:
        with server:
            player = Bot(port, "Birch")
            try:
                assert player.ready.wait(20), player.kicked
                shutil.copy(os.environ["BUNDLE"], server.folder / "plugins/turn.calcite")
                server.run("restart", "Loaded plugin turn", 30)
                server.run("list", "players online: Birch")
                check(server)
                assert not player.kicked
            finally:
                player.close()
    finally:
        (server.folder / "test.log").write_text(server.log())


if __name__ == "__main__":
    main()

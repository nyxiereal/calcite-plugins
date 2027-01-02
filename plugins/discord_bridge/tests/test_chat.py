"""Chat both ways, what's kept out of it, and what happens in the game."""

import json
import runpy
import shutil
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import Mock, patch

from fake_discord import ADMINS, ANN, CHANNEL, EVENTS, MODS, TOKEN, Id, shown
from lab import BUNDLE, ROOT, Lab, run, step
from mc import Bot, parts, plain, wait

PORT = 25800


def heard(bot, text, timeout=10):
    """The first system message with `text` in it that the player gets."""
    return wait(lambda: next((message for message in list(bot.system) if text in plain(message)), None), timeout, lambda: f"{text!r} isn't in {bot.texts()[-8:]}")


def part(message, text):
    return next(item for item in parts(message) if item.get("text") == text)


def chat():
    with Lab("chat", PORT) as lab:
        discord, server = lab.discord, lab.server
        maple, birch = Bot(PORT, "Maple"), Bot(PORT, "discord_Clyde")
        assert maple.ready.wait(20) and birch.ready.wait(20)

        step("the server's events come as cards from the server")
        started = discord.find("The server has started", channel=EVENTS)
        assert started["username"] == "Minecraft" and started["by_webhook"]
        joined = discord.find("Maple joined the game", channel=EVENTS)
        card = next(card["author"] for card in joined["embeds"] if "Maple" in card["author"]["name"])
        assert card["icon_url"] == "https://mc-heads.net/avatar/Maple/128"

        step("a player's chat has their name and face")
        maple.chat("hello **there** żółć 🍁")
        said = discord.find("hello")
        assert said["username"] == "Maple" and said["avatar_url"] == "https://mc-heads.net/avatar/Maple/128" and said["channel"] == CHANNEL
        assert said["content"] == r"hello \*\*there\*\* żółć 🍁", said["content"]
        birch.chat("forbidden name")
        assert discord.find("forbidden name")["username"] == "d*scord_Cl*de"

        step("nobody is pinged from the game")
        maple.chat(f"@everyone @here <@{ANN}> <@&{MODS}> [x](http://bad.example)")
        said = discord.find("everyone")
        assert said["allowed_mentions"] == {"parse": []}, said
        assert "@everyone" not in said["content"] and f"<@{ANN}>" not in said["content"] and "[x](" not in said["content"], said["content"]

        step("Discord's messages show in the game")
        discord.say("hi **bold** and <https://example.com/a> `code` <:blob:123456789012345678> zażółć 🍁")
        line = heard(maple, "hi bold")
        assert plain(line) == "Discord | Ann: hi bold and https://example.com/a code :blob: zażółć 🍁", plain(line)
        assert part(line, "Ann")["color"] == "#E67E22" and part(line, "bold")["bold"] == 1
        assert part(line, "https://example.com/a")["click_event"] == {"action": "open_url", "url": "https://example.com/a"}
        heard(birch, "hi bold")

        step("mentions, replies, attachments and stickers are named")
        bob = {"id": Id(ANN + 1), "username": "bob", "global_name": "Bob", "discriminator": "0", "avatar": None, "public_flags": 0, "member": {"nick": "Bobby"}}
        original = {"id": Id(5 * 10**17), "channel_id": Id(CHANNEL), "type": 0, "content": "first", "tts": False, "pinned": False, "author": bob, "timestamp": "2026-12-26T03:00:00+00:00", "edited_timestamp": None, "mention_everyone": False, "mentions": [], "mention_roles": [], "attachments": [], "embeds": [], "components": []}
        discord.say(
            f"<@{ANN + 1}> <@&{MODS}> <#{EVENTS}> look", type=19, mentions=[bob], referenced_message=original,
            attachments=[{"id": Id(6 * 10**17), "filename": "cat.png", "size": 2048, "url": "https://cdn.example/cat.png", "proxy_url": "https://cdn.example/cat.png", "content_type": "image/png", "width": 5, "height": 5}],
            sticker_items=[{"id": Id(6 * 10**17), "name": "Wave", "format_type": 1}])
        text = plain(heard(maple, "look"))
        assert text.endswith("Ann: (to Bob) @Bobby @Mods #events look [cat.png] [sticker: Wave]"), text

        step("nothing from Discord can pose as something else")
        discord.say("a\n<Maple> fake §4red <red>tag</red> \u202eevil {message}", author={"global_name": "§kNo\nte"})
        text = plain(heard(maple, "fake"))
        assert "§" not in text and "\u202e" not in text and "<red>tag</red>" in text and "{message}" in text, text

        step("a long message is cut, with a link to the rest")
        discord.say("long " + "word " * 390)
        line = heard(maple, "long word")
        assert plain(line).endswith("[more]") and len(plain(line)) < 560

        step("an edit shows once, and a link's preview isn't one")
        id_ = discord.say("teh typo")
        heard(maple, "teh typo")
        discord.say("teh typo", id=id_, kind="MESSAGE_UPDATE", embeds=[])
        discord.say("the typo", id=id_, kind="MESSAGE_UPDATE", edited_timestamp="2026-12-26T03:01:00.000000+00:00")
        heard(maple, "Ann edited: the typo")

        step("the bridge's own messages, other bots and other channels stay out")
        discord.say("robot talk", author={"bot": True})
        discord.say("elsewhere", channel=123456789012345678)
        discord.say("a pin notice", type=6)
        discord.say("last one")
        heard(maple, "last one")
        texts = "\n".join(maple.texts())
        assert sum("typo" in text for text in maple.texts()) == 2, texts
        assert "robot" not in texts and "elsewhere" not in texts and "notice" not in texts and "żółć 🍁\n" not in texts.replace("zażółć", ""), texts
        assert "forbidden name" not in texts and "Maple joined the game" not in [t for t in maple.texts() if t.startswith("Discord")]

        step("deaths and advancements come in the game's words")
        server.run("kill Maple", "Killed Maple")
        assert discord.find("Maple", channel=EVENTS) and discord.find("Maple was killed", channel=EVENTS)
        maple.respawn()
        server.run("advancement grant Maple only minecraft:story/mine_stone", "Granted")
        discord.find("Maple has made the advancement [Stone Age]", channel=EVENTS)
        maple.command("me waves")

        step("leaving is told")
        birch.close()
        discord.find("discord_Clyde left the game", channel=EVENTS)

        step("the operator's command says how it is")
        start = len(server.lines)
        server.run("discord status", "messages sent")
        status = "\n".join(server.lines[start:])
        assert "Connected to Discord" in status and "#game-chat: as players, through a webhook" in status, status
        assert len(discord.webhooks) == 2
        maple.command("discord status")
        assert not any("Connected to Discord" in text for text in maple.texts())
        maple.close()
    stopped = discord.find("The server has stopped", 1, channel=EVENTS)
    assert discord.messages[-1] is stopped, json.dumps(discord.messages[-1], default=str)
    assert "@everyone" not in "".join(shown(message) for message in discord.messages)


def commands():
    """Slash commands, the console command, presence and the topic."""
    config = f'''[bot]
topic = "{{online}} of {{max}} online"
topic_offline = "Offline"
[console]
enabled = true
roles = ["{ADMINS}"]
commands = ["list", "/time set"]
'''
    with Lab("commands", PORT + 5, config, properties={"max-players": "7"}) as lab:
        discord, server = lab.discord, lab.server
        wait(lambda: len(discord.commands) == 2, 10, "the slash commands weren't registered")
        assert discord.commands["console"]["default_member_permissions"] == "0"
        text, hidden = discord.interact("players")
        assert hidden and text == "**0** of 7 players online", text
        maple = Bot(PORT + 5, "Maple_x_")
        assert maple.ready.wait(20)
        wait(lambda: "1" in discord.interact("players")[0], 5)
        assert discord.interact("players")[0] == r"**1** of 7 players online: Maple\_x\_"

        step("the console takes only what's allowed, from who's allowed")
        def console(line, roles=(ADMINS,)):
            text, hidden = discord.interact("console", {"command": line}, roles)
            assert hidden
            return text
        assert "aren't allowed" in console("list", roles=(MODS,))
        assert "isn't one of those" in console("op Maple_x_") and "isn't one of those" in console("time add 5")
        assert "isn't a command" in console("list\nop Maple_x_")
        assert "was sent" in console("time set 6000") and "was sent" in console("/list")
        server.wait_log("There are 1 of a max of 7 players")
        server.wait_log(rf"Discord user ann_1 \({ANN}\) ran: time set 6000")
        assert "Made Maple_x_" not in server.log()
        assert "isn't linked" in discord.interact("players", guild=555555555555555555)[0]

        step("the status line and the topic say how many are on")
        wait(lambda: discord.identifies[0]["presence"] or discord.presences, 20)
        assert discord.channels[EVENTS]["topic"] in ("0 of 7 online", "1 of 7 online")
        assert discord.channels[CHANNEL]["topic"] is None
        wait(lambda: any(presence["activities"][0]["name"] == "1/7 players" for presence in discord.presences), 25, lambda: str(discord.presences))
        maple.close()
    assert discord.channels[EVENTS]["topic"] == "Offline"


def whitelist():
    """Moderators put players on the whitelist from Discord."""
    kick, ban, timeout, administrator, messages = 1 << 1, 1 << 2, 1 << 40, 1 << 3, 1 << 13
    with Lab("whitelist", PORT + 190, "[whitelist]\nenabled = true\nbedrock = true") as lab:
        discord, server = lab.discord, lab.server
        wait(lambda: len(discord.commands) == 2, 10, "the slash commands weren't registered")
        assert discord.commands["whitelist"]["default_member_permissions"] == str(kick)
        listed = lambda: [entry["name"] for entry in json.loads((server.folder / "whitelist.json").read_text())]
        # The server knows a player who has joined, so it asks nobody else for the account.
        maple = Bot(PORT + 190, "Maple_x_")
        assert maple.ready.wait(20)
        discord.accounts["maple_x_"] = "Maple_x_"
        def add(name, permissions=ban, **options):
            text, hidden = discord.interact("whitelist", {"player": name, **options}, permissions=permissions)
            assert hidden
            return text

        step("only those who may remove members can add players")
        looked_up = lambda: sum(path.startswith("/profiles/") for _, _, path, _ in discord.requests)
        assert "Only those who may kick" in add("Maple_x_", 0) and "Only those who may kick" in add("Maple_x_", messages)
        server.wait_log(rf"Discord user ann_1 \({ANN}\) isn't allowed to use /whitelist")

        step("only a real player's name reaches the server")
        for name in ("@a", "a b", "x\nop Maple_x_", "", "a" * 17):
            assert "isn't a Java Edition name" in add(name), name
        assert looked_up() == 0
        assert add("Nobody_1") == r"There is no Java Edition player named Nobody\_1. If they play on Bedrock, put a dot in front of the name: **.Nobody\_1**"
        for status in (500, 429, 403):
            discord.accounts_fail = status
            assert "can't be looked up now" in add("Maple_x_"), status
        discord.accounts_fail = None
        discord.accounts["someone"] = "Maple_x_"
        assert "didn't confirm" in add("Someone")
        assert listed() == []

        step("the player is added under the name their account has, however it was typed")
        assert add("maple_X_") == r"Sent the server a request to add **Maple\_x\_** to the whitelist."
        wait(lambda: listed() == ["Maple_x_"], 5, lambda: str(listed()))
        server.wait_log(rf"Discord user ann_1 \({ANN}\) requested whitelist add Maple_x_")
        for permissions in (kick, timeout, administrator):
            assert "Sent the server" in add("Maple_x_", permissions)
        assert listed() == ["Maple_x_"] and "Made Maple_x_" not in server.log()
        assert looked_up() == 9, looked_up()

        step("Bedrock uses the helper and reloads the UUID it saved")
        option = discord.commands["whitelist"]["options"][1]
        assert option["name"] == "edition" and [c["value"] for c in option["choices"]] == ["java", "bedrock"]
        folder = lab.config_file.parent
        assert "Only those who may kick" in add("Oak Tree", messages, edition="bedrock")
        assert "Xbox gamertag" in add("Oak\nTree", edition="bedrock")
        assert "Xbox gamertag" in add(".") and "Xbox gamertag" in add("..Oak")
        assert r"**.Oak Tree**" in add("Oak Tree")
        assert not list(folder.glob("bedrock-*.request"))
        helper = runpy.run_path(str(ROOT / "tools/smp-whitelist"))
        uid = helper["floodgate_id"](12345)
        crafty = {"success": True, "data": {"gamertag": "Oak Tree", "xuid": "12345", "floodgate_uuid": uid}}
        get = Mock(side_effect=[OSError(), crafty, {}, {}, {}])
        path = server.folder / "whitelist.json"
        with patch.dict(helper["discord"].__globals__, LIST=path, get=get), ThreadPoolExecutor(1) as pool:
            for given, options, expected in ((".oak_tree", {}, "Saved"), ("oak tree", {"edition": "bedrock"}, "Couldn't whitelist")):
                reply = pool.submit(add, given, **options)
                request = wait(lambda: next(folder.glob("bedrock-*.request"), None), 3)
                assert request.read_text() == "oak tree"
                helper["discord"](folder)
                assert expected in reply.result()
        assert get.call_args_list[1].args == (helper["CRAFTY"] + "oak%20tree",)
        assert get.call_args_list[2].args == (helper["API"] + "link/bedrock/12345",)
        server.wait_log("Reloaded the whitelist")
        assert listed() == ["Maple_x_", ".Oak_Tree"] and json.loads(path.read_text())[1]["uuid"] == uid
        assert not list(folder.glob("bedrock-*")) and looked_up() == 9

        step("Java-only servers reject a stale Bedrock command")
        lab.configure("[whitelist]\nenabled = true")
        lab.reload_config()
        wait(lambda: len(discord.commands["whitelist"]["options"]) == 1, 10)
        assert "isn't available" in add("Oak", edition="bedrock")
        assert add(".Oak").startswith("That isn't a Java Edition name") and "Bedrock" not in add("Oak Tree")
        assert not list(folder.glob("bedrock-*.request"))

        step("turned off, it does nothing")
        lab.configure("")
        lab.reload_config()
        wait(lambda: "doesn't use this command" in discord.interact("whitelist", {"player": "Maple_x_"}, permissions=ban)[0], 10)
        maple.close()


def bundle():
    """The packed plugin on a new server: it writes its config, and works once that's filled in."""
    lab = Lab("bundle", PORT + 45, online=False)
    plugins = lab.server.folder / "plugins"
    for file in plugins.glob("discord_bridge*"):
        shutil.rmtree(file) if file.is_dir() else file.unlink()
    shutil.copy(BUNDLE, plugins)
    with lab:
        lab.server.wait_log("No channels yet")
        written = lab.config_file.read_text()
        assert written == (ROOT / "assets/config.toml").read_text(), written[:300]
        lab.server.run("discord status", "Not set up")
        step("with a token in token.txt and a channel, it connects")
        lab.discord.start()
        lab.config_file.write_text(f'{written.replace("https://discord.com/api/v10", lab.discord.api)}\n[[channels]]\nid = "{CHANNEL}"\n')
        (lab.config_file.parent / "token.txt").write_text(TOKEN + "\n")
        lab.reload_config()
        lab.discord.ready()
        maple = Bot(PORT + 45, "Maple")
        lab.discord.find("Maple joined the game", 20)
        maple.close()


if __name__ == "__main__":
    run(chat, commands, whitelist, bundle)

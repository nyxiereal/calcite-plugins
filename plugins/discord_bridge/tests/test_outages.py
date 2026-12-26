"""Everything that goes wrong between the server and Discord, and what happens to the chat."""

import json
import re
import time

from fake_discord import CHANNEL, EVENTS, THREAD, TOKEN, FakeDiscord, shown
from lab import Lab, run, step
from mc import Bot, plain, wait

PORT = 25810


def text_of(discord):
    return "\n".join(shown(message) for message in list(discord.messages))


def heard(bot, text, timeout=10):
    return wait(lambda: any(text in plain(message) for message in list(bot.system)), timeout, lambda: f"{text!r} isn't in {bot.texts()[-8:]}")


def gateway():
    """Drops, resumes, dead connections, ended sessions and refusals of the gateway."""
    with Lab("gateway", PORT, "[events]\njoin = \"\"\nleave = \"\"") as lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT, "Maple")
        assert maple.ready.wait(20)
        identify = discord.identifies[0]
        assert identify["intents"] == 1 << 9 | 1 << 15 and identify["shard"] is None if "shard" in identify else True
        wait(lambda: discord.beats >= 2, 10, "no heartbeats")

        def resumed(cause, text):
            before = len(discord.resumes)
            cause()
            discord.say(text)
            wait(lambda: len(discord.resumes) > before and discord.socket, 15, "it didn't resume")
            heard(maple, text)
            assert len(discord.identifies) == 1, "it started a new session"

        step("a cut connection resumes, with what was missed")
        resumed(discord.drop, "said while cut off")
        step("so does one Discord asks to be opened again")
        resumed(lambda: (discord.op(7), setattr(discord, "socket", None)), "said while reconnecting")
        step("and one that Discord closes")
        resumed(lambda: discord.drop(4000, "Unknown error"), "said after an error")
        step("and one that's dead, though it never closed")
        def stall():
            discord.answer_beats = False
            old = discord.socket
            wait(lambda: discord.socket is not old, 20, "it didn't notice")
            discord.answer_beats = True
        resumed(stall, "said after a stall")

        step("a session that's over is replaced by a new one")
        discord.op(9, False)
        wait(lambda: len(discord.identifies) == 2, 15, "it didn't identify again")
        wait(lambda: discord.socket and discord.sessions.get(discord.session), 5)
        discord.say("in the new session")
        heard(maple, "in the new session")
        gaps = [text for text in maple.texts() if "said" in text]
        assert len(gaps) == len(set(gaps)) == 4, gaps

        step("chat goes out the whole time")
        discord.drop()
        maple.chat("while it's gone")
        discord.find("while it's gone")

        step("a refused token or intent stops it, and is told once")
        discord.token_ok = False
        discord.sessions.clear()
        discord.drop()
        server.wait_log("doesn't accept the bot's token", 30)
        requests = len(discord.requests)
        maple.chat("webhooks still work")
        discord.find("webhooks still work")
        assert all("/webhooks/" in path for _, _, path, _ in discord.requests[requests:]), discord.requests[requests:]
        start = len(server.lines)
        server.run("discord status", "messages sent")
        assert "doesn't accept the bot's token" in "\n".join(server.lines[start:])
        discord.token_ok, discord.intents_ok = True, False
        lab.reload_config()
        server.wait_log("Turn on Message Content Intent", 20)
        discord.intents_ok = True
        lab.reload_config()
        wait(lambda: discord.socket and discord.sessions.get(discord.session), 15)
        discord.say("back again")
        heard(maple, "back again")
        maple.close()


def down():
    """Discord isn't there as the server starts, and comes back later. Then its API fails."""
    lab = Lab("down", PORT + 5, online=False)
    with lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT + 5, "Maple")
        assert maple.ready.wait(20)
        server.wait_log("Discord can't be reached", 20)
        for number in range(30):
            maple.chat(f"early {number}")
        start = len(server.lines)
        server.run("discord status", "messages sent")
        assert "Connecting to Discord" in "\n".join(server.lines[start:])
        step("what's said while it's down arrives in order once it's up")
        discord.start()
        discord.find("early 29", 45)
        said = [int(number) for number in re.findall(r"early (\d+)", text_of(discord))]
        assert said == list(range(30)), said
        assert "The server has started" in text_of(discord)
        warnings = [line for line in server.lines if "can't be reached" in line]
        assert len(warnings) <= 4, warnings

        step("errors and lost connections only delay chat")
        for fail, text in ((503, "through a 503"), (0, "through a cut")):
            discord.fail = fail
            maple.chat(text)
            time.sleep(1.5)
            discord.fail = None
            discord.find(text, 20)
        assert text_of(discord).count("through a 503") == 1

        step("limits are waited for, and a limit on the whole bot isn't a webhook's")
        discord.answers.clear()
        for number in range(60):
            maple.chat(f"quick {number}")
            time.sleep(0.02)
        discord.find("quick 59", 30)
        said = [int(number) for number in re.findall(r"quick (\d+)", text_of(discord))]
        assert said == list(range(60)), said
        assert discord.answers[429] == 0, discord.answers
        maple.close()


def fallbacks():
    """Missing permissions, deleted webhooks, threads and a webhook with no bot."""
    lab = Lab("fallbacks", PORT + 10, channels=f'[[channels]]\nid = "{CHANNEL}"\n[[channels]]\nid = "{THREAD}"\nevents = false\n')
    lab.discord.manage_webhooks = False
    with lab:
        discord, server = lab.discord, lab.server
        maple = Bot(PORT + 10, "Ma_ple")
        assert maple.ready.wait(20)
        step("without Manage Webhooks, the bot writes the messages itself")
        maple.chat("plain")
        said = discord.find("plain", channel=CHANNEL)
        assert not said["by_webhook"] and said["content"] == r"**Ma\_ple**: plain" and said["allowed_mentions"] == {"parse": []}
        server.wait_log("may not manage webhooks")

        step("with it, a reload makes one, and a thread uses its channel's")
        discord.manage_webhooks = True
        lab.reload_config()
        wait(lambda: len(discord.webhooks) == 1, 10)
        maple.chat("as myself")
        assert discord.find("as myself", channel=CHANNEL)["by_webhook"] and discord.find("as myself", channel=THREAD)["username"] == "Ma_ple"

        step("a deleted webhook is made again, and nothing is lost")
        discord.webhooks.clear()
        maple.chat("after the loss")
        assert discord.find("after the loss", channel=CHANNEL, timeout=15)["by_webhook"]
        assert discord.find("after the loss", channel=THREAD, timeout=15)["by_webhook"]

        step("a reload uses the webhook that's there")
        hooks = len(discord.webhooks)
        lab.reload_config()
        maple.chat("same one")
        discord.find("same one")
        assert len(discord.webhooks) == hooks <= 2

        step("a webhook alone needs no bot")
        hook = discord.add_webhook(EVENTS)
        url = f"https://discord.com/api/webhooks/{hook['id']}/{hook['token']}"
        requests, identifies = len(discord.requests), len(discord.identifies)
        lab.configure(channels=f'[[channels]]\nid = "{EVENTS}"\nwebhook_url = "{url}"\n', token="")
        lab.reload_config()
        maple.chat("no bot")
        assert discord.find("no bot", channel=EVENTS)["username"] == "Ma_ple"
        assert all("/webhooks/" in path for _, _, path, _ in discord.requests[requests + 3 :]) and len(discord.identifies) == identifies

        step("a config with mistakes is refused without quoting it")
        lab.config_file.write_text(f'token = "{TOKEN}" oops\n')
        server.run("discord reload", "Kept the old settings. config.toml, line 1")
        maple.chat("still here")
        discord.find("still here", channel=EVENTS)
        maple.close()


if __name__ == "__main__":
    run(gateway, down, fallbacks)

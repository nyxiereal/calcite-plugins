"""A server with the bridge on it and a fake Discord beside it."""

import os
import shutil
import sys
from pathlib import Path

from fake_discord import CHANNEL, EVENTS, TOKEN, FakeDiscord
from mc import Server

ROOT = Path(__file__).resolve().parent.parent
LAB = Path(os.environ.get("LAB", ROOT / "build" / "lab"))
WASM = Path(os.environ["WASM"])
BUNDLE = Path(os.environ["BUNDLE"])
CHANNELS = f'[[channels]]\nid = "{CHANNEL}"\nevents = false\n[[channels]]\nid = "{EVENTS}"\nchat = false\n'


class Lab:
    """Uses `port` for the server, the next for Discord's API and the one after for its gateway."""

    def __init__(self, name, port, config="", channels=CHANNELS, token=TOKEN, online=True, properties=(), calcite=()):
        self.discord = FakeDiscord(port + 1)
        self.server = Server(LAB / name, port, properties, calcite=calcite)
        self.port, self.channels, self.token = port, channels, token
        plugins = self.server.folder / "plugins"
        shutil.copy(WASM, plugins / "discord_bridge.wasm")
        shutil.copy(ROOT / "plugin.toml", plugins / "discord_bridge.toml")
        self.config_file = plugins / "discord_bridge" / "config.toml"
        self.config_file.parent.mkdir()
        self.configure(config)
        self.online = online

    def configure(self, config="", channels=None, token=None):
        channels = self.channels if channels is None else channels
        token = self.token if token is None else token
        self.config_file.write_text(f'token = "{token}"\n{channels}\n{config}\n[advanced]\napi_url = "{self.discord.api}"\nprofiles_url = "{self.discord.api}/profiles"\n')

    def reload_config(self, answer="Read config.toml again"):
        return self.server.run("discord reload", answer)

    def __enter__(self):
        if self.online:
            self.discord.start()
        self.server.start()
        if self.online and self.token:
            self.discord.ready()
        return self

    def __exit__(self, kind, *_):
        code = self.server.stop()
        self.discord.stop()
        log = self.server.log()
        (LAB / f"{self.server.folder.name}.log").write_text(log)
        if kind is None:
            self.check(code, log)

    def check(self, code, log):
        assert code == 0 and "SIGSEGV" not in log, f"the server ended badly, with {code}"
        assert not self.discord.problems, self.discord.problems[:5]
        assert "crashed at" not in log, "the bridge crashed"
        assert "ms budget" not in log, "a call took longer than the host allows"
        for secret in [TOKEN, *(hook["token"] for hook in self.discord.webhooks.values())]:
            assert secret not in log, "a secret is in the log"


def step(text):
    print(f"  {text}", flush=True)


def run(*scenarios):
    """Runs the scenarios a file has, or those named on the command line."""
    for scenario in scenarios:
        if len(sys.argv) < 2 or scenario.__name__ in sys.argv[1:]:
            print(scenario.__name__, flush=True)
            scenario()

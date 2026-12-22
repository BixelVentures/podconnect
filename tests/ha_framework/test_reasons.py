"""Why a command failed reaches the panel: a fixed code, and whether nothing happened or nobody knows."""

import asyncio
import json
import pathlib
import unittest
from unittest.mock import patch

import test_room_start as starts
from aiohttp import web
from homeassistant.exceptions import HomeAssistantError

from custom_components.podconnect.api import SpotifyApi
from custom_components.podconnect.reasons import CODES

SONG = starts.SONG


class ReasonTests(unittest.IsolatedAsyncioTestCase):
    for _name in ("engine_identity", "_cleanup", "_task", "_writes", "entity_id", "call", "controls", "hold", "plays",
                  "start", "moves"):
        locals()[_name] = getattr(starts.RoomStartTests, _name)
    del _name

    async def asyncSetUp(self):
        self.switch_reply = None
        self.devices_status = 200
        await starts.RoomStartTests.asyncSetUp(self)

    async def _backend(self, request):
        if request.path == "/api/room-switch" and request.method == "POST" and self.switch_reply:
            status, body = self.switch_reply
            return web.json_response(body, status=status) if body else web.Response(status=status)
        if request.path == "/spotify/me/player/devices" and self.devices_status != 200:
            return web.Response(status=self.devices_status, headers={"Retry-After": "120"})
        return await starts.RoomStartTests._backend(self, request)

    async def failure(self, awaitable):
        with self.assertRaises(HomeAssistantError) as caught:
            await awaitable
        err = caught.exception
        self.assertEqual(err.translation_domain, "podconnect")
        return str(err), err.translation_key, err.translation_placeholders

    async def test_spotifys_pause_says_until_when(self):
        self.data.api._note_rate_limited("8395")
        message, code, details = await self.failure(self.start(SONG))
        self.assertEqual((message, code), ("room-beta: start failed", "spotify_paused"))
        self.assertEqual(details["outcome"], "nothing_happened")
        self.assertRegex(details["until"], r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\+00:00$")
        self.assertEqual(self.moves(), [])  # nothing happened: the speaker stays in the room it plays in

    async def test_a_refused_start_names_the_cause(self):
        for reply, code in (
            ((409, {"ok": False, "error": "other_room_busy"}), "other_room_busy"),
            ((502, {"ok": False, "error": "speaker_unavailable"}), "speaker_unreachable"),
            ((409, None), "speaker_not_ready"),  # an older Speakers sends no reason
        ):
            with self.subTest(code=code):
                self.switch_reply = reply
                message, got, details = await self.failure(self.start(SONG))
                self.assertEqual((message, got, details),
                                 ("room-beta: start failed", code, {"outcome": "nothing_happened"}))
        self.assertEqual(self.plays(), [])

    async def test_spotifys_own_answers(self):
        for status, code, outcome in ((404, "speaker_not_on_spotify", "nothing_happened"),
                                      (403, "spotify_refused", "nothing_happened"),
                                      (503, "no_answer", "unknown")):
            with self.subTest(status=status):
                self.play_status = status
                _, got, details = await self.failure(self.start(SONG))
                self.assertEqual((got, details), (code, {"outcome": outcome}))

    async def test_a_silent_spotify_is_unknown(self):
        self.hold("/spotify/me/player/play")
        with patch.object(SpotifyApi, "ANSWER_BUDGET_S", 0.3):
            _, code, details = await self.failure(asyncio.wait_for(self.start(SONG), 3))
        self.assertEqual((code, details), ("no_answer", {"outcome": "unknown"}))

    async def test_a_room_command_keeps_its_message_and_gets_a_code(self):
        self.assertEqual(await self.failure(self.call("media_pause", "room-beta")),
                         ("room-beta: pause failed", "room_not_playing", {"outcome": "nothing_happened"}))
        self.data.speakers._base = "http://127.0.0.1:9"  # Speakers is not running
        self.assertEqual(await self.failure(self.call("media_next_track", "room-alpha")),
                         ("room-alpha: next failed", "speaker_unreachable", {"outcome": "nothing_happened"}))

    async def move(self):
        return await self.hass.services.async_call(
            "podconnect", "move_playback",
            {"config_entry_id": "account-alpha", "kind": "configured_alias", "target_id": "room-beta"},
            blocking=True, return_response=True)

    async def test_a_move_that_sent_nothing_says_so(self):
        self.devices_status = 429
        message, code, details = await self.failure(self.move())
        self.assertEqual((message, code, details["outcome"]),
                         ("Source selection unavailable", "spotify_paused", "nothing_happened"))

    async def test_a_refused_room_choice_leaves_the_music_where_it_was(self):
        self.engine_identity = "engine-idle"  # the account's music is on another device, not on our engine
        self.switch_reply = 409, {"ok": False, "error": "other_room_busy"}
        self.assertEqual((await self.failure(self.move()))[1:], ("other_room_busy", {"outcome": "nothing_happened"}))
        self.switch_reply = 500, None
        self.assertEqual((await self.failure(self.move()))[2], {"outcome": "unknown"})

    def test_every_code_has_words(self):
        folder = pathlib.Path(__file__).parents[2] / "custom_components/podconnect"
        for name in ("strings.json", "translations/en.json", "translations/da.json"):
            known = json.loads((folder / name).read_text())["exceptions"]
            self.assertLessEqual(CODES.keys(), known.keys(), name)


if __name__ == "__main__":
    unittest.main()

"""A start on its way to the speaker: the newest press decides, and an unwanted song is never sent."""

import asyncio
import unittest
from types import MappingProxyType
from unittest.mock import patch

import test_room_player as rooms
from aiohttp import web
from homeassistant.exceptions import HomeAssistantError

from custom_components.podconnect.api import SpotifyApi

OLD, SONG, OTHER = ("spotify:track:" + letter * 22 for letter in "ABC")
TELL = {"tell_withdrawn": True}


class RoomStartTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = rooms.RoomPlayerFrameworkTests.engine_identity
    _cleanup = rooms.RoomPlayerFrameworkTests._cleanup
    _task = rooms.RoomPlayerFrameworkTests._task
    _writes = rooms.RoomPlayerFrameworkTests._writes
    entity_id = rooms.RoomPlayerFrameworkTests.entity_id
    call = rooms.RoomPlayerFrameworkTests.call
    controls = rooms.RoomPlayerFrameworkTests.controls

    async def asyncSetUp(self):
        self.play_status = 204
        self.hung_read = None
        self.arrivals = []
        self.held = {}  # request path -> event it waits for
        self.reached = {}  # request path -> set when a held request arrived
        await rooms.RoomPlayerFrameworkTests.asyncSetUp(self)
        self.data = self.entries[0].runtime_data

    def hold(self, path):
        self.held[path], self.reached[path] = asyncio.Event(), asyncio.Event()
        self.holds.append(self.held[path])
        return self.reached[path], self.held[path]

    async def _backend(self, request):
        self.arrivals.append(request.path)
        if request.method != "GET" and request.path in self.held:
            self.reached[request.path].set()
            await self.held[request.path].wait()
        if request.path == "/spotify/me/player" and request.method == "GET" and self.hung_read:
            reached, release = self.hung_read
            reached.set()
            await release.wait()
        if request.path == "/api/room-control":
            body = await request.json()
            playing = self.room_rows[body["room_id"]].get("playing") is True
            self.control_status = 409 if body["action"] == "pause" and not playing else 200
            if body["action"] == "pause" and playing:
                self.room_rows[body["room_id"]].update(state="paused", playing=False)
        reply = await rooms.RoomPlayerFrameworkTests._backend(self, request)
        if request.path == "/spotify/me/player/play" and self.play_status != 204:
            return web.Response(status=self.play_status)
        return reply

    def plays(self):
        return [
            (body.get("uris") or [body.get("context_uri")])[0]
            for method, path, body, _ in self.calls
            if path == "/spotify/me/player/play"
        ]

    def moves(self):
        return [body["room_id"] for method, path, body, _ in self.calls
                if path == "/api/room-switch" and method == "POST"]

    def start(self, uri, room="room-beta", **more):
        return asyncio.create_task(
            self.call("play_media", room, media_content_type="music", media_content_id=uri, **more)
        )

    async def begin(self, uri, room="room-beta", *, until="/api/room-switch", **more):
        """A start that has come as far as ``until``; returns it and what lets it go on."""
        reached, release = self.hold(until)
        task = self.start(uri, room, **more)
        await asyncio.wait_for(reached.wait(), 3)
        return task, release

    def sounds(self, room, uri):
        self.room_rows[room].update(state="playing", source="spotify", playing=True, track={"uri": uri})

    async def test_pause_during_a_start_means_the_song_never_begins(self):
        start, release = await self.begin(SONG)
        await self.call("media_pause", "room-beta")
        release.set()
        await start
        self.assertEqual(self.plays(), [])

    async def test_the_newest_song_is_the_only_one_sent(self):
        first, release = await self.begin(SONG)
        second = self.start(OTHER)
        await asyncio.sleep(0.05)
        release.set()
        await asyncio.gather(first, second)
        self.assertEqual(self.plays(), [OTHER])

    async def test_a_newer_start_in_another_room_replaces_the_first(self):
        first, release = await self.begin(SONG)
        second = self.start(OTHER, "room-alpha")
        await asyncio.sleep(0.05)
        release.set()
        await asyncio.gather(first, second)
        self.assertEqual(self.plays(), [OTHER])
        self.assertEqual(self.moves()[-1], "room-alpha")

    async def told(self, start):
        """What a caller who asked to be told hears about a start that somebody took back."""
        with self.assertRaises(HomeAssistantError) as caught:
            await start
        self.assertEqual(caught.exception.translation_domain, "podconnect")
        return caught.exception.translation_key, caught.exception.translation_placeholders["outcome"]

    async def test_who_asks_is_told_that_the_start_was_taken_back(self):
        """Chad said that the song had started, though somebody had pressed pause or chosen another."""
        for newer in ("pause", "song", "another room"):
            for until, outcome in (("/api/room-switch", "nothing_happened"), ("/spotify/me/player/play", "unknown")):
                with self.subTest(newer=newer, until=until):
                    self.calls.clear()
                    self.held.clear()
                    start, release = await self.begin(SONG, until=until, extra=TELL)
                    if newer == "pause":
                        await self.call("media_pause", "room-beta")
                        other = None
                    else:
                        other = self.start(OTHER, "room-beta" if newer == "song" else "room-alpha")
                        await asyncio.sleep(0.05)
                    release.set()
                    self.assertEqual(await self.told(start), ("superseded", outcome))
                    if other is not None:
                        await other
                    self.assertEqual(self.plays(), ([SONG] if outcome == "unknown" else [])
                                     + ([OTHER] if other is not None else []))

    async def test_who_asks_is_not_told_about_a_start_that_stood(self):
        await self.start(SONG, extra=TELL)
        self.assertEqual(self.plays(), [SONG])

    async def test_two_who_chose_the_same_song_each_hear_what_they_asked_for(self):
        wall, release = await self.begin(SONG)
        chad = self.start(SONG, extra=TELL)
        await asyncio.sleep(0.05)
        await self.call("media_pause", "room-beta")
        release.set()
        await wall  # the person did it themselves: no error
        self.assertEqual(await self.told(chad), ("superseded", "nothing_happened"))

    async def test_a_double_tap_is_one_start(self):
        first, release = await self.begin(SONG, until="/spotify/me/player/play")
        second = self.start(SONG)
        await asyncio.sleep(0.05)
        release.set()
        await asyncio.gather(first, second)
        self.assertEqual(self.plays(), [SONG])

    async def test_a_refused_press_leaves_a_start_alone(self):
        """Dad's song is on its way; a child presses where music may not start, or on something that is nothing."""
        entry = self.entries[0]
        rules = {"rooms": {"room-alpha": {"actions": ["pause"], "max_volume": 40}}, "other_account_guard": True,
                 "unlisted_rooms": "allow"}
        object.__setattr__(entry, "options", MappingProxyType({**entry.options, "speaker_rules": rules}))
        for room, content in (("room-alpha", OTHER), ("room-alpha", "a song to search for"), ("room-beta", "spotify:")):
            with self.subTest(room=room, content=content):
                self.calls.clear()
                self.held.clear()
                start, release = await self.begin(SONG)
                with self.assertRaises(HomeAssistantError):
                    await self.start(content, room)
                release.set()
                await start
                self.assertEqual(self.plays(), [SONG])

    async def test_volume_and_another_rooms_pause_leave_a_start_alone(self):
        start, release = await self.begin(SONG)
        await self.call("volume_set", "room-beta", volume_level=0.2)
        await self.call("media_pause", "room-alpha")
        release.set()
        await start
        self.assertEqual(self.plays(), [SONG])

    async def test_pause_after_the_song_was_sent_still_stops_it(self):
        self.room_rows["room-beta"].update(state="playing", source="spotify", playing=True, track={"uri": OLD})
        await self.data.rooms.async_refresh()
        start, release = await self.begin(SONG, until="/spotify/me/player/play")
        await self.call("media_pause", "room-beta")  # pauses the old song
        release.set()
        await start
        self.sounds("room-beta", SONG)  # Spotify had already told the speaker to begin
        await self.data.rooms.async_refresh()
        await self.hass.async_block_till_done()
        async with asyncio.timeout(3):
            while len(self.controls()) < 2:
                await asyncio.sleep(0.02)
        self.assertEqual(self.controls(), [{"room_id": "room-beta", "action": "pause"}] * 2)
        # The wish is met once: music begun again later is somebody's new wish.
        self.sounds("room-beta", SONG)
        await self.data.rooms.async_refresh()
        await asyncio.sleep(0.1)
        self.assertEqual(len(self.controls()), 2)

    async def test_a_pause_that_hit_the_song_is_not_repeated(self):
        """The song already sounded when the pause came, though Home Assistant had not heard it yet."""
        start, release = await self.begin(SONG, until="/spotify/me/player/play")
        self.sounds("room-beta", SONG)
        await self.call("media_pause", "room-beta")
        release.set()
        await start
        self.sounds("room-beta", SONG)  # somebody presses play on the phone
        await self.data.rooms.async_refresh()
        await asyncio.sleep(0.2)
        self.assertEqual(self.controls(), [{"room_id": "room-beta", "action": "pause"}])

    async def test_play_after_pause_is_the_newest_press(self):
        start, release = await self.begin(SONG, until="/spotify/me/player/play")
        await self.call("media_pause", "room-beta")
        release.set()
        await start
        await self.call("media_play", "room-beta")
        self.sounds("room-beta", SONG)
        await self.data.rooms.async_refresh()
        await asyncio.sleep(0.1)
        self.assertEqual([c["action"] for c in self.controls()], ["pause", "resume"])

    async def test_any_acceptance_from_spotify_is_a_start(self):
        for status in (200, 202):
            with self.subTest(status=status):
                self.play_status = status
                await self.start(SONG)

    async def test_a_song_from_a_playlist_continues_the_list(self):
        playlist = "spotify:playlist:" + "L" * 22
        await self.call("play_media", "room-beta", media_content_type="music", media_content_id=SONG,
                        extra={"context_uri": playlist})
        bodies = [body for method, path, body, _ in self.calls if path == "/spotify/me/player/play"]
        self.assertEqual(bodies, [{"query": {"device_id": self.engine_identity}, "context_uri": playlist,
                                   "offset": {"uri": SONG}}])

    async def test_a_song_never_starts_from_something_that_is_not_a_list(self):
        for context in ("spotify:artist:" + "L" * 22, "https://open.spotify.com/x", 7):
            with self.subTest(context=context), self.assertRaises(HomeAssistantError):
                await self.call("play_media", "room-beta", media_content_type="music", media_content_id=SONG,
                                extra={"context_uri": context})
        self.assertEqual((self.plays(), self.moves()), ([], []))

    async def test_a_start_on_its_way_is_not_sent_after_a_restart_of_podconnect(self):
        start, release = await self.begin(SONG)
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        reload = asyncio.create_task(self.hass.config_entries.async_reload(entry.entry_id))
        await asyncio.sleep(0.2)
        release.set()
        await asyncio.gather(start, reload, return_exceptions=True)
        self.assertEqual(self.plays(), [])

    async def test_a_start_without_an_answer_is_unknown_and_never_sent_again(self):
        self.hold("/spotify/me/player/play")
        with patch.object(SpotifyApi, "ANSWER_BUDGET_S", 0.3):
            with self.assertLogs("custom_components.podconnect.room_player", "WARNING") as logs:
                with self.assertRaisesRegex(HomeAssistantError, "outcome unknown"):
                    await asyncio.wait_for(self.start(SONG), 3)
        self.assertIn("event=unconfirmed", logs.output[0])
        self.held["/spotify/me/player/play"].set()
        await asyncio.sleep(0.1)
        self.assertEqual(self.arrivals.count("/spotify/me/player/play"), 1)

    async def test_a_hung_login_never_sent_the_song(self):
        async def hang():
            await asyncio.Event().wait()

        with (
            patch.object(SpotifyApi, "ANSWER_BUDGET_S", 0.3),
            patch.object(self.data.session, "async_ensure_token_valid", hang),
        ):
            with self.assertRaisesRegex(HomeAssistantError, "start failed"):
                await asyncio.wait_for(self.start(SONG), 3)
        self.assertEqual(self.plays(), [])

    async def test_one_hung_read_does_not_hold_the_next(self):
        reached, release = asyncio.Event(), asyncio.Event()
        self.holds.append(release)
        self.hung_read = (reached, release)
        with patch.object(SpotifyApi, "ANSWER_BUDGET_S", 0.3):
            first = asyncio.create_task(self.data.api.playback_state())
            await asyncio.wait_for(reached.wait(), 3)
            with self.assertRaises(TimeoutError):
                await asyncio.wait_for(first, 2)
            self.hung_read = None
            self.assertIsNotNone(await asyncio.wait_for(self.data.api.playback_state(), 2))


if __name__ == "__main__":
    unittest.main()

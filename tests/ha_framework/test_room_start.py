"""A start on its way to the speaker: the newest press decides, and an unwanted song is never sent."""

import asyncio
import unittest

import test_room_player as rooms
from aiohttp import web

OLD, SONG, OTHER = ("spotify:track:" + letter * 22 for letter in "ABC")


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
        self.held = {}  # request path -> event it waits for
        self.reached = {}  # request path -> set when a held request arrived
        await rooms.RoomPlayerFrameworkTests.asyncSetUp(self)
        self.data = self.entries[0].runtime_data

    def hold(self, path):
        self.held[path], self.reached[path] = asyncio.Event(), asyncio.Event()
        self.holds.append(self.held[path])
        return self.reached[path], self.held[path]

    async def _backend(self, request):
        if request.method != "GET" and request.path in self.held:
            self.reached[request.path].set()
            await self.held[request.path].wait()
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

    def start(self, uri, room="room-beta"):
        return asyncio.create_task(
            self.call("play_media", room, media_content_type="music", media_content_id=uri)
        )

    async def begin(self, uri, room="room-beta", *, until="/api/room-switch"):
        """A start that has come as far as ``until``; returns it and what lets it go on."""
        reached, release = self.hold(until)
        task = self.start(uri, room)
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

    async def test_a_double_tap_is_one_start(self):
        first, release = await self.begin(SONG, until="/spotify/me/player/play")
        second = self.start(SONG)
        await asyncio.sleep(0.05)
        release.set()
        await asyncio.gather(first, second)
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


if __name__ == "__main__":
    unittest.main()

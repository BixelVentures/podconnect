"""Room entities follow Speakers' room events: no timer while Speakers sends them."""

import asyncio
import unittest
from unittest.mock import patch

import test_room_player as rooms_fixture
from aiohttp import web


class RoomEventsFrameworkTests(unittest.IsolatedAsyncioTestCase):
    enable_polling = True  # automatic updates on (the entry's own setting); events need no timer
    engine_identity = rooms_fixture.RoomPlayerFrameworkTests.engine_identity
    _cleanup = rooms_fixture.RoomPlayerFrameworkTests._cleanup
    _task = rooms_fixture.RoomPlayerFrameworkTests._task
    _writes = rooms_fixture.RoomPlayerFrameworkTests._writes
    entity_id = rooms_fixture.RoomPlayerFrameworkTests.entity_id

    async def asyncSetUp(self):
        self.revision = 1
        self.changed = asyncio.Event()
        self.room_reads = []  # "plain" or "wait", one per /api/rooms request
        self.fail_waits = False
        await rooms_fixture.RoomPlayerFrameworkTests.asyncSetUp(self)

    def _rows_response(self):
        rows = [
            {"id": room_id, "homepod_id": "saved-output-" + room_id[5:], **row}
            for room_id, row in self.room_rows.items()
        ]
        return web.json_response(
            {"rooms": rows}, headers={"X-Podconnect-Rooms-Revision": f"{self.revision:032x}"}
        )

    async def _backend(self, request):
        if request.path == "/api/rooms" and request.method == "GET":
            since = request.headers.get("X-Podconnect-Rooms-Revision")
            self.room_reads.append("plain" if since is None else "wait")
            if since is not None:
                if self.fail_waits:
                    return web.Response(status=503)
                if since == f"{self.revision:032x}":
                    self.changed.clear()
                    try:
                        async with asyncio.timeout(0.5):  # Speakers waits ~20 s; shortened here
                            await self.changed.wait()
                    except TimeoutError:
                        return web.Response(status=204)
            return self._rows_response()
        return await rooms_fixture.RoomPlayerFrameworkTests._backend(self, request)

    def event(self, room_id, **row):
        """A room changes at Speakers (an engine or OwnTone event)."""
        self.room_rows[room_id].update(row)
        self.revision += 1
        self.changed.set()

    async def _state_becomes(self, room_id, want):
        async with asyncio.timeout(2):
            while self.hass.states.get(self.entity_id(room_id)).state != want:
                await asyncio.sleep(0.02)

    async def test_a_room_change_reaches_the_entity_on_its_event_without_polling(self):
        status = self.hass.config_entries.async_get_entry("account-alpha").runtime_data.rooms
        self.assertIsNone(status.update_interval)  # no timer
        plain = self.room_reads.count("plain")
        # Quiet: one waiting read at a time, each ending empty, nothing else.
        await asyncio.sleep(1.2)
        self.assertEqual(self.room_reads.count("plain"), plain)
        self.assertLessEqual(self.room_reads.count("wait"), 4)
        # The Spotify app pauses: the entity follows at once.
        loop = asyncio.get_running_loop()
        started = loop.time()
        self.event("room-alpha", state="paused", playing=False)
        await self._state_becomes("room-alpha", "paused")
        self.assertLess(loop.time() - started, 0.5)
        self.assertEqual(self.room_reads.count("plain"), plain)

    async def test_a_command_still_reads_its_effect_at_once(self):
        # The command's own read (podconnect_revision) is unchanged: it does not wait for an event.
        self.room_rows["room-alpha"]["state"] = "paused"
        await self.hass.services.async_call(
            "media_player", "media_pause", {"entity_id": self.entity_id("room-alpha")}, blocking=True
        )
        self.assertEqual(self.hass.states.get(self.entity_id("room-alpha")).state, "paused")

    async def test_late_event_cannot_restore_previous_room_or_volume_after_command(self):
        status = self.hass.config_entries.async_get_entry("account-alpha").runtime_data.rooms
        started, held, release = asyncio.Event(), asyncio.Event(), asyncio.Event()
        read = status.speakers.rooms_read

        async def delay_one_event(since=None, **kwargs):
            if since is None or held.is_set():
                return await read(since, **kwargs)
            started.set()
            response = await read(since, **kwargs)
            if response is not None:
                held.set()
                await release.wait()
            return response

        self.enterContext(patch.object(status.speakers, "rooms_read", delay_one_event))
        await asyncio.wait_for(started.wait(), 3)
        self.event("room-alpha", volume=47)
        await asyncio.wait_for(held.wait(), 2)
        try:
            self.event("room-alpha", state="idle", playing=False, source="")
            self.event("room-beta", state="playing", playing=True, source="spotify", volume=31)
            await self.hass.services.async_call(
                "media_player",
                "volume_set",
                {"entity_id": self.entity_id("room-beta"), "volume_level": 0.31},
                blocking=True,
            )
            revision = status.revision_of("room-beta")
            observed = []

            def observe():
                observed.append((
                    status.data["room-alpha"]["state"],
                    status.data["room-beta"]["volume"],
                    status.revision_of("room-beta"),
                ))

            self.addCleanup(status.async_add_listener(observe))
            observe()
        finally:
            release.set()
        # A later real event must still reach the player, with no transient rollback.
        self.event("room-beta", state="paused", playing=False)
        await self._state_becomes("room-beta", "paused")
        self.assertEqual(set(observed), {("idle", 31, revision)})

    async def test_speakers_not_answering_falls_back_to_the_timer_until_it_sends_events_again(self):
        status = self.hass.config_entries.async_get_entry("account-alpha").runtime_data.rooms
        self.fail_waits = True
        self.changed.set()  # end the current wait
        async with asyncio.timeout(3):
            while status.update_interval != rooms_fixture.ROOM_POLL:
                await asyncio.sleep(0.02)
        self.assertIsNotNone(status._unsub_refresh)  # the timed read is planned
        self.fail_waits = False
        # The timed read (ROOM_POLL; run here at once) finds the revision again and goes back to events.
        await status.async_refresh()
        self.assertIsNone(status.update_interval)
        self.event("room-beta", state="playing", source="radio", playing=True)
        await self._state_becomes("room-beta", "playing")


if __name__ == "__main__":
    unittest.main()

"""The newest press decides what plays, whichever way it came in: a start, a row of the queue, next or previous."""

import asyncio
from unittest.mock import patch

import test_room_queue
from aiohttp import web
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry

SONG = "spotify:track:" + "B" * 22


class WishOrderTests(test_room_queue.RoomQueueFrameworkTests):
    async def asyncSetUp(self):
        self.plays, self.starts, self.controlled = [], [], []
        self.reached, self.hold_switch = asyncio.Event(), None
        self.at_aliases, self.hold_aliases, self.refuse = asyncio.Event(), None, None
        await super().asyncSetUp()

    async def _backend(self, request):
        if request.path == "/api/room-switch" and request.method == "POST":
            self.starts.append(request.headers.get("X-Podconnect-Start"))
            if self.hold_switch:
                self.reached.set()
                await self.hold_switch.wait()
        if request.path == "/api/room-switch" and request.method == "GET" and self.hold_aliases:
            self.at_aliases.set()
            await self.hold_aliases.wait()
        if request.path == "/api/room-queue/commit" and self.refuse:
            self.queue_posts.append((request.path, None))
            return web.Response(status=409, text=self.refuse + "\n")
        if request.path == "/api/room-control":
            self.controlled.append((await request.json())["action"])
            return web.json_response({"ok": True, "source": "spotify"})
        if request.path == "/spotify/me/player/play":
            self.plays.append(await request.json())
            return web.Response(status=204)
        return await super()._backend(request)

    def entity(self):
        return entity_registry.async_get(self.hass).async_get_entity_id(
            "media_player", "podconnect", "account-alpha_room_room-alpha"
        )

    async def press(self, service, **data):
        await self.hass.services.async_call("media_player", service, {"entity_id": self.entity(), **data}, blocking=True)

    async def start_on_its_way(self, **extra):
        """A chosen song that waits for the speaker: nothing is sent to Spotify yet."""
        self.hold_switch = asyncio.Event()
        self.holds.append(self.hold_switch)
        start = self._task(self.press("play_media", media_content_type="music", media_content_id=SONG, **extra))
        await asyncio.wait_for(self.reached.wait(), 5)
        return start

    async def jump(self, body, prepared):
        return await self.queue_call("control_room_queue", {**body, "prepare_id": prepared["prepare_id"]})

    async def test_order_a_jump_takes_back_an_older_start(self):
        start = await self.start_on_its_way(extra={"tell_withdrawn": True})
        self.assertEqual((await self.jump(*await self.stage()))["outcome"], "accepted")
        self.hold_switch.set()
        with self.assertRaises(HomeAssistantError) as told:
            await start
        self.assertEqual((told.exception.translation_key, self.plays), ("superseded", []))

    async def test_order_an_older_start_that_reaches_speakers_late_does_not_cost_the_row(self):
        # Speakers sees the older start arrive after the row was prepared, and refuses the row as overtaken. Only here
        # is it known which was pressed last: the row was not sent, may be made again, and the start stays taken back.
        self.hold_aliases, self.hold_switch = asyncio.Event(), asyncio.Event()
        self.holds += [self.hold_aliases, self.hold_switch]
        start = self._task(self.press("play_media", media_content_type="music", media_content_id=SONG))
        await asyncio.wait_for(self.at_aliases.wait(), 5)
        chosen = await self.stage()
        self.hold_aliases.set()
        await asyncio.wait_for(self.reached.wait(), 5)
        self.refuse = "superseded"
        late = await self.jump(*chosen)
        self.assertEqual((late["outcome"], late["error_kind"]), ("rejected", "room_queue_not_sent"))
        self.hold_switch.set()
        await start
        self.assertEqual(self.plays, [])

    async def test_order_a_row_does_not_take_back_a_start_whose_login_was_sent(self):
        # That login ends the music the row is of. The song it was made for is what there is to hear.
        start = await self.start_on_its_way()
        chosen = await self.stage()
        self.assertTrue(self.entries[0].runtime_data.start.admit_login())
        late = await self.jump(*chosen)
        self.assertEqual((late["outcome"], late["error_kind"]), ("rejected", "room_queue_not_sent"))
        self.assertFalse([path for path, _ in self.queue_posts if path.endswith("commit")])
        self.hold_switch.set()
        await start
        self.assertEqual(len(self.plays), 1)

    async def test_order_a_newer_start_wins_over_a_row_chosen_before_it(self):
        chosen = await self.stage()
        start = await self.start_on_its_way()
        late = await self.jump(*chosen)
        self.assertEqual((late["outcome"], late["error_kind"]), ("rejected", "room_queue_superseded"))
        self.assertFalse([path for path, _ in self.queue_posts if path.endswith("commit")])
        self.hold_switch.set()
        await start
        self.assertEqual((len(self.plays), self.starts), (1, ["1"]))

    async def test_order_adding_a_song_leaves_a_start_alone(self):
        self.queue_corrupt_state = lambda value: value["actions"].append("enqueue_track")
        await self.queue_read(queue_edit=True)
        request = self.enqueue_request()
        start = await self.start_on_its_way()
        self.queue_corrupt_ack = None
        await self.jump(request, await self.queue_call("prepare_room_queue", request))
        self.assertEqual(self.queue_posts[-1][0], "/api/room-queue/commit")
        self.hold_switch.set()
        await start
        self.assertEqual(len(self.plays), 1)

    async def test_order_next_takes_back_an_older_start_only_where_music_plays(self):
        rooms = self.entries[0].runtime_data.rooms
        for service in ("media_next_track", "media_previous_track"):
            for state, sent in (("playing", 0), ("paused", 0), ("idle", 1)):
                with self.subTest(service=service, state=state):
                    self.plays.clear(), self.reached.clear()
                    start = await self.start_on_its_way()
                    row = rooms.data["room-alpha"]
                    playing = {**row, "state": state, "source": None if state == "idle" else "spotify"}
                    with patch.object(rooms, "data", {**rooms.data, "room-alpha": playing}):
                        await self.press(service)
                    self.hold_switch.set()
                    await start
                    self.assertEqual(len(self.plays), sent)


def load_tests(loader, tests, pattern):
    import unittest

    return unittest.TestSuite(WishOrderTests(n) for n in loader.getTestCaseNames(WishOrderTests) if n.startswith("test_order_"))

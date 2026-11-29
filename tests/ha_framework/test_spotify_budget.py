"""The account's Spotify Web API budget, and the room's queue without the Web API.

Green 29 Nov 08:53: Spotify answered 429 with Retry-After 8395 s while the family listened in
Køkkenalrum. The Kø page showed »Køen kunne ikke hentes« (the queue read waited on the account's
Web API observation) and an HA restart at 09:12 called Spotify again (7229 s more).
Spotify and Speakers are inert loopback HTTP; time is the API's own (patched) clock.
"""

import asyncio
import importlib
from collections import Counter
from unittest.mock import patch

from aiohttp import web
from homeassistant.config_entries import ConfigEntryState
from test_room_queue import RoomQueueFrameworkTests

spotify_api = importlib.import_module("custom_components.podconnect.api")

TEN_MINUTES = 600


class SpotifyBudgetTests(RoomQueueFrameworkTests):
    # The real budget, not the fixtures' lifted one.
    spotify_budget_capacity = None

    async def asyncSetUp(self):
        self.now = 1000.0
        self.spotify_paths = []
        self.spotify_429 = None  # Retry-After text while Spotify refuses.
        test = self
        for name, value in (
            ("_clock", lambda self: test.now),
            ("_wall", lambda self: 1_800_000_000.0 + test.now),
            ("_jitter", lambda self: 0.0),
        ):
            patcher = patch.object(spotify_api.SpotifyApi, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.track = "spotify:track:" + "A" * 22
        self.rooms_override = None
        await super().asyncSetUp()
        self.playing = True
        self.spotify_paths.clear()

    async def _backend(self, request):
        if request.path.startswith("/spotify/"):
            self.spotify_paths.append(request.path)
            if self.spotify_429 is not None:
                return web.Response(
                    status=429, text="slow down", headers={"Retry-After": self.spotify_429}
                )
            if request.path == "/spotify/search":
                return web.json_response({"tracks": {"items": [], "total": 0}})
        if request.path == "/api/rooms" and self.rooms_override is not None:
            return web.json_response(self.rooms_override)
        if request.path == "/api/rooms":
            return web.json_response(
                {
                    "rooms": [
                        {
                            "id": "room-alpha",
                            "name": "Alpha",
                            "homepod_id": "123",
                            "source": "spotify",
                            "state": "playing",
                            "track": {"uri": self.track, "position_ms": 1000},
                        },
                        {"id": "room-beta", "name": "Beta", "homepod_id": "456"},
                    ]
                }
            )
        return await super()._backend(request)

    @property
    def data(self):
        return self.entries[0].runtime_data

    async def settle(self):
        for _ in range(3):
            await asyncio.sleep(0)
        await self.hass.async_block_till_done()

    async def panel_reads_queue(self):
        """What PodVoice's music_queue does on every panel read (custom_components/podvoice/music_bridge.py)."""
        await self.queue_call(
            "get_playback_snapshot",
            {"config_entry_id": "account-alpha", "include_output": True},
        )
        await self.queue_call("get_room_queue_binding", {"config_entry_id": "account-alpha"})
        return await self.queue_read(autoplay_preview=True)

    async def simulate(self, seconds, *, own_engine):
        """A room playing with the panel open on Kø; HA's schedules driven by the API clock."""
        coordinator, rooms = self.data.coordinator, self.data.rooms
        coordinator._FOLLOWUP_DELAYS_S = (0.001, 0.002)
        if own_engine:
            # Music on PodConnect's own engine: Speakers' playback revisions follow it.
            coordinator._native_watch_scope = ("account-alpha", "f" * 40)
            coordinator._native_live = True
            watch = patch.object(coordinator, "_sync_native_watch", lambda: None)
            watch.start()
            self.addCleanup(watch.stop)
        start, next_poll = self.now, self.now
        for second in range(seconds):
            self.now = start + second
            if self.now >= next_poll:
                await coordinator.async_refresh()
                next_poll = self.now + coordinator.update_interval.total_seconds()
            if second % 180 == 0:
                self.track = "spotify:track:" + chr(ord("A") + second // 180) * 22
                if own_engine:
                    await coordinator.async_refresh()  # The engine's playback revision
            if second % 2 == 0:
                await rooms.async_refresh()  # Speakers' 2 s room read (a track change asks the account)
                await self.panel_reads_queue()  # The panel's queue re-read
            due = coordinator._account_read_due
            if coordinator._account_read_unsub is not None and due is not None and self.now >= due:
                coordinator._fire_account_read()
            if second % 120 == 60:
                await coordinator.async_refresh_after_command()  # A tap in the room
                await asyncio.sleep(0.01)  # Its two follow-up reads
            if second % 150 == 30:
                await self.queue_call(
                    "search_tracks", {"config_entry_id": "account-alpha", "query": "jazz"}
                )
            await self.settle()
        # The measured figures for the PR text.
        paths = dict(Counter(self.spotify_paths))
        print(f"BUDGET_SIM own_engine={own_engine} calls={len(self.spotify_paths)} {paths}")

    async def test_ten_minutes_playing_with_the_queue_open_stays_within_budget(self):
        await self.simulate(TEN_MINUTES, own_engine=True)
        calls = len(self.spotify_paths)
        budget = spotify_api.SpotifyBudget
        allowed = budget.RATE_PER_S * TEN_MINUTES + budget.CAPACITY
        self.assertLessEqual(calls, allowed)
        # The real figure (PR text): about 9 a minute, from about 45 before.
        self.assertLessEqual(calls / 10, 13, self.spotify_paths)
        self.assertEqual(self.data.api.budget.refused[spotify_api.USER], 0)
        devices = self.spotify_paths.count("/spotify/me/player/devices")
        self.assertLessEqual(devices, 10 + 5)  # Once a minute, and after each tap.

    async def test_ten_minutes_playing_on_another_device_stays_within_budget(self):
        await self.simulate(TEN_MINUTES, own_engine=False)
        calls = len(self.spotify_paths)
        budget = spotify_api.SpotifyBudget
        self.assertLessEqual(calls, budget.RATE_PER_S * TEN_MINUTES + budget.CAPACITY)
        self.assertLessEqual(calls / 10, 20, self.spotify_paths)

    async def test_background_reads_leave_the_users_reserve(self):
        api = self.data.api
        budget = api.budget
        coordinator = self.data.coordinator
        before = coordinator.poll_sequence
        # A burst of background reads (no time passes): they stop at the reserve.
        for _ in range(40):
            coordinator._devices_wanted = True
            await coordinator.async_refresh()
        self.assertGreater(coordinator.budget_deferred_polls, 0)
        self.assertLess(coordinator.poll_sequence - before, 40)
        self.assertTrue(coordinator.last_update_success)  # The last data stays.
        self.assertGreaterEqual(budget._refill(), budget.USER_RESERVE - 1)
        # A tap (search) still gets through.
        sent = len(self.spotify_paths)
        await self.queue_call("search_tracks", {"config_entry_id": "account-alpha", "query": "x"})
        self.assertEqual(len(self.spotify_paths), sent + 1)
        # Time refills the bucket; polls resume.
        self.now += 60
        deferred = coordinator.budget_deferred_polls
        await coordinator.async_refresh()
        self.assertEqual(coordinator.budget_deferred_polls, deferred)

    async def test_identical_reads_in_flight_are_one_request(self):
        api = self.data.api
        self.spotify_paths.clear()
        first, second, third = await asyncio.gather(api.devices(), api.devices(), api.devices())
        self.assertEqual(self.spotify_paths, ["/spotify/me/player/devices"])
        self.assertEqual(first, second)
        self.assertEqual(api.coalesced_reads, 2)
        first.append("mutated")
        self.assertNotIn("mutated", third)  # Every caller has its own copy.

    async def test_many_room_changes_are_one_account_read(self):
        coordinator, rooms = self.data.coordinator, self.data.rooms
        self.now += 30  # The setup read is long past.
        reads = coordinator.poll_sequence
        for index in range(8):
            self.track = "spotify:track:" + chr(ord("C") + index) * 22
            await rooms.async_refresh()
            await self.settle()
        # The first change reads now; the rest wait for one read after the gap.
        self.assertEqual(coordinator.poll_sequence, reads + 1)
        self.assertIsNotNone(coordinator._account_read_unsub)
        self.now += 5
        coordinator._fire_account_read()
        await self.settle()
        self.assertEqual(coordinator.poll_sequence, reads + 2)
        self.assertIsNone(coordinator._account_read_unsub)

    async def test_queue_renders_and_plays_from_speakers_while_spotify_rate_limits(self):
        coordinator = self.data.coordinator
        self.spotify_429 = "8395"
        await coordinator.async_refresh()
        self.assertTrue(coordinator.rate_limited)
        self.spotify_paths.clear()
        snapshot = await self.queue_call(
            "get_playback_snapshot", {"config_entry_id": "account-alpha", "include_output": True}
        )
        self.assertEqual(snapshot["error_kind"], "rate_limited")
        # PodVoice finds the room's binding from Speakers alone...
        binding = await self.queue_call("get_room_queue_binding", {"config_entry_id": "account-alpha"})
        self.assertEqual(
            {k: binding[k] for k in ("ok", "target_id", "native_room_id", "homepod_id")},
            {"ok": True, "target_id": "spotify-one", "native_room_id": "room-alpha", "homepod_id": "123"},
        )
        # ...and the queue is Speakers' own, with its jump offered.
        value = await self.queue_read(autoplay_preview=True)
        self.assertTrue(value["ok"], value)
        self.assertEqual(value["observation"]["status"], "speakers_only")
        self.assertEqual([row["option_id"] for row in value["items"]], [f"{i:024x}" for i in range(2)])
        self.assertEqual(value["actions"], ["play_queue_occurrence"])
        # A tap on a row: prepared and committed with Speakers alone.
        body = self.queue_request() | {"expected_poll_sequence": value["poll_sequence"]}
        prepared = await self.queue_call("prepare_room_queue", body)
        self.assertTrue(prepared["ok"], prepared)
        result = await self.queue_call(
            "control_room_queue", body | {"prepare_id": prepared["prepare_id"]}
        )
        self.assertEqual(result["outcome"], "accepted", result)
        await self.settle()
        self.assertEqual(self.spotify_paths, [])  # Not one Web API call during the backoff.

    async def test_no_speakers_binding_when_spotify_does_not_play_in_a_room(self):
        self.rooms_override = {
            "rooms": [{"id": "room-alpha", "homepod_id": "123", "source": "spotify", "state": "idle"}]
        }
        await self.data.rooms.async_refresh()
        binding = await self.queue_call("get_room_queue_binding", {"config_entry_id": "account-alpha"})
        self.assertEqual(binding, {"ok": False, "error_kind": "not_playing"})

    async def test_retry_after_holds_across_a_restart(self):
        entry = self.entries[0]
        self.spotify_429 = "7200"
        await entry.runtime_data.coordinator.async_refresh()
        await self.hass.async_block_till_done()  # The deadline is written to HA's storage.
        self.assertTrue(await self.hass.config_entries.async_unload(entry.entry_id))
        self.spotify_429 = None
        self.spotify_paths.clear()
        self.now += 1800  # Half an hour later HA starts again: 5400 s are left.
        await self.hass.config_entries.async_setup(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertIs(entry.state, ConfigEntryState.LOADED)
        api = entry.runtime_data.api
        self.assertAlmostEqual(api.rate_limit_remaining(), 5400, delta=1)
        await entry.runtime_data.coordinator.async_refresh()
        self.assertEqual(self.spotify_paths, [])  # No call before Spotify's deadline.
        self.now += 5401
        await entry.runtime_data.coordinator.async_refresh()
        self.assertIn("/spotify/me/player", self.spotify_paths)
        self.assertEqual(api.rate_limit_remaining(), 0)


# Only this file's own tests run here (the queue fixture's tests run in test_room_queue).
for _name in dir(RoomQueueFrameworkTests):
    if _name.startswith("test_") and _name not in SpotifyBudgetTests.__dict__:
        setattr(SpotifyBudgetTests, _name, None)

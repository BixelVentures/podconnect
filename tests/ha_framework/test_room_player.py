"""Room entities: state is Speakers' room status; each control is one direct call."""

import hashlib
import unittest
import unittest.mock

import test_targets as fixture
from aiohttp import web
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import device_registry, entity_registry

from custom_components.podconnect.room_player import ROOM_POLL
from custom_components.podconnect.speakers import SpeakersClient, SpeakersError


class RoomPlayerFrameworkTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = "spotify-one"
    _cleanup = fixture.TargetFrameworkTests._cleanup
    _task = fixture.TargetFrameworkTests._task
    _writes = fixture.TargetFrameworkTests._writes

    async def asyncSetUp(self):
        self.room_rows = {
            "room-alpha": {
                "name": "Alpha",
                "state": "playing",
                "source": "spotify",
                "playing": True,
                "now_playing": "Artist — Song",
                "volume": 30,
                "track": {
                    "uri": "spotify:track:" + "A" * 22,
                    "title": "Song",
                    "artists": ["Artist", "Guest"],
                    "album": "Album",
                    "artwork_url": "https://i.scdn.co/image/x",
                    "position_ms": 61000,
                    "duration_ms": 200000,
                },
            },
            "room-beta": {
                "name": "Beta",
                "state": "idle",
                "source": "",
                "playing": False,
                "now_playing": "",
                "volume": 12,
            },
        }
        self.control_status = 200
        self.control_attempts = []
        self.control_error = "room_not_playing"
        self.switch_status = 200
        await fixture.TargetFrameworkTests.asyncSetUp(self)
        self.calls.clear()

    async def _backend(self, request):
        if request.path == "/api/rooms":
            self.calls.append((request.method, request.path, None, False))
            rows = [
                {"id": room_id, "homepod_id": "saved-output-" + room_id[5:], **row}
                for room_id, row in self.room_rows.items()
            ]
            return web.json_response({"rooms": rows})
        if request.path == "/api/room-control":
            self.control_attempts.append(request.headers.get("X-Podconnect-Attempt"))
            body = await request.json()
            self.calls.append((request.method, request.path, body, False))
            if self.control_status != 200:
                return web.json_response(
                    {"ok": False, "error": self.control_error}, status=self.control_status
                )
            return web.json_response({"ok": True, "source": "spotify"})
        if request.path == "/api/room-switch" and request.method == "POST" and self.switch_status != 200:
            # Speakers could not make the room's HomePod the only output: nothing may play.
            self.calls.append((request.method, request.path, await request.json(), False))
            return web.Response(status=self.switch_status)
        if request.method == "PUT" and request.path == "/spotify/me/player/play":
            body = await request.json()
            self.calls.append(
                (request.method, request.path, {"query": dict(request.query), **body}, True)
            )
            return web.Response(status=204)
        return await fixture.TargetFrameworkTests._backend(self, request)

    def entity_id(self, room_id, entry="account-alpha"):
        return entity_registry.async_get(self.hass).async_get_entity_id(
            "media_player", "podconnect", f"{entry}_room_{room_id}"
        )

    async def call(self, service, room_id, **data):
        await self.hass.services.async_call(
            "media_player",
            service,
            {"entity_id": self.entity_id(room_id), **data},
            blocking=True,
        )

    def controls(self):
        return [body for method, path, body, _ in self.calls if path == "/api/room-control"]

    async def test_a_speakers_without_room_events_is_read_on_the_timer(self):
        # Speakers before 0.26.117 sends no rooms revision: the rows are read every ROOM_POLL, as before.
        status = self.hass.config_entries.async_get_entry("account-alpha").runtime_data.rooms
        self.assertEqual(status.update_interval, ROOM_POLL)

    async def test_every_configured_room_is_one_entity(self):
        for room_id in ("room-alpha", "room-beta"):
            self.assertIsNotNone(self.entity_id(room_id))
        registry = entity_registry.async_get(self.hass)
        engine = registry.async_get(
            registry.async_get_entity_id("media_player", "podconnect", "account-alpha_spotify-one")
        )
        self.assertIs(engine.hidden_by, entity_registry.RegistryEntryHider.INTEGRATION)

    async def test_reload_removes_old_devices_without_deprecated_registry_calls(self):
        # Testnoter 13. nov.: HA 2026.11 warned that podconnect removes devices
        # through async_update_device(remove_config_entry_id=...).
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        devices = device_registry.async_get(self.hass)
        old = devices.async_get_or_create(
            config_entry_id=entry.entry_id, identifiers={("podconnect", "c" * 40)}
        )
        legacy = []
        real_update = devices.async_update_device

        def update_device(device_id, **changes):
            if {"add_config_entry_id", "remove_config_entry_id"} & changes.keys():
                legacy.append(sorted(changes))
            return real_update(device_id, **changes)

        devices.async_update_device = update_device
        try:
            self.assertTrue(await self.hass.config_entries.async_reload(entry.entry_id))
            await self.hass.async_block_till_done()
        finally:
            devices.async_update_device = real_update
        self.assertEqual(legacy, [])
        self.assertIsNone(devices.async_get(old.id))

    async def test_room_state_is_what_its_homepod_outputs(self):
        alpha = self.hass.states.get(self.entity_id("room-alpha"))
        self.assertEqual(alpha.state, "playing")
        self.assertEqual(alpha.attributes["media_title"], "Song")
        self.assertEqual(alpha.attributes["media_artist"], "Artist, Guest")
        self.assertEqual(alpha.attributes["media_album_name"], "Album")
        self.assertEqual(alpha.attributes["media_content_id"], "spotify:track:" + "A" * 22)
        self.assertEqual(alpha.attributes["entity_picture"][:1], "/")  # HA proxies the artwork
        self.assertEqual(alpha.attributes["media_duration"], 200.0)
        self.assertEqual(alpha.attributes["media_position"], 61.0)
        self.assertIn("media_position_updated_at", alpha.attributes)
        self.assertEqual(alpha.attributes["volume_level"], 0.3)
        self.assertEqual(alpha.attributes["podconnect_source"], "spotify")
        self.assertEqual(self.hass.states.get(self.entity_id("room-beta")).state, "idle")

    async def test_silent_homepod_is_buffering_and_radio_is_named(self):
        self.room_rows["room-alpha"].update(state="connecting", playing=False)
        self.room_rows["room-beta"].update(state="playing", source="radio", playing=True)
        await self.call("media_pause", "room-beta")
        alpha = self.hass.states.get(self.entity_id("room-alpha"))
        beta = self.hass.states.get(self.entity_id("room-beta"))
        self.assertEqual(alpha.state, "buffering")
        self.assertEqual(beta.state, "playing")
        self.assertEqual(beta.attributes["media_title"], "Radio")
        self.assertEqual(beta.attributes["podconnect_source"], "radio")

    async def test_account_is_own_other_or_unknown_from_engine_digest(self):
        configured = self.hass.config_entries.async_get_entry("account-alpha").unique_id
        cases = {
            "own": hashlib.sha256(configured.encode()).hexdigest(),
            "other": hashlib.sha256(b"someone-else").hexdigest(),
            "unknown": None,
        }
        for want, digest in cases.items():
            with self.subTest(want):
                if digest is None:
                    self.room_rows["room-alpha"].pop("account_sha256", None)
                else:
                    self.room_rows["room-alpha"]["account_sha256"] = digest
                await self.call("media_pause", "room-alpha")
                alpha = self.hass.states.get(self.entity_id("room-alpha"))
                self.assertEqual(alpha.attributes["podconnect_account"], want)
        self.room_rows["room-alpha"]["account_sha256"] = "not-a-digest"
        await self.call("media_pause", "room-alpha")
        state = self.hass.states.get(self.entity_id("room-alpha"))
        self.assertEqual(state.attributes["podconnect_account"], "unknown")
        beta = self.hass.states.get(self.entity_id("room-beta"))
        self.assertEqual(beta.attributes["podconnect_account"], "unknown")

    async def _read_rooms(self):
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        await entry.runtime_data.rooms.async_refresh()
        await self.hass.async_block_till_done()
        return self.hass.states.get(self.entity_id("room-alpha"))

    async def test_position_is_one_anchor_that_moves_only_when_it_jumps(self):
        # Owner, 29 Nov: »the progress line moves only every other second«. Speakers is read every 2 s; each read
        # used to be a new anchor a little behind the clock. The same clock keeps its anchor; a seek is a new one.
        from datetime import timedelta

        entry = self.hass.config_entries.async_get_entry("account-alpha")
        status = entry.runtime_data.rooms
        first = await self._read_rooms()
        anchored = first.attributes["media_position_updated_at"]
        track = self.room_rows["room-alpha"]["track"]
        real_now = status.read_at
        for step, late_ms in ((2, 300), (4, -400), (6, 900)):
            track["position_ms"] = 61000 + step * 1000 - late_ms
            with unittest.mock.patch(
                "custom_components.podconnect.room_player.dt_util.utcnow",
                return_value=real_now + timedelta(seconds=step),
            ):
                state = await self._read_rooms()
            self.assertEqual(state.attributes["media_position"], 61.0)
            self.assertEqual(state.attributes["media_position_updated_at"], anchored)
        track["position_ms"] = 10000
        with unittest.mock.patch(
            "custom_components.podconnect.room_player.dt_util.utcnow",
            return_value=real_now + timedelta(seconds=8),
        ):
            seeked = await self._read_rooms()
        self.assertEqual(seeked.attributes["media_position"], 10.0)
        self.assertNotEqual(seeked.attributes["media_position_updated_at"], anchored)

    async def test_revision_grows_only_for_reads_begun_after_a_command(self):
        # Green 30 Nov: PodView's pause key must hold until a state produced after the tap. A command Speakers
        # answered raises the room's podconnect_revision for every read that begins after it; a read already on its
        # way keeps the old count, even when it lands after the command (no clock is compared).
        import asyncio

        entry = self.hass.config_entries.async_get_entry("account-alpha")
        status = entry.runtime_data.rooms
        before = (await self._read_rooms()).attributes["podconnect_revision"]
        self.assertIsInstance(before, int)
        self.assertEqual((await self._read_rooms()).attributes["podconnect_revision"], before)

        started, gate = asyncio.Event(), asyncio.Event()
        real = status.speakers.rooms_read

        async def slow_rooms(*args, **kwargs):
            started.set()
            await gate.wait()
            return await real(*args, **kwargs)

        with unittest.mock.patch.object(status.speakers, "rooms_read", slow_rooms):
            stale = asyncio.ensure_future(status.async_refresh())
            await started.wait()
            status.acknowledge("room-alpha")
            gate.set()
            await stale
        await self.hass.async_block_till_done()
        state = self.hass.states.get(self.entity_id("room-alpha"))
        self.assertEqual(state.attributes["podconnect_revision"], before)

        self.room_rows["room-alpha"]["state"] = "paused"
        await self.call("media_pause", "room-alpha")
        paused = self.hass.states.get(self.entity_id("room-alpha"))
        self.assertEqual(paused.state, "paused")
        self.assertEqual(paused.attributes["podconnect_revision"], before + 2)
        # Another room's command never moves this room's count.
        await self.call("media_pause", "room-beta")
        self.assertEqual(
            self.hass.states.get(self.entity_id("room-alpha")).attributes["podconnect_revision"], before + 2
        )

        # A refused command is no acknowledgement.
        self.control_status = 409
        with self.assertRaises(HomeAssistantError):
            await self.call("media_play", "room-alpha")
        self.assertEqual(
            self.hass.states.get(self.entity_id("room-alpha")).attributes["podconnect_revision"], before + 2
        )

    async def test_a_room_start_or_track_change_reads_the_account_at_once(self):
        # Green 29 Nov: after a start from idle the account observation (10 s poll) did not know the room played,
        # and every queue read meanwhile failed. A change of a room's Spotify music asks for an account read.
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        asked = []
        account = entry.runtime_data.coordinator

        def request_refresh():
            asked.append(True)

        # One coalesced account read per change (coordinator.async_request_account_read), never one per event.
        with unittest.mock.patch.object(account, "async_request_account_read", request_refresh):
            await self._read_rooms()
            self.assertEqual(asked, [])  # Nothing changed since the last read.
            self.room_rows["room-alpha"]["track"]["uri"] = "spotify:track:" + "B" * 22
            await self._read_rooms()
            self.assertEqual(asked, [True])
            self.room_rows["room-alpha"]["track"]["position_ms"] = 70000
            await self._read_rooms()
            self.assertEqual(asked, [True])  # A position alone is not a change.

    async def test_controls_are_one_direct_room_call_each(self):
        await self.call("media_pause", "room-alpha")
        await self.call("media_play", "room-alpha")
        await self.call("media_next_track", "room-alpha")
        await self.call("media_previous_track", "room-alpha")
        await self.call("media_seek", "room-alpha", seek_position=2.5)
        await self.call("volume_set", "room-alpha", volume_level=0.25)
        self.assertEqual(
            self.controls(),
            [
                {"room_id": "room-alpha", "action": "pause"},
                {"room_id": "room-alpha", "action": "resume"},
                {"room_id": "room-alpha", "action": "next"},
                {"room_id": "room-alpha", "action": "previous"},
                {"room_id": "room-alpha", "action": "seek", "position_ms": 2500},
                {"room_id": "room-alpha", "action": "volume", "volume": 25},
            ],
        )

    async def test_a_rejected_control_is_an_error_not_a_retry(self):
        self.control_status = 409
        with self.assertRaises(HomeAssistantError):
            await self.call("media_pause", "room-beta")
        self.assertEqual(self.controls(), [{"room_id": "room-beta", "action": "pause"}])

    async def test_room_control_reports_one_anonymous_cause_per_failed_attempt(self):
        logger = "custom_components.podconnect.speakers"
        with self.assertNoLogs(logger, level="WARNING"):
            await self.call("media_next_track", "room-alpha")
        for status, error, outcome, reason in (
            (409, "room_not_playing", "rejected", "room_not_playing"),
            (409, "room_output_unavailable", "rejected", "room_output_unavailable"),
            (503, "room_output_unavailable", "rejected", "room_output_unavailable"),
            (502, "speaker_unavailable", "unknown", "speaker_unavailable"),
            (409, "private phrase\nroom-alpha", "unknown", "http_error"),
            (502, "room_not_playing", "unknown", "http_error"),
        ):
            self.control_status, self.control_error = status, error
            with self.subTest(status=status, reason=reason):
                with self.assertLogs(logger, "WARNING") as logs, self.assertRaises(HomeAssistantError):
                    await self.call("media_next_track", "room-alpha")
                self.assertEqual(len(logs.records), 1)
                self.assertRegex(
                    logs.records[0].getMessage(),
                    rf"^room_control event=failed attempt={self.control_attempts[-1]} action=next "
                    rf"outcome={outcome} reason={reason} status={status} elapsed_ms=\d+$",
                )
        self.assertEqual(len(self.controls()), 7)
        self.assertEqual(len(set(self.control_attempts)), 7)
        for attempt in self.control_attempts:
            self.assertRegex(attempt, r"^[a-f0-9]{32}$")

    async def test_room_control_timeout_is_unknown_without_replay(self):
        session = unittest.mock.Mock()
        session.request.side_effect = TimeoutError("private details")
        client = SpeakersClient(session, "http://localhost")
        with self.assertLogs("custom_components.podconnect.speakers", "WARNING") as logs:
            with self.assertRaises(SpeakersError):
                await client.room_control("room-alpha", "previous")
        session.request.assert_called_once()
        attempt = session.request.call_args.kwargs["headers"]["X-Podconnect-Attempt"]
        self.assertEqual(len(logs.records), 1)
        self.assertRegex(
            logs.records[0].getMessage(),
            rf"^room_control event=failed attempt={attempt} action=previous "
            r"outcome=unknown reason=timeout status=none elapsed_ms=\d+$",
        )

    async def test_interruption_control_uses_its_own_anonymous_attempt(self):
        self.control_status, self.control_error = 409, "interruption_unavailable"
        with self.assertLogs("custom_components.podconnect.speakers", "WARNING") as logs:
            with self.assertRaises(SpeakersError):
                await self.entries[0].runtime_data.speakers.claim_interruption("room-alpha", "a" * 32)
        self.assertEqual(len(self.control_attempts), 1)
        self.assertRegex(self.control_attempts[0], r"^[a-f0-9]{32}$")
        self.assertNotEqual(self.control_attempts[0], "a" * 32)
        self.assertEqual(len(logs.records), 1)
        self.assertRegex(
            logs.records[0].getMessage(),
            rf"^room_control event=failed attempt={self.control_attempts[0]} action=claim_interruption "
            r"outcome=rejected reason=interruption_unavailable status=409 elapsed_ms=\d+$",
        )

    async def test_play_media_selects_the_room_and_plays_on_the_speaker(self):
        await self.call(
            "play_media",
            "room-beta",
            media_content_type="music",
            media_content_id="spotify:track:" + "A" * 22,
        )
        writes = [(method, path, body) for method, path, body, _ in self._writes()]
        self.assertEqual(
            writes,
            [
                (
                    "POST",
                    "/api/room-switch",
                    {
                        "room_id": "room-beta",
                        "expected_incarnation": "fixture-incarnation",
                        "expected_registry": "fixture-registry",
                    },
                ),
                (
                    "PUT",
                    "/spotify/me/player/play",
                    {
                        "query": {"device_id": "spotify-one"},
                        "uris": ["spotify:track:" + "A" * 22],
                    },
                ),
            ],
        )

    async def test_play_media_in_the_selected_room_still_confirms_its_output_first(self):
        # Green 30 Nov 15:08: the engine's room was not proof of its output. Speakers' room-switch
        # answers only once this room's HomePod is the only output; Spotify plays after that.
        await self.call(
            "play_media",
            "room-alpha",
            media_content_type="playlist",
            media_content_id="spotify:playlist:" + "B" * 22,
        )
        writes = [(method, path) for method, path, _, _ in self._writes()]
        self.assertEqual(
            writes,
            [("POST", "/api/room-switch"), ("PUT", "/spotify/me/player/play")],
        )

    async def test_play_media_never_plays_when_the_rooms_output_is_refused(self):
        self.switch_status = 409
        with self.assertRaises(HomeAssistantError):
            await self.call(
                "play_media",
                "room-beta",
                media_content_type="music",
                media_content_id="spotify:track:" + "A" * 22,
            )
        writes = [(method, path) for method, path, _, _ in self._writes()]
        self.assertEqual(writes, [("POST", "/api/room-switch")])

    async def test_missing_idle_output_unavailable_until_it_returns(self):
        rooms = self.hass.config_entries.async_get_entry("account-alpha").runtime_data.rooms
        entity = self.entity_id("room-beta")
        beta = self.room_rows["room-beta"]
        beta.update(owntone_up=True, output_missing=True, volume=-1)
        await rooms.async_refresh()
        self.assertEqual(self.hass.states.get(entity).state, "unavailable")
        self.assertEqual(self.hass.states.get(self.entity_id("room-alpha")).state, "playing")
        # Radio owns a separate engine. Never hide its stop control.
        beta.update(source="radio", state="playing", playing=True)
        await rooms.async_refresh()
        self.assertEqual(self.hass.states.get(entity).state, "playing")
        beta.pop("output_missing")
        beta.update(source="", state="idle", playing=False)
        await rooms.async_refresh()
        self.assertEqual(self.entity_id("room-beta"), entity)
        self.assertEqual(self.hass.states.get(entity).state, "idle")
        self.assertFalse(self.controls())


if __name__ == "__main__":
    unittest.main()

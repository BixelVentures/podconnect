"""A dropped paused route offers one explicit continuation, never an automatic start."""
import asyncio
import hashlib
import unittest

import test_room_player as rooms
from aiohttp import web
from homeassistant.exceptions import HomeAssistantError

INTENT = "podconnect:resume:" + "a" * 32


class InterruptedPlaybackTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = rooms.RoomPlayerFrameworkTests.engine_identity
    _cleanup = rooms.RoomPlayerFrameworkTests._cleanup
    _task = rooms.RoomPlayerFrameworkTests._task
    _writes = rooms.RoomPlayerFrameworkTests._writes
    entity_id = rooms.RoomPlayerFrameworkTests.entity_id
    call = rooms.RoomPlayerFrameworkTests.call

    async def asyncSetUp(self):
        self.playback = None
        self.account = "account-alpha"
        self.claims = []
        self.accept = True
        self.play_status = 204
        self.hold_read = False
        await rooms.RoomPlayerFrameworkTests.asyncSetUp(self)
        self.status = self.entries[0].runtime_data.rooms
        self.room = self.room_rows["room-alpha"]
        self.track = self.room.pop("track")
        self.offer = {
            "id": "a" * 32,
            "account_sha256": hashlib.sha256(b"account-alpha").hexdigest(),
            "track": self.track,
            "registry": "fixture-registry",
            "incarnation": "fixture-incarnation",
        }
        self.room.update(playing=False, state="idle", source="", now_playing="", released=False,
                         owntone_up=True, interrupted=self.offer)
        await self.status.async_refresh()
        self.calls.clear()

    async def _backend(self, request):
        if request.path == "/spotify/me":
            return web.json_response({"id": self.account})
        if request.path == "/spotify/me/player" and request.method == "GET":
            if self.hold_read:
                self.entered.set()
                await self.release.wait()
            return web.json_response(self.playback) if self.playback is not None else web.Response(status=204)
        if request.path == "/api/room-control":
            body = await request.json()
            self.claims.append(body)
            return web.json_response({"ok": self.accept}, status=200 if self.accept else 409)
        if request.path == "/spotify/me/player/play" and request.method == "PUT":
            self.calls.append(("PUT", request.path, (dict(request.query), await request.json()), True))
            return web.Response(status=self.play_status)
        return await rooms.RoomPlayerFrameworkTests._backend(self, request)

    def resume(self, intent=INTENT):
        return self.call("play_media", "room-alpha", media_content_id=intent, media_content_type="music")

    def plays(self):
        return [body for method, path, body, _ in self.calls if method == "PUT" and path.endswith("/play")]

    def test_state(self):
        state = self.hass.states.get(self.entity_id("room-alpha"))
        self.assertEqual(state.state, "idle")
        hint = state.attributes["podconnect_interrupted"]
        self.assertEqual(hint["position_ms"], 61000)
        self.assertEqual(hint["uri"], self.track["uri"])
        self.assertNotIn("account_sha256", hint)
        self.assertNotIn("registry", hint)
        self.assertFalse(self.plays() or self.claims)

    async def test_explicit_action_and_no_replay(self):
        await self.resume()
        self.assertEqual(self.claims, [{"action": "claim_interruption", "room_id": "room-alpha",
                                       "interruption_id": self.offer["id"]}])
        self.assertEqual(self.plays(), [({"device_id": self.engine_identity},
                                        {"uris": [self.track["uri"]], "position_ms": 61000})])
        with self.assertRaises(HomeAssistantError):
            await self.resume()
        self.assertEqual(len(self.plays()), 1)

    async def test_no_takeover_no_old_button_or_unauthorized_account(self):
        for intent in ["podconnect:resume:", "podconnect:resume:" + "b"*32]:
            with self.assertRaises(HomeAssistantError):
                await self.resume(intent)
        self.playback = {"is_playing": False, "device": {"id": "another"}}
        with self.assertRaises(HomeAssistantError):
            await self.resume()
        self.playback = None
        self.account = "someone-else"
        with self.assertRaises(HomeAssistantError):
            await self.resume()
        self.assertFalse(self.plays() or self.claims)

    async def test_new_activity_while_checking_prevents_claim(self):
        self.hold_read = True
        pending = self._task(self.resume())
        await asyncio.wait_for(self.entered.wait(), 3)
        self.room.update(state="playing", playing=True, source="radio")
        self.release.set()
        with self.assertRaises(HomeAssistantError):
            await pending
        self.assertFalse(self.plays() or self.claims)

    async def test_pause_while_checking_withdraws_the_continuation(self):
        self.hold_read = True
        pending = self._task(self.resume())
        await asyncio.wait_for(self.entered.wait(), 3)
        await self.call("media_pause", "room-alpha")
        self.release.set()
        await pending
        self.assertEqual([body["action"] for body in self.claims], ["pause"])
        self.assertFalse(self.plays())

    async def test_volume_while_checking_keeps_the_continuation(self):
        # The volume belongs to the room, not to the song: turning down while the music comes back does not stop it.
        self.hold_read = True
        pending = self._task(self.resume())
        await asyncio.wait_for(self.entered.wait(), 3)
        await self.call("volume_set", "room-alpha", volume_level=0.2)
        self.release.set()
        await pending
        self.assertEqual([body["action"] for body in self.claims], ["volume", "claim_interruption"])
        self.assertEqual(len(self.plays()), 1)

    async def test_missing_route_or_different_owner_never_offered(self):
        self.offer["account_sha256"] = "f" * 64
        await self.status.async_refresh()
        self.assertNotIn("podconnect_interrupted", self.hass.states.get(self.entity_id("room-alpha")).attributes)
        with self.assertRaises(HomeAssistantError):
            await self.resume()
        self.assertFalse(self.plays() or self.claims)

    async def test_lost_claim_or_ambiguous_provider_response_is_final(self):
        self.play_status = 500
        for _ in range(2):
            with self.assertRaises(HomeAssistantError):
                await self.resume()
        self.assertEqual(len(self.claims), 1)
        self.assertEqual(len(self.plays()), 1)

    async def test_rejected_claim_never_plays(self):
        self.accept = False
        with self.assertRaises(HomeAssistantError):
            await self.resume()
        self.assertEqual(len(self.claims), 1)
        self.assertFalse(self.plays())

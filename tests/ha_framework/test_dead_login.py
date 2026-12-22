"""The house keeps its speakers when Spotify does not answer or asks for a new login."""

import asyncio
import time
import unittest
from types import MappingProxyType
from unittest.mock import AsyncMock, patch

import test_room_player as rooms
from aiohttp import ClientConnectionError, RequestInfo
from homeassistant.config_entries import ConfigEntryState
from homeassistant.exceptions import HomeAssistantError, OAuth2TokenRequestReauthError
from yarl import URL

from custom_components.podconnect.api import SpotifyApi
from custom_components.podconnect.const import CONF_SPEAKERS_URL


class DeadLoginTests(unittest.IsolatedAsyncioTestCase):
    for _name in ("engine_identity", "asyncSetUp", "_backend", "_cleanup", "_task", "_writes", "entity_id", "call",
                  "controls"):
        locals()[_name] = getattr(rooms.RoomPlayerFrameworkTests, _name)
    del _name

    async def restart_with_a_dead_login(self):
        """Spotify answers invalid_grant to the renewal, as it does once a login is six months old."""
        url = URL("http://inert.invalid/token")
        return await self.restart(AsyncMock(side_effect=OAuth2TokenRequestReauthError(
            domain="podconnect", status=400, request_info=RequestInfo(url, "POST", {}, url)
        )))

    async def restart(self, renew):
        """Home Assistant restarts when the hourly token has run out; renew answers for Spotify's login."""
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        expired = {**entry.data["token"], "expires_at": time.time() - 1}
        object.__setattr__(entry, "data", MappingProxyType({**entry.data, "token": expired}))
        renewal = patch.object(type(entry.runtime_data.session.implementation), "async_refresh_token", renew)
        renewal.start()
        self.addCleanup(renewal.stop)
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        return entry

    def asked_for_a_login(self):
        flows = self.hass.config_entries.flow.async_progress()
        return [(flow["handler"], flow["context"]["source"], flow["step_id"]) for flow in flows]

    async def test_the_rooms_stay_and_home_assistant_asks_for_a_new_login(self):
        entry = await self.restart_with_a_dead_login()
        self.assertEqual(self.asked_for_a_login(), [("podconnect", "reauth", "reauth_confirm")])
        self.assertIs(entry.state, ConfigEntryState.LOADED)
        room = self.entity_id("room-alpha")
        self.assertNotEqual(self.hass.states.get(room).state, "unavailable")

        self.calls.clear()
        await self.call("volume_set", "room-alpha", volume_level=0.2)
        await self.call("media_pause", "room-alpha")
        self.assertEqual([(body["room_id"], body["action"]) for body in self.controls()],
                         [("room-alpha", "volume"), ("room-alpha", "pause")])
        with self.assertRaises(HomeAssistantError) as caught:  # a song needs Spotify, and says so
            await self.call("play_media", "room-alpha", media_content_type="music",
                            media_content_id="spotify:track:" + "B" * 22)
        self.assertEqual((caught.exception.translation_key, caught.exception.translation_placeholders),
                         ("spotify_login_needed", {"outcome": "nothing_happened"}))

    async def test_the_rooms_come_up_while_the_internet_is_still_away(self):
        async def silent(*_):
            await asyncio.Event().wait()

        for name, renew in (("no connection", AsyncMock(side_effect=ClientConnectionError())),
                            ("no answer", AsyncMock(side_effect=silent))):
            with self.subTest(name), patch.object(SpotifyApi, "ANSWER_BUDGET_S", 0.05):
                entry = await asyncio.wait_for(self.restart(renew), 10)
                self.assertIs(entry.state, ConfigEntryState.LOADED)
                self.assertNotEqual(self.hass.states.get(self.entity_id("room-alpha")).state, "unavailable")
                self.assertEqual(self.asked_for_a_login(), [])

    async def test_a_login_without_the_needed_rights_keeps_the_rooms(self):
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        token = {**entry.data["token"], "scope": "streaming"}
        object.__setattr__(entry, "data", MappingProxyType({**entry.data, "token": token}))
        await self.hass.config_entries.async_reload(entry.entry_id)
        await self.hass.async_block_till_done()
        self.assertEqual(self.asked_for_a_login(), [("podconnect", "reauth", "reauth_confirm")])
        self.assertIs(entry.state, ConfigEntryState.LOADED)

    async def test_without_speakers_the_entry_only_asks_for_a_login(self):
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        options = {key: value for key, value in entry.options.items() if key != CONF_SPEAKERS_URL}
        object.__setattr__(entry, "options", MappingProxyType(options))
        await self.restart_with_a_dead_login()
        self.assertEqual(self.asked_for_a_login(), [("podconnect", "reauth", "reauth_confirm")])
        self.assertIs(entry.state, ConfigEntryState.SETUP_ERROR)

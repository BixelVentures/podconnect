"""The family's Spotify profiles: whose account plays, whose lists show, and that nobody loses their music."""

import asyncio
import hashlib
import logging
import pathlib
import re
import unittest
from unittest.mock import AsyncMock, patch

import test_room_player as rooms
import test_targets as fixture
from aiohttp import web
from homeassistant.config_entries import SOURCE_REAUTH, SOURCE_USER, ConfigEntry, ConfigEntryDisabler, ConfigEntryState
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry

from custom_components.podconnect import config_flow, media_player, profiles
from custom_components.podconnect.api import ProfileRefused, SpotifyApiError
from custom_components.podconnect.config_flow import PodConnectFlowHandler
from custom_components.podconnect.speaker_rules import row_account

HOME, NORA, EMIL = "account-alpha", "entry-nora", "entry-emil"
USERS = {HOME: "user-home", NORA: "user-nora", EMIL: "user-emil"}
ENGINE = "engine-one"
SONG = "spotify:track:" + "A" * 22
LIBRARY = "/spotify/me/top/tracks"


def sha(user):
    return hashlib.sha256(user.encode()).hexdigest()


class World(unittest.IsolatedAsyncioTestCase):
    """One engine with one login (Speakers), and three Spotify accounts."""

    engine_identity = ENGINE
    knows_accounts = True
    # None: it answers Speakers. "busy": not in time. "nobody": it says that nobody is logged in.
    engine_state = None
    account_overrides = {HOME: USERS[HOME]}
    people = (NORA, EMIL)
    for _name in ("_cleanup", "_task", "_writes", "entity_id", "call"):
        locals()[_name] = getattr(rooms.RoomPlayerFrameworkTests, _name)
    del _name

    async def asyncSetUp(self):
        self.user, self.saved, self.lists = USERS[HOME], set(USERS.values()), []
        self.music = None
        self.radio = False
        self.phones, self.player_status = {}, 200
        self.login, self.login_gate, self.speakers_down, self.old_speakers = None, None, False, False
        self.rooms_gate = self.player_gate = self.after_login = None
        self.log = []
        await fixture.TargetFrameworkTests.asyncSetUp(self)
        await self.hass.config_entries.async_remove("account-beta")
        self.use_token(HOME)
        for entry_id in self.people:
            await self.add(entry_id)
        await self.settled()
        self.log.clear()

    def use_token(self, entry_id):
        entry = self.hass.config_entries.async_get_entry(entry_id)
        token = {**entry.data["token"], "access_token": USERS[entry_id]}
        self.hass.config_entries.async_update_entry(entry, data={**entry.data, "token": token})

    def person(self, entry_id):
        data = self.home.data
        return ConfigEntry(
            domain="podconnect", entry_id=entry_id, version=2, minor_version=1, source="user",
            title=entry_id.removeprefix("entry-").title(), unique_id=USERS[entry_id], discovery_keys={},
            subentries_data=None, options={},
            data={**data, "token": {**data["token"], "access_token": USERS[entry_id]}, "home_entry_id": HOME,
                  "picture": None},
        )

    async def add(self, entry_id):
        await self.hass.config_entries.async_add(self.person(entry_id))

    @property
    def home(self):
        return self.hass.config_entries.async_get_entry(HOME)

    @property
    def data(self):
        return self.home.runtime_data

    async def settled(self):
        await self.hass.async_block_till_done()
        await self.data.rooms.async_refresh()
        await self.hass.async_block_till_done()

    async def until(self, seen):
        async with asyncio.timeout(5):
            while not seen():
                await asyncio.sleep(0.01)

    def wall(self, *keys):
        found = self.hass.states.get(self.entity_id("room-alpha")).attributes.get("podconnect_profiles")
        return tuple(found[key] for key in keys) if keys else found

    async def choose(self, person):
        return await self.hass.services.async_call(
            "podconnect", "choose_profile", {"config_entry_id": HOME, "profile_id": person}, blocking=True,
            return_response=True,
        )

    async def start(self, uri=SONG, room="room-alpha"):
        await self.call("play_media", room, media_content_type="music", media_content_id=uri)

    async def refused(self, awaitable):
        with self.assertRaises(HomeAssistantError) as caught:
            await awaitable
        return caught.exception.translation_key, caught.exception.translation_placeholders

    def sent(self, *kinds):
        return [row for row in self.log if row[0] in kinds]

    # --- the world ---
    def rows(self):
        found = []
        for room in ("room-alpha", "room-beta"):
            row = {"id": room, "homepod_id": "saved-output-" + room[5:], "name": room, "state": "idle", "source": "",
                   "playing": False, "volume": 10, "alias": room != "room-alpha"}
            if room == "room-alpha":
                if not self.old_speakers:
                    row["engine_answered"] = self.engine_state != "busy"
                    if self.engine_state is None:
                        row["engine_account_sha256"] = sha(self.user)
                if self.engine_state is not None:
                    pass  # Whatever it plays, no room can show it.
                elif self.radio:
                    row.update(state="playing", source="radio", playing=True)
                elif self.music:
                    row.update(state=self.music, source="spotify", playing=self.music == "playing",
                               account_sha256=sha(self.user), track={"uri": SONG})
            found.append(row)
        return {"rooms": found}

    async def _backend(self, request):
        path, method = request.path, request.method
        body = await request.json() if request.can_read_body and path != "/oauth/token" else None
        if path.startswith("/api") and self.speakers_down:
            return web.Response(status=503)
        if path == "/api/rooms":
            if self.engine_state == "rooms down":
                return web.Response(status=503)
            answer = self.rows()
            if self.rooms_gate is not None:
                await self.rooms_gate.wait()
            return web.json_response(answer)
        if path.startswith("/api/accounts") and self.old_speakers:
            self.log.append(("list" if path == "/api/accounts" else "login", None))
            return web.Response(status=404)
        if path == "/api/accounts":
            self.lists.append(body)
            self.saved -= {user for user in USERS.values() if sha(user) in body.get("forget", ())}
            return web.json_response(self.account_reply())
        if path == "/api/accounts/login":
            return await self.engine_login(body["account_sha256"])
        if path == "/api/room-control":
            self.log.append(("control", body["action"]))
            return web.json_response({"ok": True, "source": "spotify"})
        if path == "/api/room-switch" and method == "POST":
            self.log.append(("room", body["room_id"]))
            idle = {"idle_only": True} if body.get("idle_only") else {}
            return web.json_response({"accepted_local": True, **idle, "binding": {
                "ready": True, "incarnation": "fixture-incarnation", "registry": "fixture-registry",
                "room_id": body["room_id"]}})
        if path.startswith("/spotify/"):
            user = request.headers["Authorization"].removeprefix("Bearer ")
            return await self.spotify(user, path, method, body)
        return await fixture.TargetFrameworkTests._backend(self, request)

    async def spotify(self, user, path, method, body):
        if path == "/spotify/me/player" and method == "GET":
            self.log.append(("read", user))
            if self.player_gate is not None:
                await self.player_gate.wait()
            if self.player_status != 200:
                return web.Response(status=self.player_status, headers={"Retry-After": "60"})
            if user in self.phones:
                return web.json_response(self.phones[user])
            if user == self.user and self.music:
                return web.json_response(self.player(ENGINE, self.music == "playing"))
            return web.Response(status=204)
        if method == "PUT":
            self.log.append(("play", user, self.user))
            return web.Response(status=204)
        if path == "/spotify/me/player/devices":
            return web.json_response({"devices": [
                {"id": ENGINE, "name": "x", "is_active": True, "is_restricted": False, "volume_percent": 5}]})
        self.log.append(("list", user))
        return web.json_response({"items": []})

    @staticmethod
    def player(device, playing=True):
        return {"is_playing": playing, "device": {"id": device, "name": "x", "is_active": True, "volume_percent": 5},
                "item": {"uri": SONG, "type": "track", "name": "x", "artists": [], "duration_ms": 1000},
                "progress_ms": 5, "timestamp": 1}

    def account_reply(self):
        return {"account_sha256": sha(self.user), "ready": True, "persisted": True,
                "saved": sorted(sha(user) for user in self.saved)}

    async def engine_login(self, digest):
        user = next((user for user in USERS.values() if sha(user) == digest), None)
        self.log.append(("login", user))
        if user is None:
            return web.json_response({"error": "login_missing"}, status=409)
        if self.login_gate is not None:
            await self.login_gate.wait()
        if self.login == "lost":
            return web.json_response({"error": "speaker_unavailable"}, status=502)
        if self.login and self.login != "done, then lost":
            return web.json_response({"error": self.login}, status=409)
        self.user, self.music = user, None
        if self.after_login:
            self.after_login()
        if self.login:
            return web.json_response({"error": "speaker_unavailable"}, status=502)
        return web.json_response(self.account_reply())


class OneAccountTests(World):
    people = ()

    async def test_a_home_with_one_account_is_as_before(self):
        self.assertIsNone(self.wall())
        self.assertIsNone(self.data.account_key)
        self.assertIs(self.data.library_api, self.data.api)
        await self.start()
        self.assertEqual(self.sent("play", "login"), [("play", USERS[HOME], USERS[HOME])])
        self.assertNotIn("read", [kind for kind, *_ in self.log[: self.log.index(("room", "room-alpha"))]])
        self.speakers_down = True
        await self.settled()
        self.speakers_down = False
        await self.settled()
        self.assertEqual(self.sent("login"), [])

    async def test_nobody_is_added_until_the_speaker_has_shown_that_it_knows_the_home(self):
        self.user, self.saved = "a-name-that-is-not-the-id", set()
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        flow = PodConnectFlowHandler()
        flow.hass, flow.context, flow.handler = self.hass, {"source": SOURCE_USER}, "podconnect"
        # The one who is on the speaker may be the one who is added, and that is not known before the login.
        self.assertNotEqual((await flow.async_step_user()).get("reason"), "home_not_confirmed")
        with patch.object(config_flow, "async_get_clientsession", return_value=Me(200, {"id": USERS[NORA]})):
            result = await flow.async_oauth_create_entry({"token": {"access_token": "x"}})
        self.assertEqual(result["reason"], "home_not_confirmed")
        self.user = USERS[HOME]
        await self.settled()
        self.assertNotEqual((await flow.async_step_user()).get("reason"), "home_not_confirmed")

    async def add_login(self, user):
        flow = PodConnectFlowHandler()
        flow.hass, flow.context, flow.handler = self.hass, {"source": SOURCE_USER}, "podconnect"
        flow.flow_id = "flow"
        with patch.object(config_flow, "async_get_clientsession", return_value=Me(200, {"id": user})):
            return await flow.async_oauth_create_entry(
                {"auth_implementation": "podconnect", "token": {"access_token": "x"}})

    async def test_a_name_the_speaker_may_spell_otherwise_is_not_added(self):
        for user in ("Nora", "nør", "nora%20x", "nora x", "nora\n", ""):
            with self.subTest(user=user):
                result = await self.add_login(user)
                self.assertEqual((result["type"], result.get("reason")),
                                 (FlowResultType.ABORT, "user_name_unsupported"))
        for user in ("31k7x9q2m4v8z6b1c5n3", "1123456789", "first.last_1-x"):
            with self.subTest(user=user):
                result = await self.add_login(user)
                self.assertEqual((result["type"], result["data"]["home_entry_id"]), (FlowResultType.CREATE_ENTRY, HOME))

    async def test_only_an_added_person_needs_such_a_name(self):
        self.hass.config_entries.async_update_entry(self.home, options={})  # No speakers here: an account of its own.
        await self.hass.async_block_till_done()
        result = await self.add_login("Nora")
        self.assertEqual((result["type"], result["version"]), (FlowResultType.CREATE_ENTRY, 1))
        self.assertNotIn("home_entry_id", result["data"])

    async def test_somebody_who_is_here_can_log_in_again_whatever_the_name(self):
        await self.add(NORA)
        for entry_id in (HOME, NORA):
            entry = self.hass.config_entries.async_get_entry(entry_id)
            self.hass.config_entries.async_update_entry(entry, unique_id="Nør-" + entry_id)
            entry.async_start_reauth(self.hass)
            await self.hass.async_block_till_done()
            flow_id = next(iter(entry.async_get_active_flows(self.hass, {SOURCE_REAUTH})))["flow_id"]
            flow = self.hass.config_entries.flow._progress[flow_id]
            me = Me(200, {"id": "Nør-" + entry_id})
            with patch.object(config_flow, "async_get_clientsession", return_value=me):
                result = await flow.async_oauth_create_entry(
                    {"auth_implementation": "podconnect", "token": dict(entry.data["token"])})
            self.assertEqual(result["reason"], "reauth_successful")
            await self.hass.async_block_till_done()

    async def test_the_second_login_becomes_a_person_of_the_home(self):
        home = dict(self.home.data)
        for status, body, wanted in (
            (403, {}, "user_not_registered"),
            (500, {}, "connection_error"),
            (200, {"id": USERS[NORA], "display_name": "Nora", "images": [{"url": "https://i.scdn.co/image/n"}]}, None),
        ):
            flow = PodConnectFlowHandler()
            flow.hass, flow.context, flow.handler = self.hass, {"source": SOURCE_USER}, "podconnect"
            flow.flow_id = "flow"
            self.assertEqual(flow.extra_authorize_data["show_dialog"], "true")
            with patch.object(config_flow, "async_get_clientsession", return_value=Me(status, body)):
                result = await flow.async_oauth_create_entry(
                    {"auth_implementation": "podconnect", "token": {"access_token": "x"}}
                )
            if wanted:
                self.assertEqual((result["type"], result["reason"]), (FlowResultType.ABORT, wanted))
        self.assertEqual((result["type"], result["title"], result["version"]), (FlowResultType.CREATE_ENTRY, "Nora", 2))
        self.assertEqual((result["data"]["home_entry_id"], result["data"]["picture"]),
                         (HOME, "https://i.scdn.co/image/n"))
        self.assertEqual((dict(self.home.data), self.home.version), (home, 1))


class Me:
    """Spotify's /me for the config flow."""

    def __init__(self, status, body):
        self.status, self.body = status, body

    def get(self, *_args, **_kwargs):
        return self

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_):
        return False

    async def json(self):
        return self.body


class ProfileTests(World):
    async def test_a_person_is_a_quiet_entry(self):
        nora = self.hass.config_entries.async_get_entry(NORA)
        self.assertIs(nora.state, ConfigEntryState.LOADED)
        self.assertFalse(nora.runtime_data.active)
        self.assertEqual([s for s in self.hass.states.async_entity_ids() if "nora" in s], [])
        self.assertEqual(self.wall("chosen", "playing", "phase", "reason", "loan_until"),
                         (HOME, HOME, "ready", None, None))
        self.assertEqual([(p["id"], p["home"], p["name"], p["state"]) for p in self.wall()["profiles"]], [
            (HOME, True, "Account Alpha", "ready"), (NORA, False, "Nora", "ready"), (EMIL, False, "Emil", "ready")])
        self.assertEqual(self.lists[-1], {"accounts": [sha(USERS[p]) for p in (HOME, NORA, EMIL)]})
        await self.data.coordinator.async_refresh()
        self.assertEqual({user for _, user in self.sent("read")}, {USERS[HOME]})  # only the one who plays is polled

    async def test_the_home_stays_version_1_so_an_older_control_can_load_it(self):
        self.assertTrue(await self.hass.config_entries.async_reload(HOME))
        await self.settled()
        self.assertEqual(self.home.version, 1)
        for entry_id, version in ((HOME, 1), (NORA, 2)):
            before = self.hass.config_entries.async_get_entry(entry_id)
            before.async_start_reauth(self.hass)
            await self.hass.async_block_till_done()
            flow_id = next(iter(before.async_get_active_flows(self.hass, {SOURCE_REAUTH})))["flow_id"]
            flow = self.hass.config_entries.flow._progress[flow_id]
            token = {**before.data["token"], "access_token": USERS[entry_id]}
            me = Me(200, {"id": USERS[entry_id], "display_name": "New name"})
            with patch.object(config_flow, "async_get_clientsession", return_value=me):
                await flow.async_oauth_create_entry({"auth_implementation": "podconnect", "token": token})
            await self.hass.async_block_till_done()
            entry = self.hass.config_entries.async_get_entry(entry_id)
            self.assertEqual((entry.version, entry.state), (version, ConfigEntryState.LOADED))
            self.assertEqual(entry.data.get("home_entry_id"), None if entry_id == HOME else HOME)
        await self.settled()
        self.assertEqual(len(self.wall()["profiles"]), 3)

    # --- a press ---
    async def test_a_press_in_a_quiet_home_changes_the_account_and_no_room_goes_away(self):
        entity, before = self.entity_id("room-alpha"), self.data
        seen = []
        self.hass.bus.async_listen("state_changed", lambda event: seen.append(event.data["new_state"].state))
        epoch = self.data.coordinator.owner_epoch
        answer = await self.choose(NORA)
        self.assertEqual(answer, {"ok": True, "phase": "ready", "reason": None, "chosen": NORA, "playing": NORA})
        await self.settled()
        self.assertIs(self.data, before)
        self.assertNotIn("unavailable", seen)
        self.assertNotEqual(self.data.coordinator.owner_epoch, epoch)
        self.assertEqual(self.sent("read")[-1], ("read", USERS[NORA]))
        self.assertEqual(self.wall("chosen", "playing"), (NORA, NORA))
        self.assertIsNotNone(self.wall()["loan_until"])
        # What Nora now plays is ours: the room takes its commands.
        self.music = "playing"
        await self.settled()
        self.assertEqual(self.hass.states.get(entity).attributes["podconnect_account"], "own")
        await self.call("media_pause", "room-alpha")
        self.assertEqual(self.sent("control"), [("control", "pause")])
        self.assertEqual(await self.choose(NORA), {**answer, "phase": "ready"})
        self.assertEqual(len(self.sent("login")), 1)

    async def test_choosing_never_stops_music_and_the_next_start_plays_as_the_chosen(self):
        for state in ("playing", "paused"):
            with self.subTest(state=state):
                self.log.clear()
                self.music = state
                await self.settled()
                answer = await self.choose(NORA)
                self.assertEqual((answer["ok"], answer["phase"], answer["chosen"], answer["playing"]),
                                 (True, "next_start", NORA, HOME))
                self.assertEqual(self.sent("login", "play"), [])
                await self.data.library_api.top_tracks()
                self.assertEqual(self.sent("list"), [("list", USERS[NORA])])  # her lists at once
                self.assertIs(self.data.api, self.data.profiles.account(HOME).api)
                await self.call("media_pause", "room-alpha")  # still Huset's music, and its controls
                self.assertEqual(self.sent("login"), [])
                await self.start()
                self.assertEqual(self.sent("login", "room", "play"), [
                    ("login", USERS[NORA]), ("room", "room-alpha"), ("play", USERS[NORA], USERS[NORA])])
                self.music = None
                self.data.start = None
                await self.settled()
                await self.choose(HOME)

    async def test_a_change_that_fails_says_why_and_nothing_else_happens(self):
        for error, reason in (("login_rejected", "needs_phone"), ("login_timeout", "timeout"),
                              ("login_failed", "failed"), ("talk_in_progress", "talk_in_progress"),
                              ("login_superseded", "superseded")):
            with self.subTest(error=error):
                self.log.clear()
                self.saved = set(USERS.values())
                self.data.profiles._saved = None
                self.login = error
                answer = await self.choose(NORA)
                self.assertEqual((answer["ok"], answer["phase"], answer["reason"], answer["chosen"], answer["playing"]),
                                 (False, "failed", reason, HOME, HOME))
                self.assertEqual(self.wall("phase", "reason"), ("failed", reason))
                self.assertEqual(self.sent("login"), [("login", USERS[NORA])])  # one try
        self.assertIs(self.data.api, self.data.profiles.account(HOME).api)
        self.data.profiles._failure_seen()
        self.assertEqual(self.wall("phase", "reason"), ("ready", None))

    async def test_a_lost_answer_is_read_from_the_speaker_and_never_sent_again(self):
        self.login = "done, then lost"
        self.assertEqual((await self.choose(NORA))["playing"], NORA)
        self.login = "lost"
        answer = await self.choose(EMIL)
        self.assertEqual((answer["ok"], answer["reason"], answer["playing"]), (False, "unknown", NORA))
        self.assertEqual(self.sent("login"), [("login", USERS[NORA]), ("login", USERS[EMIL])])

    async def test_the_newest_of_two_presses_wins(self):
        self.login_gate = asyncio.Event()
        first = asyncio.ensure_future(self.choose(NORA))
        await self.until(lambda: self.sent("login"))
        second = asyncio.ensure_future(self.choose(EMIL))
        again = asyncio.ensure_future(self.choose(EMIL))
        # It does not wait for the first: Speakers ends that login.
        await self.until(lambda: len(self.sent("login")) == 2)
        self.assertEqual(self.wall("phase", "chosen"), ("switching", EMIL))
        self.login_gate.set()
        first, second, again = await first, await second, await again
        self.assertEqual((first["ok"], first["reason"]), (False, "superseded"))
        self.assertEqual((second["ok"], again["ok"], second["playing"]), (True, True, EMIL))
        self.assertEqual(len(self.sent("login")), 2)
        self.assertFalse(self.data.start_lock.locked())

    async def test_an_older_press_that_waited_does_not_replace_the_newer_when_music_begins(self):
        async with self.data.start_lock:
            first = asyncio.ensure_future(self.choose(NORA))
            await self.until(lambda: self.wall("chosen") == (NORA,))
            second = asyncio.ensure_future(self.choose(EMIL))
            await self.until(lambda: self.wall("chosen") == (EMIL,))
            self.music = "playing"
            await self.data.rooms.async_refresh()
        first, second = await first, await second
        self.assertEqual((first["ok"], first["reason"]), (False, "superseded"))
        self.assertEqual((second["ok"], second["phase"], second["chosen"]), (True, "next_start", EMIL))
        self.assertEqual(self.wall("chosen", "playing", "phase"), (EMIL, HOME, "next_start"))
        self.assertEqual(self.sent("login"), [])

    async def test_a_choice_made_while_a_start_logs_in_somebody_else_stands(self):
        await self.choose(EMIL)
        self.music = "paused"
        await self.settled()
        await self.choose(HOME)
        self.login_gate = asyncio.Event()
        start = asyncio.ensure_future(self.start())
        await self.until(lambda: ("login", USERS[HOME]) in self.log)
        self.assertEqual((await self.choose(NORA))["chosen"], NORA)
        self.login_gate.set()
        await start
        await self.settled()
        self.assertEqual(self.sent("play"), [("play", USERS[HOME], USERS[HOME])])
        self.assertEqual(self.wall("chosen", "playing"), (NORA, HOME))
        await self.start("spotify:track:" + "B" * 22)
        self.assertEqual(self.sent("play")[-1], ("play", USERS[NORA], USERS[NORA]))

    async def test_next_while_the_login_is_on_its_way_does_not_end_in_silence(self):
        # The login ends the music that next was pressed for. The song it was made for is then what there is to hear.
        for service in ("media_next_track", "media_previous_track"):
            with self.subTest(service):
                self.user, self.music, self.login_gate = USERS[HOME], "playing", asyncio.Event()
                await self.settled()
                await self.choose(NORA)
                self.log.clear()
                start = asyncio.ensure_future(self.start())
                await self.until(lambda: self.sent("login"))
                await self.call(service, "room-alpha")
                self.login_gate.set()
                await start
                self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_read_on_its_way_ends_when_the_home_is_unloaded(self):
        await self.on_its_way(lambda: self.hass.config_entries.async_unload(HOME))

    async def test_a_read_on_its_way_ends_when_home_assistant_stops(self):
        await self.on_its_way(lambda: self.hass.async_stop(force=True))

    async def test_who_waits_for_a_login_that_closes_is_told_and_goes_on(self):
        api, asked = self.data.profiles.account(EMIL).api, asyncio.Event()

        async def token():
            asked.set()
            await asyncio.Event().wait()

        with patch.object(api._session, "async_ensure_token_valid", token):
            waits = [asyncio.ensure_future(api.playback_state()) for _ in range(2)]
            await asyncio.wait_for(asked.wait(), 5)
            await self.hass.config_entries.async_unload(EMIL)
            for answer in await asyncio.wait_for(asyncio.gather(*waits, return_exceptions=True), 5):
                self.assertIsInstance(answer, SpotifyApiError)

    async def on_its_way(self, end):
        """A shared read outlives whoever asked for it, but not the home: it would begin on a closed web session."""
        api, asked, gate = self.data.profiles.playing_account.api, asyncio.Event(), asyncio.Event()

        async def token():
            asked.set()
            await gate.wait()

        with patch.object(api._session, "async_ensure_token_valid", token):
            self.data.coordinator._read_started_at = None
            self.data.coordinator.async_request_account_read()
            await asyncio.wait_for(asked.wait(), 5)
            reads = list(api._inflight.values())
            self.assertTrue(reads)
            with self.assertNoLogs("custom_components.podconnect", "ERROR"):
                await end()
                gate.set()
                await asyncio.wait(reads, timeout=5)
                await asyncio.sleep(0.05)
        self.assertEqual(self.loop_errors, [])
        self.assertTrue(all(read.cancelled() for read in reads))

    async def test_a_start_taken_back_during_the_login_says_so_to_who_asks(self):
        for newer in ("pause", "song"):
            with self.subTest(newer=newer):
                self.user, self.music, self.login_gate = USERS[HOME], "playing", asyncio.Event()
                await self.settled()
                await self.choose(NORA)
                self.log.clear()
                start = asyncio.ensure_future(self.call(
                    "play_media", "room-alpha", media_content_type="music", media_content_id=SONG,
                    extra={"tell_withdrawn": True}))
                await self.until(lambda: self.sent("login"))
                other = "spotify:track:" + "B" * 22
                press = asyncio.ensure_future(
                    self.call("media_pause", "room-alpha") if newer == "pause" else self.start(other))
                await asyncio.sleep(0.05)
                self.login_gate.set()
                self.assertEqual(await self.refused(start), ("superseded", {"outcome": "nothing_happened"}))
                await press
                self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA])] + (
                    [] if newer == "pause" else [("play", USERS[NORA], USERS[NORA])]))

    async def test_somebody_who_cannot_be_chosen_is_refused_without_a_call(self):
        self.saved.discard(USERS[NORA])
        await self.data.profiles._name()
        self.assertEqual((await self.choose(NORA))["reason"], "needs_phone")
        self.hass.config_entries.async_get_entry(EMIL).async_start_reauth(self.hass)
        await self.hass.async_block_till_done()
        self.assertEqual((await self.choose(EMIL))["reason"], "needs_login")
        self.assertEqual(self.sent("login"), [])
        self.assertEqual([p["state"] for p in self.wall()["profiles"]], ["ready", "needs_phone", "needs_login"])

    async def test_an_older_speakers_keeps_the_home_as_it_was(self):
        self.old_speakers = True
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.assertEqual([p["state"] for p in self.wall()["profiles"]], ["ready", "needs_update", "needs_update"])
        self.assertEqual((await self.choose(NORA))["reason"], "needs_update")
        self.phones[USERS[HOME]] = self.player("phone")
        self.log.clear()
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("play", USERS[HOME], USERS[HOME])])

    # --- never take somebody's music ---
    async def test_nobody_loses_the_music_they_listen_to_elsewhere(self):
        phone, ours = self.player("phone"), self.player(ENGINE)
        for name, state, status, code in (
            ("on a phone", phone, 200, "profile_plays_elsewhere"),
            ("no device", {**phone, "device": None}, 200, "profile_unconfirmed"),
            ("device without id", {**phone, "device": {"id": None}}, 200, "profile_unconfirmed"),
            ("unreadable", {"device": {"id": "phone"}}, 200, "profile_unconfirmed"),
            ("error", None, 503, "profile_unconfirmed"),
            ("paused phone", self.player("phone", False), 200, None),
            ("our speaker", ours, 200, None),
            ("nothing", None, 200, None),
            ("pause in calls", None, 429, "profile_unconfirmed"),
        ):
            for who in (HOME, NORA):
                with self.subTest(name=name, who=who):
                    profiles_ = self.data.profiles
                    self.data.start = None
                    self.phones.clear()
                    self.player_status = 200
                    profiles_.account(HOME).api._rate_limited_until = None
                    await self.choose(who)
                    await self.settled()
                    if state:
                        self.phones[USERS[who]] = state
                    self.player_status = status
                    self.log.clear()
                    api = self.data.api
                    if code:
                        refused = await self.refused(self.start())
                        self.assertEqual((refused[0], refused[1]["outcome"]), (code, "nothing_happened"))
                        self.assertEqual(refused[1]["name"], "Account Alpha" if who == HOME else "Nora")
                        profiles_.account(HOME).api._rate_limited_until = None
                        with self.assertRaises(ProfileRefused):
                            await api.transfer(ENGINE)
                    else:
                        await self.start()
                        await api.transfer(ENGINE)
                    self.assertEqual(len(self.sent("play")), 0 if code else 2)
                    profiles_.account(HOME).api._rate_limited_until = None
        self.assertEqual(self.wall("chosen"), (NORA,))

    async def test_a_chosen_person_who_listens_elsewhere_is_asked_before_the_login(self):
        self.music = "playing"
        await self.settled()
        await self.choose(NORA)
        self.phones[USERS[NORA]] = self.player("car")
        self.log.clear()
        self.assertEqual((await self.refused(self.start()))[0], "profile_plays_elsewhere")
        self.assertEqual(self.sent("login", "room", "play"), [])
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, HOME, "next_start"))
        self.phones.clear()
        await self.start()
        self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_resume_from_nothing_does_not_take_a_phones_music(self):
        self.phones[USERS[HOME]] = self.player("phone")
        self.assertEqual((await self.refused(self.call("media_play", "room-alpha")))[0], "profile_plays_elsewhere")
        self.assertEqual(self.sent("control"), [])

    async def test_moving_a_phones_music_here_asks_before_the_room_is_changed(self):
        self.phones[USERS[HOME]] = self.player("phone")
        await self.data.coordinator.async_refresh()
        await self.settled()
        self.log.clear()
        move = {"config_entry_id": HOME, "kind": "configured_alias", "target_id": "room-beta"}
        code, details = await self.refused(self.hass.services.async_call(
            "podconnect", "move_playback", move, blocking=True, return_response=True))
        self.assertEqual((code, details["outcome"]), ("profile_plays_elsewhere", "nothing_happened"))
        self.assertEqual(self.sent("room", "play"), [])

    async def test_a_pause_during_the_last_look_wins(self):
        self.player_gate = asyncio.Event()
        start = asyncio.ensure_future(self.start())
        await self.until(lambda: self.sent("read"))
        await self.call("media_pause", "room-alpha")
        self.player_gate.set()
        await start
        self.assertEqual(self.sent("play"), [])

    async def test_the_engine_entity_logs_in_only_for_a_song_it_can_play(self):
        engine = entity_registry.async_get(self.hass).async_get_entity_id(
            "media_player", "podconnect", f"{HOME}_{ENGINE}")

        async def play(what):
            await self.hass.services.async_call("media_player", "play_media", {
                "entity_id": engine, "media_content_type": "music", "media_content_id": what}, blocking=True)

        self.music = "paused"
        await self.settled()
        await self.choose(NORA)
        self.log.clear()
        with self.assertRaises(HomeAssistantError):
            await play("no such song")
        self.assertEqual(self.sent("login"), [])
        self.assertEqual((self.music, self.sent("list")), ("paused", [("list", USERS[NORA])]))
        # What Speakers does with the start itself is test_media_player_native_owner's.
        ready = patch.object(media_player, "start_guards", return_value=(lambda: True, AsyncMock()))
        owners = []

        async def native(_uri, source):
            coordinator = self.data.coordinator
            owners.append((source[2] is self.data.profiles.account(NORA).api,
                           source[7:9] == (coordinator.owner_epoch, coordinator.poll_sequence),
                           self.data.observations.playback(HOME)["ok"]))
            return False

        with ready, patch.object(media_player.PodConnectMediaPlayer, "_native_selected_content", side_effect=native):
            await play(SONG)
        self.assertEqual(self.sent("login"), [("login", USERS[NORA])])
        self.assertEqual(owners, [(True, True, True)])  # offered with Nora's login and a fresh look at her account
        self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    # --- the engine is the truth ---
    async def test_a_start_whose_login_fails_leaves_the_old_music(self):
        self.music = "playing"
        await self.settled()
        await self.choose(NORA)
        for error, outcome in (("login_failed", "nothing_happened"), ("lost", "unknown")):
            self.login = error
            self.log.clear()
            await self.choose(NORA)
            code, details = await self.refused(self.start())
            self.assertEqual((code, details["outcome"]), ("profile_login_failed", outcome))
            self.assertEqual(self.sent("room", "play"), [])
            self.assertEqual(self.wall("chosen", "playing", "phase"), (HOME, HOME, "failed"))
            self.assertEqual(self.music, "playing")

    async def test_a_phone_that_takes_the_speaker_after_the_login_stops_the_start(self):
        self.music = "paused"
        await self.settled()
        await self.choose(NORA)

        async def phone():
            self.user, self.music = USERS[EMIL], "playing"
            await self.data.rooms.async_refresh()
            return {"binding": {}, "aliases": []}

        self.data.speakers.aliases = phone
        with patch.object(self.data.speakers, "move", return_value=None):
            code, _ = await self.refused(self.start())
        self.assertEqual(code, "profile_login_failed")
        self.assertEqual(self.sent("play"), [])
        await self.settled()
        self.assertEqual(self.wall("playing", "chosen"), (EMIL, EMIL))

    async def test_whoever_changes_the_login_podconnect_follows_without_a_command(self):
        self.user = USERS[NORA]
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, NORA, "ready"))
        self.user, self.music = "somebody-else", "playing"
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (HOME, "guest"))
        self.assertIs(self.data.api, self.data.profiles.account(HOME).api)
        self.assertEqual((await self.refused(self.start()))[0], "other_account_playing")
        self.assertEqual(self.sent("login", "play"), [])
        self.music = None  # The guest has stopped: the speaker is Huset's again when Huset starts.
        await self.settled()
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME])])

    async def test_a_rooms_answer_from_before_the_login_does_not_undo_it(self):
        self.rooms_gate = gate = asyncio.Event()
        old = asyncio.ensure_future(self.data.rooms.async_refresh())
        await asyncio.sleep(0.05)
        self.rooms_gate = None
        await self.choose(NORA)
        gate.set()
        await old
        self.assertEqual(self.wall("playing"), (NORA,))

    async def test_the_song_a_login_ends_is_never_shown_as_a_strangers(self):
        seen = []

        def note(event):
            state = event.data["new_state"]
            if state.entity_id == self.entity_id("room-alpha"):
                seen.append((state.attributes["podconnect_account"], state.attributes.get("media_content_id")))

        self.music = "playing"
        await self.settled()
        await self.choose(NORA)
        stop = self.hass.bus.async_listen("state_changed", note)
        await self.start("spotify:track:" + "B" * 22)
        await self.settled()
        stop()
        self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])
        self.assertTrue(seen)
        self.assertNotIn("other", [account for account, _ in seen])
        self.assertEqual(seen[-1], ("unknown", None))
        # A row read before the engine's account changed: one of us, never a stranger.
        row = {"source": "spotify", "account_sha256": sha(USERS[HOME])}
        self.assertEqual(row_account(self.home, row), "unknown")
        self.assertEqual(row_account(self.home, {**row, "account_sha256": sha("somebody")}), "other")

    async def test_the_same_song_as_somebody_else_is_a_new_start(self):
        self.player_gate = asyncio.Event()
        first = asyncio.ensure_future(self.start())
        await self.until(lambda: self.sent("read"))
        await self.choose(NORA)
        second = asyncio.ensure_future(self.start())
        await asyncio.sleep(0.05)
        self.player_gate.set()
        await first
        await second
        self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_read_of_the_last_account_is_never_shown_as_the_next(self):
        coordinator = self.data.coordinator
        self.player_gate = asyncio.Event()
        self.phones[USERS[HOME]] = self.player("phone-of-home")
        self.log.clear()
        read = asyncio.ensure_future(coordinator.async_refresh())
        await self.until(lambda: self.sent("read"))
        press = asyncio.ensure_future(self.choose(NORA))
        await asyncio.sleep(0.1)
        self.player_gate.set()
        await read
        await press
        await self.settled()
        self.assertEqual(self.sent("read")[-1], ("read", USERS[NORA]))
        self.assertNotIn("phone-of-home", str(coordinator.data))

    async def test_a_late_list_is_never_shown_as_the_next_persons(self):
        gate, spotify = asyncio.Event(), self.spotify

        async def slow(user, path, method, body):
            if path.startswith("/spotify/me/top"):
                self.log.append(("list", user))
                await gate.wait()
                return web.json_response({"items": []})
            return await spotify(user, path, method, body)

        self.spotify = slow
        self.music = "playing"
        await self.settled()
        late = asyncio.ensure_future(self.hass.services.async_call(
            "podconnect", "top_tracks", {"config_entry_id": HOME}, blocking=True, return_response=True))
        await self.until(lambda: self.sent("list"))
        await self.choose(NORA)
        gate.set()
        with self.assertRaises(HomeAssistantError):
            await late

    # --- one home, one quota ---
    async def test_spotifys_pause_is_for_the_whole_home_and_one_persons_answer_does_not_end_it(self):
        home, nora = (self.data.profiles.account(p).api for p in (HOME, NORA))
        self.assertIs(home.budget, nora.budget)
        nora._note_rate_limited("60")
        self.assertGreater(home.rate_limit_remaining(), 50)
        nora._note_not_rate_limited()
        self.assertGreater(home.rate_limit_remaining(), 50)
        with self.assertRaises(SpotifyApiError):
            await home.top_tracks()
        self.assertEqual(self.log, [])

    async def test_a_login_that_ends_asks_that_person(self):
        nora = self.data.profiles.account(NORA)
        with patch.object(nora.session, "async_ensure_token_valid", side_effect=profiles.OAuth2TokenRequestReauthError(
            request_info=None, history=(), status=400, domain="podconnect")):
            self.assertEqual((await self.choose(NORA))["reason"], "needs_login")
            await self.hass.async_block_till_done()
            with self.assertRaises(SpotifyApiError):
                await nora.api.top_tracks()
        flows = self.hass.config_entries.flow.async_progress()
        self.assertEqual({flow["context"]["entry_id"] for flow in flows}, {NORA})
        self.assertEqual(self.sent("login"), [])

    # --- the loan ---
    async def expire(self):
        self.data.profiles._loan_timer.cancel()
        self.data.profiles._loan_over()
        await self.until(lambda: self.data.profiles._trying is None)
        await self.settled()

    async def test_the_speaker_is_husets_again_half_an_hour_after_the_last_sound(self):
        await self.choose(NORA)
        clock = self.data.profiles
        self.assertAlmostEqual(clock._loan_timer.when() - self.hass.loop.time(), 1800, delta=5)
        self.music = "playing"
        await self.settled()
        self.assertIsNone(clock._loan_timer)  # never while it plays
        self.assertIsNone(self.wall()["loan_until"])
        self.music, self.radio = None, True  # Radio is nobody's.
        await self.settled()
        self.assertIsNotNone(clock._loan_timer)
        first = clock._loan_timer
        await self.settled()
        self.assertIs(clock._loan_timer, first)  # A read is not a sound.
        self.speakers_down = True
        await self.settled()
        self.assertIsNone(clock._loan_timer)  # No answer is not silence.
        self.speakers_down = False
        await self.settled()
        self.login = "login_timeout"
        self.log.clear()
        await self.expire()
        self.assertEqual(self.sent("login"), [("login", USERS[HOME])])
        self.assertEqual(self.wall("chosen", "playing", "phase", "reason"), (NORA, NORA, "failed", "timeout"))
        self.assertAlmostEqual(clock._loan_timer.when() - self.hass.loop.time(), 1800, delta=5)
        self.login = None
        await self.expire()
        self.assertEqual(self.wall("chosen", "playing", "phase"), (HOME, HOME, "ready"))
        self.assertIsNone(clock._loan_timer)

    async def test_music_that_begins_as_the_loan_ends_plays_on(self):
        await self.choose(NORA)
        async with self.data.start_lock:
            self.data.profiles._loan_timer.cancel()
            self.data.profiles._loan_over()
            self.music = "playing"
            await self.data.rooms.async_refresh()
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, NORA, "ready"))
        self.assertEqual(len(self.sent("login")), 1)

    # --- who belongs to the home ---
    async def test_somebody_who_leaves_is_forgotten_by_the_speaker(self):
        await self.choose(NORA)
        await self.hass.config_entries.async_remove(NORA)
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.assertEqual(self.sent("login")[-1], ("login", USERS[HOME]))
        self.assertEqual(self.lists[-1], {"accounts": [sha(USERS[HOME]), sha(USERS[EMIL])],
                                          "forget": [sha(USERS[NORA])]})
        self.lists.clear()
        self.speakers_down = True
        await self.settled()
        await self.hass.config_entries.async_remove(EMIL)
        await self.settled()
        self.assertEqual(self.lists, [])
        self.speakers_down = False
        await self.settled()
        self.assertEqual(self.lists, [{"accounts": [sha(USERS[HOME])], "forget": [sha(USERS[EMIL])]}])
        self.assertIsNone(self.wall())
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.assertEqual(self.lists[1:], [{"accounts": [sha(USERS[HOME])]}])  # Nobody is forgotten twice.

    async def test_somebody_who_leaves_while_the_speaker_is_away_is_off_it_when_it_is_back(self):
        await self.choose(NORA)
        self.speakers_down = True
        await self.settled()
        await self.hass.config_entries.async_remove(NORA)
        await self.settled()
        self.assertEqual(self.sent("login"), [("login", USERS[NORA])])
        self.speakers_down = False
        await self.settled()
        await self.settled()
        self.assertEqual(self.sent("login")[1:], [("login", USERS[HOME])])
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.assertEqual(self.lists[-1]["forget"], [sha(USERS[NORA])])

    async def leave_during(self, change):
        self.log.clear()
        self.login_gate = asyncio.Event()
        change = asyncio.ensure_future(change)
        await self.until(lambda: self.sent("login"))
        await self.hass.config_entries.async_remove(NORA)
        await asyncio.sleep(0.1)
        self.login_gate.set()
        answer = await change
        await self.settled()
        self.assertEqual(self.sent("login"), [("login", USERS[EMIL])])
        self.assertEqual(self.wall("chosen", "playing"), (EMIL, EMIL))
        self.assertEqual(self.lists[-1]["forget"], [sha(USERS[NORA])])
        return answer

    async def test_somebody_who_leaves_does_not_undo_a_press_on_its_way(self):
        await self.choose(NORA)
        self.assertTrue((await self.leave_during(self.choose(EMIL)))["ok"])

    async def test_somebody_who_leaves_does_not_undo_a_start_on_its_way(self):
        await self.choose(NORA)
        self.music = "paused"
        await self.settled()
        await self.choose(EMIL)
        await self.leave_during(self.start())
        self.assertEqual(self.sent("play"), [("play", USERS[EMIL], USERS[EMIL])])

    async def restart(self, meanwhile=None):
        await self.hass.config_entries.async_unload(HOME)
        if meanwhile:
            meanwhile()
        await self.hass.config_entries.async_setup(HOME)
        await self.settled()

    async def test_somebody_who_left_while_the_speaker_was_away_is_off_it_after_a_restart(self):
        await self.choose(NORA)
        self.speakers_down = True
        await self.settled()
        await self.hass.config_entries.async_remove(NORA)
        await self.settled()
        self.log.clear()
        await self.restart(lambda: setattr(self, "speakers_down", False))
        await self.settled()
        self.assertEqual(self.sent("login"), [("login", USERS[HOME])])
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.assertEqual(self.lists[-1]["forget"], [sha(USERS[NORA])])

    async def test_a_loan_has_half_an_hour_after_a_restart(self):
        await self.choose(NORA)
        self.lists.clear()
        await self.restart()
        self.assertEqual(self.wall("chosen", "playing"), (NORA, NORA))
        self.assertAlmostEqual(self.data.profiles._loan_timer.when() - self.hass.loop.time(), 1800, delta=5)
        self.assertEqual(len(self.lists), 1)  # The people of the home are told once per start.

    async def test_somebody_who_was_turned_off_first_is_forgotten_too(self):
        await self.hass.config_entries.async_set_disabled_by(NORA, ConfigEntryDisabler.USER)
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.lists.clear()
        await self.hass.config_entries.async_remove(NORA)
        await self.settled()
        self.assertEqual(self.lists, [{"accounts": [sha(USERS[HOME]), sha(USERS[EMIL])],
                                       "forget": [sha(USERS[NORA])]}])

    async def test_somebody_who_is_turned_off_keeps_the_login(self):
        await self.hass.config_entries.async_set_disabled_by(NORA, ConfigEntryDisabler.USER)
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.assertEqual(self.lists[-1], {"accounts": [sha(USERS[p]) for p in (HOME, NORA, EMIL)]})
        self.assertEqual([p["id"] for p in self.wall()["profiles"]], [HOME, EMIL])

    async def test_nobody_is_named_in_the_log(self):
        with self.assertLogs(level=logging.DEBUG) as logs:
            logging.getLogger("custom_components.podconnect").setLevel(logging.DEBUG)
            await self.choose(NORA)
            self.login = "login_failed"
            await self.choose(EMIL)
            self.login = None
            await self.start()
        ours = [r.getMessage() for r in logs.records if r.name.startswith("custom_components.podconnect")]
        self.assertTrue(ours)
        self.assertNotRegex("\n".join(ours), "|".join((*USERS.values(), "Nora", "Emil", "[0-9a-f]{64}")))


class WhoseAccountTests(unittest.TestCase):
    def test_only_accounts_says_which_account_is_ours(self):
        folder = pathlib.Path(__file__).parents[2] / "custom_components/podconnect"
        allowed = {"accounts.py", "profiles.py", "config_flow.py"}
        found = {
            (path.name, line.strip())
            for path in folder.glob("*.py")
            if path.name not in allowed
            for line in path.read_text().splitlines()
            if re.search(r"(?:entry|config)\.unique_id", line)
        }
        self.assertEqual(found, {
            ("__init__.py", "entry.unique_id,"),  # which entry this is, not who plays
            ("targets.py", 'and entry.unique_id == f"{entry_id}_{target_id}"'),  # an entity
        })


class NoAnswerTests(World):
    """Several accounts. The engine is busy for a moment (Speakers waits three seconds for it), or Speakers does not
    answer: no room shows Spotify then. That is not »nothing plays«, and no login is sent."""

    GUEST = "somebody-else"

    async def unheard(self, engine):
        """A guest's music has just begun on a quiet speaker, and nobody can say so."""
        self.user, self.music, self.engine_state = self.GUEST, None, None
        await self.settled()
        self.user, self.music, self.engine_state = self.GUEST, "playing", engine
        self.log.clear()

    async def test_a_start_waits_for_an_answer(self):
        for engine in ("busy", "rooms down"):
            with self.subTest(engine=engine):
                await self.unheard(engine)
                code, placeholders = await self.refused(self.start())
                self.assertEqual((code, placeholders["outcome"]), ("profile_login_failed", "nothing_happened"))
                self.assertEqual((self.sent("login", "play"), self.music), ([], "playing"))
                self.data.start = None

    async def test_a_guest_who_began_a_moment_ago_plays_on(self):
        await self.unheard(None)
        self.assertEqual((await self.refused(self.start()))[0], "other_account_playing")
        self.assertEqual((self.sent("login", "play"), self.music), ([], "playing"))

    async def test_a_press_waits_for_an_answer(self):
        for engine in ("busy", "rooms down"):
            with self.subTest(engine=engine):
                await self.unheard(engine)
                answer = await self.choose(NORA)
                self.assertEqual((answer["ok"], answer["reason"]), (False, "failed"))
                self.assertEqual((self.sent("login"), self.music), ([], "playing"))
        await self.unheard(None)
        self.assertTrue((await self.choose(NORA))["ok"])  # The next start is hers.
        self.assertEqual((self.sent("login"), self.music, self.wall("chosen")), ([], "playing", (NORA,)))

    async def test_a_loan_does_not_end_on_no_answer(self):
        self.user, self.music = USERS[NORA], None
        await self.settled()
        self.music, self.engine_state = "playing", "busy"
        self.log.clear()
        self.data.profiles._loan_over()
        await self.hass.async_block_till_done()
        await self.until(lambda: self.data.profiles._trying is None)
        self.assertEqual((self.sent("login"), self.music), ([], "playing"))
        self.assertEqual(self.wall("phase")[0], "ready")

    async def test_a_speaker_nobody_is_logged_in_on_gets_the_login(self):
        self.engine_state = "nobody"
        await self.settled()
        self.log.clear()
        self.after_login = lambda: setattr(self, "engine_state", None)
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME])])


if __name__ == "__main__":
    unittest.main()

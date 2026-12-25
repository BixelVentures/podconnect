"""A whole evening in a house with three Spotify accounts: people press, leave, come back and take over.

The world below is what Speakers and Spotify promise (one engine, one login). Whatever order things happen in, a song is
only sent as the person the engine is logged in as, never while that person listens elsewhere, choosing never ends the
music, and the wall ends up showing the engine's truth.
"""

import asyncio
import hashlib
import os
import random
import unittest

import test_room_player as rooms
import test_targets as fixture
from aiohttp import web
from homeassistant.config_entries import ConfigEntry
from homeassistant.exceptions import HomeAssistantError

HOME = "account-alpha"
PEOPLE = {HOME: "huset", "entry-nora": "nora", "entry-emil": "emil"}
ENGINE = "spotify-one"
SEEDS = int(os.environ.get("HOUSE_SEEDS", "6"))


def sha(user):
    return hashlib.sha256(user.encode()).hexdigest()


class HouseTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = ENGINE
    knows_accounts = True
    account_overrides = {HOME: "huset"}
    for _name in ("_cleanup", "_task", "_writes", "entity_id", "call"):
        locals()[_name] = getattr(rooms.RoomPlayerFrameworkTests, _name)
    del _name

    huset = HOME  # whose login the speaker goes back to

    async def asyncSetUp(self):
        self.user, self.saved, self.family = "huset", {"huset", "nora", "emil"}, None
        self.music = None  # {"room", "state", "uri"}: what the engine plays
        self.radio, self.room, self.incarnation = None, "room-alpha", 1
        self.out = set()  # who listens on a phone or in a car
        self.login = "ok"  # how the next logins go
        self.may_end = False  # a start or a phone may end the music; a choice may not
        self.wrong, self.plays, self.logins, self.unreadable = [], [], 0, False
        self.random = random.Random(0)
        self.calls, self.asked = [], []
        await fixture.TargetFrameworkTests.asyncSetUp(self)
        await self.hass.config_entries.async_remove("account-beta")
        for entry_id, user in PEOPLE.items():
            if entry_id != HOME:
                await self.hass.config_entries.async_add(self.person(entry_id, user))
        home = self.hass.config_entries.async_get_entry(HOME)
        token = {**home.data["token"], "access_token": "huset"}
        self.hass.config_entries.async_update_entry(home, data={**home.data, "token": token})
        await self.settled()

    def person(self, entry_id, user):
        base = self.hass.config_entries.async_get_entry(HOME)
        return ConfigEntry(
            domain="podconnect", entry_id=entry_id, version=2, minor_version=1, source="user", title=user.title(),
            unique_id=user, discovery_keys={}, subentries_data=None, options={},
            data={**base.data, "token": {**base.data["token"], "access_token": user}, "home_entry_id": HOME},
        )

    async def settled(self):
        await self.hass.async_block_till_done()
        await self.data.rooms.async_refresh()
        await self.hass.async_block_till_done()

    @property
    def data(self):
        return self.hass.config_entries.async_get_entry(HOME).runtime_data

    def wall(self):
        return self.hass.states.get(self.entity_id("room-alpha")).attributes.get("podconnect_profiles")

    # --- the world ---
    def rows(self):
        out = []
        for room in ("room-alpha", "room-beta"):
            row = {"id": room, "homepod_id": "saved-output-" + room[5:], "name": room, "state": "idle", "source": "",
                   "playing": False, "volume": 10, "alias": room != "room-alpha"}
            if room == "room-alpha" and self.user:
                row["engine_account_sha256"] = sha(self.user)
            if self.radio == room:
                row.update(state="playing", source="radio", playing=True)
            elif self.music and self.music["room"] == room:
                row.update(state=self.music["state"], source="spotify", playing=self.music["state"] == "playing",
                           account_sha256=sha(self.user), track={"uri": self.music["uri"]})
            out.append(row)
        return {"rooms": out}

    def account_reply(self):
        family = self.family or []
        return {"account_sha256": sha(self.user), "ready": True, "persisted": sha(self.user) in family,
                "saved": sorted(sha(u) for u in self.saved if sha(u) in family) if len(family) > 1 else []}

    async def _backend(self, request):
        path, method = request.path, request.method
        self.asked.append(path)
        await asyncio.sleep(self.random.choice((0, 0, 0.001, 0.004)))
        if path == "/api/rooms":
            return web.json_response(self.rows())
        if path == "/api/accounts":
            told = await request.json()
            self.family, gone = told["accounts"], told.get("forget", [])
            if set(self.family) & set(gone):
                return web.json_response({"error": "invalid_request"}, status=400)
            self.saved = {u for u in self.saved if sha(u) not in gone}  # nobody else loses their login
            return web.json_response(self.account_reply())
        if path == "/api/accounts/login":
            return await self.engine_login((await request.json())["account_sha256"])
        if path == "/api/room-control":
            body = await request.json()
            if self.music and self.music["room"] == body["room_id"] and body["action"] in ("pause", "resume"):
                self.music["state"] = "paused" if body["action"] == "pause" else "playing"
            elif self.radio == body["room_id"] and body["action"] == "pause":
                self.radio = None
            else:
                return web.json_response({"ok": False, "error": "room_not_playing"}, status=409)
            return web.json_response({"ok": True, "source": "spotify"})
        if path.startswith("/spotify/"):
            user = request.headers["Authorization"].removeprefix("Bearer ")
            if path == "/spotify/me/player" and method == "GET":
                if self.unreadable:
                    return web.Response(status=503)
                if user in self.out:
                    return web.json_response(self.player("phone"))
                if user == self.user and self.music:
                    return web.json_response(self.player(ENGINE, self.music["state"] == "playing"))
                return web.Response(status=204)
            if path == "/spotify/me/player/play" and method == "PUT":
                uri = (await request.json())["uris"][0]
                if user != self.user:
                    self.wrong.append(f"{uri} sent as {user}, the engine is {self.user}")
                # On the profile the family chose as Huset, only a clear answer from Spotify stops a start.
                chosen_huset = self.huset != HOME and user == PEOPLE[self.huset]
                if user in self.out and not (chosen_huset and self.unreadable):
                    self.wrong.append(f"took the music from {user}")
                self.plays.append((user, uri))
                self.music, self.radio = {"room": self.room, "state": "playing", "uri": uri}, None
                return web.Response(status=204)
            if path == "/spotify/me/player/devices":
                return web.json_response({"devices": []})
            return web.json_response({})
        if path == "/api/room-switch":
            # Each login has its own names for the rooms: what was read before a change is refused after it.
            binding = {"ready": True, "incarnation": f"login-{self.incarnation}", "registry": "fixture-registry"}
            if method == "GET":
                return web.json_response({"binding": {**binding, "room_id": self.room}, "aliases": [
                    {"id": 1, "room_id": "room-alpha", "name": "Alpha"},
                    {"id": 2, "room_id": "room-beta", "name": "Beta"}]})
            body = await request.json()
            if body.get("expected_incarnation", binding["incarnation"]) != binding["incarnation"]:
                return web.json_response({"error": "alias_binding_changed"}, status=409)
            self.room = body["room_id"]
            return web.json_response({"accepted_local": True, "binding": {**binding, "room_id": self.room}})
        return await fixture.TargetFrameworkTests._backend(self, request)

    @staticmethod
    def player(device, playing=True):
        return {"is_playing": playing, "device": {"id": device, "name": device, "is_active": True, "volume_percent": 5},
                "item": {"uri": "spotify:track:" + "P" * 22, "type": "track", "name": "x", "artists": [],
                         "duration_ms": 1000}, "progress_ms": 5, "timestamp": 1}

    async def engine_login(self, digest):
        self.logins += 1
        mode = self.random.choice(("ok", "ok", "ok", "refused", "lost-done", "lost-not")) if self.login == "any" else (
            self.login)
        user = next((u for u in self.saved if sha(u) == digest), None)
        if mode == "refused" and user != self.user:
            self.saved.discard(user)  # Spotify said no: that login is gone until their phone gives a new one.
        if user is None or mode == "refused":
            error = "login_missing" if user is None else "login_rejected"
            return web.json_response({"error": error}, status=409)
        if mode != "lost-not" and user != self.user:
            if self.music and self.music["state"] == "playing" and not self.may_end:
                self.wrong.append(f"choosing ended {self.user}'s music")
            self.user, self.music = user, None
            self.incarnation += 1
        if mode != "ok":
            return web.json_response({"error": "speaker_unavailable"}, status=502)
        return web.json_response(self.account_reply())

    # --- what people do ---
    async def choose(self, person):
        return await self.hass.services.async_call(
            "podconnect", "choose_profile", {"config_entry_id": HOME, "profile_id": person}, blocking=True,
            return_response=True)

    async def start(self, room, letter):
        try:
            await self.call("play_media", room, media_content_type="music",
                            media_content_id="spotify:track:" + letter * 22)
        except HomeAssistantError as err:
            return err

    async def pause(self, room):
        try:
            await self.call("media_pause", room)
        except HomeAssistantError:
            pass

    async def phone(self, user):
        self.incarnation += user != self.user
        self.user, self.radio = user, None
        self.music = {"room": "room-alpha", "state": "playing", "uri": "spotify:track:" + "Q" * 22}
        if self.family and sha(user) in self.family:
            self.saved.add(user)
        self.out.discard(user)
        await self.data.rooms.async_refresh()

    async def leave(self, user):
        self.out ^= {user}

    async def half_an_hour(self):
        profiles = self.data.profiles
        await self.data.rooms.async_refresh()
        if self.data.start is not None and self.data.start.sent_at is not None:
            self.data.start.sent_at -= 1800
        if profiles._loan_timer is not None:
            profiles._loan_timer.cancel()
            profiles._loan_over()
            if profiles._trying is not None:
                await asyncio.wait({profiles._trying[1]})

    async def evening(self, seed):
        dice = self.random = random.Random(seed)
        self.login, self.wrong = "any", []
        story = []
        for _ in range(14):
            acts, self.may_end, sent = [], False, len(self.plays)
            self.unreadable = dice.random() < 0.1
            for _ in range(dice.choice((1, 1, 2, 3))):
                kind = dice.choice(("choose", "choose", "choose", "start", "start", "pause", "phone", "leave", "leave",
                                    "half_an_hour", "radio", "read"))
                if kind == "choose":
                    args = (dice.choice(list(PEOPLE)),)
                    act = self.choose(*args)
                elif kind == "start":
                    args = (dice.choice(("room-alpha", "room-beta")), dice.choice("ABCD"))
                    act, self.may_end = self.start(*args), True
                elif kind == "pause":
                    args = (dice.choice(("room-alpha", "room-beta")),)
                    act = self.pause(*args)
                elif kind == "phone":
                    args = (dice.choice(("huset", "nora", "emil", "guest")),)
                    act, self.may_end = self.phone(*args), True
                elif kind == "leave":
                    args = (dice.choice(("huset", "nora", "emil")),)
                    act = self.leave(*args)
                elif kind == "half_an_hour":
                    args, act = (), self.half_an_hour()
                elif kind == "radio":
                    args, self.radio = (), dice.choice(("room-beta", None))
                    if self.radio and self.music and self.music["room"] == self.radio:
                        self.music = None  # A room has one sound.
                    act = asyncio.sleep(0)
                else:
                    args, act = (), self.data.rooms.async_refresh()
                acts.append((kind, args))
                acts[-1] += (asyncio.ensure_future(act),)
            story.append([(kind, args) for kind, args, _ in acts])
            async with asyncio.timeout(20):
                results = await asyncio.gather(*(task for _, _, task in acts), return_exceptions=True)
            for result in results:
                # A start may be refused, but then it says why.
                if isinstance(result, HomeAssistantError) and result.translation_key:
                    continue
                if isinstance(result, BaseException):
                    raise AssertionError(f"seed {seed}: {story[-1]}") from result
            await self.settled()
            wall = self.wall()
            truth = next((i for i, u in PEOPLE.items() if u == self.user), "guest")
            where = f"seed {seed}, after {story}: engine {self.user}, wall {wall}"
            self.assertEqual(self.wrong, [], where)
            self.assertLessEqual(len(self.plays) - sent, sum(kind == "start" for kind, *_ in acts), where)
            self.assertEqual(wall["playing"], truth, where)
            self.assertNotEqual(wall["phase"], "switching", where)
            self.assertIn(wall["chosen"], PEOPLE, where)
            self.assertEqual(self.data.account_key, wall["chosen"], where)
            self.assertFalse(self.data.start_lock.locked(), where)
        # Whatever happened: with everybody home and Spotify answering, a choice and a start work, and it is given back.
        self.login, self.unreadable, self.radio, self.music, self.may_end = "ok", False, None, None, True
        self.out.clear()
        await self.settled()
        for profile, user in PEOPLE.items():  # Whom the wall asks for their phone plays here once from it.
            asked = {p["id"] for p in self.wall()["profiles"] if p["state"] == "needs_phone"}
            if user not in self.saved or profile in asked:
                await self.phone(user)
                self.music = None
                await self.settled()
        before, answer = self.wall(), await self.choose("entry-nora")
        refused = await self.start("room-beta", "Z")
        await self.settled()
        where = f"seed {seed}, after {story}, then {before}, nora {answer} and a song: {self.wall()}"
        self.assertIsNone(refused, where)
        self.assertEqual(self.plays[-1], ("nora", "spotify:track:" + "Z" * 22), where)
        self.assertEqual((self.wall()["chosen"], self.wall()["playing"]), ("entry-nora", "entry-nora"), where)
        self.music = None
        await self.settled()
        await self.half_an_hour()
        await self.settled()
        where = f"seed {seed}, after {story}, then half an hour of silence: {self.wall()}"
        self.assertEqual((self.wall()["chosen"], self.wall()["playing"], self.user),
                         (self.huset, self.huset, PEOPLE[self.huset]), where)

    async def test_a_home_with_one_account_is_asked_and_told_nothing_new(self):
        for entry_id in ("entry-nora", "entry-emil"):
            await self.hass.config_entries.async_remove(entry_id)
        await self.settled()
        self.assertEqual(self.saved, {"huset"})  # Their logins went with them.
        self.asked, self.out = [], {"huset"}
        self.assertIsNone(self.wall())
        # Today's rule stands: with one account a start takes the music from the family's own phone.
        self.assertIsNone(await self.start("room-alpha", "A"))
        await self.pause("room-alpha")
        await self.data.rooms.async_refresh()
        self.assertEqual(self.plays[-1], ("huset", "spotify:track:" + "A" * 22))
        self.assertEqual([path for path in self.asked if "accounts" in path], [])
        self.assertIsNone(self.wall())

    async def test_no_order_of_events_breaks_the_promises(self):
        first = int(os.environ.get("HOUSE_FIRST", "1"))
        for seed in range(first, first + SEEDS):
            with self.subTest(seed=seed):
                await self.evening(seed)


class ChosenHusetTests(HouseTests):
    """The same evenings where Emil's profile is the kitchen screen's own: »Huset« by the family's choice."""

    huset = "entry-emil"

    async def asyncSetUp(self):
        await super().asyncSetUp()
        home = self.hass.config_entries.async_get_entry(HOME)
        self.hass.config_entries.async_update_entry(home, options={**home.options, "home_profile": sha("emil")})
        await self.settled()

    async def test_nobody_is_refused_while_huset_is_free(self):
        await self.choose("entry-nora")
        for out in ({"nora"}, {"huset"}, {"nora", "huset"}):
            with self.subTest(out=out):
                self.out = out
                self.assertIsNone(await self.start("room-alpha", "ABC"[len(self.plays) % 3]))
                self.assertEqual((self.plays[-1][0], self.wrong), ("emil", []))


if __name__ == "__main__":
    unittest.main()

"""Somebody takes the music along: the kitchen is »Huset« again and offers to go on with the same music there.
Nora's profile is the kitchen screen's own here; Emil and the first account belong to people."""

import asyncio
from unittest.mock import patch

import test_profiles as world
import test_profiles_huset as huset
from aiohttp import web

from custom_components.podconnect import followed
from custom_components.podconnect.config_flow import (
    PodConnectFlowHandler,  # noqa: F401 - registers the flow
)

HOME, NORA, EMIL, USERS = world.HOME, world.NORA, world.EMIL, world.USERS
SONG, NEXT, LATER = (f"spotify:track:{letter * 22}" for letter in "ABC")
MINE, SPOTIFYS = "spotify:playlist:" + "P" * 22, "spotify:playlist:37i9" + "P" * 18
COVER = "https://i.scdn.co/image/cover"


def heard(uri=SONG, at=151_000, context=None, device="car", **more):
    return {
        "is_playing": True,
        "device": {"id": device, "name": "x", "is_active": True, "is_private_session": False, "volume_percent": 5},
        "item": {"uri": uri, "type": "track", "name": f"Song {uri[-1]}", "artists": [{"name": "Band"}],
                 "duration_ms": 243_000, "album": {"images": [{"url": COVER}]}},
        "progress_ms": at, "timestamp": 1, "context": context and {"uri": context, "type": context.split(":")[1]},
        **more,
    }


class FollowedWorld(huset.HusetWorld):
    async def asyncSetUp(self):
        self.queues, self.closed, self.no, self.bodies = {}, set(), {}, []
        for name, value in (("FIRST_S", (0.01,) * 10), ("EVERY_S", 0.03), ("QUIET_S", 0.03)):
            patcher = patch.object(followed, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        await super().asyncSetUp()

    async def spotify(self, user, path, method, body):
        if path == "/spotify/me/player/queue":
            self.log.append(("queue", user))
            queue = self.queues.get(user)
            return web.Response(status=503) if queue is None else web.json_response(queue)
        if path.startswith("/spotify/playlists/"):
            self.log.append(("playlist", user))
            return web.Response(status=404) if path.rsplit("/", 1)[1] in self.closed else web.json_response({"id": "x"})
        if path == "/spotify/me/player/play" and method == "PUT":
            self.bodies.append(body)
            self.log.append(("play", user, self.user))
            return web.Response(status=self.no.get("list" if "context_uri" in body else "songs", 204))
        return await super().spotify(user, path, method, body)

    def offer(self, room="room-alpha"):
        return self.hass.states.get(self.entity_id(room)).attributes.get("podconnect_followed")

    async def leaves(self, person=EMIL, **what):
        """The person's music plays in the kitchen, and then somewhere else."""
        await self.on_speaker(person, "playing")
        self.phones[USERS[person]] = heard(**what)
        self.music = None
        await self.data.rooms.async_refresh()

    async def offered(self, **what):
        await self.leaves(**what)
        await self.until(lambda: self.offer() and self.wall("playing") == (NORA,))
        self.log.clear()
        return self.offer()

    async def go_on(self, offer):
        await self.start("podconnect:followed:" + offer["id"])

    async def gone(self):
        await self.until(lambda: self.offer() is None)

    async def reads(self, person, more=3):
        def count():
            return self.log.count(("read", USERS[person]))
        before = count()
        await self.until(lambda: count() >= before + more)


class OfferTests(FollowedWorld):
    async def test_the_kitchen_is_husets_again_and_offers_the_same_music(self):
        offer = await self.offered()
        self.assertEqual({k: offer[k] for k in ("name", "uri", "title", "artists", "duration_ms", "artwork_url")}, {
            "name": "Emil", "uri": SONG, "title": "Song A", "artists": ["Band"], "duration_ms": 243_000,
            "artwork_url": COVER})
        self.assertEqual(offer["position_ms"], 151_000)
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, NORA, "ready"))
        self.assertIsNone(self.offer("room-beta"))  # Only where the music was.
        self.assertEqual(self.sent("play", "control", "room"), [])  # Nothing begins by itself.

    async def test_nothing_is_kept_in_the_history_or_the_log(self):
        with self.assertLogs("custom_components.podconnect", "DEBUG") as logs:
            offer = await self.offered()
            await self.go_on(offer)
        said = " ".join(logs.output)
        for word in ("Emil", "Song A", SONG, USERS[EMIL]):
            self.assertNotIn(word, said)
        from custom_components.podconnect.room_player import PodConnectRoomPlayer
        self.assertIn("podconnect_followed", PodConnectRoomPlayer._unrecorded_attributes)

    async def test_what_is_no_music_elsewhere_is_not_offered(self):
        device = heard()["device"]
        for name, state in (
            ("paused", heard(is_playing=False)), ("nothing", None), ("here", heard(device=world.ENGINE)),
            ("no device", heard() | {"device": None}), ("a podcast or an advert", heard() | {"item": None}),
            ("a private session", heard() | {"device": {**device, "is_private_session": True}}),
            ("a local file", heard(uri="spotify:local:a:b:c:1")), ("no position", heard() | {"progress_ms": None}),
        ):
            with self.subTest(name=name):
                await self.on_speaker(EMIL, "playing")
                self.phones.clear()
                if state is not None:
                    self.phones[USERS[EMIL]] = state
                self.music = None
                await self.data.rooms.async_refresh()
                await self.reads(EMIL)
                self.assertIsNone(self.offer())
                self.assertEqual(self.wall("playing"), (EMIL,))  # And the loan has its half hour.

    async def test_a_person_who_just_stopped_is_not_asked_for_long(self):
        await self.leaves(is_playing=False)
        await self.until(lambda: self.data.profiles.followed._task is None)
        self.assertLessEqual(self.log.count(("read", USERS[EMIL])), 12)

    async def test_only_a_loan_is_followed(self):
        for person in (NORA, "somebody-else"):
            with self.subTest(person=person):
                self.user, self.music = USERS.get(person, person), "playing"
                await self.settled()
                self.phones[self.user] = heard()
                self.music = None
                await self.settled()
                self.assertIsNone(self.data.profiles.followed._task)
                self.assertIsNone(self.offer())

    async def test_a_profile_that_is_not_logged_in_shows_nothing(self):
        await self.offered()
        self.hass.config_entries.async_get_entry(EMIL).async_start_reauth(self.hass)
        await self.gone()

    async def test_it_goes_when_they_stop_and_is_back_when_they_play(self):
        first = await self.offered()
        self.phones[USERS[EMIL]] = heard(is_playing=False)
        await self.gone()
        self.phones[USERS[EMIL]] = heard(uri=NEXT, at=1000)
        await self.until(self.offer)
        self.assertEqual(self.offer()["uri"], NEXT)
        self.assertNotEqual(self.offer()["id"], first["id"])

    async def test_it_goes_when_it_is_too_old(self):
        with patch.object(followed, "OFFER_S", 0.5):
            await self.offered()
            await self.gone()
        self.log.clear()
        await asyncio.sleep(0.15)
        self.assertNotIn(("read", USERS[EMIL]), self.log)

    async def test_it_goes_when_something_plays_at_home(self):
        for what in ("radio", "music"):
            with self.subTest(what=what):
                self.radio = False
                await self.offered()
                if what == "radio":
                    self.radio = True
                else:
                    self.user, self.music = USERS[NORA], "playing"
                await self.data.rooms.async_refresh()
                self.assertIsNone(self.offer())
                self.radio, self.music = False, None
                await self.settled()
                self.assertIsNone(self.offer())

    async def test_other_music_is_an_answer_to_the_offer(self):
        await self.offered()
        self.no["songs"] = 403
        await self.refused(self.start(LATER))
        self.assertIsNone(self.offer())

    async def test_somebody_who_leaves_the_home_takes_it_with_them(self):
        await self.offered()
        await self.hass.config_entries.async_remove(EMIL)
        self.assertIsNone(self.offer())
        self.assertIsNone(self.data.profiles.followed._task)

    async def test_the_newest_of_two_who_are_out(self):
        await self.offered(person=HOME)
        self.assertEqual(self.offer()["name"], "Account Alpha")
        await self.offered(person=EMIL, uri=NEXT)
        self.assertEqual((self.offer()["name"], self.offer()["uri"]), ("Emil", NEXT))
        self.phones.pop(USERS[EMIL])
        await self.gone()

    async def test_one_lost_answer_does_not_take_it_away_but_a_silence_does(self):
        offer = await self.offered()
        self.player_status = 503
        await self.reads(EMIL)
        self.assertEqual(self.offer(), offer)
        with patch.object(followed, "FRESH_S", 0):
            await self.gone()
        self.player_status = 200
        await self.until(self.offer)

    async def test_spotifys_pause_takes_it_away_and_nobody_is_asked_meanwhile(self):
        await self.offered()
        self.player_status = 429
        await self.gone()
        self.log.clear()
        await asyncio.sleep(0.15)
        self.assertNotIn(("read", USERS[EMIL]), self.log)

    async def test_a_song_that_goes_on_is_no_news(self):
        """The wall counts by itself: a state is only written when something else is true than what it shows."""
        await self.offered()
        seen = []
        self.hass.bus.async_listen("state_changed", lambda event: seen.append(event.data["entity_id"]))
        await self.reads(EMIL)
        self.assertNotIn(self.entity_id("room-alpha"), seen)
        self.phones[USERS[EMIL]] = heard(at=20_000)  # They went back in the song.
        await self.until(lambda: self.offer()["position_ms"] == 20_000)

    async def test_whoever_chooses_a_profile_meanwhile_keeps_it(self):
        await self.on_speaker(EMIL, "playing")
        self.player_gate = asyncio.Event()
        self.phones[USERS[EMIL]] = heard()
        self.music = None
        await self.data.rooms.async_refresh()
        self.assertTrue((await self.choose(HOME))["ok"])
        self.player_gate.set()
        await self.until(self.offer)
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.log.clear()
        await self.go_on(self.offer())  # And the offer is still Huset's.
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])


class GoOnTests(FollowedWorld):
    def plays(self):
        return self.sent("login", "play")

    async def test_one_tap_goes_on_as_huset_and_leaves_the_other_alone(self):
        offer = await self.offered(context=MINE)
        await self.go_on(offer)
        self.assertEqual(self.plays(), [("play", USERS[NORA], USERS[NORA])])
        body = self.bodies[-1]
        self.assertAlmostEqual(body.pop("position_ms"), 151_000, delta=5000)
        self.assertGreater(151_000 + 5000, offer["position_ms"])
        self.assertEqual(body, {"context_uri": MINE, "offset": {"uri": SONG}})
        self.assertEqual([row for row in self.log if row[0] != "read" and row[1] == USERS[EMIL]], [])
        self.assertIsNone(self.offer())

    async def test_it_goes_on_from_where_they_are_now(self):
        offer = await self.offered()
        ahead = self.hass.loop.time() + 40
        with patch.object(followed, "_now", lambda _hass: ahead):
            self.assertAlmostEqual(self.data.profiles.followed.take(offer["id"]).position_ms, 191_000, delta=3000)

    async def test_two_taps_are_one_start(self):
        offer = await self.offered()
        await asyncio.gather(self.go_on(offer), self.go_on(offer))
        self.assertEqual(self.plays(), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_tap_before_huset_is_back_logs_in_first(self):
        self.login = "login_timeout"  # The speaker could not go back by itself.
        await self.leaves()
        await self.until(self.offer)
        await self.until(lambda: self.wall("phase") == ("failed",))
        self.login = None
        self.log.clear()
        await self.go_on(self.offer())
        self.assertEqual(self.plays(), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_a_list_huset_cannot_open_goes_on_as_its_songs(self):
        for name, context, closed, refused in (
            ("seen before", MINE, True, 204), ("refused", SPOTIFYS, False, 403), ("not found", SPOTIFYS, False, 404),
            ("liked songs", f"spotify:user:{USERS[EMIL]}:collection", False, 204),
            ("an artist", "spotify:artist:" + "Q" * 22, False, 204), ("no list", None, False, 204),
        ):
            with self.subTest(name=name):
                self.rested()
                self.closed, self.no["list"] = {MINE.rsplit(":", 1)[1]} if closed else set(), refused
                self.queues[USERS[EMIL]] = {"currently_playing": heard()["item"], "queue": [
                    {"uri": NEXT}, {"uri": SONG}, {"uri": "spotify:episode:" + "E" * 22}, {"uri": LATER}, None]}
                await self.go_on(await self.offered(context=context))
                body = self.bodies[-1]
                self.assertEqual(body["uris"], [SONG, NEXT, LATER])
                self.assertAlmostEqual(body["position_ms"], 151_000, delta=5000)
                self.assertEqual({user for kind, user, *_ in self.sent("play", "playlist")}, {USERS[NORA]})

    async def test_only_the_song_is_known(self):
        await self.go_on(await self.offered())
        self.assertEqual(self.bodies[-1]["uris"], [SONG])

    async def test_music_huset_may_not_play_is_said(self):
        self.no = {"list": 403, "songs": 403}
        offer = await self.offered(context=MINE)
        code, details = await self.refused(self.go_on(offer))
        self.assertEqual((code, details["outcome"]), ("home_cannot_play", "nothing_happened"))
        self.assertEqual(len(self.sent("play")), 2)
        self.assertEqual(self.offer()["id"], offer["id"])  # They may try again.

    async def test_a_lost_answer_is_never_sent_again(self):
        self.no = {"list": 503}
        code, details = await self.refused(self.go_on(await self.offered(context=MINE)))
        self.assertEqual((code, details["outcome"]), ("no_answer", "unknown"))
        self.assertEqual(len(self.sent("play")), 1)

    async def test_husets_own_music_elsewhere_is_not_taken(self):
        offer = await self.offered()
        self.phones[USERS[NORA]] = heard(device="ipad")
        code, details = await self.refused(self.go_on(offer))
        self.assertEqual((code, details["name"]), ("profile_plays_elsewhere", "Huset"))
        self.assertEqual(self.sent("play"), [])

    async def test_an_offer_that_is_over_starts_nothing(self):
        offer = await self.offered()
        self.phones[USERS[EMIL]] = heard(uri=NEXT)
        await self.until(lambda: self.offer()["uri"] == NEXT)
        await self.refused(self.go_on(offer))
        self.assertEqual(self.sent("play", "room", "login"), [])
        self.assertEqual(self.offer()["uri"], NEXT)

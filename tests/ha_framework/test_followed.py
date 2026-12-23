"""Somebody leaves with the music: the kitchen is »Huset« again and holds the song as it was left there.
Nora's profile is the kitchen screen's own here; Emil and the first account belong to people."""

import asyncio
from datetime import timedelta
from unittest.mock import AsyncMock, patch

import test_profiles as world
import test_profiles_huset as huset
from aiohttp import web
from homeassistant.config_entries import ConfigEntryDisabler

from custom_components.podconnect import followed
from custom_components.podconnect.config_flow import (
    PodConnectFlowHandler,  # noqa: F401 - registers the flow
)

HOME, NORA, EMIL, USERS = world.HOME, world.NORA, world.EMIL, world.USERS
SONG, NEXT, LATER, CARS = (f"spotify:track:{letter * 22}" for letter in "ABCD")
MINE, SPOTIFYS = "spotify:playlist:" + "P" * 22, "spotify:playlist:37i9" + "P" * 18
COVER = "https://i.scdn.co/image/cover"
CONFIRM_S, RETURN_S = followed.CONFIRM_S, getattr(followed, "RETURN_S", 0)  # the real times


def heard(uri=CARS, at=9000, device="car", **more):
    """What the person hears in the car: another song than the kitchen's, which nobody at home is told."""
    return {
        "is_playing": True,
        "device": {"id": device, "name": "x", "is_active": True, "is_private_session": False, "volume_percent": 5},
        "item": {"uri": uri, "type": "track", "name": "Car song", "artists": [{"name": "Car band"}],
                 "duration_ms": 200_000},
        "progress_ms": at, "timestamp": 1, "context": None, **more,
    }


def track(uri=SONG, at=151_000):
    return {"uri": uri, "title": f"Song {uri[-1]}", "artists": ["Band"], "album": "x", "artwork_url": COVER,
            "position_ms": at, "duration_ms": 243_000}


class FollowedWorld(huset.HusetWorld):
    async def asyncSetUp(self):
        self.closed, self.no, self.bodies = set(), {}, []
        self.track, self.list, self.mark, self.coming, self.queue_status = track(), None, "1", [], 200
        for name, value in (("CONFIRM_S", (0.01,) * 10), ("LOOK_S", 0.03), ("QUEUE_S", 0), ("RETURN_S", 0)):
            patcher = patch.object(followed, name, value, create=True)
            patcher.start()
            self.addCleanup(patcher.stop)
        # The offer's own questions. (The home's account reader also reads whoever the speaker is logged in as.)
        spy = patch.object(followed, "plays_elsewhere", wraps=followed.plays_elsewhere)
        self.asked = spy.start()
        self.addCleanup(spy.stop)
        await super().asyncSetUp()

    def rows(self):
        found = super().rows()
        room = found["rooms"][0]
        if room["source"] == "spotify":
            room.update(track=dict(self.track), queue_mark=self.mark)
            if self.list:
                room["context_uri"] = self.list
        return found

    async def _backend(self, request):
        if request.path == "/api/room-queue/state":
            self.log.append(("queue", request.query["account_user_id"]))
            rows = [{"id": f"{n:024x}", "position": n, "uri": uri, "queued": queued}
                    for n, (uri, queued) in enumerate(self.coming)]
            return web.json_response({"queue": {"items": rows}}, status=self.queue_status)
        return await super()._backend(request)

    async def spotify(self, user, path, method, body):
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

    async def plays(self, person=EMIL, state="playing", uri=SONG, at=151_000, context=None, coming=()):
        """The person's music in the kitchen, and what is to come there."""
        self.track, self.list, self.coming = track(uri, at), context, list(coming)
        self.mark += "+"
        await self.on_speaker(person, state)
        await self.until(lambda: self.data.profiles.followed._reading is None)

    async def silent(self, car=None, person=EMIL):
        """The music is gone from the kitchen; `car` is what the person's own device plays."""
        self.phones.pop(USERS[person], None)
        if car is not None:
            self.phones[USERS[person]] = car
        self.music = None
        self.log.clear()
        self.asked.reset_mock()
        await self.data.rooms.async_refresh()

    async def offered(self, person=EMIL, seen=False, **what):
        """`seen`: the kitchen saw the song coming in its list."""
        if seen:
            await self.plays(person, uri=CARS, context=what["context"], coming=[(what.get("uri", SONG), False)])
        await self.plays(person, **what)
        await self.silent(heard(), person)
        await self.until(lambda: self.offer() and self.wall("playing") == (NORA,))
        self.log.clear()
        return self.offer()

    async def go_on(self, offer):
        await self.start("podconnect:followed:" + offer["id"])

    async def gone(self):
        await self.until(lambda: self.offer() is None)

    async def over(self):
        await self.until(lambda: self.data.profiles.followed._task is None)

    def reads(self, person=EMIL):
        return self.log.count(("read", USERS[person]))


class OfferTests(FollowedWorld):
    async def test_the_kitchen_is_husets_again_and_holds_the_song_as_it_was_left(self):
        """The car plays another song by then. The home is not told which."""
        offer = await self.offered(state="paused")
        self.assertRegex(offer.pop("id"), "^[0-9a-f]{32}$")
        self.assertEqual(offer, {
            "name": "Emil", "uri": SONG, "title": "Song A", "artists": ["Band"], "duration_ms": 243_000,
            "artwork_url": COVER, "position_ms": 151_000})  # No time beside it: a wall must not count on from it.
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, NORA, "ready"))
        self.assertIsNone(self.offer("room-beta"))  # Only where the music was.
        self.assertEqual(self.sent("play", "control", "room"), [])  # Nothing begins by itself.

    async def test_a_playing_song_is_held_where_the_kitchen_had_come_to(self):
        await self.played_for(40)
        await self.until(self.offer)
        self.assertAlmostEqual(self.offer()["position_ms"], 191_000, delta=3000)

    async def test_a_song_that_had_played_out_is_not_on_hold(self):
        await self.played_for(92)  # The last song of a list, and they start the car some time after it.
        self.assertIsNone(self.data.profiles.followed._task)

    async def played_for(self, seconds):
        await self.plays()
        rooms = self.data.rooms
        rooms.read_at -= timedelta(seconds=seconds)
        rooms.async_update_listeners()
        await self.silent(heard())

    async def test_what_they_do_afterwards_changes_nothing_and_is_not_read(self):
        """They stop, change song, or Spotify is away: the offer is the kitchen's own song."""
        offer = await self.offered()
        for name, car, status in (("another song", heard(uri=LATER, at=1), 200), ("stopped", None, 200),
                                  ("paused", heard(is_playing=False), 200), ("Spotify pauses us", heard(), 429)):
            with self.subTest(name=name):
                self.phones, self.player_status = {USERS[EMIL]: car} if car else {}, status
                await asyncio.sleep(0.15)
                await self.data.rooms.async_refresh()
                self.assertEqual(self.offer(), offer)
        self.assertEqual(self.reads(), 0)
        self.assertEqual(self.sent("playlist"), [])

    async def test_one_yes_is_enough(self):
        await self.plays()
        await self.silent(heard())
        await self.until(self.offer)
        await asyncio.sleep(0.15)
        self.assertEqual(self.asked.call_count, 1)

    async def test_nothing_is_kept_in_the_history_or_the_log(self):
        with self.assertLogs("custom_components.podconnect", "DEBUG") as logs:
            offer = await self.offered()
            await self.go_on(offer)
        said = " ".join(logs.output)
        for word in ("Emil", "Song A", "Car song", SONG, CARS, USERS[EMIL]):
            self.assertNotIn(word, said)
        from custom_components.podconnect.room_player import PodConnectRoomPlayer
        self.assertIn("podconnect_followed", PodConnectRoomPlayer._unrecorded_attributes)

    async def test_a_stop_at_home_is_no_offer_and_is_asked_about_ten_times_at_most(self):
        device = heard()["device"]
        for name, state in (
            ("paused", heard(is_playing=False)), ("nothing", None), ("here", heard(device=world.ENGINE)),
            ("no device", heard() | {"device": None}),
            ("a private session", heard() | {"device": {**device, "is_private_session": True}}),
        ):
            with self.subTest(name=name):
                await self.plays()
                await self.silent(state)
                await self.over()
                self.assertIsNone(self.offer())
                self.assertEqual(self.asked.call_count, 10)
                self.assertEqual(self.wall("playing"), (EMIL,))  # And the loan has its half hour.

    async def test_the_reads_get_fewer_and_end_within_a_quarter_of_an_hour(self):
        self.assertEqual(list(CONFIRM_S), sorted(CONFIRM_S))
        self.assertLessEqual(len(CONFIRM_S), 10)
        self.assertLessEqual(sum(CONFIRM_S), 15 * 60)

    async def test_the_car_begins_a_while_after_the_kitchen_fell_silent(self):
        await self.plays(state="paused")
        await self.silent()
        await self.until(lambda: self.asked.call_count >= 5)
        self.assertIsNone(self.offer())
        self.phones[USERS[EMIL]] = heard()
        await self.until(self.offer)
        self.assertEqual((self.offer()["uri"], self.offer()["position_ms"]), (SONG, 151_000))

    async def test_a_song_paused_in_the_kitchen_waits_for_the_car_without_asking_spotify(self):
        await self.plays(state="paused")
        self.asked.reset_mock()
        for _ in range(5):
            await self.data.rooms.async_refresh()
        await asyncio.sleep(0.05)
        self.assertEqual((self.asked.call_count, self.offer()), (0, None))
        await self.silent(heard())  # The speaker says it the moment another device takes the music.
        await self.until(self.offer)
        self.assertEqual(self.offer()["position_ms"], 151_000)

    async def test_only_a_loan_is_followed(self):
        for person in (NORA, "somebody-else"):
            with self.subTest(person=person):
                self.user, self.music = USERS.get(person, person), "playing"
                await self.settled()
                self.log.clear()
                self.phones[self.user] = heard()
                self.music = None
                await self.settled()
                self.assertIsNone(self.data.profiles.followed._task)
                self.assertIsNone(self.offer())
                self.assertEqual(self.sent("queue"), [])

    async def test_what_is_no_song_is_not_held(self):
        await self.plays()
        self.track = {**track(), "uri": "spotify:episode:" + "E" * 22}
        await self.data.rooms.async_refresh()
        await self.silent(heard())
        self.assertIsNone(self.data.profiles.followed._task)

    async def test_a_profile_that_is_not_logged_in_shows_nothing(self):
        await self.offered()
        self.hass.config_entries.async_get_entry(EMIL).async_start_reauth(self.hass)
        await self.gone()

    async def test_it_goes_when_it_is_too_old(self):
        with patch.object(followed, "OFFER_S", 0.5):
            await self.offered()
            await self.gone()
        await self.over()

        with patch.object(followed, "OFFER_S", 0):  # Spotify's pause was that long.
            await self.plays()
            await self.silent(heard())
            await self.over()
        self.assertEqual(self.asked.call_count, 0)

    async def test_a_speaker_that_changed_login_was_not_left(self):
        await self.plays()
        self.user = USERS[HOME]
        await self.silent(heard())
        self.assertIsNone(self.data.profiles.followed._task)

    async def test_it_goes_when_their_profile_becomes_the_homes_own(self):
        await self.offered()
        self.agree(EMIL)
        await self.gone()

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

    async def test_a_profile_that_is_switched_off_shows_nothing(self):
        await self.offered()
        await self.hass.config_entries.async_set_disabled_by(EMIL, ConfigEntryDisabler.USER)
        await self.gone()

    async def test_the_newest_of_two_who_are_out(self):
        await self.offered(HOME)
        self.assertEqual(self.offer()["name"], "Account Alpha")
        await self.offered(EMIL, uri=NEXT)
        self.assertEqual((self.offer()["name"], self.offer()["uri"]), ("Emil", NEXT))

    async def test_spotifys_pause_is_waited_out_before_the_first_answer(self):
        await self.plays()
        self.player_status = 429
        await self.silent(heard())
        await self.until(self.reads)
        await asyncio.sleep(0.15)
        self.assertLessEqual(self.reads(), 2)
        self.assertIsNone(self.offer())

    async def test_one_lost_answer_is_asked_for_again(self):
        await self.plays()
        self.player_status = 503
        await self.silent(heard())
        await self.until(lambda: self.reads() >= 2)
        self.assertIsNone(self.offer())
        self.player_status = 200
        await self.until(self.offer)

    async def test_whoever_chooses_a_profile_meanwhile_keeps_it(self):
        await self.plays()
        self.player_gate = asyncio.Event()
        await self.silent(heard())
        self.assertTrue((await self.choose(HOME))["ok"])
        self.player_gate.set()
        await self.until(self.offer)
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.log.clear()
        await self.go_on(self.offer())  # And the offer is still Huset's.
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_the_song_stands_where_speakers_last_said_when_it_was_away(self):
        """Speakers restarts and the music ends with it. Nobody heard the song go on."""
        for away in (90, 200):  # The song has 183 seconds left.
            with self.subTest(away=away):
                await self.plays(at=60_000)
                rooms = self.data.rooms
                rooms.read_at -= timedelta(seconds=away)
                rooms.async_update_listeners()
                self.speakers_down = True
                await rooms.async_refresh()
                self.speakers_down = False
                await self.silent(heard())
                await self.until(self.offer)
                self.assertEqual(self.offer()["position_ms"], 60_000)

    async def test_a_home_without_a_chosen_profile_is_as_before(self):
        self.agree(None)
        await self.settled()
        await self.plays()
        self.assertEqual(self.sent("queue"), [])
        await self.silent(heard())
        await asyncio.sleep(0.1)
        await self.settled()
        self.assertEqual((self.offer(), self.asked.call_count, self.sent("login", "queue")), (None, 0, []))
        self.assertEqual(self.wall("chosen", "playing"), (EMIL, EMIL))

    async def test_it_goes_when_no_profile_is_the_homes_own_any_more(self):
        await self.offered()
        self.agree(None)
        await self.gone()


class ReturnTests(FollowedWorld):
    """»Huset« comes back by itself, but never over music."""

    async def test_the_offer_is_there_at_once_and_huset_comes_back_when_it_has_been_quiet_a_while(self):
        self.assertTrue(60 <= RETURN_S <= 120)
        with patch.object(followed, "RETURN_S", 0.3):
            await self.plays()
            await self.silent(heard())
            await self.until(self.offer)
            offer = self.offer()
            self.assertEqual((self.wall("chosen", "playing", "phase"), self.sent("login")), ((EMIL, EMIL, "ready"), []))
            await self.until(lambda: self.wall("playing") == (NORA,))
        self.assertEqual((self.offer(), self.sent("login")), (offer, [("login", USERS[NORA])]))

    async def back(self, state="playing"):
        """He picks the kitchen on his phone again."""
        self.phones.clear()
        self.user, self.music = USERS[EMIL], state
        await self.data.rooms.async_refresh()

    async def still_his(self, state="playing"):
        await self.until(lambda: self.data.profiles._trying is None)
        await self.settled()
        self.assertEqual((self.sent("login", "play"), self.music, self.user), ([], state, USERS[EMIL]))
        self.assertEqual(self.wall("chosen", "playing", "phase"), (EMIL, EMIL, "ready"))

    async def test_music_that_comes_straight_back_plays_on(self):
        with patch.object(followed, "RETURN_S", 0.2):
            await self.plays()
            await self.silent(heard())
            await self.until(self.offer)
            await self.back()
            self.assertIsNone(self.offer())
            await asyncio.sleep(0.4)
        await self.still_his()

    async def test_music_that_is_back_while_husets_login_is_fetched_plays_on(self):
        """The kitchen's rows still say silence then: they are read again just before the speaker changes."""
        for state in ("playing", "paused"):
            with self.subTest(state=state):
                await self.plays()
                asked, gate, session = asyncio.Event(), asyncio.Event(), self.data.profiles.account(NORA).session

                async def slow():
                    asked.set()
                    await gate.wait()

                with patch.object(session, "async_ensure_token_valid", slow):
                    await self.silent(heard())
                    await asyncio.wait_for(asked.wait(), 5)
                    self.phones.clear()
                    self.user, self.music = USERS[EMIL], state
                    gate.set()
                    await self.still_his(state)

    async def test_nothing_changes_while_speakers_does_not_answer(self):
        await self.plays()
        asked, gate, session = asyncio.Event(), asyncio.Event(), self.data.profiles.account(NORA).session

        async def slow():
            asked.set()
            await gate.wait()

        with patch.object(session, "async_ensure_token_valid", slow):
            await self.silent(heard())
            await asyncio.wait_for(asked.wait(), 5)
            self.speakers_down = True
            gate.set()
            await self.until(lambda: self.data.profiles._trying is None)
        self.speakers_down = False
        await self.settled()
        self.assertEqual((self.sent("login"), self.wall("playing", "phase")), ([], (EMIL, "ready")))

    async def test_a_tap_never_ends_music_that_is_back(self):
        for name in ("Spotify is asked", "the login is fetched"):
            with self.subTest(name=name), patch.object(followed, "RETURN_S", 60):
                self.rested()
                await self.plays()
                await self.silent(heard())
                await self.until(self.offer)
                self.log.clear()
                session, asked, gate = self.data.profiles.account(NORA).session, asyncio.Event(), asyncio.Event()

                async def slow():
                    asked.set()
                    await gate.wait()

                if name == "Spotify is asked":
                    self.player_gate = gate
                    tap = asyncio.ensure_future(self.go_on(self.offer()))
                    await self.until(lambda: self.sent("read"))
                    await self.back()
                    gate.set()
                else:
                    with patch.object(self.data.profiles.account(NORA).api, "refuse_elsewhere", AsyncMock()), \
                            patch.object(session, "async_ensure_token_valid", slow):
                        tap = asyncio.ensure_future(self.go_on(self.offer()))
                        await asyncio.wait_for(asked.wait(), 5)
                        self.phones.clear()
                        self.user, self.music = USERS[EMIL], "playing"  # Not in the rooms PodConnect has read.
                        gate.set()
                        await asyncio.wait([tap], timeout=5)
                self.assertEqual((await self.refused(tap))[0], "offer_gone")
                await self.still_his()

    async def test_whoever_chooses_their_own_profile_again_keeps_it(self):
        """The newest choice stands, also when it is the one there already was: they stay for the usual half hour."""
        for when in ("before the answer", "while the offer is shown"):
            with self.subTest(when=when), patch.object(followed, "RETURN_S", 0.1):
                await self.plays()
                self.player_gate = asyncio.Event()
                await self.silent(heard())
                if when == "before the answer":
                    await self.until(self.reads)
                    self.assertTrue((await self.choose(EMIL))["ok"])
                self.player_gate.set()
                await self.until(self.offer)
                if when != "before the answer":
                    self.assertTrue((await self.choose(EMIL))["ok"])
                await asyncio.sleep(0.3)
                await self.settled()
                self.assertEqual((self.sent("login"), self.wall("chosen", "playing")), ([], (EMIL, EMIL)))
                self.assertIsNotNone(self.offer())

    async def test_whoever_chooses_huset_while_it_comes_back_and_the_music_too_gets_it_next(self):
        await self.plays()
        asked, gate, session = asyncio.Event(), asyncio.Event(), self.data.profiles.account(NORA).session

        async def slow():
            asked.set()
            await gate.wait()

        with patch.object(session, "async_ensure_token_valid", slow):
            await self.silent(heard())
            await asyncio.wait_for(asked.wait(), 5)
            press = asyncio.ensure_future(self.choose(NORA))
            await asyncio.sleep(0.05)
            await self.back()
            gate.set()
            answer = await press
        self.assertEqual((answer["ok"], answer["chosen"], self.music, self.sent("login")), (True, NORA, "playing", []))
        self.assertEqual(self.wall("chosen", "playing", "phase"), (NORA, EMIL, "next_start"))


class GoOnTests(FollowedWorld):
    async def test_one_tap_goes_on_as_huset_and_leaves_the_other_alone(self):
        await self.go_on(await self.offered(seen=True, context=MINE, state="paused"))
        self.assertEqual(self.sent("login", "play"), [("play", USERS[NORA], USERS[NORA])])
        self.assertEqual(self.bodies[-1], {
            "context_uri": MINE, "offset": {"uri": SONG}, "position_ms": 151_000})
        self.assertEqual([row for row in self.log if row[1] == USERS[EMIL]], [])  # Not even read.
        self.assertIsNone(self.offer())

    async def test_two_taps_are_one_start(self):
        offer = await self.offered()
        await asyncio.gather(self.go_on(offer), self.go_on(offer))
        self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_tap_before_huset_is_back_logs_in_first(self):
        self.login = "login_timeout"  # The speaker could not go back by itself.
        await self.plays()
        await self.silent(heard())
        await self.until(self.offer)
        await self.until(lambda: self.wall("phase") == ("failed",))
        self.login = None
        self.log.clear()
        await self.go_on(self.offer())
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_a_list_huset_cannot_open_goes_on_as_the_kitchens_own_songs(self):
        """What the kitchen was to play next, also the songs somebody had added there."""
        for name, context, closed, refused in (
            ("seen before", MINE, True, 204), ("refused", SPOTIFYS, False, 403), ("not found", SPOTIFYS, False, 404),
            ("no list", None, False, 204),
        ):
            with self.subTest(name=name):
                self.rested()
                self.closed, self.no["list"] = {MINE.rsplit(":", 1)[1]} if closed else set(), refused
                await self.go_on(await self.offered(
                    seen=bool(context), context=context, state="paused", coming=[(NEXT, True), (LATER, False)]))
                self.assertEqual(self.bodies[-1], {"uris": [SONG, NEXT, LATER], "position_ms": 151_000})
                self.assertEqual({user for kind, user, *_ in self.sent("play", "playlist")}, {USERS[NORA]})

    async def test_a_song_somebody_had_added_is_not_looked_for_in_the_list(self):
        await self.plays(context=MINE, coming=[(NEXT, True), (LATER, False)])
        await self.go_on(await self.offered(uri=NEXT, context=MINE, coming=[(LATER, False)]))
        self.assertEqual(self.bodies[-1]["uris"], [NEXT, LATER])

    async def test_whether_the_first_song_is_in_the_list_is_not_guessed(self):
        """Emil moved his music here in the middle of a song; perhaps somebody had added it. The kitchen's own next
        songs always play."""
        await self.go_on(await self.offered(context=MINE, coming=[(LATER, False)]))
        self.assertEqual(self.bodies[-1]["uris"], [SONG, LATER])

    async def test_a_list_that_was_started_here_goes_on_as_the_list(self):
        for name, uri, extra in (("at a song", SONG, {"extra": {"context_uri": MINE}}), ("the list", MINE, {})):
            with self.subTest(name=name):
                self.rested()
                await self.on_speaker(EMIL)
                await self.call(
                    "play_media", "room-alpha", media_content_type="music", media_content_id=uri, **extra)
                self.assertEqual(self.sent("play"), [("play", USERS[EMIL], USERS[EMIL])])
                await self.plays(context=MINE, coming=[(LATER, False)])
                self.data.start.sent_at -= 60  # A minute later
                await self.silent(heard())
                await self.until(self.offer)
                await self.go_on(self.offer())
                self.assertEqual(self.bodies[-1].get("context_uri"), MINE)

    async def test_only_the_first_song_after_the_start_is_known_to_be_the_lists(self):
        """Next, before the queue was read, to a song somebody had added."""
        for name, first_list in (("the list is shown", MINE), ("the list comes a moment later", None)):
            with self.subTest(name=name):
                self.rested()
                await self.on_speaker(EMIL)
                await self.start(MINE)
                with patch.object(followed, "QUEUE_S", 5):
                    self.track, self.list, self.music, self.mark = track(SONG, 500), first_list, "playing", name
                    await self.data.rooms.async_refresh()
                await self.plays(uri=NEXT, context=MINE, coming=[(LATER, False)])
                self.data.start.sent_at -= 60
                await self.silent(heard())
                await self.until(self.offer)
                await self.go_on(self.offer())
                self.assertEqual(self.bodies[-1].get("uris"), [NEXT, LATER])

    async def test_the_same_song_added_again_stays(self):
        await self.go_on(await self.offered(coming=[(NEXT, True), (SONG, True), (LATER, False)]))
        self.assertEqual(self.bodies[-1]["uris"], [SONG, NEXT, SONG, LATER])

    async def test_the_queue_is_read_at_home_and_only_when_it_changed(self):
        await self.plays(coming=[(NEXT, False)])
        self.log.clear()
        for _ in range(3):
            await self.data.rooms.async_refresh()
            await asyncio.sleep(0.03)
        self.assertEqual(self.sent("queue"), [])
        self.mark = "another"
        self.coming = [(LATER, True), (NEXT, False)]
        await self.data.rooms.async_refresh()
        await self.until(lambda: self.sent("queue"))
        self.assertEqual(self.sent("queue"), [("queue", USERS[EMIL])])
        await self.until(lambda: self.data.profiles.followed._reading is None)
        await self.silent(heard())
        await self.until(self.offer)
        await self.go_on(self.offer())
        self.assertEqual(self.bodies[-1]["uris"], [SONG, LATER, NEXT])

    async def test_a_song_change_just_before_they_left_uses_what_came_after_it(self):
        await self.plays(coming=[(NEXT, False), (LATER, False)])
        self.queue_status = 409
        await self.go_on(await self.offered(uri=NEXT))
        self.assertEqual(self.bodies[-1]["uris"], [NEXT, LATER])

    async def test_only_the_song_is_known(self):
        self.queue_status = 409  # Also an older Speakers.
        await self.go_on(await self.offered())
        self.assertEqual(self.bodies[-1]["uris"], [SONG])

    async def test_music_huset_may_not_play_is_said(self):
        self.no = {"list": 403, "songs": 403}
        offer = await self.offered(seen=True, context=MINE)
        code, details = await self.refused(self.go_on(offer))
        self.assertEqual((code, details["outcome"]), ("home_cannot_play", "nothing_happened"))
        self.assertEqual(len(self.sent("play")), 2)
        self.assertEqual(self.offer(), offer)  # They may try again.

    async def test_a_lost_answer_is_never_sent_again(self):
        self.no = {"list": 503}
        code, details = await self.refused(self.go_on(await self.offered(seen=True, context=MINE)))
        self.assertEqual((code, details["outcome"]), ("no_answer", "unknown"))
        self.assertEqual(len(self.sent("play")), 1)

    async def test_husets_own_music_elsewhere_is_not_taken(self):
        offer = await self.offered()
        self.phones[USERS[NORA]] = heard(device="ipad")
        code, details = await self.refused(self.go_on(offer))
        self.assertEqual((code, details["name"]), ("profile_plays_elsewhere", "Huset"))
        self.assertEqual(self.sent("play"), [])

    async def test_an_offer_that_is_over_starts_nothing(self):
        old = await self.offered()
        new = await self.offered(uri=NEXT)
        self.assertEqual(
            await self.refused(self.go_on(old)), ("offer_gone", {"outcome": "nothing_happened"}))
        self.assertEqual(self.sent("play", "room", "login"), [])
        self.assertEqual(self.offer(), new)

    async def test_an_offer_that_is_over_leaves_the_song_on_its_way_alone(self):
        old = await self.offered()
        self.player_gate = asyncio.Event()
        chosen = asyncio.ensure_future(self.start(LATER))
        await self.until(lambda: self.sent("read"))
        self.assertEqual((await self.refused(self.go_on(old)))[0], "offer_gone")
        self.player_gate.set()
        await chosen
        self.assertEqual([body["uris"] for body in self.bodies], [[LATER]])

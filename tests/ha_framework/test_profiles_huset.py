"""»Huset« is the profile the family chose, not the home's first account: everybody else's is a loan that goes back to
it, and a start by somebody who listens elsewhere plays on »Huset« instead. Nora's profile is the kitchen screen's own
here; the first account belongs to a person."""

import asyncio
from unittest.mock import AsyncMock, patch

import test_profiles as world
from aiohttp import web
from homeassistant.config_entries import SOURCE_REAUTH, SOURCE_USER, ConfigEntryDisabler
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers import entity_registry

from custom_components.podconnect import config_flow, media_player, profiles
from custom_components.podconnect.api import ProfileRefused
from custom_components.podconnect.commands import CommandRejected
from custom_components.podconnect.config_flow import PodConnectFlowHandler

HOME, NORA, EMIL, USERS = world.HOME, world.NORA, world.EMIL, world.USERS
SONG, OTHER, LIST = world.SONG, "spotify:track:" + "B" * 22, "spotify:playlist:" + "P" * 22
ELSEWHERE, UNCONFIRMED = "profile_plays_elsewhere", "profile_unconfirmed"
sha = world.sha


class HusetWorld(world.World):
    chosen_home = NORA

    async def asyncSetUp(self):
        await super().asyncSetUp()
        self.agree(self.chosen_home)
        await self.settled()
        self.log.clear()

    def agree(self, person):
        options = {k: v for k, v in self.home.options.items() if k != "home_profile"}
        if person:
            options["home_profile"] = sha(USERS[person])
        self.hass.config_entries.async_update_entry(self.home, options=options)

    def rested(self):
        """The rate limit and the starts before this belong to another evening."""
        self.data.start = None
        self.phones.clear()
        self.player_status = 200
        self.data.profiles.account(HOME).api._rate_limited_until = None

    async def on_speaker(self, person, music=None):
        self.user, self.music = USERS[person], music
        await self.settled()
        self.log.clear()

    def names(self):
        return [(p["id"], p["home"], p["name"]) for p in self.wall()["profiles"]]

    def ended_login(self, person):
        account = self.data.profiles.account(person)
        return patch.object(account.session, "async_ensure_token_valid", side_effect=(
            profiles.OAuth2TokenRequestReauthError(request_info=None, history=(), status=400, domain="podconnect")))

    async def expire(self):
        self.data.profiles._loan_timer.cancel()
        self.data.profiles._loan_over()
        await self.until(lambda: self.data.profiles._trying is None)
        await self.settled()


class HusetTests(HusetWorld):
    # --- what it is called, and where the speaker goes back to ---
    async def test_the_chosen_profile_is_huset_and_the_first_account_has_its_own_name(self):
        self.assertEqual(self.names(), [
            (NORA, True, "Nora"), (HOME, False, "Account Alpha"), (EMIL, False, "Emil")])
        # Lists without a name on them are still the first account's, whoever is Huset.
        self.assertEqual(self.wall("home"), (HOME,))
        self.assertEqual((self.data.account_key, self.data.library_api), (HOME, self.data.api))

    async def test_it_says_when_a_start_may_have_to_change_account(self):
        """PodVoice starts through the room then: a prepared start belongs to one account."""
        for speaker, wanted in ((HOME, True), (EMIL, True), (NORA, False)):
            await self.on_speaker(speaker)
            self.assertEqual(self.wall("gives_way"), (wanted,), speaker)
        self.hass.config_entries.async_get_entry(NORA).async_start_reauth(self.hass)
        await self.settled()
        self.assertEqual(self.wall("chosen", "gives_way"), (NORA, True))
        self.agree(None)
        await self.on_speaker(EMIL)
        self.assertEqual(self.wall("gives_way"), (False,))

    async def test_choosing_it_changes_no_owner_and_stops_nothing(self):
        before, epoch, seen = self.data, self.data.coordinator.owner_epoch, []
        self.hass.bus.async_listen("state_changed", lambda event: seen.append(event.data["new_state"].state))
        self.music = "playing"
        await self.settled()
        self.log.clear()
        self.agree(None)
        await self.settled()
        self.assertEqual(self.names()[0], (HOME, True, "Account Alpha"))
        self.agree(NORA)
        await self.settled()
        self.assertEqual(self.names()[0], (NORA, True, "Nora"))
        self.assertIs(self.data, before)
        self.assertEqual(self.data.coordinator.owner_epoch, epoch)
        self.assertNotIn("unavailable", seen)
        self.assertEqual(self.sent("login", "room", "play", "control"), [])

    async def test_the_first_accounts_music_is_a_loan_too(self):
        clock = self.data.profiles
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.assertAlmostEqual(clock._loan_timer.when() - self.hass.loop.time(), 1800, delta=5)
        self.music = "playing"
        await self.settled()
        self.assertIsNone(clock._loan_timer)
        self.music = None
        await self.settled()
        await self.expire()
        self.assertEqual(self.sent("login"), [("login", USERS[NORA])])
        self.assertEqual(self.wall("chosen", "playing", "phase", "loan_until"), (NORA, NORA, "ready", None))
        self.assertIsNone(clock._loan_timer)

    async def test_a_start_after_a_guest_or_a_restart_is_husets(self):
        self.user = "somebody-else"
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (NORA, "guest"))
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])
        # Home Assistant and Speakers start again, and the engine has not said yet whose login it has.
        self.old_speakers, self.music = True, None
        with patch.object(world.profiles.Profiles, "_name", AsyncMock()):
            await self.hass.config_entries.async_unload(HOME)
            await self.hass.config_entries.async_setup(HOME)
            await self.settled()
            self.old_speakers = False
            self.log.clear()
            self.assertEqual(self.wall("chosen", "playing"), (NORA, None))
            await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    # --- somebody listens elsewhere ---
    async def test_whoever_listens_elsewhere_keeps_the_music_and_the_home_plays_on_huset(self):
        phone = self.player("phone")
        for name, speaker, person in (
            ("on the speaker", HOME, HOME), ("chosen while Huset plays", NORA, EMIL),
            ("chosen while another plays", HOME, EMIL), ("on the speaker, added", EMIL, EMIL),
        ):
            for state, status, code in ((phone, 200, ELSEWHERE), (None, 503, UNCONFIRMED),
                                        ({**phone, "device": None}, 200, UNCONFIRMED)):
                with self.subTest(name=name, code=code):
                    self.rested()
                    await self.on_speaker(speaker, "playing")
                    await self.choose(person)
                    if state:
                        self.phones[USERS[person]] = state
                    self.player_status = status
                    self.log.clear()
                    await self.start()
                    login = [] if speaker == NORA else [("login", USERS[NORA])]
                    self.assertEqual(self.sent("login", "room", "play"), [
                        *login, ("room", "room-alpha"), ("play", USERS[NORA], USERS[NORA])])
                    self.assertEqual(self.wall("chosen", "playing", "phase", "reason"), (NORA, NORA, "failed", code))
                    self.assertFalse(self.data.start_lock.locked())
                    # The next one asks nobody else, and somebody who is chosen again is asked again.
                    self.log.clear()
                    await self.start(OTHER)
                    self.assertEqual(self.sent("login", "play"), [("play", USERS[NORA], USERS[NORA])])
                    self.assertNotIn(("read", USERS[person]), self.log)
                    self.rested()
                    self.music = None
                    await self.settled()
                    self.assertEqual((await self.choose(person))["ok"], True)
                    self.assertEqual(self.wall("phase", "reason"), ("ready", None))

    async def test_nobodys_music_is_taken_when_huset_is_in_use_too(self):
        for speaker in (HOME, NORA):
            with self.subTest(speaker=speaker):
                self.rested()
                await self.on_speaker(speaker, "paused")
                await self.choose(EMIL)
                self.phones = {USERS[EMIL]: self.player("car"), USERS[NORA]: self.player("ipad")}
                self.log.clear()
                code, details = await self.refused(self.start())
                self.assertEqual((code, details), (ELSEWHERE, {"outcome": "nothing_happened", "name": "Emil"}))
                self.assertEqual(self.sent("login", "room", "play"), [])
                self.assertEqual(self.wall("chosen", "playing", "phase"), (EMIL, speaker, "next_start"))

    async def test_only_a_clear_no_stops_a_start_on_huset(self):
        phone = self.player("phone")
        for name, state, status, code in (
            ("elsewhere", phone, 200, ELSEWHERE), ("error", None, 503, None), ("quiet", None, 200, None),
            ("a device without a name", {**phone, "device": None}, 200, UNCONFIRMED),
            ("unreadable", {"device": {"id": "phone"}}, 200, None),
        ):
            for speaker in (HOME, NORA):
                with self.subTest(name=name, speaker=speaker):
                    self.rested()
                    await self.on_speaker(NORA)
                    if speaker == HOME:
                        await self.on_speaker(HOME)
                        await self.choose(NORA)
                    if state:
                        self.phones[USERS[NORA]] = state
                    self.player_status = status
                    self.log.clear()
                    if code is None:
                        await self.start()
                    else:
                        refused = await self.refused(self.start())
                        self.assertEqual((refused[0], refused[1]["name"]), (code, "Huset"))
                    self.assertEqual(len(self.sent("play")), 0 if code else 1)

    async def test_spotifys_pause_is_said_and_nothing_is_changed_for_a_song_that_cannot_be_sent(self):
        await self.on_speaker(HOME, "paused")
        self.player_status = 429
        code, details = await self.refused(self.start())
        self.assertEqual((code, details["outcome"]), ("spotify_paused", "nothing_happened"))
        self.assertEqual(self.sent("login", "room", "play"), [])
        self.assertEqual((self.music, self.wall("playing")), ("paused", (HOME,)))

    async def test_a_persons_own_music_is_never_moved_here(self):
        """A move or a resume takes over what plays: it does not start something else, also not on an unclear answer."""
        for speaker in (HOME, NORA):
            for status, state, code in ((200, self.player("phone"), ELSEWHERE), (503, None, UNCONFIRMED)):
                with self.subTest(speaker=speaker, code=code):
                    self.rested()
                    await self.on_speaker(speaker)
                    if state:
                        self.phones[USERS[speaker]] = state
                    self.player_status = status
                    self.log.clear()
                    self.assertEqual((await self.refused(self.call("media_play", "room-alpha")))[0], code)
                    with self.assertRaises(ProfileRefused):
                        await self.data.api.transfer(world.ENGINE)
                    with self.assertRaises(ProfileRefused):
                        await self.data.api.play(world.ENGINE)  # resume
                    self.assertEqual(self.sent("login", "room", "play", "control"), [])

    # --- two people, two presses ---
    async def test_a_double_tap_is_one_start_also_after_the_choice_went_to_huset(self):
        self.phones[USERS[HOME]] = self.player("phone")
        self.login_gate = asyncio.Event()
        move, gate = self.data.speakers.move, asyncio.Event()

        async def slow(*args, **kwargs):
            await gate.wait()
            return await move(*args, **kwargs)

        with patch.object(self.data.speakers, "move", slow):
            taps = [asyncio.ensure_future(self.start())]
            await self.until(lambda: self.sent("login"))
            taps.append(asyncio.ensure_future(self.start()))
            self.login_gate.set()
            await self.until(lambda: self.wall("chosen") == (NORA,))
            taps.append(asyncio.ensure_future(self.start()))
            await asyncio.sleep(0.05)
            gate.set()
            await asyncio.gather(*taps)
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_a_newer_press_while_huset_logs_in_wins(self):
        for newer in ("pause", "song", "person"):
            with self.subTest(newer=newer):
                self.rested()
                await self.on_speaker(HOME, "playing")
                self.phones[USERS[HOME]] = self.player("phone")
                self.login_gate = asyncio.Event()
                self.log.clear()
                start = asyncio.ensure_future(self.start())
                await self.until(lambda: self.sent("login"))
                press = asyncio.ensure_future(
                    self.call("media_pause", "room-alpha") if newer == "pause" else
                    self.start(OTHER) if newer == "song" else self.choose(EMIL))
                await asyncio.sleep(0.05)
                self.login_gate.set()
                await asyncio.gather(start, press, return_exceptions=True)
                await self.settled()
                self.assertEqual(self.sent("play"), [] if newer == "pause" else [("play", USERS[NORA], USERS[NORA])])
                self.assertEqual(len(self.sent("login")), 1)
                # A choice made meanwhile is for the next song.
                self.assertEqual(self.wall("chosen", "playing"), (EMIL if newer == "person" else NORA, NORA))
                self.login_gate = None

    async def test_the_loan_that_ends_during_a_start_leaves_it_alone(self):
        self.phones[USERS[HOME]] = self.player("phone")
        self.login_gate = asyncio.Event()
        start = asyncio.ensure_future(self.start())
        await self.until(lambda: self.sent("login"))
        self.data.profiles._loan_over()
        self.login_gate.set()
        await start
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_a_conversation_or_a_lost_answer_ends_the_start_as_before(self):
        for error, outcome in (("talk_in_progress", "nothing_happened"), ("lost", "unknown")):
            with self.subTest(error=error):
                self.rested()
                await self.on_speaker(HOME, "playing")
                self.phones[USERS[HOME]], self.login = self.player("phone"), error
                code, details = await self.refused(self.start())
                self.assertEqual((code, details["outcome"]), ("profile_login_failed", outcome))
                self.assertEqual((self.sent("login"), self.sent("room", "play")), ([("login", USERS[NORA])], []))
                self.assertEqual((self.music, self.wall("playing")), ("playing", (HOME,)))

    async def test_a_login_refused_after_their_phone_gave_it_is_theirs(self):
        """Nora's phone takes the speaker while the wall logs her in: the late no is about the login before that."""
        await self.on_speaker(EMIL)
        self.login, self.login_gate = "login_rejected", asyncio.Event()
        choice = asyncio.ensure_future(self.choose(NORA))
        await self.until(lambda: self.sent("login"))
        self.user = USERS[NORA]
        await self.data.rooms.async_refresh()
        self.login_gate.set()
        self.assertEqual(((await choice)["ok"], self.wall("chosen", "playing", "phase")), (True, (NORA, NORA, "ready")))
        self.login = self.login_gate = None
        await self.on_speaker(EMIL)
        self.assertEqual([p["state"] for p in self.wall()["profiles"]], ["ready"] * 3)

    async def test_a_list_huset_may_not_open_ends_with_a_reason(self):
        spotify = self.spotify
        for status in (403, 404):
            with self.subTest(status=status):
                async def private(user, path, method, body, status=status):
                    if method == "PUT":
                        self.log.append(("play", user, self.user))
                        return web.Response(status=status)
                    return await spotify(user, path, method, body)

                self.spotify = private
                self.rested()
                await self.on_speaker(HOME)
                self.phones[USERS[HOME]] = self.player("phone")
                code, details = await self.refused(self.start(LIST))
                self.assertEqual((code, details["outcome"]), (
                    "spotify_refused" if status == 403 else "speaker_not_on_spotify", "nothing_happened"))
                self.assertEqual(self.sent("play"), [("play", USERS[NORA], USERS[NORA])])

    # --- the other ways to start ---
    async def test_the_engine_entity_plays_on_huset_too(self):
        engine = entity_registry.async_get(self.hass).async_get_entity_id(
            "media_player", "podconnect", f"{HOME}_{world.ENGINE}")

        async def play():
            await self.hass.services.async_call("media_player", "play_media", {
                "entity_id": engine, "media_content_type": "music", "media_content_id": SONG}, blocking=True)

        ready = patch.object(media_player, "start_guards", return_value=(lambda: True, AsyncMock()))
        native = patch.object(media_player.PodConnectMediaPlayer, "_native_selected_content", return_value=False)
        self.phones[USERS[HOME]] = self.player("phone")
        with ready, native:
            await play()
            self.assertEqual(self.sent("login", "play"), [
                ("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])
            await self.on_speaker(HOME)
            self.phones[USERS[NORA]] = self.player("ipad")
            self.assertEqual((await self.refused(play()))[0], ELSEWHERE)
        self.assertEqual(self.sent("login", "play"), [])

    async def test_a_prepared_room_start_is_refused_for_the_person_and_asks_huset_only_for_a_clear_no(self):
        """Its offer belongs to one account: whoever asked starts again through the room, which finds Huset."""
        self.phones[USERS[HOME]] = self.player("phone")
        for person, status, code in ((HOME, 200, ELSEWHERE), (HOME, 503, UNCONFIRMED), (NORA, 503, None),
                                     (NORA, 429, "rate_limited")):
            with self.subTest(person=person, status=status):
                self.player_status = 200
                await self.on_speaker(person)
                self.player_status = status
                content = self.data.commands.room_content
                if code is None:
                    await content._may_sound()
                else:
                    with self.assertRaisesRegex(CommandRejected, code):
                        await content._may_sound()

    # --- Huset can't play here ---
    async def test_a_huset_that_cannot_play_never_keeps_the_home_from_it(self):
        nora = self.hass.config_entries.async_get_entry(NORA)

        async def phone():
            self.saved.discard(USERS[NORA])
            await self.data.profiles._name()

        async def phone_back():
            self.saved.add(USERS[NORA])
            await self.data.profiles._name()

        async def login():
            nora.async_start_reauth(self.hass)
            await self.hass.async_block_till_done()

        async def login_back():
            for flow in nora.async_get_active_flows(self.hass, {SOURCE_REAUTH}):
                self.hass.config_entries.flow.async_abort(flow["flow_id"])

        async def disabled(by=ConfigEntryDisabler.USER):
            await self.hass.config_entries.async_set_disabled_by(NORA, by)

        for name, broken, healed, named in (
            ("no login on the speaker", phone, phone_back, NORA), ("no login at Spotify", login, login_back, NORA),
            ("turned off", disabled, lambda: disabled(None), HOME),
        ):
            with self.subTest(name=name):
                self.rested()
                await self.on_speaker(EMIL)
                await broken()
                await self.settled()
                # It keeps its name while it only misses a login, so the wall says who must log in.
                self.assertEqual([p["id"] for p in self.wall()["profiles"] if p["home"]], [named])
                await self.expire()
                self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
                self.assertIsNone(self.data.profiles._loan_timer)
                await self.on_speaker(EMIL)
                self.phones[USERS[EMIL]] = self.player("car")
                await self.start()
                self.assertEqual(self.sent("login", "play"), [
                    ("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME])])
                self.music = self.data.start = None
                await healed()
                await self.settled()
                self.assertEqual(self.names()[0], (NORA, True, "Nora"))
                await self.expire()
                self.assertEqual(self.wall("chosen", "playing"), (NORA, NORA))

    async def test_a_huset_whose_new_login_nobody_saw_is_found_at_the_next_start(self):
        """The iPad chose the speaker, and a phone took it before anybody looked."""
        self.saved.discard(USERS[NORA])
        await self.data.profiles._name()
        self.saved.add(USERS[NORA])
        await self.on_speaker(HOME)
        self.assertEqual(self.wall("chosen", "loan_until"), (HOME, None))
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("play", USERS[HOME], USERS[HOME])])
        self.music = self.data.start = None
        await self.settled()
        await self.expire()
        self.assertEqual(self.wall("chosen", "playing"), (NORA, NORA))

    async def test_a_login_that_turns_out_to_be_gone_costs_no_press(self):
        """Nobody knew: the start itself hears it from Speakers or Spotify."""
        for name in ("speaker", "spotify", "on the speaker"):
            with self.subTest(name=name):
                self.rested()
                self.saved = set(USERS.values())
                await self.data.profiles._name()
                await self.on_speaker(NORA if name == "on the speaker" else EMIL)
                if name != "on the speaker":
                    self.phones[USERS[EMIL]] = self.player("car")
                if name == "speaker":
                    self.saved.discard(USERS[NORA])
                    refuse, login = {sha(USERS[NORA])}, self.engine_login

                    async def engine_login(digest, refuse=refuse, login=login):
                        if digest in refuse:
                            self.log.append(("refused", USERS[NORA]))
                            return web.json_response({"error": "login_missing"}, status=409)
                        return await login(digest)

                    with patch.object(self, "engine_login", engine_login):
                        await self.start()
                    self.assertEqual(len(self.sent("refused")), 1)
                else:
                    with self.ended_login(NORA):
                        await self.start()
                self.assertEqual(self.sent("login", "play"), [
                    ("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME])])
                self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
                await self.hass.async_block_till_done()
                for flow in self.hass.config_entries.flow.async_progress():
                    self.hass.config_entries.flow.async_abort(flow["flow_id"])

    async def test_an_older_speakers_is_as_before(self):
        self.old_speakers = True
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.assertEqual([(p["id"], p["home"], p["state"]) for p in self.wall()["profiles"]], [
            (HOME, True, "ready"), (NORA, False, "needs_update"), (EMIL, False, "needs_update")])
        self.log.clear()
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("play", USERS[HOME], USERS[HOME])])

    # --- somebody leaves ---
    async def test_when_a_person_leaves_huset_is_back_on_the_speaker(self):
        await self.on_speaker(EMIL)
        await self.hass.config_entries.async_remove(EMIL)
        await self.settled()
        self.assertEqual(self.sent("login"), [("login", USERS[NORA])])
        self.assertEqual(self.wall("chosen", "playing"), (NORA, NORA))
        # The first one is whose login the engine keeps for itself when a login is deleted.
        self.assertEqual(self.lists[-1], {"accounts": [sha(USERS[NORA]), sha(USERS[HOME])],
                                          "forget": [sha(USERS[EMIL])]})

    async def test_when_huset_leaves_the_first_account_is_huset_again_and_takes_it_back_later(self):
        await self.on_speaker(NORA)
        await self.hass.config_entries.async_remove(NORA)
        await self.settled()
        self.assertEqual(self.sent("login"), [("login", USERS[HOME])])
        self.assertEqual(self.names(), [(HOME, True, "Account Alpha"), (EMIL, False, "Emil")])
        self.assertEqual(self.wall("chosen", "playing", "loan_until"), (HOME, HOME, None))
        await self.add(NORA)
        await self.settled()
        self.assertEqual(self.names()[0], (NORA, True, "Nora"))


class FirstAccountTests(HusetWorld):
    """The home whose first account is the shared one can say so, and has the same rules."""

    chosen_home = HOME

    async def test_the_first_account_can_be_chosen_as_huset(self):
        self.assertEqual(self.names()[0], (HOME, True, "Account Alpha"))
        await self.on_speaker(EMIL, "playing")
        self.phones[USERS[EMIL]] = self.player("car")
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME])])
        self.assertEqual(self.wall("chosen", "reason"), (HOME, ELSEWHERE))


class ChoosingHusetTests(world.World):
    people = (EMIL,)

    async def added(self, wanted):
        flow = PodConnectFlowHandler()
        flow.hass, flow.context, flow.handler = self.hass, {"source": SOURCE_USER}, "podconnect"
        flow.flow_id = "flow"
        me = world.Me(200, {"id": USERS[NORA], "display_name": "Nora"})
        with patch.object(config_flow, "async_get_clientsession", return_value=me):
            asked = await flow.async_oauth_create_entry(
                {"auth_implementation": "podconnect", "token": {"access_token": "x"}})
        self.assertEqual((asked["type"], asked["step_id"], asked["description_placeholders"]),
                         (FlowResultType.FORM, "home_profile", {"name": "Nora"}))
        self.assertEqual(asked["data_schema"]({}), {"home_profile": False})
        self.assertNotIn("home_profile", self.home.options)  # The question alone changes nothing.
        return await flow.async_step_home_profile({"home_profile": wanted})

    async def test_it_is_asked_when_an_account_is_added(self):
        for wanted in (False, True):
            with self.subTest(wanted=wanted):
                result = await self.added(wanted)
                self.assertEqual((result["type"], result["title"], result["version"]),
                                 (FlowResultType.CREATE_ENTRY, "Nora", 2))
                self.assertNotIn("home_profile", result["data"])
        self.assertEqual(self.home.options["home_profile"], sha(USERS[NORA]))
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))
        self.assertTrue(self.wall()["profiles"][0]["home"])  # Nora is not here yet: the home is as it was.
        await self.add(NORA)
        await self.settled()
        self.assertEqual([p["id"] for p in self.wall()["profiles"] if p["home"]], [NORA])

    async def options(self, entry_id, values=None):
        manager = self.hass.config_entries.options
        form = await manager.async_init(entry_id)
        if values is None:
            manager.async_abort(form["flow_id"])
            return form
        done = await manager.async_configure(form["flow_id"], values)
        await self.settled()
        return done

    async def test_it_can_be_changed_later_on_any_account(self):
        await self.add(NORA)
        await self.settled()
        owner, url = self.data, self.home.options["speakers_url"]
        await self.options(NORA, {"home_profile": True})
        self.assertEqual(self.home.options["home_profile"], sha(USERS[NORA]))
        self.assertIs(self.data, owner)
        await self.options(EMIL, {"home_profile": False})  # Not Emil: that says nothing about Nora.
        self.assertEqual(self.home.options["home_profile"], sha(USERS[NORA]))
        self.assertEqual((await self.options(NORA))["data_schema"]({}), {"home_profile": True})
        await self.options(NORA, {"home_profile": False})
        self.assertNotIn("home_profile", self.home.options)
        with patch.object(config_flow.PodConnectOptionsFlow, "_targets_now", AsyncMock(return_value=[])):
            form = await self.options(HOME)
            self.assertEqual(form["data_schema"]({}), {"speakers_url": url, "home_profile": False})
            await self.options(HOME, {"speakers_url": url, "home_profile": True})
        self.assertEqual(self.home.options["home_profile"], sha(USERS[HOME]))
        self.assertIs(self.data, owner)

    async def test_a_home_with_one_account_is_not_asked(self):
        await self.hass.config_entries.async_remove(EMIL)
        await self.settled()
        form = await self.options(HOME)
        self.assertEqual([str(key) for key in form["data_schema"].schema], ["speakers_url"])



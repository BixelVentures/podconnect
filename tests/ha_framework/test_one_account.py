"""A home with one Spotify account, whose speaker somebody else has used: their login stays on the speaker, and Spotify
answers 404 to everything the home's own account starts there."""

import asyncio
from unittest.mock import patch

import test_profiles as world
import test_profiles_standard as adding
from aiohttp import web
from homeassistant.config_entries import ConfigEntryDisabler, ConfigEntryState

from custom_components.podconnect import profiles

HOME, NORA, USERS, sha = world.HOME, world.NORA, world.USERS, world.sha
LOGIN, PLAY, NOT_SEEN = ("login", USERS[HOME]), ("play", USERS[HOME], USERS[HOME]), "speaker_not_on_spotify"
GUEST = "somebody-else"


class Speaker:
    """Spotify knows the speaker only for the account it is logged in as."""

    async def spotify(self, user, path, method, body):
        if method == "PUT" and user != self.user and not self.same_person:
            self.log.append(("refused", user))
            return web.json_response({"error": {"status": 404, "message": "Device not found"}}, status=404)
        return await super().spotify(user, path, method, body)

    same_person = False  # Spotify's user name on the speaker is not always the account's id

    async def engine_login(self, digest):
        if not any(sha(user) == digest for user in self.saved):
            self.log.append(("login", None))
            return web.json_response({"error": "login_missing"}, status=409)
        return await super().engine_login(digest)

    async def guest(self, music=None):
        self.user, self.music = GUEST, music
        await self.settled()
        self.log.clear()


class OneAccountTests(Speaker, world.World):
    people = ()

    async def away_and_back(self):
        self.speakers_down = True
        await self.settled()
        self.speakers_down = False
        await self.settled()

    async def test_speakers_is_told_once_each_time_it_comes_back(self):
        only = {"accounts": [sha(USERS[HOME])]}
        self.assertEqual(self.lists.count(only), 1)
        self.lists.clear()  # The world begins with another home, which is told of as well.
        await self.away_and_back()
        self.assertEqual(self.lists, [only])
        for _ in range(3):
            await self.settled()
        self.assertEqual(self.lists, [only])
        await self.away_and_back()
        self.assertEqual(self.lists, [only] * 2)
        await self.start()
        self.assertEqual(self.sent("login", "play"), [PLAY])

    async def test_an_older_speakers_is_asked_once_and_plays_as_before(self):
        self.old_speakers = True
        with self.assertNoLogs("custom_components.podconnect", "WARNING"):
            await self.hass.config_entries.async_reload(HOME)
            await self.settled()
            for _ in range(3):
                await self.settled()
        self.assertEqual(self.sent("list"), [("list", None)])
        await self.start()
        self.assertEqual(self.sent("login", "play"), [PLAY])

    async def test_a_start_puts_the_homes_own_login_back(self):
        await self.guest()
        await self.start()
        self.assertEqual(self.sent("login", "refused", "play"), [LOGIN, PLAY])
        await self.start(world.SONG[:-1] + "B")
        self.assertEqual(self.sent("login", "refused", "play"), [LOGIN, PLAY, PLAY])

    async def test_a_guests_music_is_never_ended_and_is_the_reason(self):
        for music in ("playing", "paused", "connecting"):
            with self.subTest(music=music):
                await self.guest(music)
                self.assertEqual((await self.refused(self.start()))[0], "other_account_playing")
                self.assertEqual((self.sent("login"), self.user, self.music), ([], GUEST, music))

    async def test_a_guests_music_stays_in_its_room(self):
        for heard in (True, False):
            with self.subTest(heard=heard):
                await self.guest("playing" if heard else None)
                self.music = "playing"
                self.assertEqual((await self.refused(self.start(room="room-beta")))[0], "other_account_playing")
                self.assertEqual(self.sent("room", "login", "play", "refused"), [])

    async def test_a_guest_who_began_a_moment_ago_plays_on(self):
        await self.guest()
        self.music = "playing"  # Home Assistant has not heard of it yet.
        self.assertEqual((await self.refused(self.start()))[0], "other_account_playing")
        self.assertEqual((self.sent("login"), self.user, self.music), ([], GUEST, "playing"))

    async def test_no_answer_is_never_nothing_plays(self):
        """The engine is busy for a moment, or Speakers does not answer, just as a guest's music plays."""
        for engine in ("busy", "rooms down"):
            for heard in (False, True):
                with self.subTest(engine=engine, heard=heard):
                    await self.guest("playing" if heard else None)
                    self.music, self.engine_state = "playing", engine
                    if engine == "busy":
                        await self.settled()
                        self.log.clear()
                    self.assertIn((await self.refused(self.start()))[0], (NOT_SEEN, "other_account_playing"))
                    self.assertEqual((self.sent("login"), self.user, self.music), ([], GUEST, "playing"))
                    self.engine_state = None

    async def test_a_speaker_nobody_is_logged_in_on_gets_the_homes_login(self):
        for restarted in (False, True):
            with self.subTest(restarted=restarted):
                self.engine_state, self.user, self.data.start = "nobody", GUEST, None
                if restarted:
                    await self.hass.config_entries.async_reload(HOME)
                await self.settled()
                self.log.clear()
                self.after_login = lambda: setattr(self, "engine_state", None)
                await self.start()
                self.assertEqual(self.sent("login", "refused", "play"), [LOGIN, PLAY])

    async def test_a_home_with_another_name_on_the_speaker_is_not_logged_in_again_and_again(self):
        self.saved, self.same_person = set(), True
        await self.guest()
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.log.clear()
        for letter in "ABC":
            self.data.start = None
            await self.start(world.SONG[:-1] + letter)
        self.assertEqual(self.sent("login", "play"), [("play", USERS[HOME], GUEST)] * 3)

    async def test_the_homes_login_is_known_from_the_moment_its_phone_gave_it(self):
        self.saved = set()
        await self.guest()
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()
        self.user, self.saved = USERS[HOME], {USERS[HOME]}  # The engine keeps it by itself.
        await self.settled()
        await self.guest()
        await self.start()
        self.assertEqual(self.sent("login", "refused", "play"), [LOGIN, PLAY])

    async def test_without_a_login_of_its_own_the_start_is_tried_as_before(self):
        self.saved = set()
        await self.guest()
        self.assertEqual((await self.refused(self.start()))[0], NOT_SEEN)
        # The same account under another name: it never was a guest, and its own music does not stop it.
        self.same_person = True
        for music in (None, "playing"):
            await self.guest(music)
            await self.start()
            self.assertEqual(self.sent("play", "refused"), [("play", USERS[HOME], GUEST)])

    async def test_a_login_that_does_not_go_through_is_not_the_starts_answer(self):
        for answer in ("login_failed", "talk_in_progress", "lost", "done, then lost"):
            with self.subTest(answer=answer):
                await self.guest()
                self.login = answer
                if answer == "done, then lost":
                    await self.start()
                    self.assertEqual(self.sent("login", "play"), [LOGIN, PLAY])
                else:
                    self.assertEqual((await self.refused(self.start()))[0], NOT_SEEN)
                    self.assertEqual(self.sent("login"), [LOGIN])

    async def test_a_newer_press_takes_over_while_the_login_is_on_its_way(self):
        await self.guest()
        self.login_gate = asyncio.Event()
        first = self._task(self.start())
        await self.until(lambda: self.sent("login"))
        second = self._task(self.start(world.SONG[:-1] + "B"))
        await asyncio.sleep(0.05)
        self.login_gate.set()
        await asyncio.gather(first, second, return_exceptions=True)
        self.assertEqual(self.sent("login", "play"), [LOGIN, PLAY])

    async def test_the_log_says_it_once_per_change_and_never_who(self):
        with self.assertLogs("custom_components.podconnect", "WARNING") as logs:
            for _ in range(2):
                await self.guest()
                await self.settled()
                self.user = USERS[HOME]
                await self.settled()
        self.assertEqual(len([line for line in logs.output if "speaker_login event=another_account" in line]), 2)
        self.assertNotRegex("\n".join(logs.output), "|".join((GUEST, *USERS.values(), sha(GUEST), sha(USERS[HOME]))))


class SleepingAccountTests(Speaker, world.World):
    """A second account that is not loaded: the wall shows one, but the speaker may be logged in as the other."""

    people = (NORA,)

    async def test_a_start_is_the_homes_whatever_became_of_the_other(self):
        for name in ("turned off", "not loaded"):
            with self.subTest(name=name):
                self.data.start = None  # The one before belongs to another evening.
                self.assertTrue((await self.choose(NORA))["ok"])
                self.assertEqual(self.user, USERS[NORA])
                if name == "turned off":
                    await self.hass.config_entries.async_set_disabled_by(NORA, ConfigEntryDisabler.USER)
                    await self.hass.config_entries.async_reload(HOME)
                else:
                    with patch.object(profiles.Profiles, "add", side_effect=KeyError("x")):
                        await self.hass.config_entries.async_reload(HOME)
                await self.settled()
                self.log.clear()
                self.assertIsNone(self.wall())
                await self.start()
                self.assertEqual(self.sent("login", "refused", "play"), [LOGIN, PLAY])
                await self.hass.config_entries.async_set_disabled_by(NORA, None)
                await self.hass.config_entries.async_reload(NORA)
                await self.settled()


class AddingToOneTests(Speaker, adding.AddingTests):
    """The rule: adding an account never touches the one that works."""

    async def attempt(self):
        """What the page is told in the end."""
        first = await self.flows.async_init("podconnect", context={"source": "user"})
        if first["type"] == "abort":
            return first["reason"]
        step = await self.leave(first)
        await self.back(step)
        return (await self.flows.async_configure(step["flow_id"]))["reason"]

    def home_as_it_is(self):
        return dict(self.home.data), dict(self.home.options), self.home.title, self.home.state, id(self.data), (
            self.data.profiles._told, self.user, self.lists[:], self.sent("login", "control", "room", "play"))

    async def test_an_attempt_that_fails_leaves_nothing_behind(self):
        self.codes = 9
        for name, who, status, reason in (
            ("the browser is signed in as the home", USERS[HOME], 200, "already_configured"),
            ("not on the app's list", USERS[NORA], 403, "user_not_registered"),
            ("Spotify is busy", USERS[NORA], 429, "connection_error"),
            ("a name that may be spelled otherwise", "Nora X", 200, "user_name_unsupported"),
        ):
            with self.subTest(name=name):
                before = self.home_as_it_is()
                self.who, self.me_status = who, status
                self.assertEqual(await self.attempt(), reason)
                await self.settled()
                self.assertEqual(self.home_as_it_is(), before)
                self.assertIs(self.home.state, ConfigEntryState.LOADED)
                self.assertEqual((self.flows.async_progress(), self.wall()), ([], None))
        await self.start()
        self.assertEqual(self.sent("login", "play"), [PLAY])

    async def test_the_account_that_the_speaker_is_already_logged_in_as_can_be_added(self):
        """The home's own is not on the speaker, because this one is."""
        self.saved = {USERS[NORA]}
        self.user = USERS[NORA]
        await self.settled()
        self.assertEqual(await self.attempt(), "account_saved")
        await self.settled()
        self.assertEqual(self.wall("chosen", "playing"), (self.added()[0].entry_id,) * 2)
        self.assertEqual([(p["name"], p["home"], p["state"]) for p in self.wall()["profiles"]],
                         [("Account Alpha", True, "needs_phone"), ("Nora", False, "ready")])
        self.log.clear()
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("play", USERS[NORA], USERS[NORA])])

    async def test_a_home_whose_login_the_speaker_keeps_is_known(self):
        await self.guest()
        self.assertEqual(await self.attempt(), "account_saved")

    async def test_anybody_else_waits_until_the_speaker_knows_the_home(self):
        self.saved = set()
        for name, unique_id in (("another guest", USERS[HOME]), ("a home that may be spelled otherwise", "Home X")):
            with self.subTest(name=name):
                self.hass.config_entries.async_update_entry(self.home, unique_id=unique_id)
                await self.guest()
                await self.hass.config_entries.async_reload(HOME)
                await self.settled()
                if unique_id != USERS[HOME]:
                    self.user = USERS[NORA]
                    await self.settled()
                self.exchanged = 0
                self.assertEqual(await self.attempt(), "home_not_confirmed")
                self.assertEqual((self.added(), self.flows.async_progress()), ([], []))


for _name in [name for name in dir(adding.AddingTests) if name.startswith("test_")]:
    setattr(AddingToOneTests, _name, None)  # Run in their own file.

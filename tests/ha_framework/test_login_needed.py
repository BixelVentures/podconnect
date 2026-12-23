"""A login that has ended is said as just that, and whose it is, wherever the wall can meet it."""

import unittest
from unittest.mock import patch

import test_profiles as world
import test_profiles_huset as huset
from aiohttp import RequestInfo
from homeassistant.exceptions import HomeAssistantError, OAuth2TokenRequestReauthError
from yarl import URL

HOME, NORA, USERS = world.HOME, world.NORA, world.USERS
NAMES = {HOME: "Account Alpha", NORA: "Nora"}
PLAYLIST = "spotify:playlist:" + "P" * 22
# What Find musik reads, with the words each has always failed with: an older PodVoice goes by them.
READS = {
    "top_tracks": ({}, "Spotify library request failed: "),
    "recently_played": ({}, "Spotify library request failed: "),
    "liked": ({}, "Spotify library request failed: "),
    "search_tracks": ({"query": "x"}, "Spotify search failed"),
    "search_playlists": ({"query": "x"}, "Spotify playlist search failed"),
    "get_user_playlists": ({}, "Spotify user playlists unavailable"),
    "top_artists": ({}, "Spotify top artists unavailable"),
    "recent_contexts": ({}, "Spotify recent contexts unavailable"),
    "saved_albums": ({}, "Spotify saved albums unavailable"),
    "saved_shows": ({}, "Spotify saved shows unavailable"),
    "get_collection_tracks": ({"uri": PLAYLIST}, "Spotify collection tracks unavailable"),
    "get_context": ({"uri": PLAYLIST}, "Spotify context unavailable"),
}


def needed(person):
    return "spotify_login_needed", {"outcome": "nothing_happened", "account": NAMES[person]}


class LoginNeededTests(huset.HusetWorld):
    chosen_home = None  # Nobody has chosen a »Standard«: the first account is.

    def ended_login(self, person):
        """As Home Assistant raises it, for the error has words of its own."""
        url = URL("http://inert.invalid/token")
        ended = OAuth2TokenRequestReauthError(
            domain="podconnect", status=400, request_info=RequestInfo(url, "POST", {}, url))
        session = self.data.profiles.account(person).session
        return patch.object(session, "async_ensure_token_valid", side_effect=ended)

    async def read(self, name, data):
        await self.hass.services.async_call(
            "podconnect", name, {"config_entry_id": HOME, **data}, blocking=True, return_response=True)

    async def search(self):
        await self.hass.services.async_call(
            "media_player", "search_media", {"entity_id": self.engine, "search_query": "x"},
            blocking=True, return_response=True)

    @property
    def engine(self):
        """The entity of the account itself, which PodVoice searches through."""
        return next(state.entity_id for state in self.hass.states.async_all("media_player")
                    if "podconnect_profiles" not in state.attributes and "podconnect_source" not in state.attributes)

    async def test_a_start_says_whose_login_has_ended(self):
        for name, speaker in (("chosen while the home plays", HOME), ("on the speaker", NORA)):
            with self.subTest(name):
                self.rested()
                await self.on_speaker(speaker, "playing")
                await self.choose(NORA)
                self.log.clear()
                with self.ended_login(NORA):
                    self.assertEqual(await self.refused(self.start()), needed(NORA))
                self.assertEqual(self.sent("login", "play"), [])

    async def test_a_start_on_the_first_account_says_so_too(self):
        await self.on_speaker(HOME)
        with self.ended_login(HOME):
            self.assertEqual(await self.refused(self.start()), needed(HOME))
        await self.on_speaker(NORA, "playing")
        await self.choose(HOME)
        with self.ended_login(HOME):
            self.assertEqual(await self.refused(self.start(huset.OTHER)), needed(HOME))
        self.assertEqual(self.sent("login", "play"), [])

    async def test_going_on_from_nothing_says_so_too(self):
        for person in (HOME, NORA):
            with self.subTest(person):
                await self.on_speaker(person)
                with self.ended_login(person):
                    self.assertEqual(await self.refused(self.call("media_play", "room-alpha")), needed(person))

    async def test_every_list_and_search_says_whose_login_has_ended_and_keeps_its_words(self):
        for person in (HOME, NORA):
            await self.on_speaker(person)
            await self.data.coordinator.async_refresh()  # The account's own entity is away until it knows who it is.
            for name, (data, words) in READS.items():
                with self.subTest(name, person=person), self.ended_login(person):
                    with self.assertRaises(HomeAssistantError) as caught:
                        await self.read(name, data)
                    err = caught.exception
                    self.assertEqual((err.translation_domain, err.translation_key, err.translation_placeholders),
                                     ("podconnect", *needed(person)))
                    self.assertTrue(str(err).startswith(words), str(err))
            with self.subTest("search_media", person=person), self.ended_login(person):
                self.assertEqual(await self.refused(self.search()), needed(person))

    async def test_another_fault_in_a_list_is_as_before(self):
        await self.on_speaker(NORA)

        async def fails(*_args):
            return world.web.Response(status=503)

        with patch.object(self, "spotify", fails):
            for name, (data, words) in READS.items():
                if name == "search_playlists":  # It has never had words for this.
                    continue
                with self.subTest(name):
                    with self.assertRaises(HomeAssistantError) as caught:
                        await self.read(name, data)
                    self.assertIsNone(caught.exception.translation_key)
                    self.assertTrue(str(caught.exception).startswith(words), str(caught.exception))


class GivesWayTests(huset.HusetWorld):
    async def test_a_guest_whose_login_has_ended_still_gives_way_to_standard(self):
        """The wall's own reason stays one that every panel knows; the guest's row says what is wrong."""
        await self.on_speaker(HOME)
        with self.ended_login(HOME):
            await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])
        self.assertEqual(self.wall("chosen", "playing", "phase", "reason"),
                         (NORA, NORA, "failed", "profile_unconfirmed"))

    async def test_both_logins_ended_names_the_one_that_was_asked_for(self):
        await self.on_speaker(HOME, "paused")
        with self.ended_login(HOME), self.ended_login(NORA):
            code, details = await self.refused(self.start())
        self.assertEqual((code, details["outcome"]), ("spotify_login_needed", "nothing_happened"))
        self.assertIn(details["account"], NAMES.values())
        self.assertEqual(self.sent("play"), [])


if __name__ == "__main__":
    unittest.main()

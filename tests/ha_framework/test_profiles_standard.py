"""Several Spotify accounts on one screen: a new one is kept as soon as its login is, and one that is broken is
nobody else's problem."""

import asyncio
from types import SimpleNamespace
from unittest.mock import PropertyMock, patch

import test_profiles as world
from aiohttp import web
from homeassistant.components.http import KEY_HASS
from homeassistant.config_entries import SOURCE_REAUTH, SOURCE_USER, ConfigEntryState
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers.config_entry_oauth2_flow import (
    LocalOAuth2Implementation,
    OAuth2AuthorizeCallbackView,
)
from yarl import URL

from custom_components.podconnect import config_flow, profiles
from custom_components.podconnect.const import SPOTIFY_SCOPES

HOME, NORA, EMIL, USERS, sha = world.HOME, world.NORA, world.EMIL, world.USERS, world.sha


class AddingTests(world.World):
    """The login leaves the page for Spotify and comes back through Home Assistant's own callback."""

    people = ()

    async def asyncSetUp(self):
        self.who, self.me_status, self.exchanged, self.codes = USERS[NORA], 200, 0, 1
        self.exchange_gate = None
        await super().asyncSetUp()
        for target, name, value in (
            (config_flow, "SPOTIFY_API", self.base + "/spotify"),
            (config_flow, "CALL_S", 0.05),
            (config_flow, "STAY_S", 0.2),
        ):
            self.stack.enter_context(patch.object(target, name, value, create=True))
        self.stack.enter_context(patch.object(
            LocalOAuth2Implementation, "redirect_uri", PropertyMock(return_value="http://home/auth/external/callback")
        ))

    async def _backend(self, request):
        if request.path == "/oauth/token" and (await request.post()).get("grant_type") == "authorization_code":
            self.exchanged += 1
            if self.exchange_gate is not None:
                await self.exchange_gate.wait()
            if self.exchanged > self.codes:
                return web.json_response({"error": "invalid_grant"}, status=400)  # A code can be used only once.
            return web.json_response({"access_token": self.who, "refresh_token": "new", "expires_in": 3600,
                                      "token_type": "Bearer", "scope": " ".join(SPOTIFY_SCOPES)})
        if request.path == "/spotify/me":
            return web.json_response({"id": self.who, "display_name": "Nora", "images": []}, status=self.me_status)
        return await super()._backend(request)

    @property
    def flows(self):
        return self.hass.config_entries.flow

    def added(self):
        return [e for e in self.hass.config_entries.async_entries("podconnect") if e.unique_id == USERS[NORA]]

    async def to_spotify(self):
        step = await self.flows.async_init("podconnect", context={"source": SOURCE_USER})
        return await self.leave(step)

    async def leave(self, step):
        if step["type"] is FlowResultType.FORM:
            answer = {} if step["step_id"] == "reauth_confirm" else {"implementation": "podconnect"}
            step = await self.flows.async_configure(step["flow_id"], answer)
        self.assertIs(step["type"], FlowResultType.EXTERNAL_STEP)
        return step

    async def back(self, step, **answer):
        """Spotify sends the browser to Home Assistant, which closes that page."""
        query = {"state": URL(step["url"]).query["state"], **(answer or {"code": "once"})}
        request = SimpleNamespace(query=query, app={KEY_HASS: self.hass})
        self.assertEqual((await OAuth2AuthorizeCallbackView().get(request)).status, 200)

    async def test_an_account_is_there_when_nobody_came_back_to_the_page(self):
        await self.back(await self.to_spotify())
        await self.until(self.added)
        await self.settled()
        self.assertEqual([(p["name"], p["home"], p["state"]) for p in self.wall()["profiles"]],
                         [("Account Alpha", True, "ready"), ("Nora", False, "ready")])
        self.assertNotIn("home_profile", self.home.options)
        await self.until(lambda: not self.flows.async_progress())
        self.assertEqual((len(self.added()), self.exchanged), (1, 1))

    async def test_a_page_that_is_there_waits_for_the_answer(self):
        self.exchange_gate = asyncio.Event()
        step = await self.to_spotify()
        await self.back(step)
        page = self._task(self.flows.async_configure(step["flow_id"]))
        await self.until(lambda: self.exchanged)
        self.exchange_gate.set()
        self.assert_saved(await page)

    def assert_saved(self, told):
        self.assertEqual((told["type"], told["reason"]), (FlowResultType.ABORT, "account_saved"))
        self.assertEqual((len(self.added()), self.exchanged, self.flows.async_progress()), (1, 1, []))

    async def test_closing_the_dialog_after_the_login_never_loses_it(self):
        for when in ("at once", "while Spotify answers", "while the page waits"):
            with self.subTest(when=when):
                self.exchanged, self.exchange_gate = 0, asyncio.Event()
                step = await self.to_spotify()
                await self.back(step)
                page = None
                if when != "at once":
                    await self.until(lambda: self.exchanged)
                if when == "while the page waits":
                    page = self._task(self.flows.async_configure(step["flow_id"]))
                    await asyncio.sleep(0.02)
                self.flows.async_abort(step["flow_id"])
                self.exchange_gate.set()
                await self.until(self.added)
                await self.settled()
                if page is not None:
                    await page
                self.assertEqual((len(self.added()), self.exchanged), (1, 1))
                self.assertEqual([p["name"] for p in self.wall()["profiles"]], ["Account Alpha", "Nora"])
                await self.hass.config_entries.async_remove(self.added()[0].entry_id)
                await self.settled()

    async def test_closing_the_dialog_before_the_login_adds_nothing(self):
        step = await self.to_spotify()
        self.flows.async_abort(step["flow_id"])
        await asyncio.sleep(0.1)
        self.assertEqual((self.added(), self.exchanged), ([], 0))

    async def test_a_page_that_slept_is_called_until_it_asks_also_after_a_second_trip(self):
        # Nothing else in Home Assistant's page moves that dialog on.
        self.stack.enter_context(patch.object(config_flow, "STAY_S", 5))
        step = await self.to_spotify()
        await self.back(step)
        await self.until(self.added)
        await self.back(step, code="another")  # Pressed »Open website« again: no error page.
        called = []
        self.addCleanup(self.hass.bus.async_listen("data_entry_flow_progressed", lambda e: called.append(e.data)))
        await self.until(lambda: called)
        self.assert_saved(await self.flows.async_configure(called[0]["flow_id"]))

    async def test_the_same_person_twice_is_one_account_and_the_second_page_is_told(self):
        self.codes = 3  # Every trip to Spotify has its own.
        first, second = await self.to_spotify(), await self.to_spotify()
        await self.back(first)
        await self.back(second)
        told = [await self.flows.async_configure(step["flow_id"]) for step in (first, second)]
        third = await self.to_spotify()
        await self.back(third)
        told.append(await self.flows.async_configure(third["flow_id"]))
        self.assertEqual(told[0]["reason"], "account_saved")
        self.assertIn(told[1]["reason"], ("already_configured", "already_in_progress"))
        self.assertEqual(told[2]["reason"], "already_configured")
        self.assertEqual(len(self.added()), 1)

    async def test_a_renewed_login_is_kept_too(self):
        self.who = USERS[HOME]
        self.home.async_start_reauth(self.hass)
        await self.hass.async_block_till_done()
        flow = next(iter(self.home.async_get_active_flows(self.hass, {SOURCE_REAUTH})))
        await self.back(await self.leave(await self.flows.async_configure(flow["flow_id"])))
        self.flows.async_abort(flow["flow_id"])  # Closed at once.
        await self.until(lambda: self.home.data["token"].get("refresh_token") == "new")
        await self.settled()
        self.assertEqual((self.flows.async_progress(), self.wall()), ([], None))

    async def test_a_login_that_nobody_sees_fail_is_said_in_the_log(self):
        self.me_status = 403
        with self.assertLogs("custom_components.podconnect", "WARNING") as logs:
            await self.back(await self.to_spotify())
            await self.until(lambda: not self.flows.async_progress())
        self.assertIn("login event=not_saved reason=user_not_registered", logs.output[-1])
        self.assertNotRegex("\n".join(logs.output), "nora|Nora")
        self.assertEqual(self.added(), [])

    async def test_somebody_who_says_no_to_spotify_adds_nothing(self):
        await self.back(await self.to_spotify(), error="access_denied")
        await self.until(lambda: not self.flows.async_progress())
        self.assertEqual((self.added(), self.exchanged), ([], 0))

    async def test_somebody_who_says_no_and_then_yes_is_added(self):
        step = await self.to_spotify()
        await self.back(step, error="access_denied")
        await self.back(step)
        self.assert_saved(await self.flows.async_configure(step["flow_id"]))


class BrokenAccountTests(world.World):
    """One added account that cannot be loaded never takes the rooms or the other accounts with it."""

    async def restart_home(self):
        await self.hass.config_entries.async_reload(HOME)
        await self.settled()

    def asked_to_log_in(self):
        return [flow["context"].get("entry_id") for flow in self.hass.config_entries.flow.async_progress()]

    async def test_a_login_app_that_is_gone_asks_only_that_person(self):
        nora = self.hass.config_entries.async_get_entry(NORA)
        self.hass.config_entries.async_update_entry(nora, data={**nora.data, "auth_implementation": "gone"})
        await self.restart_home()
        self.assertIs(self.home.state, ConfigEntryState.LOADED)
        self.assertEqual(self.asked_to_log_in(), [NORA])
        self.assertEqual([p["id"] for p in self.wall()["profiles"]], [HOME, EMIL])
        await self.start()
        self.assertEqual(self.sent("play"), [("play", USERS[HOME], USERS[HOME])])

    async def test_an_account_that_breaks_in_any_way_is_skipped_and_said_without_its_name(self):
        real = profiles.async_get_config_entry_implementation

        async def broken(hass, entry):
            if entry.entry_id == NORA:
                raise KeyError("Nora")
            return await real(hass, entry)

        with (
            patch.object(profiles, "async_get_config_entry_implementation", broken),
            self.assertLogs("custom_components.podconnect", "WARNING") as logs,
        ):
            await self.restart_home()
        self.assertIs(self.home.state, ConfigEntryState.LOADED)
        self.assertEqual([p["id"] for p in self.wall()["profiles"]], [HOME, EMIL])
        self.assertIn("profile event=not_loaded reason=KeyError", "\n".join(logs.output))
        self.assertNotRegex("\n".join(logs.output), "nora|Nora")


class ReturnTests(world.World):
    """The way back to the account that is the screen's own, when its login does not go through."""

    people = (NORA,)

    async def asyncSetUp(self):
        await super().asyncSetUp()
        self.stack.enter_context(patch.object(profiles, "LOAN_S", 60))
        await self.choose(NORA)
        self.login = "login_failed"

    def left(self):
        return round(self.data.profiles._loan_timer.when() - self.hass.loop.time())

    async def over(self):
        self.data.profiles._loan_timer.cancel()
        self.data.profiles._loan_over()
        await self.until(lambda: self.data.profiles._trying is None)
        await self.settled()

    async def test_the_tries_grow_further_and_further_apart(self):
        waited = []
        for _ in range(6):
            await self.over()
            waited.append(self.left() / 60)
        self.assertEqual(waited, [1, 2, 4, 12, 12, 12])  # Of half an hour: 30 minutes, 1, 2 and then 6 hours.
        self.login = None
        await self.over()
        self.assertEqual(self.wall("chosen", "playing", "phase"), (HOME, HOME, "ready"))

    async def test_somebody_who_uses_the_screen_starts_it_over(self):
        for use in ("a press", "a song"):
            with self.subTest(use=use):
                for _ in range(3):
                    await self.over()
                self.assertEqual(self.left(), 240)
                if use == "a press":
                    await self.choose(NORA)
                else:
                    self.music = "playing"
                    await self.settled()
                    self.music = None
                    await self.settled()
                self.assertEqual(self.left(), 60)


class ChoosingStandardTests(world.World):
    """»Gør til standard«: one press on the wall, which never touches the music."""

    async def make(self, person):
        answer = await self.hass.services.async_call(
            "podconnect", "choose_standard", {"config_entry_id": HOME, "profile_id": person}, blocking=True,
            return_response=True,
        )
        await self.settled()
        return answer

    def standard(self):
        return self.home.options.get("home_profile"), [p["id"] for p in self.wall()["profiles"] if p["home"]]

    def is_standard(self, person):
        self.assertEqual(self.standard(), (sha(USERS[person]), [person]))

    async def test_the_new_standard_is_chosen_when_the_old_one_was(self):
        owner = self.data
        self.assertEqual(await self.make(NORA),
                         {"ok": True, "phase": "ready", "reason": None, "chosen": NORA, "playing": NORA})
        self.is_standard(NORA)
        self.assertEqual(self.sent("login"), [("login", USERS[NORA])])
        self.assertIsNone(self.wall()["loan_until"])
        self.assertIs(self.data, owner)
        self.log.clear()
        self.assertTrue((await self.make(NORA))["ok"])  # Pressed again: it already is.
        self.assertEqual(self.sent("login"), [])

    async def test_it_never_stops_music(self):
        self.music = "playing"
        await self.settled()
        self.log.clear()
        self.assertEqual((await self.make(NORA))["phase"], "next_start")
        self.is_standard(NORA)
        self.assertEqual(self.sent("login", "control", "play", "room"), [])
        self.assertEqual((self.music, self.user), ("playing", USERS[HOME]))
        await self.start()
        self.assertEqual(self.sent("login", "play"), [("login", USERS[NORA]), ("play", USERS[NORA], USERS[NORA])])

    async def test_a_guest_who_is_chosen_stays(self):
        await self.choose(EMIL)
        self.log.clear()
        self.assertTrue((await self.make(NORA))["ok"])
        self.is_standard(NORA)
        self.assertEqual(self.wall("chosen", "playing"), (EMIL, EMIL))
        self.assertEqual(self.sent("login"), [])
        self.assertIsNotNone(self.wall()["loan_until"])  # And goes home to Nora as any guest does.
        self.assertTrue((await self.make(EMIL))["ok"])  # The guest who is here becomes the standard.
        self.is_standard(EMIL)
        self.assertIsNone(self.wall()["loan_until"])
        self.assertEqual(self.sent("login"), [])

    async def test_an_account_that_is_not_ready_is_refused_and_changes_nothing(self):
        self.saved.discard(USERS[NORA])
        self.data.profiles._saved.discard(sha(USERS[NORA]))
        self.hass.config_entries.async_get_entry(EMIL).async_start_reauth(self.hass)
        await self.hass.async_block_till_done()
        for person, reason in ((NORA, "needs_phone"), (EMIL, "needs_login")):
            answer = await self.make(person)
            self.assertEqual((answer["ok"], answer["reason"]), (False, reason))
            self.assertEqual(self.standard(), (None, [HOME]))
        self.assertEqual(self.sent("login"), [])
        with self.assertRaises(world.HomeAssistantError):
            await self.make("somebody")

    async def test_a_login_that_does_not_go_through_leaves_the_old_standard(self):
        self.login = "login_timeout"
        answer = await self.make(NORA)
        self.assertEqual((answer["ok"], answer["reason"]), (False, "timeout"))
        self.assertEqual(self.standard(), (None, [HOME]))
        self.assertEqual(self.wall("chosen", "playing"), (HOME, HOME))

    async def test_the_newest_of_two_presses_is_the_standard(self):
        self.login_gate = asyncio.Event()
        first = self._task(self.make(NORA))
        await self.until(lambda: self.sent("login"))
        second = self._task(self.make(EMIL))
        await asyncio.sleep(0.05)
        self.login_gate.set()
        await asyncio.gather(first, second)
        self.is_standard(EMIL)
        self.assertEqual(self.wall("chosen", "playing"), (EMIL, EMIL))

    async def test_a_guest_chosen_right_after_does_not_undo_it(self):
        self.login_gate = asyncio.Event()
        first = self._task(self.make(NORA))
        await self.until(lambda: self.sent("login"))
        second = self._task(self.choose(EMIL))
        await asyncio.sleep(0.05)
        self.login_gate.set()
        await asyncio.gather(first, second)
        self.assertTrue(first.result()["ok"])
        await self.settled()
        self.is_standard(NORA)
        self.assertEqual(self.wall("chosen", "playing"), (EMIL, EMIL))

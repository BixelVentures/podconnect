"""The family's Spotify accounts (profiles) on the home's one speaker engine.

The engine is logged in as one person at a time, and that login (Speakers' `engine_account_sha256`) is the only truth
about who plays: PodConnect follows it, whoever changed it (the wall, a phone, a restart), and keeps no second choice.
`chosen` is whose lists the wall shows and who the next start plays as. The home entry owns the speakers; every added
account is a dormant config entry that only keeps a login. A home without added profiles has two things here: Speakers
is told whose it is, and a start puts the home's login back when somebody else's is on the speaker.

»Standard« is the home entry's account, or the one the family has chosen as the home's own (CONF_HOME_PROFILE): every
other account is a loan that goes back to it. With such a choice, a start by somebody who listens elsewhere plays on
»Standard« instead. While the chosen one can't play here, the home entry's account takes its place.
"""

from __future__ import annotations

import asyncio
import hashlib
import re
from contextlib import asynccontextmanager
from dataclasses import dataclass
from datetime import timedelta
from functools import partial

import voluptuous as vol
from aiohttp import ClientError
from homeassistant.config_entries import SOURCE_REAUTH
from homeassistant.core import SupportsResponse, callback
from homeassistant.exceptions import (
    ConfigEntryAuthFailed,
    HomeAssistantError,
    OAuth2TokenRequestReauthError,
    ServiceValidationError,
)
from homeassistant.helpers.config_entry_oauth2_flow import (
    ImplementationUnavailableError,
    OAuth2Session,
    async_get_config_entry_implementation,
)
from homeassistant.util import dt as dt_util

from .api import LoginNeeded, ProfileRefused, SpotifyApi, SpotifyApiError
from .const import CONF_HOME_PROFILE, CONF_SPEAKERS_URL, DOMAIN, LOGGER, SPOTIFY_SCOPES
from .followed import Followed
from .speakers import SpeakersError

# In a profile's entry data: the home it belongs to. PodVoice reads the same key.
PROFILE_OF = "home_entry_id"
PICTURE = "picture"
GUEST = "guest"

# A loan ends this long after its last Spotify sound.
LOAN_S = 30 * 60
# The way back is tried again after a login that did not go through: after 30 minutes, 1, 2 and then every 6 hours.
_AGAIN = (1, 2, 4, 12)
FAILED_SHOWN_S = 60
# PodVoice waits 33 s for the answer to a press.
ANSWER_S = 31

READY, NEEDS_PHONE, NEEDS_LOGIN, NEEDS_UPDATE = "ready", "needs_phone", "needs_login", "needs_update"
SUPERSEDED, UNKNOWN, FAILED = "superseded", "unknown", "failed"
# This account can't be on the speaker before somebody does something about it.
CANNOT = (NEEDS_PHONE, NEEDS_LOGIN, NEEDS_UPDATE)
# Speakers' refusals of a login, in the wall's words.
_REFUSED = {
    "login_missing": NEEDS_PHONE,
    "login_rejected": NEEDS_PHONE,
    "login_timeout": "timeout",
    "login_superseded": SUPERSEDED,
    "talk_in_progress": "talk_in_progress",
    "unsupported": NEEDS_UPDATE,
}


def may_be_added(home, user: str | None = None) -> bool:
    """Whether another person can be added; before the login, without `user`, whether anybody can."""
    profiles = getattr(getattr(home, "runtime_data", None), "profiles", None)
    return profiles is not None and profiles.may_be_added(user)


def same_name(user: str | None) -> bool:
    """The speaker knows a person by the hash of the user name it logs in with, PodConnect by the hash of the id.
    Nothing promises that Spotify spells both alike, but letter case and escaping cannot change a name like this."""
    return re.fullmatch(r"[a-z0-9._-]+", user or "") is not None


def is_profile(entry) -> bool:
    return PROFILE_OF in entry.data


def homes(hass) -> list:
    """The entries that own speakers: a new login beside exactly one of them is a profile of it."""
    return [
        entry
        for entry in hass.config_entries.async_entries(DOMAIN, include_disabled=False, include_ignore=False)
        if not is_profile(entry) and entry.options.get(CONF_SPEAKERS_URL)
    ]


def home_of(hass, entry):
    """The home a profile belongs to; a home that was deleted and added again takes its profiles back."""
    home = hass.config_entries.async_get_entry(entry.data[PROFILE_OF])
    if home is None and len(found := homes(hass)) == 1:
        home = found[0]
    return home


def _hash(entry) -> str:
    return account_hash(entry.unique_id)


def account_hash(user: str | None) -> str:
    return hashlib.sha256((user or "").encode()).hexdigest()


def is_home_profile(home, user: str | None) -> bool:
    """Whether the family has chosen this account as the home's own."""
    return home.options.get(CONF_HOME_PROFILE) == account_hash(user)


def home_profile_options(home, user: str | None, wanted: bool) -> dict:
    """The home's options after its own profile was switched on or off for this account."""
    options = dict(home.options)
    if wanted:
        options[CONF_HOME_PROFILE] = account_hash(user)
    elif is_home_profile(home, user):
        del options[CONF_HOME_PROFILE]
    return options


class ProfileApi(SpotifyApi):
    """An added person's login. Spotify counts per app, so the home's budget and pause hold for everybody."""

    def __init__(self, hass, session, home: SpotifyApi, entry) -> None:
        super().__init__(hass, session)
        self._home, self._entry = home, entry
        self.budget = home.budget

    @property
    def rate_limited_until_epoch(self):
        return getattr(self._home, "rate_limited_until_epoch", None)

    def rate_limit_remaining(self) -> float:
        return self._home.rate_limit_remaining()

    def _note_rate_limited(self, header: str | None) -> None:
        self._home._note_rate_limited(header)

    def _note_not_rate_limited(self) -> None:
        self._home._note_not_rate_limited()

    async def _request(self, *args, **kwargs):
        try:
            return await super()._request(*args, **kwargs)
        except OAuth2TokenRequestReauthError as err:
            # The person whose login ended is asked, never the home.
            self._entry.async_start_reauth(self._hass)
            raise LoginNeeded("Spotify asks for a new login", self.owner()[0]) from err


@dataclass
class ProfileData:
    """Runtime data of a dormant profile entry: it has no coordinator, platform or service."""

    active: bool = False


@dataclass
class Account:
    entry: object
    session: OAuth2Session
    api: SpotifyApi

    @property
    def id(self) -> str:
        return self.entry.entry_id


@dataclass
class _EngineStart:
    account: str
    wanted: bool = True
    logged_in: bool = False
    offer: None = None

    def check(self) -> None:
        return

    def admit_login(self) -> bool:
        return True


class Profiles:
    """One per home with Speakers. All changes of login and of the account in use happen here."""

    def __init__(self, hass, entry, data, store) -> None:
        self._hass, self._entry, self._data, self._store = hass, entry, data, store
        self._home = Account(entry, data.session, data.api)
        self._accounts = {entry.entry_id: self._home}
        self._saved: set[str] | None = None  # whose login the speaker keeps; None until it has said so
        self.supported = True
        self._told: list[str] = []  # the accounts Speakers was last told of; kept over a restart
        self._telling = asyncio.Lock()
        self._digest: str | None = None
        self.playing: str | None = None
        # Counts login answers: a rooms read that began before one may not undo it.
        self.answers = 0
        self._open: str | None = None  # chosen while music plays: the next start logs in
        self._trying: tuple[str, asyncio.Task | None] | None = None
        self._press = 0
        self._standard: tuple[str] | None = None  # the newest press for a new standard, while its login is on its way
        self._joined = 0  # the return to »Standard« that somebody then pressed for as well
        self._turns = 0
        self._failed: tuple[str, str] | None = None
        self._failed_timer = None
        self._loan: tuple | None = None
        self._loan_timer = None
        self._loan_left: float | None = None
        self._loan_until = None
        self._returned = 0  # tries to go back that did not go through, since somebody last used the speaker
        self._speakers_ok = False  # Until the first rooms: only then is it known whose login the speaker has.
        self.followed = Followed(hass, entry, data, self)

    # --- who ---
    @property
    def on(self) -> bool:
        return len(self._accounts) > 1

    @property
    def agreed(self) -> bool:
        """The family has said which profile is the home's own; only then may a start change to it."""
        return bool(self._entry.options.get(CONF_HOME_PROFILE))

    @property
    def _standard_account(self) -> Account:
        """The home's own profile by name, also while it needs a login."""
        chosen = (a for a in self._accounts.values() if is_home_profile(self._entry, a.entry.unique_id))
        account = next(chosen, self._home)
        return account if self.supported and account.entry.disabled_by is None else self._home

    @property
    def _fixed(self) -> Account:
        """Where the speaker goes back to: »Standard«, or the home entry's account while that can't play here."""
        account = self._standard_account
        return account if self.state(account) == READY else self._home

    @property
    def home_id(self) -> str:
        return self._fixed.id

    def _owner(self, account: Account) -> tuple[str, bool]:
        """For SpotifyApi.refuse_elsewhere: what to call the account, and whether it was chosen as the home's own.
        A home with one account is told no name."""
        return account.entry.title if self.on else "", is_home_profile(self._entry, account.entry.unique_id)

    @property
    def chosen(self) -> str:
        if self._trying is not None:
            return self._trying[0]
        return self._open or (self.playing if self.playing in self._accounts else self.home_id)

    @property
    def playing_account(self) -> Account:
        """Whose login PodConnect uses for what plays; the home entry's while a guest is on the speaker."""
        return self._accounts.get(self.playing, self._home)

    def account(self, profile_id: str) -> Account:
        return self._accounts.get(profile_id, self._home)

    def knows(self, digest: str | None) -> bool:
        return self._of_ours(digest) != GUEST

    @property
    def _another_login(self) -> bool:
        """The speaker has said whose login it has, and it is none of ours."""
        return self._digest is not None and not self.knows(self._digest)

    def may_be_added(self, user: str | None) -> bool:
        """The speaker must know the home's own account by its id: with another name there the home would be taken for a
        guest in its own house, once there are more accounts. It has shown that with its login or a saved one. Or the
        home is not on the speaker because the added account itself is."""
        if self.knows(self._digest) or _hash(self._home.entry) in (self._saved or ()):
            return True
        other = self._another_login and same_name(self._home.entry.unique_id)
        return other and (user is None or account_hash(user) == self._digest)

    def _on_speaker(self, account: Account) -> bool:
        return self._digest is not None and self._of_ours(self._digest) == account.id

    def _of_ours(self, digest: str | None) -> str:
        return next((a.id for a in self._accounts.values() if _hash(a.entry) == digest), GUEST)

    def state(self, account: Account) -> str:
        if account is not self._home and not self.supported:
            return NEEDS_UPDATE
        if any(account.entry.async_get_active_flows(self._hass, {SOURCE_REAUTH})):
            return NEEDS_LOGIN
        if self._saved is not None and _hash(account.entry) not in self._saved and self.playing != account.id:
            return NEEDS_PHONE
        return READY

    # --- the wall's view ---
    @property
    def _phase(self) -> str:
        if self._trying is not None:
            return "switching"
        if self._failed is not None:
            return "failed"
        return "next_start" if self._open is not None and self._music() else "ready"

    def snapshot(self) -> dict | None:
        if not self.on:
            return None
        standard = self._standard_account
        return {
            # The entry that owns the speakers. Lists without a name on them are its account's. »Standard« is the flag
            # `home` on a profile.
            "home": self._home.id,
            "chosen": self.chosen,
            "playing": self.playing,
            "phase": self._phase,
            "reason": self._failed[1] if self._phase == "failed" else None,
            "loan_until": self._loan_until if self.chosen != self.home_id else None,
            # The next start may have to change to another account: only the room's own start (play_media) can.
            "gives_way": self.agreed and (self.chosen != standard.id or self.state(standard) != READY),
            "profiles": [
                {
                    "id": a.id,
                    "home": a is standard,
                    "name": a.entry.title,
                    "picture": a.entry.data.get(PICTURE),
                    "state": self.state(a),
                }
                for a in sorted(self._accounts.values(), key=lambda a: a is not standard)
            ],
        }

    @callback
    def publish(self) -> None:
        self._clock()
        if self._data.rooms is not None:
            self._data.rooms.async_update_listeners()

    def _answer(self, reason: str | None) -> dict:
        return {
            "ok": reason is None,
            "phase": self._phase,
            "reason": reason,
            "chosen": self.chosen,
            "playing": self.playing,
        }

    # --- rooms ---
    def _spotify(self, *states: str) -> bool:
        rows = (getattr(self._data.rooms, "data", None) or {}).values()
        return any(row.get("source") == "spotify" and row.get("state") in states for row in rows)

    @property
    def _login_told(self) -> str | None:
        """Whose login the last rooms name. `_digest` is kept over an answer that names nobody."""
        rows = (getattr(self._data.rooms, "data", None) or {}).values()
        return next((digest for row in rows if (digest := row.get("engine_account_sha256"))), None)

    @property
    def _told_all(self) -> bool:
        """The last rooms say what the engine does. Speakers may not answer, or its engine not answer Speakers (it is
        busy for a moment): then no room shows Spotify, and that is not »nothing plays«. An older Speakers does not say
        which it is, so there only a login that is named counts."""
        rows = (getattr(self._data.rooms, "data", None) or {}).values()
        answered = self._login_told is not None or any(row.get("engine_answered") is True for row in rows)
        return self._data.rooms.last_update_success and answered

    @property
    def _logged_out(self) -> bool:
        return self._told_all and self._login_told is None

    def _music(self) -> bool:
        """Spotify music that a change of login would end: also a paused song, and a start on its way."""
        start = self._data.start
        return self._spotify("playing", "paused", "connecting") or (start is not None and not start.over)

    @callback
    def rooms_changed(self) -> None:
        ok = self._data.rooms.last_update_success
        back, self._speakers_ok = ok and not self._speakers_ok, ok
        if back:
            self._name_soon()  # It may be another version, or have missed that somebody left.
        self._clock()
        self.followed.rooms_changed()

    # --- the loan ---
    @callback
    def _clock(self) -> None:
        """A loan ends 30 minutes after its last Spotify sound, or after the press. No answer from Speakers is not
        silence: the clock stands still meanwhile."""
        lent = self.playing in self._accounts and self.playing != self.home_id
        if not self.on or not (lent or self.chosen != self.home_id) or (
            self._told_all and lent and self._spotify("playing", "connecting")
        ):
            self._stop_clock()
            self._loan = self._loan_left = None
            self._returned = 0
            return
        now = self._hass.loop.time()
        if not self._told_all:
            if self._loan_timer is not None:
                self._loan_left = max(0, self._loan_timer.when() - now)
                self._stop_clock()
            return
        loan = (self.chosen, self.playing)
        if loan != self._loan:
            self._loan, self._loan_left = loan, None
            self._stop_clock()
        if self._loan_timer is None:
            left = self._loan_left
            if left is None:
                left = LOAN_S * _AGAIN[min(max(self._returned - 1, 0), len(_AGAIN) - 1)]
            self._loan_left = None
            self._loan_timer = self._hass.loop.call_later(left, self._loan_over)
            self._loan_until = (dt_util.utcnow() + timedelta(seconds=left)).isoformat(timespec="seconds")

    def _stop_clock(self) -> None:
        if self._loan_timer is not None:
            self._loan_timer.cancel()
        self._loan_timer = self._loan_until = None

    @callback
    def _loan_over(self) -> None:
        self._loan_timer = self._loan_until = None
        start = self._data.start
        if self._trying is not None or (start is not None and not start.over):
            self._clock()  # Somebody is choosing or starting right now.
            return
        self._open = None
        if self.playing in self._accounts and self.playing != self.home_id:
            self._returned += 1
            self._begin(self._fixed, self._sounds_again)
        else:
            self.publish()

    @callback
    def went_along(self, account: Account) -> bool:
        """The music went along with them, and it has been quiet here a while: the loan ends now, not in half an hour.
        False while somebody is choosing or starting, or Speakers does not answer: ask again."""
        start = self._data.start
        if self._trying is not None or (start is not None and not start.over) or not self._quiet:
            return False
        if self.agreed and self.playing == account.id == self.chosen:
            self._stop_clock()
            self._begin(self._fixed, self._music_again)
        return True

    @property
    def _quiet(self) -> bool:
        """Speakers says that a change of login ends nothing, not even a paused song."""
        return self._told_all and not self._spotify("playing", "paused", "connecting")

    def _music_again(self, _account: Account) -> bool:
        """Their music is back, or Speakers does not answer: this change of login can wait."""
        if self._quiet:
            return False
        if self._joined == self._press:
            return self._waits_for_start(self._fixed)
        self._trying = None
        self.publish()
        return True

    def _sounds_again(self, _account: Account) -> bool:
        """The loan plays again just as it ran out, or may do so: it goes on. (A home that can't log in stays where
        it is, says why, and the clock tries again later and later.)"""
        if self._told_all and not self._spotify("playing", "connecting"):
            return False
        self._trying = None
        self.publish()
        return True

    # --- a press ---
    async def choose(self, profile_id: str) -> dict:
        account = self._accounts.get(profile_id)
        if account is None or not self.on:
            raise ServiceValidationError(translation_domain=DOMAIN, translation_key="unknown_account")
        self._forget_failure()
        self._returned, self._loan = 0, None  # Somebody is here: the usual half hour begins again.
        self.followed.profile_chosen()
        if self._trying is not None and self._trying[0] == profile_id:
            self._joined = self._press
            press = self._trying[1]
        elif profile_id == self.chosen:
            self.publish()
            return self._answer(None)
        elif (state := self.state(account)) != READY:
            self._fail(profile_id, state)
            return self._answer(state)
        elif self._trying is None and self._waits_for_start(account):
            return self._answer(None)
        else:
            press = self._begin(account, self._waits_for_start)
        done, _ = await asyncio.wait({press}, timeout=ANSWER_S)
        return self._answer(press.result() if done else UNKNOWN)

    async def choose_standard(self, profile_id: str) -> dict:
        """Make an account the home's own. The music is never touched. Whoever had the old one chosen has the new one;
        a guest who is chosen stays. A login that does not go through leaves everything as it was."""
        account = self._accounts.get(profile_id)
        if account is None or not self.on:
            raise ServiceValidationError(translation_domain=DOMAIN, translation_key="unknown_account")
        if (state := self.state(account)) != READY:
            self._fail(profile_id, state)
            return self._answer(state)
        # The newest press wins, also over one that is still logging in: its account is nobody's guest.
        before = (self._standard_account.id, self.home_id, self._standard and self._standard[0])
        self._standard = mine = (profile_id,)
        try:
            if profile_id != self.chosen and self.chosen in before:
                answer = await self.choose(profile_id)
                # Somebody who chose a guest meanwhile has not taken this back.
                if not answer["ok"] and answer["reason"] != SUPERSEDED:
                    return answer
            if self._standard is not mine:
                return self._answer(SUPERSEDED)
            self._hass.config_entries.async_update_entry(
                self._entry, options=home_profile_options(self._entry, account.entry.unique_id, True)
            )
        finally:
            if self._standard is mine:
                self._standard = None
        self.publish()
        return self._answer(None)

    def _begin(self, account: Account, given_up) -> asyncio.Task:
        self._press += 1
        change = self._change(account, self._press, given_up)
        task = self._entry.async_create_background_task(
            self._hass, change, "podconnect profile change", eager_start=False
        )
        self._trying = account.id, task
        self.publish()
        return task

    def _waits_for_start(self, account: Account) -> bool:
        """Choosing stops nothing: while music plays only the lists change, and the next start logs in."""
        if not self._music():
            return False
        self._press += 1
        self._trying = None
        self._open = None if account.id == self.playing else account.id
        self._loan = None
        self.publish()
        return True

    async def _change(self, account: Account, mine: int, given_up) -> str | None:
        """Log the engine in for the newest press. None, or the reason nothing changed."""
        reason = FAILED
        try:
            async with self._turn():
                if self._press != mine:
                    return SUPERSEDED
                await self.look_again(account)
                if self._press != mine:
                    return SUPERSEDED
                if given_up(account):  # A song began while this waited: it plays on.
                    return None
                if not self._told_all:
                    return reason  # Nobody knows what this login would end.
                reason = await self._login(account, lambda: self._press == mine)
        finally:
            if self._press == mine and self._trying is not None:
                self._trying = None
                if reason is None:
                    self._open = None
                else:
                    self._fail(account.id, reason)
        if self._press != mine:
            return SUPERSEDED
        await self._data.rooms.async_refresh()  # The rows from before the login are over; this also shows the rest.
        return reason

    @asynccontextmanager
    async def _turn(self):
        """Logins and starts take turns (`start_lock`), but a newer press goes straight to the speaker, where it
        ends the login of the older one."""
        if self._turns == 0:
            await self._data.start_lock.acquire()
        self._turns += 1
        try:
            yield
        finally:
            self._turns -= 1
            if self._turns == 0:
                self._data.start_lock.release()

    def _fail(self, profile_id: str, reason: str) -> None:
        LOGGER.warning("profile event=not_changed reason=%s", reason)
        self._show_failure(profile_id, reason)

    def _show_failure(self, profile_id: str, reason: str) -> None:
        self._forget_failure()
        self._failed = profile_id, reason
        self._failed_timer = self._hass.loop.call_later(FAILED_SHOWN_S, self._failure_seen)
        self.publish()

    @callback
    def _failure_seen(self) -> None:
        self._failed = self._failed_timer = None
        self.publish()

    def _forget_failure(self) -> None:
        if self._failed_timer is not None:
            self._failed_timer.cancel()
        self._failed = self._failed_timer = None

    # --- a start ---
    async def login_for(self, start) -> None:
        """The start's own person on the engine, before anything else is touched. Runs under `start_lock`."""
        from .reasons import explain

        if not self.supported:
            return
        if not self.on:
            await self._own_login(start)
            return
        self._forget_failure()
        account = self._accounts.get(start.account)
        if account is None:
            return
        if self._guests_music:
            self._refuse_for_another()
        if self.agreed and self.state(self._standard_account) == NEEDS_PHONE:
            self._name_soon()  # Perhaps its phone gave the speaker a login that nobody saw: then the next is there.
        asked, why, before = account, None, self.playing
        try:
            await self._ask(account)
        except ProfileRefused as refused:
            account, why = self._fixed, refused
            if not self.agreed or account is asked:
                raise
            start.check()
            try:
                await account.api.refuse_elsewhere(new_content=True)
            except ProfileRefused:
                raise refused from None  # Both are in use: nobody's music is taken.
        start.check()
        reason = await self._login_unless_there(account, start)
        if reason in CANNOT and account is self._standard_account and account is not self._home:
            account = self._home
            await self._ask(account)
            start.check()
            reason = await self._login_unless_there(account, start)
        if reason == NEEDS_UPDATE and account is self._home:
            return  # An older Speakers: one login, as before.
        if reason is not None:
            if self._open == account.id:
                self._open = None
            self._fail(account.id, reason)
            failed = HomeAssistantError("The chosen profile could not log in")
            if reason == NEEDS_LOGIN:
                raise explain(failed, LoginNeeded("Spotify asks for a new login", account.entry.title))
            raise explain(failed, code="profile_login_failed", unknown=reason == UNKNOWN)
        start.account = account.id
        start.logged_in = True  # `_resolve` has closed the choice this login answers; one made meanwhile stands.
        if why is not None:
            # A wall knows these two; that the login has ended, it sees on the person themselves.
            ended = why.code == "spotify_login_needed"
            self._gave_way(asked, "profile_unconfirmed" if ended else why.code)
        if before == account.id:
            return
        await self._data.rooms.async_refresh()  # The song the login ended is not shown as somebody else's.
        start.check()

    @property
    def _kept(self) -> bool:
        """Whether the speaker may have the home's own login. It keeps none for a home whose name there is not its id:
        that one is on the speaker under the other name, and what plays may be its own."""
        return self._saved is None or _hash(self._home.entry) in self._saved

    @property
    def _own_login_wanted(self) -> bool:
        """One account: somebody else's login is on the speaker, or none at all."""
        alone = self.supported and not self.on
        return alone and self._kept and (self._digest != _hash(self._home.entry) or self._logged_out)

    async def _own_login(self, start) -> None:
        """One account, but not its login on the speaker (a phone, or an account that is not here now): Spotify would
        not find the speaker. Only when Speakers has just said that it ends nobody's music. A login that is refused
        stops nothing: the start is tried as it always was."""
        if not self._own_login_wanted:
            return
        await self.look_again(self._home)
        start.check()
        if self._saved is not None and self._guests_music:
            self._refuse_for_another()  # Before the room is changed: a guest's music stays where it is.
        if not self._own_login_wanted or not self._told_all or self._guests_music:
            return
        reason = await self._login(self._home, start.admit_login)
        start.check()
        LOGGER.info("speaker_login event=own_login reason=%s", reason)
        if reason is None:
            await self._data.rooms.async_refresh()
            start.check()

    @property
    def _guests_music(self) -> bool:
        return self._another_login and self._spotify("playing", "paused", "connecting")

    def not_seen(self) -> None:
        """Spotify does not find the speaker for the home's one account. Somebody else's music there is why."""
        if not self.on and self._guests_music:
            self._refuse_for_another()

    def _refuse_for_another(self) -> None:
        from .speaker_rules import OTHER_ACCOUNT

        room = next(row for row in self._data.rooms.data.values() if row.get("source") == "spotify")
        raise ServiceValidationError(
            translation_domain=DOMAIN,
            translation_key=OTHER_ACCOUNT,
            translation_placeholders={"room": room.get("name") or room["id"], "action": "play_track"},
        )

    async def _ask(self, account: Account) -> None:
        """Whether this person listens elsewhere. A start on the login the speaker has asks itself, just before it is
        sent; only where it may go to »Standard« instead is it asked before the room is touched."""
        if self.playing != account.id or (self.agreed and account is not self._standard_account):
            await account.api.refuse_elsewhere(new_content=True)

    async def _login_unless_there(self, account: Account, start) -> str | None:
        if self.playing != account.id or self._logged_out:
            await self.look_again(account)
            start.check()
        if self.playing != account.id or self._logged_out:
            if self._guests_music:
                self._refuse_for_another()
            reason = await self._login(account, start.admit_login) if self._told_all else FAILED
        else:
            # The speaker plays as »Standard«, but its login at Spotify has ended: nothing can be started with it.
            there = account is self._standard_account and account is not self._home
            reason = NEEDS_LOGIN if there and await self._token(account) == NEEDS_LOGIN else None
        start.check()
        return reason

    def _gave_way(self, asked: Account, reason: str) -> None:
        """The start plays on »Standard«, and so do the next: the wall says why, and whose choice it was it knows."""
        if self._open == asked.id:
            self._open = None
        self._show_failure(asked.id, reason)
        LOGGER.info("profile event=gave_way reason=%s", reason)

    async def login_for_chosen(self) -> bool:
        """The same, for a start that does not go through a room (the hidden engine entity). Whether it asked, so the
        account that is in use may be another."""
        if not self.supported or not (self.on or self._own_login_wanted):
            return False
        if self.on and self.playing == self.chosen and not (self.agreed and self.chosen != self._standard_account.id):
            return False
        try:
            async with self._data.start_lock:
                await self.login_for(_EngineStart(self.chosen))
        except SpotifyApiError as err:
            from .reasons import explain

            raise explain(HomeAssistantError("Nothing was started"), err) from err
        return True

    # --- the engine's login ---
    async def _login(self, account: Account, wanted) -> str | None:
        """One login on the engine, never sent twice. None when the engine then says it is this account's."""
        if (reason := await self._token(account)) is not None:
            return reason
        if not wanted():
            return SUPERSEDED
        try:
            reply = await self._data.speakers.login_account(_hash(account.entry))
        except SpeakersError as err:
            if err.rejected:
                if self._on_speaker(account):
                    return None  # Their own phone gave the speaker a login meanwhile: the no is about the one before.
                if err.reason == "unsupported":
                    self.supported = False
                    self._guard()
                reason = _REFUSED.get(err.reason, FAILED)
                if reason == NEEDS_PHONE and self._saved is not None:
                    self._saved.discard(_hash(account.entry))
                return reason
            # The answer was lost: the engine itself says who it is now.
            try:
                rows = await self._data.speakers.rooms()
            except SpeakersError:
                return UNKNOWN
            self.answers += 1
            self.follow(rows)
            return None if self._on_speaker(account) else UNKNOWN
        self.answers += 1
        self._saved = set(reply["saved"])
        self._engine(reply["account_sha256"])
        return None if self._on_speaker(account) else SUPERSEDED

    async def look_again(self, account: Account) -> None:
        """A login ends what plays, so just before it the rooms are read. Renewing the account's own login can take
        seconds: that is done first, so that nothing is left between the last look and the change."""
        await self._token(account)
        await self._data.rooms.async_refresh()

    async def _token(self, account: Account) -> str | None:
        """None when Spotify still takes this person's login."""
        try:
            async with asyncio.timeout(SpotifyApi.ANSWER_BUDGET_S):
                await account.session.async_ensure_token_valid()
        except OAuth2TokenRequestReauthError:
            account.entry.async_start_reauth(self._hass)
            return NEEDS_LOGIN
        except (ClientError, TimeoutError):
            return FAILED
        return None

    @callback
    def follow(self, rows: list[dict]) -> None:
        """Speakers' rooms say whose login the engine has. No answer about it is no change."""
        self._engine(next((row["engine_account_sha256"] for row in rows if row.get("engine_account_sha256")), None))

    def _engine(self, digest: str | None) -> None:
        new, self._digest = digest and digest != self._digest, digest or self._digest
        self._resolve()
        if new and self._another_login and not self.on:
            LOGGER.warning("speaker_login event=another_account")
        if new and self.knows(digest) and self._saved is not None and digest not in self._saved:
            self._name_soon()  # Their phone just gave the speaker a login: ask once whether it is kept.

    def _resolve(self) -> None:
        self.playing = self._of_ours(self._digest) if self.on and self._digest else None
        if self._open is not None and self._open == self.playing:
            self._open = None
        if self._failed is not None and self._failed[0] == self.playing:
            self._forget_failure()
        self._swap()

    def _swap(self) -> None:
        """The account in use follows the engine: here only, without a reload, so every room stays."""
        from .commands import PlaybackCommands
        from .observations import ObservationReader

        account, data = self.playing_account, self._data
        if data.api is account.api:
            return
        data.session, data.api = account.session, account.api
        data.observations = ObservationReader(data.coordinator, account.api)
        data.coordinator.replace_account(account.api)
        data.commands = None  # Every offer and command made for the account before is refused by its owner epoch.
        data.commands = PlaybackCommands(data)

    # --- who belongs to the home ---
    async def load(self) -> None:
        for entry in self._profile_entries():
            try:
                await self.add(entry, announce=False)
            except ImplementationUnavailableError:
                LOGGER.warning("profile event=login_unavailable")
            except Exception as err:  # noqa: BLE001 - one person's broken account never takes the rooms with it
                LOGGER.warning("profile event=not_loaded reason=%s", type(err).__name__)
                if isinstance(err, (ConfigEntryAuthFailed, ValueError)):  # Its login app is gone.
                    entry.async_start_reauth(self._hass)
        stored = await self._store.async_load()
        told = stored.get("told") if isinstance(stored, dict) else None
        self._told = told if isinstance(told, list) else []

    def _profile_entries(self) -> list:
        return [
            entry
            for entry in self._hass.config_entries.async_entries(DOMAIN)
            if is_profile(entry) and home_of(self._hass, entry) is self._entry
        ]

    async def add(self, entry, *, announce: bool = True) -> None:
        """A profile's login: one session per person, also after it is loaded again."""
        if entry.disabled_by is not None:
            return
        if entry.entry_id not in self._accounts:
            implementation = await async_get_config_entry_implementation(self._hass, entry)
            if entry.entry_id not in self._accounts:
                session = OAuth2Session(self._hass, entry, implementation)
                api = ProfileApi(self._hass, session, self._home.api, entry)
                self._accounts[entry.entry_id] = Account(entry, session, api)
                self._guard()
                self._resolve()
                self._entry.async_create_background_task(
                    self._hass, self._check_login(self._accounts[entry.entry_id]), "podconnect profile login"
                )
        if announce:
            self._name_soon()
            self.publish()

    def _guard(self) -> None:
        """The never-steal rule holds from the moment the home has more than one account Speakers can change to."""
        for account in self._accounts.values():
            account.api.own_engine = self._data.speakers.start_identity if self.on and self.supported else None
            account.api.owner = partial(self._owner, account)

    async def _check_login(self, account: Account) -> None:
        """A login lasts six months: ask for a new one before somebody needs it. No Web API call."""
        try:
            async with asyncio.timeout(SpotifyApi.ANSWER_BUDGET_S):
                await account.session.async_ensure_token_valid()
        except OAuth2TokenRequestReauthError:
            account.entry.async_start_reauth(self._hass)
        except (ClientError, TimeoutError):
            return
        else:
            if not set(account.session.token["scope"].split(" ")).issuperset(SPOTIFY_SCOPES):
                account.entry.async_start_reauth(self._hass)
        self.publish()

    async def remove(self, entry_id: str) -> None:
        """A person left the home: »Standard« is back on the speaker, and their login is deleted there."""
        account = self._accounts.pop(entry_id, None)
        if account is None:  # Turned off before the home was loaded: only the speaker still knows them.
            await self._name()
            return
        if self._trying is not None and self._trying[0] == entry_id:
            self._press += 1
            self._trying = None
        if self._open == entry_id:
            self._open = None
        account.api.own_engine = None
        self.followed.forget(account)
        self._guard()
        self._resolve()
        self.publish()
        await self._name()

    def _name_soon(self) -> None:
        self._entry.async_create_task(self._hass, self._name(), "podconnect accounts")

    def _family(self) -> list[str]:
        """Everybody who belongs to the home, first the one the speaker goes back to by itself; also a person whose
        entry is disabled for now."""
        entries = (self._fixed.entry, self._entry, *self._profile_entries())
        return list(dict.fromkeys(_hash(entry) for entry in entries))

    def _gone(self) -> list[str]:
        """Those Speakers was told of who have left the home."""
        family = self._family()
        return [digest for digest in self._told if digest not in family]

    async def _name(self) -> None:
        """Tell Speakers who belongs to the home, and whose saved login to delete: those it knew who have left."""
        async with self._telling:
            if self._gone():
                async with self._data.start_lock:  # A press or a start on its way decides first who is on the speaker.
                    if self._digest in self._gone():
                        reason = await self._login(standard := self._fixed, lambda: True)
                        if reason in CANNOT and standard is not self._home:
                            await self._login(self._home, lambda: True)
            family = self._family()
            try:
                reply = await self._data.speakers.name_accounts(family, self._gone())
            except SpeakersError as err:
                if err.reason != "unsupported":
                    return  # Told again when Speakers is back, or at the next start.
                self.supported = False
            else:
                # Whose login the engine has comes from the rooms: this answer may be older than they are.
                self.supported, self._saved = True, set(reply["saved"])
                if self._told != family:
                    self._told = family
                    await self._store.async_save({"told": family})
        self._guard()
        self.publish()

    def close(self) -> None:
        self._press += 1
        self._trying = None
        self._stop_clock()
        self._forget_failure()
        self.followed.end()


# --- Home Assistant side ---
async def async_setup_profile(hass, entry) -> bool:
    """A person's entry only keeps a login: no poll, no entity, no service. The home uses it."""
    entry.runtime_data = ProfileData()
    if (profiles := _profiles_of(hass, entry)) is not None:
        await profiles.add(entry)
    return True


def _profiles_of(hass, entry) -> Profiles | None:
    home = home_of(hass, entry)
    data = getattr(home, "runtime_data", None)
    return data.profiles if getattr(data, "active", False) else None


def removed(hass, entry) -> None:
    if (profiles := _profiles_of(hass, entry)) is not None:
        hass.async_create_task(profiles.remove(entry.entry_id), "podconnect profile removed")


def register_profile_service(hass) -> None:
    if hass.services.has_service(DOMAIN, "choose_profile"):
        return

    def service(method):
        async def choose(call):
            from .observations import current

            profiles = current(hass, call.data["config_entry_id"]).profiles
            if profiles is None:
                raise ServiceValidationError(translation_domain=DOMAIN, translation_key="unknown_account")
            return await method(profiles, call.data["profile_id"])

        return choose

    entry_id = vol.All(str, vol.Length(min=1, max=1024))
    schema = vol.Schema({vol.Required("config_entry_id"): entry_id, vol.Required("profile_id"): entry_id})
    for name, method in (("choose_profile", Profiles.choose), ("choose_standard", Profiles.choose_standard)):
        hass.services.async_register(
            DOMAIN, name, service(method), schema=schema, supports_response=SupportsResponse.ONLY
        )

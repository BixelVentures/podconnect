"""Somebody leaves with the music: it played here on a lent profile, and now they play on their own device.

The home is »Standard« again, and the room they left holds the song as it was left there: the song, its list, how far
it had come and what was to play next. All of that is the kitchen's own. Their login is asked one thing only: whether they
play on another device now. After the first yes it is not read again, and nothing ever sends a command with it. What
they hear is neither kept nor shown. Nothing of the offer survives a restart, or is in the history or the log.

Only a home that has chosen its own profile has any of this: in another, »Standard« may be a person's account.
"""

from __future__ import annotations

import asyncio
import re
import secrets
from dataclasses import dataclass

from aiohttp import ClientError
from homeassistant.core import callback
from homeassistant.exceptions import HomeAssistantError, OAuth2TokenRequestReauthError

from .accounts import account_id
from .api import LoginNeeded, ProfileRefused, SpotifyApiError
from .reasons import explain
from .speakers import SpeakersError

FOLLOWED_PREFIX = "podconnect:followed:"

# The offer ends this long after the music left the kitchen.
OFFER_S = 30 * 60
# When they are asked for after the music left: ten times at most, in a quarter of an hour. Spotify needs a moment to
# say that another device took the music; somebody who stopped it here and starts the car later is found a little late.
# (A song that is only paused here needs none of this: the speaker itself says when another device takes it.)
CONFIRM_S = (1, 2, 4, 8, 15, 30, 60, 120, 240, 420)
# »Standard« is back on the speaker this long after the first yes, not at once: a change of login ends what plays, and
# somebody who just moved the music to their phone may move it straight back.
RETURN_S = 90
# A song this close to its end when the music stopped had played out: nothing is on hold.
SONG_END_MS = 3000
# How often an offer looks at the home's own knowledge (its age, and whether the person is still logged in).
LOOK_S = 15
# The kitchen's queue is read from the speaker this long after it changed: a press right after another is not delayed.
QUEUE_S = 2

_SONG = re.compile(r"spotify:track:[A-Za-z0-9]{22}")
_LIST = re.compile(r"spotify:(album|playlist):([A-Za-z0-9]{22})")
# Spotify's own playlists can be played by everybody, but Spotify does not let an app read them.
_SPOTIFYS = "37i9"


@dataclass(frozen=True)
class Held:
    """What the kitchen played when they left. It never changes."""

    id: str
    account: object
    room_id: str
    uri: str
    title: str
    artists: tuple[str, ...]
    duration_ms: int
    artwork_url: str | None
    position_ms: int
    list_uri: str | None
    coming: tuple[str, ...]


def plays_elsewhere(state, engine: str) -> bool:
    """Whether Spotify clearly says that the account plays on another device than ours."""
    device = state.get("device") if isinstance(state, dict) else None
    return (
        isinstance(device, dict)
        and state.get("is_playing") is True
        and device.get("id") != engine
        and device.get("is_private_session") is not True
    )


def _playable(track) -> bool:
    return (
        isinstance(track, dict)
        and isinstance(track.get("uri"), str)
        and _SONG.fullmatch(track["uri"]) is not None
        and isinstance(track.get("title"), str)
        and bool(track["title"].strip())
        and type(track.get("duration_ms")) is int
        and type(track.get("position_ms")) is int
        and 0 <= track["position_ms"] < track["duration_ms"]
    )


class Followed:
    """One per home. The newest who left is remembered, and nobody else."""

    def __init__(self, hass, entry, data, profiles) -> None:
        self._hass, self._entry, self._data, self._profiles = hass, entry, data, profiles
        # (lent account, room row, when it was read) while their music is in a room. No time: Speakers was away since.
        self._here: tuple | None = None
        self._asked: tuple | None = None  # whose queue was asked for, and which
        self._forget_queue()
        self._first: tuple | None = None  # a room's own start, and the first song that was seen after it
        self._reading: asyncio.Task | None = None
        self._held: Held | None = None
        self._left = 0.0
        self._confirmed: float | None = None  # when Spotify said yes
        self._returns = False  # whether »Standard« is still to come back by itself
        self._shown: dict | None = None
        self._task: asyncio.Task | None = None

    # --- the offer ---
    def _current(self) -> Held | None:
        from .profiles import READY

        held = self._held
        if (
            held is None
            or self._confirmed is None
            or not self._profiles.agreed
            or held.account.id == self._profiles.home_id  # chosen as »Standard« since: it would take their music
            or held.account.entry.disabled_by is not None
            or self._profiles.state(held.account) != READY
        ):
            return None
        return held

    def offer(self, room_id: str) -> dict | None:
        held = self._current()
        return None if held is None or held.room_id != room_id else {
            "id": held.id,
            "name": held.account.entry.title,
            "uri": held.uri,
            "title": held.title,
            "artists": list(held.artists),
            "duration_ms": held.duration_ms,
            "artwork_url": held.artwork_url,
            # Where the song stands, on hold. There is no time beside it: nothing counts on from it.
            "position_ms": held.position_ms,
        }

    @callback
    def _publish(self) -> None:
        held = self._current()
        shown = held and self.offer(held.room_id)
        if shown != self._shown:
            self._shown = shown
            self._data.rooms.async_update_listeners()

    # --- the kitchen ---
    @callback
    def rooms_changed(self) -> None:
        """Music in a room ends the offer. A lent profile's music that is gone from every room may have gone along."""
        rooms, profiles = self._data.rooms, self._profiles
        if not profiles.agreed:
            self._forget_kitchen()
            if self._held is not None:
                self.end()
            return
        if not rooms.last_update_success:
            if self._here is not None:  # How far the song came meanwhile is not known.
                self._here = *self._here[:2], None
            return
        playing = profiles.playing if profiles.on and profiles.playing != profiles.home_id else None
        lent = profiles.playing_account if playing == profiles.playing_account.id else None
        busy = [row for row in (rooms.data or {}).values() if row.get("source")]
        here = self._here
        if busy:
            self.end()
            row = next((row for row in busy if row["source"] == "spotify"), None)
            if row is None or lent is None:
                self._forget_kitchen()
            elif row.get("track") or here is None or (here[0], here[1]["id"]) != (lent, row["id"]):
                self._here = lent, row, rooms.read_at
                self._know_queue(lent, row)
            return
        held = None if here is None or here[0] is not lent else self._hold(*here, rooms.read_at)
        self._forget_kitchen()
        if held is not None:
            self.end()
            self._held, self._left, self._returns = held, self._hass.loop.time(), True
            self._task = self._entry.async_create_background_task(
                self._hass, self._ask(held), "podconnect music that left", eager_start=False
            )

    def _forget_kitchen(self) -> None:
        self._here = self._asked = None
        self._forget_queue()
        if self._reading is not None:
            self._reading.cancel()
            self._reading = None

    def _forget_queue(self) -> None:
        # The list and the song it was read at, whether somebody had added that song (None: not known), and the
        # (song, added) to come after it.
        self._queue: tuple[str | None, str | None, bool | None, list[tuple[str, bool]]] = None, None, None, []

    def _hold(self, account, row: dict, read_at, left_at) -> Held | None:
        track = row.get("track")
        if not _playable(track):
            return None
        position = track["position_ms"]
        if row.get("state") == "playing" and read_at is not None and left_at is not None:
            position += max(0, round((left_at - read_at).total_seconds() * 1000))
            if position > track["duration_ms"] - SONG_END_MS:
                return None  # It had played out.
        added, coming = self._known(row)
        artists, list_uri, artwork = track.get("artists"), row.get("context_uri"), track.get("artwork_url")
        return Held(
            id=secrets.token_hex(16),
            account=account,
            room_id=row["id"],
            uri=track["uri"],
            title=track["title"][:256],
            artists=tuple(a[:256] for a in artists[:20] if isinstance(a, str)) if isinstance(artists, list) else (),
            duration_ms=track["duration_ms"],
            artwork_url=artwork if isinstance(artwork, str) and artwork else None,
            position_ms=position,
            # A song that somebody added is not in the list, which could not begin at it. Not known: its own songs.
            list_uri=list_uri if added is False and isinstance(list_uri, str) and _LIST.fullmatch(list_uri) else None,
            coming=tuple(uri for uri, _ in coming),
        )

    # --- its queue, from the speaker ---
    def _know_queue(self, account, row: dict) -> None:
        """Read when it changed: once the music has left, the speaker no longer has it."""
        track = row.get("track")
        if not _playable(track):
            return
        asked = account.id, row["id"], row.get("context_uri"), track["uri"], row.get("queue_mark")
        if asked == self._asked:
            return
        self._asked = asked
        if self._began_here(row) and self._known(row)[0] is None:
            self._queue = row["context_uri"], track["uri"], False, self._known(row)[1]
        if self._reading is not None:
            self._reading.cancel()
        self._reading = self._entry.async_create_background_task(
            self._hass, self._read_queue(account_id(self._entry), row), "podconnect kitchen queue", eager_start=False
        )

    async def _read_queue(self, user: str, row: dict) -> None:
        await asyncio.sleep(QUEUE_S)
        try:
            state = await self._data.speakers.room_queue_state({
                "account_user_id": user,
                "target_id": await self._data.speakers.start_identity(),
                "room_id": row["id"],
                "homepod_id": row.get("homepod_id") or "",
            })
            items = [(item["uri"], item["queued"] is True) for item in state["queue"]["items"]]
            rows = [item for item in items if _SONG.fullmatch(item[0])]
        except (SpeakersError, KeyError, TypeError):
            pass  # What is known already, or only the song.
        else:
            self._queue = row.get("context_uri"), row["track"]["uri"], self._known(row)[0], rows
        self._reading = None

    def _known(self, row: dict) -> tuple[bool | None, list[tuple[str, bool]]]:
        """Whether somebody had added this song, and what comes after it. The queue may be from the song before. The
        speaker says it of the songs to come only: one that already played when the kitchen saw it is not known."""
        list_uri, read_at, added, rows = self._queue
        song = row["track"]["uri"]
        if song != read_at:
            added, rows = next(((was, rows[n + 1:]) for n, (uri, was) in enumerate(rows) if uri == song), (None, []))
        return (added if row.get("context_uri") == list_uri else None), rows

    def _began_here(self, row: dict) -> bool:
        """Whether the song is the one a room's own start began this list with."""
        start, list_uri, song = self._data.start, row.get("context_uri"), row["track"]["uri"]
        if start is None or start.sent_at is None or start.room_id != row["id"]:
            return False
        if self._first is None or self._first[0] is not start:
            self._first = start, song
        if not list_uri:
            return False
        if start.content == (list_uri, None):  # The next one may be a song that somebody had added.
            return self._first[1] == song and not start.over
        return start.content == (song, list_uri)

    # --- when ---
    @callback
    def chosen(self, media_id: str) -> None:
        """Somebody chose other music here: that is an answer too."""
        if not media_id.startswith(FOLLOWED_PREFIX):
            self.end()

    @callback
    def profile_chosen(self) -> None:
        """Whoever chose, also the profile that was there already: that stands, for a loan's usual half hour."""
        self._returns = False

    @callback
    def forget(self, account) -> None:
        if self._here is not None and self._here[0] is account:
            self._forget_kitchen()
        if self._held is not None and self._held.account is account:
            self.end()

    @callback
    def end(self) -> None:
        task, self._task, self._held, self._confirmed = self._task, None, None, None
        if task is not None and task is not asyncio.current_task():
            task.cancel()
        self._publish()

    async def _ask(self, held: Held) -> None:
        """Until the first yes. After that only the home's own knowledge is looked at."""
        for wait in CONFIRM_S:
            paused = held.account.api.rate_limit_remaining()
            await asyncio.sleep(max(wait, paused + 1 if paused > 0 else 0))
            if self._age() >= OFFER_S:
                break
            try:
                engine = await self._data.speakers.start_identity()
                if plays_elsewhere(await held.account.api.playback_state(), engine):
                    self._confirmed = self._hass.loop.time()
                    break
            except (LoginNeeded, OAuth2TokenRequestReauthError):
                break
            except (SpotifyApiError, SpeakersError, ClientError, TimeoutError):
                continue
        while self._confirmed is not None and (left := OFFER_S - self._age()) > 0:
            self._publish()
            quiet = self._hass.loop.time() - self._confirmed  # Music in any room would have ended this.
            if self._returns and quiet >= RETURN_S:
                self._returns = not self._profiles.went_along(held.account)
            await asyncio.sleep(min(LOOK_S, left, RETURN_S - quiet if self._returns and quiet < RETURN_S else LOOK_S))
        self.end()

    def _age(self) -> float:
        return self._hass.loop.time() - self._left

    # --- going on here ---
    def take(self, key: str) -> Held:
        held = self._current()
        if held is None or key != held.id:
            raise self._gone()
        return held

    def check(self, held: Held) -> None:
        """Music at home, or a newer choice, has ended the offer since the tap: that stands."""
        if self._held is not held:
            raise self._gone()

    @staticmethod
    def _gone() -> HomeAssistantError:
        return explain(HomeAssistantError("The offer to go on here is gone"), code="offer_gone")

    async def play(self, held: Held, api, engine: str, start) -> None:
        """The same music on the home's own login: its list, or what the kitchen was to play."""
        if api is held.account.api:  # The speaker could not change login: this would take their music.
            raise ProfileRefused("profile_login_failed")

        async def send(**content) -> None:
            await api.play(engine, **content, position_ms=held.position_ms,
                           async_execution_guard=start.before_send, on_send=start.mark_sent)

        if held.list_uri and await self._opens(api, held.list_uri):
            try:
                await send(context_uri=held.list_uri, offset_uri=held.uri)
                return
            except SpotifyApiError as err:
                if err.status not in (403, 404):
                    raise
        start.check()
        try:
            await send(uris=[held.uri, *held.coming])
        except SpotifyApiError as err:
            if err.status != 403:
                raise
            refused = ProfileRefused("home_cannot_play")
            refused.status = err.status
            raise refused from err

    async def _opens(self, api, list_uri: str) -> bool:
        """Whether this login may see the list. Only a clear no counts."""
        kind, list_id = _LIST.fullmatch(list_uri).groups()
        if kind == "album" or list_id.startswith(_SPOTIFYS):
            return True

        async def anybody() -> None:
            return

        try:
            await api.library_read(f"/playlists/{list_id}", {"fields": "id"}, owner_guard=anybody)
        except SpotifyApiError as err:
            return err.status not in (403, 404)
        except (ClientError, TimeoutError):
            return True
        return True

"""Somebody leaves with the music: it played here on a lent profile, and now they play on their own device.

The home is »Huset« again, and the room they left holds the song as it was left there: the song, its list, how far it
had come and what was to play next. All of that is the kitchen's own. Their login is asked one thing only: whether they
play on another device now. After the first yes it is not read again, and nothing ever sends a command with it. What
they hear is neither kept nor shown. Nothing of the offer survives a restart, or is in the history or the log.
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
from .speakers import SpeakersError

FOLLOWED_PREFIX = "podconnect:followed:"

# The offer ends this long after the music left the kitchen.
OFFER_S = 30 * 60
# When they are asked for after the music left: ten times at most, in a quarter of an hour. Spotify needs a moment to
# say that another device took the music; somebody who stopped it here and starts the car later is found a little late.
# (A song that is only paused here needs none of this: the speaker itself says when another device takes it.)
CONFIRM_S = (1, 2, 4, 8, 15, 30, 60, 120, 240, 420)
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
        self._here: tuple | None = None  # (lent account, room row, when it was read) while their music is in a room
        self._asked: tuple | None = None  # whose queue was asked for, and which
        # The song it was read at, whether somebody had added that song, and the (song, added) to come after it.
        self._queue: tuple[str | None, bool, list[tuple[str, bool]]] = None, False, []
        self._reading: asyncio.Task | None = None
        self._held: Held | None = None
        self._left = 0.0
        self._confirmed = False
        self._shown: dict | None = None
        self._task: asyncio.Task | None = None

    # --- the offer ---
    def _current(self) -> Held | None:
        from .profiles import READY

        held = self._held
        if (
            held is None
            or not self._confirmed
            or held.account.id == self._profiles.home_id  # chosen as »Huset« since: it would take their music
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
        if not rooms.last_update_success:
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
            self._held, self._left = held, self._hass.loop.time()
            self._task = self._entry.async_create_background_task(
                self._hass, self._ask(held), "podconnect music that left", eager_start=False
            )

    def _forget_kitchen(self) -> None:
        self._here = self._asked = None
        self._queue = None, False, []
        if self._reading is not None:
            self._reading.cancel()
            self._reading = None

    def _hold(self, account, row: dict, read_at, left_at) -> Held | None:
        track = row.get("track")
        if not _playable(track):
            return None
        position = track["position_ms"]
        if row.get("state") == "playing" and read_at is not None and left_at is not None:
            position += max(0, round((left_at - read_at).total_seconds() * 1000))
            if position > track["duration_ms"] - SONG_END_MS:
                return None  # It had played out.
        added, coming = self._known(track["uri"])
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
            # A song that somebody added is not in the list, which could not begin at it.
            list_uri=list_uri if not added and isinstance(list_uri, str) and _LIST.fullmatch(list_uri) else None,
            coming=tuple(uri for uri, _ in coming),
        )

    # --- its queue, from the speaker ---
    def _know_queue(self, account, row: dict) -> None:
        """Read when it changed: once the music has left, the speaker no longer has it."""
        track = row.get("track")
        if not _playable(track):
            return
        asked = account.id, row["id"], track["uri"], row.get("queue_mark")
        if asked == self._asked:
            return
        self._asked = asked
        if self._reading is not None:
            self._reading.cancel()
        self._reading = self._entry.async_create_background_task(
            self._hass, self._read_queue(account_id(self._entry), row), "podconnect kitchen queue", eager_start=False
        )

    async def _read_queue(self, user: str, row: dict) -> None:
        song = row["track"]["uri"]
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
            self._queue = song, self._known(song)[0], rows
        self._reading = None

    def _known(self, song: str) -> tuple[bool, list[tuple[str, bool]]]:
        """Whether somebody had added this song, and what comes after it. The queue may be from the song before."""
        read_at, added, rows = self._queue
        if song == read_at:
            return added, rows
        return next(((was, rows[n + 1:]) for n, (uri, was) in enumerate(rows) if uri == song), (False, []))

    # --- when ---
    @callback
    def chosen(self, media_id: str) -> None:
        """Somebody chose other music here: that is an answer too."""
        if not media_id.startswith(FOLLOWED_PREFIX):
            self.end()

    @callback
    def forget(self, account) -> None:
        if self._here is not None and self._here[0] is account:
            self._forget_kitchen()
        if self._held is not None and self._held.account is account:
            self.end()

    @callback
    def end(self) -> None:
        task, self._task, self._held, self._confirmed = self._task, None, None, False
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
                self._confirmed = plays_elsewhere(await held.account.api.playback_state(), engine)
            except (LoginNeeded, OAuth2TokenRequestReauthError):
                break
            except (SpotifyApiError, SpeakersError, ClientError, TimeoutError):
                continue
            if self._confirmed:
                self._profiles.plays_elsewhere(held.account)
                break
        while self._confirmed and (left := OFFER_S - self._age()) > 0:
            self._publish()
            await asyncio.sleep(min(LOOK_S, left))
        self.end()

    def _age(self) -> float:
        return self._hass.loop.time() - self._left

    # --- going on here ---
    def take(self, key: str) -> Held:
        held = self._current()
        if held is None or key != held.id:
            raise HomeAssistantError("PodConnect followed music changed")
        return held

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
            await send(uris=list(dict.fromkeys((held.uri, *held.coming))))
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

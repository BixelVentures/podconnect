"""The music went along with somebody: it played here on a lent profile, and now it plays on their own device.

The home is »Huset« again, and the room the music left offers to go on with the same music on that profile. Nothing
here ever sends a command with the other person's login: it is only read, and only after their music was here, until
the offer is over. The offer is what the last read said. Nothing of it is kept over a restart, in the history or in
the log.
"""

from __future__ import annotations

import asyncio
import re
import secrets
from dataclasses import dataclass

from aiohttp import ClientError
from homeassistant.core import callback
from homeassistant.exceptions import HomeAssistantError, OAuth2TokenRequestReauthError
from homeassistant.util import dt as dt_util

from .api import USER, LoginNeeded, ProfileRefused, SpotifyApiError
from .artwork import spotify_album_artwork
from .speakers import SpeakersError

FOLLOWED_PREFIX = "podconnect:followed:"

# The offer ends this long after the music left.
OFFER_S = 30 * 60
# When to look for the music that left: Spotify needs a moment, and a car a little more. Somebody who only stopped is
# not asked for again after these.
FIRST_S = (1, 2, 3, 5, 8, 13, 20, 30, 30, 30)
# How often an offer is read again, and how often while they pause.
EVERY_S, QUIET_S = 15, 30
# Without an answer for this long, nobody knows any more.
FRESH_S = 60
# A position this close to where the last one counted to is the same clock.
JITTER_MS = 1500
SONG_END_MS = 5000
QUEUE_WAIT_S = 4

_SONG = re.compile(r"spotify:track:[A-Za-z0-9]{22}")
_LIST = re.compile(r"spotify:(album|playlist):([A-Za-z0-9]{22})")
# Spotify's own playlists can be played by everybody, but Spotify does not let an app read them.
_SPOTIFYS = "37i9"


def _now(hass) -> float:
    return hass.loop.time()


@dataclass(frozen=True)
class Heard:
    """What somebody hears elsewhere, as Spotify said at `at`."""

    hass: object
    account: object
    uri: str
    title: str
    artists: tuple[str, ...]
    duration_ms: int
    artwork_url: str | None
    list_uri: str | None
    progress_ms: int
    at: float
    said_at: str

    def counted(self) -> int:
        return self.progress_ms + round((_now(self.hass) - self.at) * 1000)

    @property
    def position_ms(self) -> int:
        """Where they are in the song now."""
        return max(0, min(self.counted(), self.duration_ms - 1000))

    def goes_on(self, before: Heard | None) -> bool:
        return (
            before is not None
            and (self.uri, self.list_uri) == (before.uri, before.list_uri)
            and abs(self.counted() - before.counted()) < JITTER_MS
        )


def hear(hass, account, state, engine: str) -> Heard | None:
    """The song that plays on another device than ours, or None when Spotify does not clearly say so."""
    device = state.get("device") if isinstance(state, dict) else None
    item = state.get("item") if isinstance(state, dict) else None
    if (
        not isinstance(device, dict)
        or not isinstance(item, dict)
        or state.get("is_playing") is not True
        or device.get("id") == engine
        or device.get("is_private_session") is True
    ):
        return None
    uri, title, duration, progress = (
        item.get("uri"), item.get("name"), item.get("duration_ms"), state.get("progress_ms"))
    if (
        not isinstance(uri, str)
        or not _SONG.fullmatch(uri)
        or not isinstance(title, str)
        or not title.strip()
        or type(duration) is not int
        or type(progress) is not int
        or not 0 <= progress < duration
    ):
        return None
    artists = item.get("artists") if isinstance(item.get("artists"), list) else []
    context = state.get("context") if isinstance(state.get("context"), dict) else {}
    artwork = spotify_album_artwork(item)
    list_uri = context.get("uri")
    return Heard(
        hass, account, uri, title[:256],
        tuple(a["name"][:256] for a in artists[:20] if isinstance(a, dict) and isinstance(a.get("name"), str)),
        duration, artwork and artwork["url"],
        list_uri if isinstance(list_uri, str) and _LIST.fullmatch(list_uri) else None,
        progress, _now(hass), dt_util.utcnow().isoformat(timespec="milliseconds"),
    )


class Followed:
    """One per home. The newest who left is followed, and nobody else."""

    def __init__(self, hass, entry, data, profiles) -> None:
        self._hass, self._entry, self._data, self._profiles = hass, entry, data, profiles
        self._here: tuple[str, str] | None = None  # the lent account whose music is in a room, and that room
        self._account = self._room = None
        self._left = self._fresh = 0.0
        self._heard: Heard | None = None
        self._id = ""
        self._shown: dict | None = None
        self._task: asyncio.Task | None = None

    # --- the offer ---
    def _current(self) -> Heard | None:
        from .profiles import READY

        heard, now = self._heard, _now(self._hass)
        if (
            self._task is None
            or heard is None
            or now - self._fresh > FRESH_S
            or heard.counted() > heard.duration_ms + SONG_END_MS
            or self._account.entry.disabled_by is not None
            or self._profiles.state(self._account) != READY
            or self._account.api.rate_limit_remaining() > 0
        ):
            return None
        return heard

    def offer(self, room_id: str) -> dict | None:
        heard = self._current() if room_id == self._room else None
        return heard and {
            "id": self._id,
            "name": self._account.entry.title,
            "uri": heard.uri,
            "title": heard.title,
            "artists": list(heard.artists),
            "duration_ms": heard.duration_ms,
            "artwork_url": heard.artwork_url,
            "position_ms": heard.progress_ms,
            "position_at": heard.said_at,
        }

    @callback
    def _publish(self) -> None:
        shown = self.offer(self._room)
        if shown != self._shown:
            self._shown = shown
            self._data.rooms.async_update_listeners()

    # --- when ---
    @callback
    def rooms_changed(self) -> None:
        """Music in a room ends the offer. A lent profile's music that is gone from every room may have gone along."""
        if not self._data.rooms.last_update_success:
            return
        profiles = self._profiles
        playing = profiles.playing if profiles.on and profiles.playing != profiles.home_id else None
        lent = playing if playing == profiles.playing_account.id else None
        busy = [row for row in (self._data.rooms.data or {}).values() if row.get("source")]
        here, self._here = self._here, None
        if busy:
            self.end()
            room = next((row["id"] for row in busy if row["source"] == "spotify"), None)
            self._here = (lent, room) if lent and room else None
        elif here is not None and here[0] == lent:
            self._begin(profiles.playing_account, here[1])

    def _begin(self, account, room_id: str) -> None:
        self.end()
        self._account, self._room, self._left = account, room_id, _now(self._hass)
        self._task = self._entry.async_create_background_task(
            self._hass, self._follow(), "podconnect followed music", eager_start=False
        )

    @callback
    def chosen(self, media_id: str) -> None:
        """Somebody chose other music here: that is an answer too."""
        if not media_id.startswith(FOLLOWED_PREFIX):
            self.end()

    @callback
    def forget(self, account) -> None:
        if self._here is not None and self._here[0] == account.id:
            self._here = None
        if self._account is account:
            self.end()

    @callback
    def end(self) -> None:
        task, self._task, self._heard = self._task, None, None
        if task is not None and task is not asyncio.current_task():
            task.cancel()
        self._publish()

    # --- reading ---
    async def _follow(self) -> None:
        account, first, engine, seen = self._account, list(FIRST_S), None, False
        while _now(self._hass) - self._left <= OFFER_S:
            await asyncio.sleep(self._wait(first))
            try:
                engine = engine or await self._data.speakers.start_identity()
                heard = hear(self._hass, account, await account.api.playback_state(), engine)
            except (LoginNeeded, OAuth2TokenRequestReauthError):
                break
            except (SpotifyApiError, SpeakersError, ClientError, TimeoutError):
                pass  # What was last said stands, for FRESH_S.
            else:
                self._fresh = _now(self._hass)
                if heard is None or not heard.goes_on(self._heard):
                    if heard is None or self._heard is None or heard.uri != self._heard.uri:
                        self._id = secrets.token_hex(16)
                    self._heard = heard
                if heard is not None and not seen:
                    seen = True
                    self._profiles.plays_elsewhere(account)
                elif not seen and not first:
                    break
            self._publish()
        self.end()

    def _wait(self, first: list) -> float:
        paused = self._account.api.rate_limit_remaining()
        if paused > 0:
            return min(paused + 1, OFFER_S)
        if self._heard is not None:
            left = (self._heard.duration_ms - self._heard.counted()) / 1000
            return min(EVERY_S, max(1, left + 1))  # The next song is read as it begins.
        return first.pop(0) if first else QUIET_S

    # --- going on here ---
    def take(self, key: str) -> Heard:
        heard = self._current()
        if heard is None or key != self._id:
            raise HomeAssistantError("PodConnect followed music changed")
        return heard

    async def play(self, heard: Heard, api, engine: str, start) -> None:
        """The same music on the home's own login: the list it comes from, else the songs that are known."""
        if api is heard.account.api:  # The speaker could not change login: this would take their music.
            raise ProfileRefused("profile_login_failed")

        async def send(**content) -> None:
            await api.play(engine, **content, position_ms=heard.position_ms,
                           async_execution_guard=start.before_send, on_send=start.mark_sent)

        if heard.list_uri and await self._opens(api, heard.list_uri):
            try:
                await send(context_uri=heard.list_uri, offset_uri=heard.uri)
                return
            except SpotifyApiError as err:
                if err.status not in (403, 404):
                    raise
        songs = await self._songs(heard)
        start.check()
        try:
            await send(uris=songs)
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

    async def _songs(self, heard: Heard) -> list[str]:
        """Their song, and those Spotify says come after it."""
        try:
            async with asyncio.timeout(QUEUE_WAIT_S):
                queue = await heard.account.api.queue(priority=USER)
        except (SpotifyApiError, ClientError, TimeoutError, ValueError):
            return [heard.uri]
        queue = queue if isinstance(queue, dict) else {}
        rows = queue.get("queue") if isinstance(queue.get("queue"), list) else []
        uris = [row.get("uri") for row in (queue.get("currently_playing"), *rows) if isinstance(row, dict)]
        return list(dict.fromkeys([heard.uri, *(u for u in uris if isinstance(u, str) and _SONG.fullmatch(u))]))

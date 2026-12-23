"""Minimal async Spotify Web API client for PodConnect.

Self-contained (no third-party Spotify library): backed by HA's OAuth2Session for
token handling, talks to the Web API with the shared aiohttp client session.
"""

from __future__ import annotations

import asyncio
import copy
import json as json_module
import random
import re
import time
from collections.abc import Awaitable, Callable
from typing import Any

from aiohttp import ClientError, ClientSession, ClientTimeout
from homeassistant.const import CONF_ACCESS_TOKEN
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import OAuth2TokenRequestReauthError
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.config_entry_oauth2_flow import OAuth2Session

from .const import LOGGER, SPOTIFY_API
from .speakers import SpeakersError

# Highest `limit` Spotify's /search accepts since the February 2026 API change.
SEARCH_PROVIDER_MAX_LIMIT = 10

# Read-only library endpoints the Find musik shelves may call (exact or by prefix).
_LIBRARY_READ_PATHS = (
    "/me/top/artists",
    "/me/albums",
    "/me/shows",
    "/me/player/recently-played",
)
_LIBRARY_OBJECT_PATH = re.compile(
    r"/(?:albums|artists|playlists|shows)/[A-Za-z0-9]{22}"
    r"|/albums/[A-Za-z0-9]{22}/tracks"
    r"|/playlists/[A-Za-z0-9]{22}/items"
)


class SpotifyApiError(Exception):
    """Raised when a Spotify Web API request fails."""

    def __init__(
        self, message: str, *, status: int | None = None, retry_after: int | None = None
    ):
        super().__init__(message)
        self.status = status
        self.retry_after = retry_after


class SpotifyBudgetExceeded(SpotifyApiError):
    """PodConnect's own budget has no room for this call now; nothing was sent."""

    def __init__(self, retry_after: int) -> None:
        super().__init__(
            f"rate limited (retry-after={retry_after}s, local budget)",
            status=429,
            retry_after=retry_after,
        )
        self.local_budget = True


class LoginNeeded(SpotifyApiError):
    """An added person's login has ended; Home Assistant asks that person for a new one. `account`: their name."""

    def __init__(self, message: str, account: str = "") -> None:
        super().__init__(message)
        self.account = account


class ProfileRefused(SpotifyApiError):
    """PodConnect stopped a start itself, before anything was sent: `code` is its reason (reasons.CODES)."""

    def __init__(self, code: str, name: str = "") -> None:
        super().__init__(code)
        self.code, self.name = code, name


# Who asked for a Web API call. A user's tap (play, search, Find musik) may use the
# whole bucket; background reads (polls, follow-ups, queue labels) leave a reserve.
USER = "user"
BACKGROUND = "background"


class SpotifyBudget:
    """One token bucket for every Web API call of an account.

    Spotify limits an app over a rolling 30 s window and, once tripped, has asked
    for hours of silence (Green 29 Nov: Retry-After 8395 s). The steady rate is far
    below that window: 30 calls a minute, a burst of 30. Background reads never take
    the last USER_RESERVE tokens, so a tap always has room. Nothing waits: a call
    without room is not sent (SpotifyBudgetExceeded), and a poll keeps its last data.
    """

    RATE_PER_S = 0.5
    CAPACITY = 30.0
    USER_RESERVE = 10.0

    def __init__(self, clock: Callable[[], float]) -> None:
        self._clock = clock
        self._tokens = self.CAPACITY
        self._stamp = clock()
        self.sent = {USER: 0, BACKGROUND: 0}
        self.refused = {USER: 0, BACKGROUND: 0}

    def _refill(self) -> float:
        now = self._clock()
        if now > self._stamp:
            self._tokens = min(
                self.CAPACITY, self._tokens + (now - self._stamp) * self.RATE_PER_S
            )
        self._stamp = now
        return self._tokens

    def _floor(self, priority: str) -> float:
        return 0.0 if priority == USER else self.USER_RESERVE

    def available(self, priority: str, calls: int = 1) -> bool:
        """Whether `calls` calls of this priority would be admitted now (no spend)."""
        return self._refill() - calls >= self._floor(priority)

    def take(self, priority: str) -> None:
        tokens = self._refill()
        floor = self._floor(priority)
        if tokens - 1 < floor:
            self.refused[priority] += 1
            wait = (floor + 1 - tokens) / self.RATE_PER_S
            raise SpotifyBudgetExceeded(max(1, int(wait + 0.999)))
        self._tokens = tokens - 1
        self.sent[priority] += 1


class SpotifyApi:
    """Thin Spotify Web API client."""

    # Retry-After missing or unreadable: 30 s doubling to 15 min. A stated
    # Retry-After is honoured in full (Spotify has asked for hours), max one day.
    RATE_LIMIT_FALLBACK_S = 30
    RATE_LIMIT_FALLBACK_MAX_S = 900
    RATE_LIMIT_MAX_S = 86400
    # The longest the login refresh, and then the request itself, may take. Without an answer in that time a
    # command's outcome is unknown (TimeoutError reaches the caller); it is never sent again.
    ANSWER_BUDGET_S = 8
    CONNECT_BUDGET_S = 5

    def __init__(
        self, hass: HomeAssistant, session: OAuth2Session, store: Any = None
    ) -> None:
        """Initialise with an OAuth2 session that owns token refresh."""
        self._hass = hass
        self._session = session
        self._web: ClientSession = async_get_clientsession(hass)
        # Where Spotify's Retry-After deadline survives an HA restart (helpers.storage).
        self._store = store
        self.budget = SpotifyBudget(self._clock)
        # Identical GETs in flight share one request (and one token).
        self._inflight: dict[tuple, asyncio.Future] = {}
        self.coalesced_reads = 0
        # Reads our own engine's device id; set only while the home has more than one Spotify account.
        self.own_engine: Callable[[], Awaitable[str]] | None = None
        # Whose account it is, and whether the family has chosen it as the home's own (profiles.py).
        self.owner: Callable[[], tuple[str, bool]] = lambda: ("", False)

    # --- Spotify's deadline across restarts ---
    async def async_restore_rate_limit(self) -> None:
        """Before the first read: a Retry-After that has not passed yet still holds."""
        if self._store is None:
            return
        try:
            data = await self._store.async_load()
        except Exception:  # noqa: BLE001 - an unreadable file only loses the hint
            return
        until = data.get("until_epoch") if isinstance(data, dict) else None
        if type(until) not in (int, float):
            return
        remaining = min(float(until) - self._wall(), self.RATE_LIMIT_MAX_S)
        if remaining <= 0:
            return
        self._rate_limited_until = self._clock() + remaining
        self.rate_limited_until_epoch = self._wall() + remaining
        LOGGER.warning(
            "spotify_rate_limit event=restored remaining_s=%s until=%s",
            int(remaining + 0.999),
            time.strftime(
                "%Y-%m-%dT%H:%M:%S%z", time.localtime(self.rate_limited_until_epoch)
            ),
        )

    def _persist_rate_limit(self) -> None:
        if getattr(self, "_store", None) is None:
            return
        data = {"until_epoch": getattr(self, "rate_limited_until_epoch", None)}
        try:
            self._hass.async_create_task(
                self._store.async_save(data), "podconnect rate limit", eager_start=False
            )
        except Exception:  # noqa: BLE001 - persistence never alters the backoff itself
            return

    # --- account-wide rate-limit backoff (one Spotify account per entry) ---
    def _clock(self) -> float:
        return time.monotonic()

    def _wall(self) -> float:
        return time.time()

    def _jitter(self) -> float:
        return random.uniform(0.5, 3.0)

    def rate_limit_remaining(self) -> float:
        """Seconds left of Spotify's requested backoff; 0 when requests may go out."""
        until = getattr(self, "_rate_limited_until", None)
        if until is None:
            return 0.0
        return max(0.0, until - self._clock())

    def _note_rate_limited(self, header: str | None) -> None:
        """A 429: no request of any kind to Spotify until the deadline passes."""
        previous_until = getattr(self, "_rate_limited_until", None)
        active = previous_until is not None and previous_until > self._clock()
        stated = (
            isinstance(header, str)
            and header.isascii()
            and header.isdigit()
            and len(header) <= 6
        )
        if stated:
            seconds = int(header)
        elif active:
            return  # A parallel read's 429 belongs to the backoff already running.
        else:
            previous = getattr(self, "_rate_limit_fallback_s", None)
            seconds = (
                self.RATE_LIMIT_FALLBACK_S
                if previous is None
                else min(self.RATE_LIMIT_FALLBACK_MAX_S, previous * 2)
            )
            self._rate_limit_fallback_s = seconds
        seconds = min(self.RATE_LIMIT_MAX_S, max(1, seconds))
        until = self._clock() + seconds + self._jitter()
        self._rate_limited_until = max(until, previous_until or until)
        # Wall-clock deadline, for logs and the stale marker on the entity.
        self.rate_limited_until_epoch = (
            self._wall() + self._rate_limited_until - self._clock()
        )
        self._persist_rate_limit()
        if not active:
            LOGGER.warning(
                "spotify_rate_limit event=started retry_after_s=%s until=%s",
                seconds,
                time.strftime(
                    "%Y-%m-%dT%H:%M:%S%z",
                    time.localtime(self.rate_limited_until_epoch),
                ),
            )

    def _note_not_rate_limited(self) -> None:
        """Spotify answered without 429 after a backoff: the backoff has ended."""
        if (
            getattr(self, "_rate_limited_until", None) is None
            # A reply to a request sent before the 429 does not end the backoff.
            or self.rate_limit_remaining() > 0
        ):
            return
        self._rate_limited_until = None
        self.rate_limited_until_epoch = None
        self._rate_limit_fallback_s = None
        self._persist_rate_limit()
        LOGGER.warning("spotify_rate_limit event=ended")

    def admit(self) -> None:
        """Raise while Spotify has asked for a pause in calls: a request now would never be sent."""
        remaining = self.rate_limit_remaining()
        if remaining > 0:
            retry_after = max(1, int(remaining + 0.999))
            raise SpotifyApiError(
                f"rate limited (retry-after={retry_after}s)",
                status=429,
                retry_after=retry_after,
            )

    async def _request(
        self,
        method: str,
        path: str,
        *,
        params: dict[str, Any] | None = None,
        json: dict[str, Any] | None = None,
        max_bytes: int | None = None,
        playback_response: bool = False,
        execution_guard: Callable[[], bool] | None = None,
        async_execution_guard: Callable[[], Awaitable[None]] | None = None,
        on_send: Callable[[], None] | None = None,
        priority: str | None = None,
        starts: bool = False,
        new_content: bool = False,
    ) -> Any:
        """Make an authenticated request; returns parsed JSON or None."""
        # During Spotify's requested backoff nothing is sent, not even a token refresh.
        self.admit()
        # Drop None-valued query params (Spotify rejects empty device_id).
        if params:
            params = {k: v for k, v in params.items() if v is not None}
        if priority is None:
            priority = "background" if method == "GET" else "user"
        budget = getattr(self, "budget", None)
        inflight = getattr(self, "_inflight", None)
        arguments = {
            "params": params,
            "json": json,
            "max_bytes": max_bytes,
            "playback_response": playback_response,
            "execution_guard": execution_guard,
            "async_execution_guard": async_execution_guard,
            "on_send": on_send,
            "starts": starts,
            "new_content": new_content,
        }
        if (
            inflight is None
            or method != "GET"
            or execution_guard is not None
            or async_execution_guard is not None
            or on_send is not None
        ):
            if budget is not None:
                budget.take(priority)
            return await self._send(method, path, **arguments)
        key = (
            path,
            tuple(sorted((params or {}).items())),
            max_bytes,
            playback_response,
        )
        pending = inflight.get(key)
        if pending is not None:
            # The same read is already on its way: share its answer, send nothing.
            self.coalesced_reads += 1
            return copy.deepcopy(await self._answer(pending))
        if budget is not None:
            budget.take(priority)
        # It outlives whoever asked first, since others may wait for it too, but never the login's entry: once that is
        # unloaded or Home Assistant stops, the web session closes.
        task = self._session.config_entry.async_create_background_task(
            self._hass, self._send(method, path, **arguments), "podconnect spotify read", eager_start=False
        )
        inflight[key] = task

        def done(finished: asyncio.Future) -> None:
            if inflight.get(key) is finished:
                del inflight[key]
            if not finished.cancelled():
                finished.exception()  # Retrieved here; every waiter re-raises it.

        task.add_done_callback(done)
        return await self._answer(task)

    @staticmethod
    async def _answer(read: asyncio.Task) -> Any:
        try:
            return await asyncio.shield(read)
        except asyncio.CancelledError:
            if read.cancelled() and not asyncio.current_task().cancelling():
                raise SpotifyApiError("The login was closed during the read") from None  # Who asked goes on.
            raise

    async def _send(
        self,
        method: str,
        path: str,
        *,
        params: dict[str, Any] | None,
        json: dict[str, Any] | None,
        max_bytes: int | None,
        playback_response: bool,
        execution_guard: Callable[[], bool] | None,
        async_execution_guard: Callable[[], Awaitable[None]] | None,
        on_send: Callable[[], None] | None,
        starts: bool = False,
        new_content: bool = False,
    ) -> Any:
        try:
            async with asyncio.timeout(self.ANSWER_BUDGET_S):
                await self._session.async_ensure_token_valid()
        except OAuth2TokenRequestReauthError as err:
            err.account = self.owner()[0]  # Whose it is, for who asked (reasons.explain). Home Assistant acts on it.
            raise
        token = self._session.token[CONF_ACCESS_TOKEN]
        if execution_guard is not None and not execution_guard():
            raise SpotifyApiError("Command admission expired")
        if async_execution_guard is not None:
            await async_execution_guard()
        if execution_guard is not None and not execution_guard():
            raise SpotifyApiError("Command admission expired")
        if starts:
            await self.refuse_elsewhere(new_content=new_content)
            if execution_guard is not None and not execution_guard():
                raise SpotifyApiError("Command admission expired")
        if on_send is not None:
            on_send()
        async with self._web.request(
            method,
            f"{SPOTIFY_API}{path}",
            headers={"Authorization": f"Bearer {token}"},
            params=params or None,
            json=json,
            timeout=ClientTimeout(total=self.ANSWER_BUDGET_S, connect=self.CONNECT_BUDGET_S),
            **(
                {"allow_redirects": False}
                if execution_guard is not None or async_execution_guard is not None
                else {}
            ),
        ) as resp:
            if resp.status == 429:
                self._note_rate_limited(resp.headers.get("Retry-After"))
            else:
                self._note_not_rate_limited()
            if execution_guard is not None and resp.status != 204:
                raise SpotifyApiError(
                    "Spotify command did not return acceptance", status=resp.status
                )
            if max_bytes is not None:
                if resp.status != 200:
                    retry_after = None
                    if resp.status == 429:
                        header = resp.headers.get("Retry-After", "")
                        retry_after = (
                            max(10, min(3600, int(header)))
                            if header.isascii()
                            and header.isdigit()
                            and len(header) <= 6
                            else 60
                        )
                    raise SpotifyApiError(
                        "Spotify queue read failed",
                        status=resp.status,
                        retry_after=retry_after,
                    )
                if resp.content_type != "application/json":
                    raise SpotifyApiError("Invalid queue content type")
                raw = bytearray()
                async for chunk in resp.content.iter_chunked(8192):
                    raw.extend(chunk)
                    if len(raw) > max_bytes:
                        raise SpotifyApiError("Queue response exceeds budget")
                return json_module.loads(raw)
            if resp.status == 204:
                return None
            if resp.status == 429:
                header = resp.headers.get("Retry-After")
                waited = max(1, int(self.rate_limit_remaining()))
                raise SpotifyApiError(
                    f"rate limited (retry-after={header or waited}s)",
                    status=resp.status,
                    retry_after=waited,
                )
            if resp.status >= 300:  # a guarded command never follows a redirect, and it is no acceptance
                raise SpotifyApiError(
                    f"{method} {path} -> {resp.status}: {await resp.text()}",
                    status=resp.status,
                )
            if playback_response:
                if resp.status != 200 or resp.content_type != "application/json":
                    raise SpotifyApiError("Invalid playback response")
                try:
                    playback = await resp.json()
                except (ValueError, UnicodeDecodeError) as err:
                    raise SpotifyApiError("Invalid playback response") from err
                if not isinstance(playback, dict):
                    raise SpotifyApiError("Invalid playback response")
                return playback
            if resp.content_type == "application/json":
                return await resp.json()
            return None

    # --- read ---
    async def current_user(self) -> dict[str, Any]:
        """Bounded GET /me through this entry's existing OAuth session."""
        return await self._request("GET", "/me", max_bytes=16384, priority=USER)

    async def ensure_idle_account(self, expected: str) -> None:
        """Read through this OAuth owner after the tap, never join an older in-flight poll."""
        async def fresh_read() -> None:
            if self.rate_limit_remaining() > 0:
                raise SpotifyApiError("Account read unavailable")

        user = await self._request(
            "GET", "/me", max_bytes=16384, priority=USER, async_execution_guard=fresh_read
        )
        if not expected or not isinstance(user, dict) or user.get("id") != expected:
            raise SpotifyApiError("Account changed")
        state = await self._request(
            "GET", "/me/player", playback_response=True, priority=USER, async_execution_guard=fresh_read
        )
        if state is not None:
            raise SpotifyApiError("Spotify is in use")

    async def refuse_elsewhere(self, *, new_content: bool = False) -> None:
        """Never take the music from someone who listens on this account somewhere else: the one place that decides.

        One fresh read of this account, never a shared poll, just before sound may begin. What Spotify does not
        say clearly is not sent. A home with one account is not asked.

        `new_content`: a chosen song or list, not music that is taken over from where it plays. On the profile the
        family has chosen as the home's own, only a clear »plays elsewhere« stops it.
        """
        own_engine = getattr(self, "own_engine", None)
        if own_engine is None:
            return

        async def fresh_read() -> None:
            return

        playing = cause = None
        try:
            async with asyncio.timeout(self.ANSWER_BUDGET_S):
                engine = await own_engine()
                state = await self._request(
                    "GET", "/me/player", playback_response=True, priority=USER, async_execution_guard=fresh_read
                )
            playing = state is not None and state["is_playing"]
            device = state["device"]["id"] if playing else None
            unclear = type(playing) is not bool or (playing and not isinstance(device, str))
        except (SpotifyApiError, SpeakersError, ClientError, TimeoutError, KeyError, TypeError) as err:
            unclear, cause = True, err
        name, the_homes = self.owner()
        if unclear and new_content and the_homes and playing is not True:
            if getattr(cause, "status", None) == 429:
                raise cause  # The song could not be sent either: nothing is changed for it.
            return
        if unclear:
            ended = isinstance(cause, (LoginNeeded, OAuth2TokenRequestReauthError))
            raise ProfileRefused("spotify_login_needed" if ended else "profile_unconfirmed", name) from cause
        if playing and device != engine:
            raise ProfileRefused("profile_plays_elsewhere", name)

    async def playback_state(self) -> dict[str, Any] | None:
        """GET /me/player (None when nothing is playing)."""
        return await self._request("GET", "/me/player", playback_response=True)

    async def queue(self) -> dict[str, Any]:
        """Bounded account-wide queue read; credentials never leave this owner."""
        return await self._request("GET", "/me/player/queue", max_bytes=262144)

    async def devices(self) -> list[dict[str, Any]]:
        """GET /me/player/devices."""
        data = await self._request("GET", "/me/player/devices")
        return (data or {}).get("devices", [])

    async def playlists(self, limit: int = 50) -> list[dict[str, Any]]:
        """GET /me/playlists — the user's playlists."""
        data = await self._request(
            "GET", "/me/playlists", params={"limit": limit}, priority=USER
        )
        return (data or {}).get("items", [])

    async def user_playlists(
        self,
        limit: int,
        *,
        owner_guard: Callable[[], Awaitable[None]],
    ) -> dict[str, Any]:
        """Read one bounded first page through this entry's existing OAuth owner."""
        if type(limit) is not int or not 1 <= limit <= 20:
            raise SpotifyApiError("Invalid playlist limit")
        return await self._request(
            "GET",
            "/me/playlists",
            params={"limit": limit, "offset": 0},
            max_bytes=262144,
            async_execution_guard=owner_guard,
            priority=USER,
        )

    async def library_read(
        self,
        path: str,
        params: dict[str, Any] | None,
        *,
        owner_guard: Callable[[], Awaitable[None]],
        max_bytes: int = 262144,
    ) -> Any:
        """One bounded GET of a read-only library endpoint through this owner."""
        if path not in _LIBRARY_READ_PATHS and not _LIBRARY_OBJECT_PATH.fullmatch(path):
            raise SpotifyApiError("Unsupported library read")
        return await self._request(
            "GET",
            path,
            params=params,
            max_bytes=max_bytes,
            async_execution_guard=owner_guard,
            priority=USER,
        )

    async def search(
        self,
        query: str,
        types: str = "track,artist,album,playlist,show,episode,audiobook",
        limit: int = 8,
    ) -> dict[str, Any]:
        """GET /search — returns {tracks,artists,albums,playlists: {items:[...]}}."""
        # Spotify's February 2026 Web API caps search at 10 results per type
        # (default 5); asking for more fails, so callers get at most 10 rows.
        limit = max(1, min(int(limit), SEARCH_PROVIDER_MAX_LIMIT))
        return (
            await self._request(
                "GET",
                "/search",
                params={"q": query, "type": types, "limit": limit},
                priority=USER,
            )
            or {}
        )

    async def top_artists(self, limit: int = 20) -> list[dict[str, Any]]:
        """GET /me/top/artists (needs user-top-read)."""
        data = await self._request(
            "GET", "/me/top/artists", params={"limit": limit}, priority=USER
        )
        return (data or {}).get("items", [])

    async def top_tracks(self, limit: int = 20) -> list[dict[str, Any]]:
        """GET /me/top/tracks (needs user-top-read)."""
        data = await self._request(
            "GET", "/me/top/tracks", params={"limit": limit}, priority=USER
        )
        return (data or {}).get("items", [])

    async def recently_played(self, limit: int = 25) -> list[dict[str, Any]]:
        """GET /me/player/recently-played → de-duplicated track objects (needs user-read-recently-played)."""
        data = await self._request(
            "GET", "/me/player/recently-played", params={"limit": limit}, priority=USER
        )
        out: list[dict[str, Any]] = []
        seen: set[str] = set()
        for entry in (data or {}).get("items", []):
            track = entry.get("track") or {}
            uri = track.get("uri")
            if uri and uri not in seen:
                seen.add(uri)
                out.append(track)
        return out

    async def saved_tracks(self, limit: int = 50) -> list[dict[str, Any]]:
        """GET /me/tracks → the user's Liked Songs as track objects (needs user-library-read)."""
        data = await self._request(
            "GET", "/me/tracks", params={"limit": limit}, priority=USER
        )
        return [entry.get("track") or {} for entry in (data or {}).get("items", [])]

    # --- control (device_id targets a specific Connect device) ---
    async def play(
        self,
        device_id: str | None = None,
        *,
        context_uri: str | None = None,
        uris: list[str] | None = None,
        offset_uri: str | None = None,
        position_ms: int | None = None,
        execution_guard: Callable[[], bool] | None = None,
        async_execution_guard: Callable[[], Awaitable[None]] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """PUT /me/player/play (resume, or start a context/uris; offset_uri is the context's first song)."""
        body: dict[str, Any] = {}
        if context_uri:
            body["context_uri"] = context_uri
        if uris:
            body["uris"] = uris
        if offset_uri:
            body["offset"] = {"uri": offset_uri}
        if position_ms is not None:
            body["position_ms"] = position_ms
        await self._request(
            "PUT",
            "/me/player/play",
            params={"device_id": device_id},
            json=body or None,
            starts=True,
            new_content=bool(context_uri or uris),
            **(
                {
                    "execution_guard": execution_guard,
                    "async_execution_guard": async_execution_guard,
                    "on_send": on_send,
                }
                if execution_guard is not None or async_execution_guard is not None
                else {}
            ),
        )

    async def pause(
        self,
        device_id: str | None = None,
        *,
        execution_guard: Callable[[], bool] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """PUT /me/player/pause."""
        await self._request(
            "PUT",
            "/me/player/pause",
            params={"device_id": device_id},
            **(
                {"execution_guard": execution_guard, "on_send": on_send}
                if execution_guard is not None
                else {}
            ),
        )

    async def next(
        self,
        device_id: str | None = None,
        *,
        execution_guard: Callable[[], bool] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """POST /me/player/next."""
        await self._request(
            "POST",
            "/me/player/next",
            params={"device_id": device_id},
            **(
                {"execution_guard": execution_guard, "on_send": on_send}
                if execution_guard is not None
                else {}
            ),
        )

    async def previous(
        self,
        device_id: str | None = None,
        *,
        execution_guard: Callable[[], bool] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """POST /me/player/previous."""
        await self._request(
            "POST",
            "/me/player/previous",
            params={"device_id": device_id},
            **(
                {"execution_guard": execution_guard, "on_send": on_send}
                if execution_guard is not None
                else {}
            ),
        )

    async def seek(
        self,
        position_ms: int,
        device_id: str | None = None,
        *,
        execution_guard: Callable[[], bool] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """PUT /me/player/seek."""
        await self._request(
            "PUT",
            "/me/player/seek",
            params={"position_ms": int(position_ms), "device_id": device_id},
            **(
                {"execution_guard": execution_guard, "on_send": on_send}
                if execution_guard is not None
                else {}
            ),
        )

    async def set_volume(
        self,
        volume_percent: int,
        device_id: str | None = None,
        *,
        execution_guard: Callable[[], bool] | None = None,
        on_send: Callable[[], None] | None = None,
    ) -> None:
        """PUT /me/player/volume (0-100)."""
        await self._request(
            "PUT",
            "/me/player/volume",
            params={"volume_percent": int(volume_percent), "device_id": device_id},
            **(
                {"execution_guard": execution_guard, "on_send": on_send}
                if execution_guard is not None
                else {}
            ),
        )

    async def set_repeat(self, state: str, device_id: str | None = None) -> None:
        """PUT /me/player/repeat (state = track | context | off)."""
        await self._request(
            "PUT", "/me/player/repeat", params={"state": state, "device_id": device_id}
        )

    async def set_shuffle(self, state: bool, device_id: str | None = None) -> None:
        """PUT /me/player/shuffle (state = true | false)."""
        await self._request(
            "PUT",
            "/me/player/shuffle",
            params={"state": "true" if state else "false", "device_id": device_id},
        )

    async def transfer(
        self,
        device_id: str,
        play: bool = True,
        *,
        execution_guard: Callable[[], bool] | None = None,
        async_execution_guard: Callable[[], Awaitable[None]] | None = None,
    ) -> None:
        """PUT /me/player — move playback to a device."""
        await self._request(
            "PUT",
            "/me/player",
            json={"device_ids": [device_id], "play": play},
            starts=True,
            **(
                {
                    "execution_guard": execution_guard,
                    "async_execution_guard": async_execution_guard,
                }
                if execution_guard is not None
                else {}
            ),
        )

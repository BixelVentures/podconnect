"""One media_player per PodConnect room.

The room's state is what Speakers reports its HomePod outputs (/api/rooms), whether the
source is Spotify or radio. Every control is one direct Speakers call; last command wins.
"""

from __future__ import annotations

import asyncio
import logging
import re
import time
from datetime import datetime, timedelta

from aiohttp import ClientError
from homeassistant.components.media_player import (
    MediaPlayerEntity,
    MediaPlayerEntityFeature,
    MediaPlayerState,
    MediaType,
)
from homeassistant.core import callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.util import dt as dt_util
from homeassistant.helpers.update_coordinator import (
    CoordinatorEntity,
    DataUpdateCoordinator,
    UpdateFailed,
)

from .accounts import account_id, library_api
from .api import ProfileRefused, SpotifyApiError
from .const import DOMAIN, LOGGER
from .followed import FOLLOWED_PREFIX
from .reasons import NOT_SENT, explain, may_have_acted
from .speaker_rules import enforce, own_context, room_account, row_account
from .speakers import SpeakersError

_LOGGER = logging.getLogger(__name__)

# Only for a Speakers without room events (older than 0.26.117, or while it does not answer): then rooms are read
# this often. A Speakers with events answers a waiting read when a room changes, and nothing polls.
ROOM_POLL = timedelta(seconds=2)
# One waiting read lasts at most ~20 s at Speakers; the budget covers it.
ROOM_WAIT_BUDGET_S = 25
# A playing room's reported position within this of where its last anchor counted to is the same clock (read
# jitter); only a real jump (seek, new track, pause, resume) moves media_position_updated_at.
POSITION_JITTER_S = 1.5

_STATES = {
    "playing": MediaPlayerState.PLAYING,
    "paused": MediaPlayerState.PAUSED,
    "connecting": MediaPlayerState.BUFFERING,
    "idle": MediaPlayerState.IDLE,
}
_SEARCH_TYPES = {
    "artist": "artist",
    "album": "album",
    "playlist": "playlist",
    "show": "show",
    "podcast": "show",
    "episode": "episode",
}


RESUME_PREFIX = "podconnect:resume:"
# The lists Spotify can start from one of their songs.
_LIST_URI = re.compile(r"spotify:(?:album|playlist):[A-Za-z0-9]{22}")
# From Spotify's acceptance until the speaker plays the song. A pause in that time also applies to the song that is
# still on its way.
START_SOUND_S = 10


class _Superseded(Exception):
    """A newer press replaced this start before it was sent."""


class _Start:
    """One chosen song or list on its way to the speaker. The newest press decides: a newer start in any of the
    account's rooms, or a pause in this room, withdraws it, and a withdrawn start is never sent."""

    def __init__(self, data, room_id: str, media_id: str, list_uri: str | None) -> None:
        self._data = data
        # Whose login it plays with: the chosen person's. A paused song goes on as whoever it belongs to, and music that
        # somebody took along (followed.py) as »Standard«.
        profiles = data.profiles
        self.asked = None if profiles is None else (
            profiles.playing_account.id if media_id.startswith(RESUME_PREFIX)
            else profiles.home_id if media_id.startswith(FOLLOWED_PREFIX)
            else profiles.chosen
        )
        self.account = self.asked  # »Standard« instead, when that person listens elsewhere (Profiles.login_for)
        self.logged_in = media_id.startswith(RESUME_PREFIX)  # the engine was that person's when the start needed it
        self.room_id = room_id
        self.content = media_id, list_uri
        self.offer = None  # the music somebody left here (followed.py), when that is what goes on
        self.login_sent = False
        self.sent_at: float | None = None
        self.replaced: set = {None}  # what the account's rooms played when it was sent
        self.done = asyncio.Event()
        self.error: Exception | None = None

    def same_press(self, other: _Start) -> bool:
        """The same thing, here, for the same person: also when the start has changed the choice to »Standard«."""
        return (self.room_id, self.content) == (other.room_id, other.content) and (
            other.asked in (self.asked, self.account)
        )

    @property
    def wanted(self) -> bool:
        return self._data.start is self

    def check(self) -> None:
        if not self.wanted:
            raise _Superseded
        if self.offer is not None and self.sent_at is None:
            self._data.profiles.followed.check(self.offer)
        if self.lost:
            raise ProfileRefused("profile_login_failed")

    @property
    def lost(self) -> bool:
        """Somebody else took the speaker (a phone, a restart) before the song was sent: it is not theirs to play."""
        profiles = self._data.profiles
        return profiles is not None and profiles.on and self.logged_in and profiles.playing != self.account

    async def before_send(self) -> None:
        self.check()

    def mark_sent(self) -> None:
        self.check()  # Whoever pressed pause during the last read before this wins.
        self.sent_at = asyncio.get_running_loop().time()
        rows = (self._data.rooms.data or {}).values()
        self.replaced |= {(row.get("track") or {}).get("uri") for row in rows}

    def admit_login(self) -> bool:
        """Asked just before this start's login is sent. That login ends the music that plays."""
        self.login_sent = self.login_sent or self.wanted
        return self.wanted

    def withdraw_unsent(self) -> bool:
        """A newer press decided something else. A song that Spotify already has is left to that press. One whose login
        was sent goes on: the music the press was for ends, and there would be nothing to hear. False says so."""
        if self.wanted and self.sent_at is None:
            if self.login_sent:
                return False
            self._data.start = None
        return True

    @property
    def over(self) -> bool:
        """Sent so long ago that nothing is on its way any more."""
        return self.sent_at is not None and asyncio.get_running_loop().time() > self.sent_at + START_SOUND_S


def _interruption(row: dict, account: str | None) -> dict | None:
    """Only the owning account may see a continuation. The speaker itself is still idle."""
    hint = row.get("interrupted")
    if (row.get("state") != "idle" or row.get("playing") is not False or row.get("source")
            or row.get("released") or row.get("owntone_up") is not True or row.get("output_missing")
            or not row.get("homepod_id") or not isinstance(hint, dict)
            or room_account(hint, account) != "own"):
        return None
    track = hint.get("track")
    if not isinstance(track, dict) or not all(
        isinstance(hint.get(k), str) and hint[k] for k in ("id", "registry", "incarnation")
    ):
        return None
    if (not re.fullmatch("[0-9a-f]{32}", hint["id"]) or not isinstance(track.get("uri"), str)
            or not re.fullmatch("spotify:track:[a-zA-Z0-9]{22}", track["uri"])
            or type(track.get("position_ms")) is not int or type(track.get("duration_ms")) is not int
            or not 0 <= track["position_ms"] < track["duration_ms"]):
        return None
    return hint


def room_unique_id(entry_id: str, room_id: str) -> str:
    return f"{entry_id}_room_{room_id}"


def room_device_key(room_id: str) -> str:
    return f"room_{room_id}"


class RoomStatus(DataUpdateCoordinator[dict[str, dict]]):
    """Speakers' room rows by room id: the one source of room state.

    Speakers sends a revision with the rows. While it does, the rows follow its events: one waiting read at a
    time, answered when a room changes (an engine or OwnTone event), and no timer. Without a revision (an older
    Speakers) or while Speakers does not answer, the rows are read every ROOM_POLL instead.
    """

    def __init__(self, hass, entry, speakers) -> None:
        super().__init__(
            hass,
            LOGGER,
            config_entry=entry,
            name="PodConnect rooms",
            update_interval=ROOM_POLL,
        )
        self.speakers = speakers
        self.read_at: datetime | None = None
        self._spotify: dict[str, tuple] | None = None
        # Per room: the commands Speakers acknowledged (counted from the start time in ms, so a restart never counts
        # back), and the count each room's current row was read under. A read that began before a command's answer
        # carries the old count even when it lands after it: »produced after the command« is a higher count, never a
        # clock comparison (PodView's play/pause wish, Green 30 Nov).
        self._commands_base = time.time_ns() // 1_000_000
        self._commands: dict[str, int] = {}
        self.revisions: dict[str, int] = {}
        # Speakers' revision of the rows last read, and the task that waits for the next change.
        self._rooms_revision: str | None = None
        self._watch = None

    def acknowledge(self, room_id: str) -> None:
        """Speakers answered a command for this room: the next read that begins now shows its effect."""
        self._commands[room_id] = self.revision_of(room_id, self._commands) + 1

    def revision_of(self, room_id: str, counts: dict[str, int] | None = None) -> int:
        return (self.revisions if counts is None else counts).get(room_id, self._commands_base)

    async def _async_update_data(self) -> dict[str, dict]:
        answers = None
        while answers != self._login_answers:  # Rows from before a change of login are over: read them again.
            issued, answers = dict(self._commands), self._login_answers
            try:
                rows, revision = await self.speakers.rooms_read()
            except SpeakersError as err:
                raise UpdateFailed(str(err)) from err
        data = self._publish(issued, rows, revision)
        self._follow_events()
        return data

    @property
    def _profiles(self):
        return getattr(getattr(self.config_entry, "runtime_data", None), "profiles", None)

    @property
    def _login_answers(self) -> int:
        return 0 if self._profiles is None else self._profiles.answers

    def _publish(self, issued: dict[str, int], rows: list[dict], revision: str | None) -> dict[str, dict]:
        self.read_at = dt_util.utcnow()
        self.revisions = issued
        self._rooms_revision = revision
        if self._profiles is not None:
            self._profiles.follow(rows)
        self._follow_account(rows)
        return {row["id"]: row for row in rows}

    def _follow_events(self) -> None:
        """Speakers sends room events: wait for them instead of reading on a timer."""
        if self._rooms_revision is None or (self._watch is not None and not self._watch.done()):
            return
        if self.config_entry is None or self.config_entry.pref_disable_polling or self.hass.is_stopping:
            return  # Automatic updates are off for this entry: rows are read on demand only, as before.
        self.update_interval = None
        self._watch = self.config_entry.async_create_background_task(
            self.hass, self._watch_rooms(), "podconnect room events"
        )

    async def _watch_rooms(self) -> None:
        """One waiting read at a time. A change answers it at once; a quiet one ends empty and waits again."""
        while self._rooms_revision is not None and not self.hass.is_stopping:
            issued, answers = dict(self._commands), self._login_answers
            published = self.revisions
            started = self.hass.loop.time()
            try:
                reply = await self.speakers.rooms_read(self._rooms_revision, budget=ROOM_WAIT_BUDGET_S)
            except SpeakersError:
                # Speakers does not answer (a restart): the next read is a timed one, ROOM_POLL from now; the first
                # one that brings a revision goes back to events.
                break
            if reply is None:
                if self.hass.loop.time() - started < 1:
                    await asyncio.sleep(1)  # A quiet wait lasts ~20 s; never a hot loop on a broken server.
                continue
            if self.revisions is not published or answers != self._login_answers:
                # A direct read published a full snapshot during this wait. Its revision is a hash,
                # not an ordered counter. Wait from it again so a delayed reply cannot undo a move
                # or a volume change; Speakers returns any still-new change on that next read.
                continue
            rows, revision = reply
            self.async_set_updated_data(self._publish(issued, rows, revision))
        self.update_interval = ROOM_POLL
        if not self.hass.is_stopping:
            self._schedule_refresh()

    def _follow_account(self, rows: list[dict]) -> None:
        """A room's Spotify music changed (a start, a new track, pause or stop): read the account now.

        The account observation (Spotify Web API, read every 10 s while idle) fences transport and moves. Without
        this a start from idle is unknown to it for up to 10 s. The account coordinator coalesces the requests into
        at most one read per ACCOUNT_READ_GAP_SECONDS, never one per change (Spotify's rate limit).
        """
        seen = {
            row["id"]: (row.get("state"), (row.get("track") or {}).get("uri"))
            for row in rows
            if isinstance(row, dict) and row.get("source") == "spotify"
        }
        before, self._spotify = self._spotify, seen
        if before is None or before == seen:
            return
        data = getattr(self.config_entry, "runtime_data", None)
        account = getattr(data, "coordinator", None)
        if account is not None:
            account.async_request_account_read()


async def async_setup_rooms(hass, entry, async_add_entities) -> None:
    """Add a room entity for every configured room, now and when rooms are added."""
    status = RoomStatus(hass, entry, entry.runtime_data.speakers)
    # The speaker rules read each room's account from the same observation.
    entry.runtime_data.rooms = status
    if (profiles := entry.runtime_data.profiles) is not None:
        entry.async_on_unload(status.async_add_listener(profiles.rooms_changed))
    await status.async_refresh()
    known: set[str] = set()

    @callback
    def _discover() -> None:
        new = [
            PodConnectRoomPlayer(status, entry, room_id, row.get("name") or room_id)
            for room_id, row in (status.data or {}).items()
            if room_id not in known
        ]
        known.update(player.room_id for player in new)
        if new:
            async_add_entities(new)

    _discover()
    entry.async_on_unload(status.async_add_listener(_discover))


class PodConnectRoomPlayer(CoordinatorEntity[RoomStatus], MediaPlayerEntity):
    """A PodConnect room: its HomePod, whatever plays on it."""

    _attr_has_entity_name = True
    _attr_name = None
    _attr_media_content_type = MediaType.MUSIC
    # Names, pictures and what somebody listens to: never in the history.
    _unrecorded_attributes = frozenset({"podconnect_profiles", "podconnect_followed"})
    _attr_supported_features = (
        MediaPlayerEntityFeature.PLAY
        | MediaPlayerEntityFeature.PAUSE
        | MediaPlayerEntityFeature.NEXT_TRACK
        | MediaPlayerEntityFeature.PREVIOUS_TRACK
        | MediaPlayerEntityFeature.SEEK
        | MediaPlayerEntityFeature.VOLUME_SET
        | MediaPlayerEntityFeature.PLAY_MEDIA
    )

    def __init__(self, status: RoomStatus, entry, room_id: str, name: str) -> None:
        super().__init__(status)
        self._entry = entry
        self.room_id = room_id
        # Where the room's clock counts from: (track and state, position in s, when it was read).
        self._anchor: tuple[tuple, float, datetime] | None = None
        self._intent = 0
        self._claimed: str | None = None
        self._pressed = 0  # presses that decide whether the room plays (_keep_paused)
        self._attr_unique_id = room_unique_id(entry.entry_id, room_id)
        self._attr_device_info = DeviceInfo(
            identifiers={(DOMAIN, room_device_key(room_id))},
            name=name,
            manufacturer="PodConnect",
            model="Connect room",
        )

    @property
    def _row(self) -> dict | None:
        return (self.coordinator.data or {}).get(self.room_id)

    @property
    def available(self) -> bool:
        row = self._row
        return super().available and row is not None and not (
            row.get("state") == "idle" and row.get("output_missing") is True
        )

    @property
    def state(self) -> MediaPlayerState | None:
        row = self._row
        if row is None:
            return None
        return _STATES.get(row.get("state"), MediaPlayerState.IDLE)

    @property
    def volume_level(self) -> float | None:
        volume = (self._row or {}).get("volume")
        if not isinstance(volume, int) or volume < 0:
            return None
        return min(volume, 100) / 100

    def _now_playing(self) -> tuple[str | None, str | None]:
        text = (self._row or {}).get("now_playing")
        if not isinstance(text, str) or not text:
            return None, None
        artist, sep, title = text.partition(" — ")
        return (title, artist) if sep else (text, None)

    @property
    def _track(self) -> dict:
        track = (self._row or {}).get("track")
        return track if isinstance(track, dict) else {}

    @property
    def media_title(self) -> str | None:
        if (self._row or {}).get("source") == "radio":
            return "Radio"
        return self._track.get("title") or self._now_playing()[0]

    @property
    def media_artist(self) -> str | None:
        artists = self._track.get("artists")
        if isinstance(artists, list) and artists:
            return ", ".join(str(a) for a in artists)
        return self._now_playing()[1]

    @property
    def media_album_name(self) -> str | None:
        return self._track.get("album") or None

    @property
    def media_content_id(self) -> str | None:
        return self._track.get("uri") or None

    @property
    def media_image_url(self) -> str | None:
        return self._track.get("artwork_url") or None

    @property
    def media_duration(self) -> float | None:
        duration = self._track.get("duration_ms")
        return duration / 1000 if isinstance(duration, int) and duration > 0 else None

    def _position_anchor(self) -> tuple[tuple, float, datetime] | None:
        """The room's position as one anchor that moves only when the position jumps (HA's media_position rule).

        Speakers was read every 2 s; a new anchor on every read made the state change every 2 s and, read a little
        late each time, put the clock a fraction of a second back each time (the panel's timeline stalled). Rows
        now come on events, but a read after a command carries the position too: the same clock keeps its anchor.
        """
        position = self._track.get("position_ms")
        read_at = self.coordinator.read_at
        if not isinstance(position, int) or position < 0 or read_at is None:
            self._anchor = None
            return None
        state = (self._row or {}).get("state")
        key = (self._track.get("uri"), state)
        seconds = position / 1000
        anchor = self._anchor
        if anchor is not None and anchor[0] == key:
            counted = anchor[1] + (
                (read_at - anchor[2]).total_seconds() if state == "playing" else 0
            )
            if abs(counted - seconds) < POSITION_JITTER_S:
                return anchor
        self._anchor = (key, seconds, read_at)
        return self._anchor

    @callback
    def _handle_coordinator_update(self) -> None:
        self._position_anchor()
        super()._handle_coordinator_update()

    @property
    def media_position(self) -> float | None:
        anchor = self._anchor or self._position_anchor()
        return anchor[1] if anchor is not None else None

    @property
    def media_position_updated_at(self) -> datetime | None:
        anchor = self._anchor or self._position_anchor()
        return anchor[2] if anchor is not None else None

    @property
    def extra_state_attributes(self) -> dict:
        row = self._row or {}
        attributes = {}
        owner = getattr(self._entry.runtime_data, "profiles", None)
        profiles = None if owner is None else owner.snapshot()
        hint = _interruption(row, account_id(self._entry))
        if hint and hint["id"] != self._claimed:
            keys = ("uri", "title", "artists", "position_ms", "duration_ms", "artwork_url")
            track = hint["track"]
            attributes["podconnect_interrupted"] = {"id": hint["id"], **{k: track[k] for k in keys if k in track}}
        followed = None if owner is None else owner.followed.offer(self.room_id)
        if followed is not None:
            attributes["podconnect_followed"] = followed
        context, _ = own_context(self._entry, row)
        if context is not None:
            attributes["podconnect_context"] = context
        mark = row.get("queue_mark")
        if row.get("source") == "spotify" and isinstance(mark, str) and 0 < len(mark) <= 40:
            # Another word every time the queue changed, whoever did it: get_room_queue_controls tells what it is now.
            attributes["podconnect_queue"] = mark
        return {
            **attributes,
            "podconnect_source": row.get("source") or None,
            **({"podconnect_profiles": profiles} if profiles is not None else {}),
            "podconnect_account": row_account(self._entry, row),
            # Grows when a read began after a command Speakers answered for this room (RoomStatus.acknowledge).
            "podconnect_revision": self.coordinator.revision_of(self.room_id),
        }

    async def _control(self, action: str, **arguments) -> None:
        if action != "volume":  # The volume is the room's: it is no newer wish for what plays.
            self._intent += 1
        try:
            await self.coordinator.speakers.room_control(self.room_id, action, **arguments)
            self.coordinator.acknowledge(self.room_id)
        except SpeakersError as err:
            failed = HomeAssistantError(f"{self.name or self.room_id}: {action} failed")
            raise explain(failed, err, unknown=may_have_acted(err)) from err
        finally:
            await self.coordinator.async_refresh()

    def _allowed(self, action: str, percent: int | None = None):
        """The family's speaker rules for this room, before anything is sent."""
        return enforce(self._entry, self.room_id, action, percent=percent)

    async def async_media_play(self) -> None:
        self._allowed("resume")
        if (self._row or {}).get("source") not in ("spotify", "radio"):
            # Nothing of ours is on the speaker: this takes the account's music here from where it is.
            try:
                await self._entry.runtime_data.api.refuse_elsewhere()
            except ProfileRefused as err:
                raise explain(HomeAssistantError(f"{self.name or self.room_id}: resume refused"), err) from err
        self._pressed += 1
        await self._control("resume")

    async def async_media_pause(self) -> None:
        self._allowed("pause")
        self._pressed += 1
        pressed = self._pressed
        data = self._entry.runtime_data
        start = data.start
        if start is None or start.room_id != self.room_id or start.over:
            await self._control("pause")
            return
        # The room has a start on its way: the pause withdraws it, and an unsent song is never sent.
        data.start = None
        begun = False
        try:
            await self._control("pause")
            begun = self._track.get("uri") not in start.replaced  # read after the pause: it hit the new song
        except HomeAssistantError as err:
            # Nothing sounded in the room yet, which is what the pause asked for.
            if err.translation_key != "room_not_playing":
                raise
        if start.sent_at is not None and not begun and self._pressed == pressed:
            self._entry.async_create_background_task(
                self.hass, self._keep_paused(start, pressed), "podconnect pause a start"
            )

    async def _keep_paused(self, start: _Start, pressed: int) -> None:
        """Spotify already had the song when the pause came: pause the room when the song begins, at most once."""
        changed = asyncio.Event()
        unsub = self.coordinator.async_add_listener(changed.set)
        try:
            async with asyncio.timeout_at(start.sent_at + START_SOUND_S):
                while self.state != MediaPlayerState.PLAYING:
                    changed.clear()
                    await changed.wait()
                    if self._pressed != pressed:
                        return
            await self.coordinator.speakers.room_control(self.room_id, "pause")
            self.coordinator.acknowledge(self.room_id)
            await self.coordinator.async_refresh()
        except TimeoutError:
            pass  # it never began
        except SpeakersError:
            _LOGGER.warning("room_start event=pause_failed room=%s", self.room_id)
        finally:
            unsub()

    def _skipping(self) -> None:
        """The newest press decides: a song chosen before this one, and not sent yet, is not sent. In a silent room
        there is nothing to skip, and the start goes on."""
        self._pressed += 1
        start, row = self._entry.runtime_data.start, self._row or {}
        if start is not None and row.get("source") == "spotify" and row.get("state") in ("playing", "paused"):
            start.withdraw_unsent()

    async def async_media_next_track(self) -> None:
        self._allowed("next")
        self._skipping()
        await self._control("next")

    async def async_media_previous_track(self) -> None:
        self._allowed("previous")
        self._skipping()
        await self._control("previous")

    async def async_media_seek(self, position: float) -> None:
        self._allowed("seek")
        await self._control("seek", position_ms=round(position * 1000))

    async def async_set_volume_level(self, volume: float) -> None:
        # volume_up/volume_down arrive here too (HA steps through volume_set).
        percent = self._allowed("volume", round(volume * 100))
        await self._control("volume", volume=percent)

    async def _continue_interrupted(self, key: str, start: _Start) -> None:
        """A new, explicit start. Never fall back to a generic play or search."""
        self._allowed("resume")
        self._allowed("play_track")
        entry, row, intent = self._entry, self._row or {}, self._intent
        hint = _interruption(row, account_id(entry))
        if not hint or key != hint["id"] or key == self._claimed or not self.available:
            raise HomeAssistantError("The interrupted track is no longer available")
        data = entry.runtime_data
        speakers, api = data.speakers, data.api
        engine = await speakers.start_identity()
        track = hint["track"]
        claimed = False

        def current() -> bool:
            live = self._row or {}
            return (
                self._intent == intent and start.wanted and entry.runtime_data is data and self.available
                and live.get("homepod_id") == row["homepod_id"] and live.get("state") == "idle"
                and not live.get("source") and not live.get("released")
                and (live.get("interrupted") == hint or (claimed and not live.get("interrupted")))
            )

        async def claim() -> None:
            nonlocal claimed
            # A genuinely fresh /me/player 204 is needed. A paused phone is also someone else's session.
            await api.ensure_idle_account(account_id(entry))
            catalog = await speakers.aliases()
            if (catalog["binding"] != {"room_id": self.room_id, "ready": True,
                                       "incarnation": hint["incarnation"], "registry": hint["registry"]}
                    or await speakers.start_identity() != engine):
                raise SpeakersError("Speaker changed")
            rooms = await speakers.rooms()
            fresh = next((r for r in rooms if r["id"] == self.room_id), {})
            if (not current() or _interruption(fresh, account_id(entry)) != hint
                    or fresh.get("homepod_id") != row["homepod_id"] or self._claimed == key):
                raise SpeakersError("Interrupted route changed")
            self._allowed("resume")
            self._allowed("play_track")
            self._claimed = key
            await speakers.claim_interruption(self.room_id, key)
            claimed = True
            self._allowed("resume")
            self._allowed("play_track")

        await api.play(engine, uris=[track["uri"]], position_ms=track["position_ms"],
                       execution_guard=current, async_execution_guard=claim,
                       on_send=start.mark_sent)
        self.coordinator.acknowledge(self.room_id)

    async def async_play_media(self, media_type: str, media_id: str, **kwargs) -> None:
        """Start Spotify content in this room: select the room, then play on the speaker.

        ``extra: {"context_uri": "spotify:playlist:…"}`` (or an album) with a song as the content starts the list at
        that song, so it goes on to the next ones. Without it only the song plays, as before.

        ``extra: {"tell_withdrawn": true}``: a start that a newer press took back ends with the error ``superseded``,
        for a caller that reports what happened. Everybody else gets no error for what the family did itself.
        """
        extra = kwargs.get("extra") or {}
        list_uri = extra.get("context_uri")
        if list_uri is not None and not (
            isinstance(list_uri, str)
            and _LIST_URI.fullmatch(list_uri)
            and media_id.startswith("spotify:track:")
        ):
            raise HomeAssistantError("context_uri must be the playlist or album of the chosen song")
        if media_id == "spotify:":
            raise HomeAssistantError("No Spotify content was chosen")
        # Before the press counts: a refused one leaves the start that is on its way alone.
        if media_id.startswith(RESUME_PREFIX):
            self._allowed("resume")
            song = True
        elif media_id.startswith(FOLLOWED_PREFIX):
            self._allowed("play_context")
            song = True
        elif media_id.startswith("spotify:"):
            song = media_id.startswith(("spotify:track:", "spotify:episode:"))
        else:
            song = _search_type(media_type) in ("track", "episode")
        if song:
            self._allowed("play_track")
        if not song or list_uri:
            self._allowed("play_context")
        data = self._entry.runtime_data
        running, start = data.start, _Start(data, self.room_id, media_id, list_uri)
        if running is not None and running.same_press(start):
            if not running.done.is_set():
                # A double tap: the same song is already on its way here. One start, one answer.
                await running.done.wait()
                if running.error is not None:
                    raise running.error
                self._tell_withdrawn(running, extra)
                return
        if media_id.startswith(FOLLOWED_PREFIX):  # The same goes for an offer that is over: it stops nothing.
            if data.profiles is None:
                raise HomeAssistantError("Nobody has left with the music here")
            start.offer = data.profiles.followed.take(media_id.removeprefix(FOLLOWED_PREFIX))
        data.start = start
        if data.profiles is not None:
            data.profiles.followed.chosen(media_id)
        self._intent += 1
        self._pressed += 1
        try:
            await self._start_media(start, media_type, media_id)
        except Exception as err:
            if start.wanted or start.sent_at is not None:
                start.error = err
                raise
            # The family changed its mind meanwhile, and nothing was sent.
        finally:
            start.done.set()
            if start.wanted and start.sent_at is None:
                data.start = None
            await self.coordinator.async_refresh()
            # The account observation follows the start soon, not at its next 10 s poll (transport, moves).
            if data.coordinator is not None:
                data.coordinator.async_request_account_read()
        self._tell_withdrawn(start, extra)

    def _tell_withdrawn(self, start: _Start, extra: dict) -> None:
        if extra.get("tell_withdrawn") is True and not start.wanted:
            withdrawn = HomeAssistantError(f"{self.name or self.room_id}: a newer press took the start back")
            raise explain(withdrawn, code="superseded", unknown=start.sent_at is not None)

    async def _start_media(self, start: _Start, media_type: str, media_id: str) -> None:
        data = self._entry.runtime_data
        speakers, api = data.speakers, data.api
        try:
            if media_id.startswith(RESUME_PREFIX):
                await self._continue_interrupted(media_id.removeprefix(RESUME_PREFIX), start)
                return
            followed = start.offer
            uri = followed.uri if followed else media_id if media_id.startswith("spotify:") else None
            if uri is None:
                uri = await _search_top_uri(library_api(data), media_id, media_type)
            kind = uri.split(":")[1] if uri.count(":") >= 2 else ""
            list_uri = start.content[1]
            async with data.start_lock:  # One room choice at a time, so the newest start also decides the room.
                start.check()
                api.admit()  # The song could not be sent, so the speaker stays in the room it plays in.
                if data.profiles is not None:
                    await data.profiles.login_for(start)
                    api = data.api
                catalog = await speakers.aliases()
                start.check()
                # Always, also when the engine is already this room's: Speakers answers only once this
                # room's HomePod is the engine's only output, so the start can sound nowhere else
                # (Green 30 Nov 15:08: a start in Køkkenalrum played on Freja's still-selected HomePod).
                await speakers.move(self.room_id, catalog, start=True)
            engine = await speakers.start_identity()
            start.check()
            if followed:
                await data.profiles.followed.play(followed, api, engine, start)
                data.profiles.followed.end()
                self.coordinator.acknowledge(self.room_id)
                return
            if list_uri:
                content = {"context_uri": list_uri, "offset_uri": uri}
            else:
                content = {"uris": [uri]} if kind in ("track", "episode") else {"context_uri": uri}
            await api.play(
                engine,
                **content,
                async_execution_guard=start.before_send,
                on_send=start.mark_sent,
            )
            self.coordinator.acknowledge(self.room_id)
        except _Superseded:
            return
        except (SpeakersError, SpotifyApiError, ClientError, TimeoutError) as err:
            if isinstance(err, NOT_SENT):
                start.sent_at = None  # no connection to Spotify: the song never left the house
            if not start.wanted and start.sent_at is None:
                return
            # Green 10 Dec 11:38: refused starts left no line in HA's log either.
            status = getattr(err, "status", None)
            if status == 404 and data.profiles is not None:
                data.profiles.not_seen()
            # Sent, but without an answer that says what happened: the song may still begin. Never sent again.
            unconfirmed = start.sent_at is not None and (status is None or status >= 500)
            _LOGGER.warning(
                "room_start event=%s room=%s kind=%s status=%s",
                "unconfirmed" if unconfirmed else "failed",
                self.room_id,
                type(err).__name__,
                status,
            )
            outcome = "start outcome unknown" if unconfirmed else "start failed"
            failed = HomeAssistantError(f"{self.name or self.room_id}: {outcome}")
            raise explain(failed, err, unknown=unconfirmed) from err


def _search_type(media_type: str | None) -> str:
    return _SEARCH_TYPES.get((media_type or "").lower(), "track")


async def _search_top_uri(api, query: str, media_type: str | None) -> str:
    """The first playable Spotify search result for a spoken or typed request."""
    want = _search_type(media_type)
    data = await api.search(query, want)
    for item in (data.get(want + "s") or {}).get("items", []):
        if item and isinstance(item.get("uri"), str):
            return item["uri"]
    raise HomeAssistantError(f"Nothing on Spotify matches {query!r}")

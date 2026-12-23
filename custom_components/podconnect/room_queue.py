"""Distinct staged queue purpose; shared PlaybackCommands owns irreversible sequence."""

from __future__ import annotations

import asyncio
import copy
import hashlib
import json
import logging
import re
import time
import uuid

from homeassistant.exceptions import HomeAssistantError
from homeassistant.util import dt as dt_util

from .accounts import account_id
from .artwork import validate_spotify_artwork
from .observations import PLAYBACK_MAX_AGE_S, QUEUE_CACHE_S, current
from .reasons import may_have_acted
from .room_transport import _NATIVE, valid_identity
from .speakers import SpeakersError

PURPOSE = "queue_occurrence_v1"
ACTION = "play_queue_occurrence"
ENQUEUE = "enqueue_track"
_H32 = re.compile(r"[a-f0-9]{32}")
_H24 = re.compile(r"[a-f0-9]{24}")
_DISPLAY_ID = re.compile(r"display-[a-f0-9]{24}")
_H64 = re.compile(r"[a-f0-9]{64}")
_DEC = re.compile(r"0|[1-9][0-9]{0,19}")
_TRACK = re.compile(r"spotify:track:[A-Za-z0-9]{22}")
_LOGGER = logging.getLogger(__name__)

# Why the account observation (Spotify Web API) has nothing for the room right now.
# The room's queue does not wait for it: Speakers owns that queue and fences every
# occurrence (account, engine, room, session, revision, route and writer) itself.
_ACCOUNT_UNOBSERVED = frozenset({"rate_limited", "stale", "unavailable"})
# Labels from the account's queue (one Web API read) are asked for at most this often.
METADATA_WARM_GAP_S = 30.0
# How long Speakers' engine identity is reused for a Speakers-only binding.
ENGINE_IDENTITY_TTL_S = 60.0


# Finite CommandRejected kinds that may appear in a diagnostic log line.
_REJECT_KINDS = frozenset(
    {
        "owner_replaced",
        "stale_observation",
        "room_queue_unavailable",
        "room_queue_expired",
        "target_not_current",
        "invalid_target",
        "capabilities_unavailable",
        "unavailable",
        "rate_limited",
    }
)


def _first(*checks):
    """Name the first failing check, so a rejection is never a guess (#140)."""
    for failed, reason in checks:
        if failed:
            return reason
    return None


def _hex(value, pattern):
    return isinstance(value, str) and pattern.fullmatch(value) is not None


def _int(value, minimum, maximum):
    return type(value) is int and minimum <= value <= maximum


def _decimal(value, minimum=0, maximum=2**64 - 1):
    return (
        isinstance(value, str)
        and _DEC.fullmatch(value) is not None
        and minimum <= int(value) <= maximum
    )


def selection(value, action):
    if action not in (ACTION, ENQUEUE):
        return False
    field, pattern = ("track_uri", _TRACK) if action == ENQUEUE else ("occurrence_id", _H24)
    return (
        isinstance(value, dict)
        and set(value)
        == {"observation_id", "session_id", "queue_revision", field}
        and _hex(value["observation_id"], _H32)
        and _hex(value[field], pattern)
        and isinstance(value["session_id"], str)
        and 1 <= len(value["session_id"]) <= 255
        and _int(value["queue_revision"], 0, 2**53 - 1)
    )


def identity(native, route, scope):
    if not valid_identity(native, route, scope):
        return False
    for key, value in native.items():
        if key == "alias_revision":
            continue
        limit = 160 if key == "account_user_id" else 255
        if len(value) > limit or any(
            ord(c) < 32 or ord(c) > 126 or c in '\\"' for c in value
        ):
            return False
    return (
        _hex(native["alias_incarnation"], _H32)
        and _hex(native["alias_registry"], _H64)
        and _decimal(native["homepod_id"], 1)
        and all(
            _decimal(
                route[k], 0 if k in {"route_revision", "selection_revision"} else 1
            )
            for k in set(route) - {"process", "input_path_digest"}
        )
    )


def native_identity(native, scope):
    """The engine's owner of a read-only queue (one without an output route): identity's checks on the owner."""
    if (
        not isinstance(native, dict)
        or set(native) != _NATIVE
        or any(not isinstance(native[k], str) or not native[k] for k in _NATIVE - {"alias_revision"})
        or type(native["alias_revision"]) is not int
        or not 0 <= native["alias_revision"] < 2**53
        or any(native[k] != scope[k] for k in scope)
    ):
        return False
    for key, value in native.items():
        if key == "alias_revision":
            continue
        limit = 160 if key == "account_user_id" else 255
        if len(value) > limit or any(ord(c) < 32 or ord(c) > 126 or c in '\\"' for c in value):
            return False
    return (
        _hex(native["alias_incarnation"], _H32)
        and _hex(native["alias_registry"], _H64)
        and _decimal(native["homepod_id"], 1)
    )


def writer(value, route):
    if not isinstance(value, dict) or set(value) != {
        "native_process",
        "writer_fd",
        "pipe_identity",
        "source_epoch",
        "open_generation",
        "input_path_digest",
    }:
        return False
    process, pipe = value["native_process"], value["pipe_identity"]
    if not isinstance(process, dict) or set(process) != {
        "boot_id",
        "pid",
        "proc_start_ticks",
    }:
        return False
    try:
        if (
            not isinstance(process["boot_id"], str)
            or str(uuid.UUID(process["boot_id"])) != process["boot_id"]
        ):
            return False
    except (ValueError, AttributeError):
        return False
    return (
        isinstance(pipe, dict)
        and set(pipe) == {"device", "inode", "type"}
        and pipe["type"] == "fifo"
        and _decimal(pipe["device"], 1)
        and _decimal(pipe["inode"], 1)
        and _decimal(process["pid"], 1, 2**31 - 1)
        and _decimal(process["proc_start_ticks"], 1)
        and _decimal(value["writer_fd"], 0, 2**31 - 1)
        and _decimal(value["source_epoch"])
        and _decimal(value["open_generation"], 1)
        and _hex(value["input_path_digest"], _H64)
        and value["input_path_digest"] == route["input_path_digest"]
    )


def context(value, target, args, *, action, prepared=False):
    keys = {"room_id", "homepod_id", "native", "route", "purpose"} | (
        {"prepare_id"} if prepared else set()
    )
    if (
        not isinstance(value, dict)
        or set(value) != keys
        or value["purpose"] != PURPOSE
        or not selection(args, action)
    ):
        return False
    native = value["native"]
    scope = {
        "account_user_id": native.get("account_user_id")
        if isinstance(native, dict)
        else None,
        "target_id": target,
        "room_id": value["room_id"],
        "homepod_id": value["homepod_id"],
    }
    return (
        identity(native, value["route"], scope)
        and args["session_id"] == native["session_id"]
        and (not prepared or _hex(value["prepare_id"], _H32))
    )


def _origin(row, autoplay, context):
    """Where one row of the queue comes from: somebody queued it, Spotify chose it, or the list that plays."""
    list_uri, autoplay_plays = context
    if row["queued"]:
        return "queued"
    if autoplay_plays or row["id"] in (autoplay or {}).get("display_ids", {}):
        return "autoplay"
    return "context" if list_uri is not None else None


def _fingerprint(request):
    return hashlib.sha256(
        json.dumps(request, sort_keys=True, allow_nan=False).encode()
    ).digest()


class RoomQueue:
    def __init__(self, commands):
        self.commands = commands
        self.observations = {}
        self.preparations = {}
        self._aside = {}  # prepare_id -> why an unused preparation no longer counts
        self._queue_read_log_after = {}
        self._metadata_task = None
        self._engine = None
        self.speakers_only_reads = 0

    def observe(self, hass, entry, target, *, for_command=False):
        """The account's controls for the target, or Speakers' own when it has none.

        The Web API observation may only add to the room's queue (labels); it never
        gates it. While Spotify rate limits the account (or its observation is old,
        or has not seen the start yet) the queue's authority is Speakers alone.
        """
        from .commands import CommandRejected

        commands = self.commands
        try:
            # A press right after another one waits neither for Spotify's own reading nor for that one to finish.
            return commands.controls(entry, target, for_command=for_command, room_queue=True)
        except CommandRejected as exc:
            kind = str(exc)
            if kind == "target_not_current":
                seen = commands.data.observations.playback(entry)
                if not seen.get("ok") or seen["playback"]["target"] is not None:
                    raise
            elif kind not in _ACCOUNT_UNOBSERVED:
                raise
        if not commands._refresh_owner_current(hass, entry):
            raise CommandRejected("owner_replaced")
        capacity = for_command or commands.command_sequence < 2**53 - 1
        ready = capacity
        return {
            "ok": True,
            "schema": "podconnect.controls.v1",
            "config_entry_id": entry,
            "owner_epoch": commands.owner_epoch,
            "poll_sequence": commands.data.coordinator.poll_sequence,
            "next_command_sequence": commands.command_sequence + 1
            if capacity
            else None,
            "observation": {
                "status": "speakers_only",
                "observed_at": dt_util.utcnow().isoformat(),
                "age_ms": 0,
                "max_age_ms": int(PLAYBACK_MAX_AGE_S * 1000),
                "source": "podconnect_speakers",
            },
            "target": {"kind": "spotify_device", "target_id": target, "name": None},
            "actions": [],
            "volume_percent": None,
            "track_play_supported": True,
            "status": "ready" if ready else "awaiting_observation",
            "physical_result_verified": False,
        }

    async def binding(self, hass, entry):
        """Where the account's music plays, from Speakers alone (no Web API).

        The room PodView asks about is bound when Speakers says Spotify plays there
        for this account; the engine is Speakers' own configured Spotify identity.
        """
        from .speaker_rules import row_account

        data = current(hass, entry, self.commands.data)
        config = hass.config_entries.async_get_entry(entry)
        rooms = getattr(data.rooms, "data", None)
        if data.speakers is None or not isinstance(rooms, dict) or config is None:
            return {"ok": False, "error_kind": "unavailable"}
        playing = [
            row
            for row in rooms.values()
            if isinstance(row, dict)
            and row.get("source") == "spotify"
            and row.get("state") in ("playing", "paused")
        ]
        if len(playing) != 1:
            return {"ok": False, "error_kind": "not_playing"}
        row = playing[0]
        if row_account(config, row) == "other":
            return {"ok": False, "error_kind": "other_account"}
        homepod = row.get("homepod_id")
        if not isinstance(row.get("id"), str) or not _decimal(homepod, 1):
            return {"ok": False, "error_kind": "unavailable"}
        now = time.monotonic()
        if self._engine is None or now >= self._engine[1]:
            try:
                engine = await data.speakers.start_identity()
            except SpeakersError:
                return {"ok": False, "error_kind": "unavailable"}
            current(hass, entry, data)
            self._engine = (engine, now + ENGINE_IDENTITY_TTL_S)
        return {
            "ok": True,
            "schema": "podconnect.room_queue_binding.v1",
            "config_entry_id": entry,
            "target_id": self._engine[0],
            "native_room_id": row["id"],
            "homepod_id": homepod,
            "source": "podconnect_speakers",
        }

    def _warm_queue_metadata(self, hass, entry_id):
        if self._metadata_task is not None and not self._metadata_task.done():
            return
        entry = hass.config_entries.async_get_entry(entry_id)
        if entry is None:
            return
        data = self.commands.data
        reader = data.observations
        if (
            reader._queue_cache is not None
            and time.monotonic() - reader._queue_cached_at < reader._queue_cache_ttl
        ):
            return

        def verify():
            current(hass, entry_id, data)
            if data.observations is not reader:
                raise HomeAssistantError("PodConnect account observations replaced")

        async def warm():
            try:
                verify()
                started = time.monotonic()
                await reader.queue(entry_id, 20, verify)
            except HomeAssistantError:
                return
            # A panel reads the room's queue every few seconds; its labels come from
            # Speakers. The account's queue (a Web API read) fills gaps at most this
            # often for the same track (a new track reads at once).
            reader._queue_next_read_at = max(
                reader._queue_next_read_at, started + METADATA_WARM_GAP_S
            )

        self._metadata_task = entry.async_create_background_task(
            hass, warm(), "podconnect native queue labels", eager_start=False
        )

    def _trace_read_failure(self, reason, observed=None):
        try:
            now = time.monotonic()
            if now < self._queue_read_log_after.get(reason, 0):
                return
            self._queue_read_log_after[reason] = now + 10
            poll_ref = "none"
            if observed is not None:
                epoch, sequence = observed["owner_epoch"], observed["poll_sequence"]
                if (
                    isinstance(epoch, str)
                    and 1 <= len(epoch) <= 160
                    and type(sequence) is int
                ):
                    poll_ref = hashlib.sha256(
                        f"{epoch}:{sequence}".encode()
                    ).hexdigest()[:16]
            _LOGGER.warning(
                "room_queue_read event=failed reason=%s poll_ref=%s", reason, poll_ref
            )
        except (Exception, asyncio.CancelledError):  # noqa: BLE001
            return  # Diagnostic failures must preserve the original rejection.

    def _scope(self, hass, entry, target, room, homepod):
        from .commands import CommandRejected

        current(hass, entry, self.commands.data)
        config = hass.config_entries.async_get_entry(entry)
        account = account_id(config) if config is not None else None
        if (
            not self.commands._refresh_owner_current(hass, entry)
            or not isinstance(account, str)
            or not account
            or self.commands.data.speakers is None
        ):
            raise CommandRejected("room_queue_unavailable")
        return {
            "account_user_id": account,
            "target_id": target,
            "room_id": room,
            "homepod_id": homepod,
        }

    def _context(self, hass, entry, room):
        """(the list the room plays, or None; whether Spotify itself chooses the songs), from Speakers' room row."""
        from .speaker_rules import own_context, room_row

        if not getattr(self.commands.data.rooms, "last_update_success", False):
            return None, False  # Speakers' last answer may be an earlier list's.
        config = hass.config_entries.async_get_entry(entry)
        return own_context(config, room_row(config, room))

    def _fresh(self, hass, request, scope):
        from .commands import CommandRejected

        if (
            self._scope(
                hass,
                request["config_entry_id"],
                request["target_id"],
                scope["room_id"],
                scope["homepod_id"],
            )
            != scope
        ):
            raise CommandRejected("owner_replaced")
        observed = self.observe(
            hass, request["config_entry_id"], request["target_id"], for_command=True
        )
        # The selected occurrence is fenced by Speakers (observation, session,
        # queue revision, route and writer) at prepare and commit. A routine
        # Spotify Web API poll landing meanwhile is not a new owner and must
        # not reject the user's explicit queue choice (issue #140).
        if observed["owner_epoch"] != request["owner_epoch"]:
            raise CommandRejected("stale_observation")
        return observed

    async def read(
        self, hass, entry, target, room, homepod, *, autoplay_preview=False, queue_edit=False
    ):
        from .commands import CommandRejected

        observed = None
        reason = "scope_unavailable"
        try:
            scope = self._scope(hass, entry, target, room, homepod)
            reason = "playback_before_unavailable"
            before = self.observe(hass, entry, target)
            observed = before
            # Several screens read the same room's queue. A newer read never
            # invalidates an older one; Speakers fences each occurrence at
            # prepare and commit, so only expired observations are dropped.
            now = time.monotonic()
            for key in [k for k, v in self.observations.items() if v["deadline"] <= now]:
                del self.observations[key]
            started = time.monotonic()
            context_before = self._context(hass, entry, room)
            reason = "speakers_unavailable"
            # Autoplay previews and old readers keep their read/jump-only contract.
            edit = queue_edit and not autoplay_preview
            value = await self.commands.data.speakers.room_queue_state(
                scope, autoplay_preview=autoplay_preview, queue_edit=edit
            )
            reason = "playback_after_unavailable"
            latest = self.observe(hass, entry, target)
            observed = latest
            reason = "scope_changed"
            if self._scope(hass, entry, target, room, homepod) != scope:
                raise CommandRejected("stale_observation")
            reason = "owner_epoch_changed"
            if before["owner_epoch"] != latest["owner_epoch"]:
                raise CommandRejected("stale_observation")
            # A routine Spotify poll landing meanwhile is not a new owner
            # (AGENTS.md); the queue read stays valid.
        except (CommandRejected, SpeakersError):
            self._trace_read_failure(reason, observed)
            raise
        keys = {
            "schema",
            "ok",
            "purpose",
            "native",
            "route",
            "queue",
            "actions",
            "physical_result_verified",
        }
        if (
            not isinstance(value, dict)
            or (
                set(value) != keys
                and (not autoplay_preview or set(value) != keys | {"autoplay"})
            )
            or value["schema"] != "podconnect.room_queue_state.v1"
            or value["ok"] is not True
            or value["purpose"] != PURPOSE
            or value["physical_result_verified"] is not False
            or (
                value["actions"] not in ([], [ACTION])
                and not (edit and value["actions"] in ([ACTION, ENQUEUE], [ENQUEUE]))
            )
        ):
            self._trace_read_failure("native_response_invalid", latest)
            raise CommandRejected("room_queue_unavailable")
        # Speakers shows the engine's own queue read-only (no output route, no jump action) while OwnTone has
        # no session: paused (pause = OwnTone stop) or a resume still healing. The rows are the same occurrences.
        if value["route"] is None and value["actions"] == []:
            valid = native_identity(value["native"], scope)
        else:
            valid = identity(value["native"], value["route"], scope)
        if not valid:
            self._trace_read_failure("native_route_identity_invalid", latest)
            raise CommandRejected("room_queue_unavailable")
        queue = value["queue"]
        if (
            not isinstance(queue, dict)
            or set(queue) - {"metadata", "passed", "playing", "played"}
            != {"observation_id", "queue_revision", "expires_after_ms", "items", "truncated"}
            or not _hex(queue["observation_id"], _H32)
            or not _int(queue["queue_revision"], 0, 2**53 - 1)
            or not _int(queue["expires_after_ms"], 1, 10000)
            or type(queue["truncated"]) is not bool
            or not isinstance(queue["items"], list)
            or len(queue["items"]) > 20
        ):
            self._trace_read_failure("queue_payload_invalid", latest)
            raise CommandRejected("room_queue_unavailable")
        seen = set()
        for index, row in enumerate(queue["items"]):
            if (
                not isinstance(row, dict)
                or set(row) != {"id", "position", "uri", "queued"}
                or not _hex(row["id"], _H24)
                or row["id"] in seen
                or type(row["position"]) is not int
                or row["position"] != index
                or not _hex(row["uri"], _TRACK)
                or type(row["queued"]) is not bool
            ):
                self._trace_read_failure("queue_rows_invalid", latest)
                raise CommandRejected("room_queue_unavailable")
            seen.add(row["id"])
        # The playing row, and those already passed that can still be chosen: ids only, never one of the rows to come.
        passed, playing = queue.get("passed", []), queue.get("playing")
        others = [*passed, *([playing] if "playing" in queue else [])] if isinstance(passed, list) else [None]
        if (
            len(others) > 21
            or not all(_hex(row, _H24) for row in others)
            or len({*others, *seen}) != len(others) + len(seen)
        ):
            self._trace_read_failure("queue_rows_invalid", latest)
            raise CommandRejected("room_queue_unavailable")
        # What was heard before the playing one, oldest first: rows of their own, also when the same song comes again.
        played = queue.get("played", [])
        taken = {*others, *seen}
        if (
            not isinstance(played, list)
            or len(played) > 20
            or not all(
                isinstance(row, dict)
                and set(row) == {"id", "uri", "queued"}
                and _hex(row["id"], _H24)
                and _hex(row["uri"], _TRACK)
                and type(row["queued"]) is bool
                for row in played
            )
            or len({*taken, *(row["id"] for row in played)}) != len(taken) + len(played)
        ):
            self._trace_read_failure("queue_rows_invalid", latest)
            raise CommandRejected("room_queue_unavailable")
        autoplay = None
        if "autoplay" in value:
            autoplay = value["autoplay"]
            if autoplay == {"kind": "pending"}:
                if seen or queue["truncated"] or value["actions"]:
                    self._trace_read_failure("queue_payload_invalid", latest)
                    raise CommandRejected("room_queue_unavailable")
            elif (
                not isinstance(autoplay, dict)
                or set(autoplay) != {"kind", "display_ids"}
                or autoplay["kind"] not in ("preview", "promotion")
                or not isinstance(display_ids := autoplay["display_ids"], dict)
                or not display_ids
                or not display_ids.keys() <= seen
                or (autoplay["kind"] == "preview" and display_ids.keys() != seen)
                or not all(_hex(display_id, _DISPLAY_ID) for display_id in display_ids.values())
                or len(set(display_ids.values())) != len(display_ids)
            ):
                self._trace_read_failure("queue_payload_invalid", latest)
                raise CommandRejected("room_queue_unavailable")
        from datetime import datetime

        stamp = datetime.fromisoformat(latest["observation"]["observed_at"]).timestamp()
        observation = latest["observation"]
        wall_now, monotonic_now = time.time(), time.monotonic()
        remaining = min(
            queue["expires_after_ms"] / 1000 - (monotonic_now - started),
            stamp + observation["max_age_ms"] / 1000 - wall_now,
            (observation["max_age_ms"] - observation["age_ms"]) / 1000,
        )
        if remaining <= 0:
            self._trace_read_failure("queue_expired", latest)
            raise CommandRejected("room_queue_expired")
        if ENQUEUE in value["actions"]:
            from .speaker_rules import decide, room_account_of, rules_of

            config = hass.config_entries.async_get_entry(entry)
            if decide(rules_of(config), room, ENQUEUE, account=room_account_of(config, room)):
                value = {**value, "actions": [a for a in value["actions"] if a != ENQUEUE]}
        if autoplay != {"kind": "pending"}:
            self.observations[queue["observation_id"]] = {
                "value": copy.deepcopy(value),
                "scope": scope,
                "entry": entry,
                "epoch": latest["owner_epoch"],
                "poll": latest["poll_sequence"],
                "deadline": monotonic_now + remaining,
            }
        metadata = {}
        cache = getattr(self.commands.data.observations, "_queue_cache", None)
        cached_at = getattr(self.commands.data.observations, "_queue_cached_at", 0)
        cache_current = (
            isinstance(cache, dict)
            and cache.get("ok") is True
            and cache.get("config_entry_id") == entry
            and cache.get("owner_epoch") == latest["owner_epoch"]
            and 0 <= time.monotonic() - cached_at < QUEUE_CACHE_S
        )
        if cache_current:
            for row in cache.get("items", []):
                if isinstance(row, dict) and isinstance(row.get("uri"), str):
                    metadata[row["uri"]] = row
        native_metadata = queue.get("metadata")
        if isinstance(native_metadata, dict):
            native_uris = {row["uri"] for row in (*queue["items"], *played)}
            for uri, label in native_metadata.items():
                if uri not in native_uris or not isinstance(label, dict):
                    continue
                name, artist = label.get("name"), label.get("artist")
                if (
                    not isinstance(name, str)
                    or not 1 <= len(name) <= 256
                    or not isinstance(artist, str)
                    or not 1 <= len(artist) <= 512
                ):
                    continue
                image = label.get("artwork")
                artwork = (
                    {"kind": "album_cover", "provider": "spotify", "url": image}
                    if isinstance(image, str)
                    else None
                )
                metadata[uri] = {"name": name, "artists": [artist], "artwork": artwork}
        # Another list started during the read: the rows are of one of them, and it is not known which.
        context = self._context(hass, entry, room)
        if context != context_before:
            context = (None, False)

        def shown(row, index, origin):
            label = metadata.get(row["uri"], {})
            name = label.get("name")
            metadata_known = isinstance(name, str) and 1 <= len(name) <= 256 and bool(name.strip())
            name = name if metadata_known else "Nummer i køen"
            artists = label.get("artists", [])
            artist = (
                ", ".join(artists)[:512]
                if isinstance(artists, list)
                and all(isinstance(v, str) for v in artists)
                else ""
            )
            artwork = validate_spotify_artwork(label.get("artwork"))
            return {
                "option_id": row["id"],
                "index": index,
                "uri": row["uri"],
                "name": name,
                "metadata_known": metadata_known,
                "artist": artist,
                "artwork": artwork["url"] if artwork else None,
                **({"origin": origin} if origin is not None else {}),
            }

        items = [shown(row, row["position"], _origin(row, autoplay, context)) for row in queue["items"]]
        heard = [shown(row, index, "queued" if row["queued"] else None) for index, row in enumerate(played)]
        # Account metadata can label an existing Native occurrence, but it
        # cannot supply order, membership, authority, or an action deadline.
        if latest["observation"]["status"] == "speakers_only":
            self.speakers_only_reads += 1
        elif (
            (autoplay is None or autoplay["kind"] != "preview")
            and not cache_current
            and any(not row["metadata_known"] for row in items)
        ):
            self._warm_queue_metadata(hass, entry)
        return {
            **{
                key: latest[key]
                for key in (
                    "ok",
                    "config_entry_id",
                    "owner_epoch",
                    "poll_sequence",
                    "next_command_sequence",
                    "target",
                    "observation",
                )
            },
            "schema": "podconnect.room_queue_controls.v1",
            **({"autoplay": copy.deepcopy(autoplay)} if autoplay is not None else {}),
            **({"context": {"uri": context[0], "type": context[0].split(":")[1]}} if context[0] is not None else {}),
            "purpose": PURPOSE,
            "native": copy.deepcopy(value["native"]),
            "route": copy.deepcopy(value["route"]),
            "queue": {
                "observation_id": queue["observation_id"],
                "session_id": value["native"]["session_id"],
                "queue_revision": queue["queue_revision"],
                "expires_in_ms": int(remaining * 1000),
            },
            "items": items,
            **({"passed": list(passed)} if passed else {}),
            **({"playing": playing} if playing is not None else {}),
            **({"played": heard} if "played" in queue else {}),
            "returned_count": len(queue["items"]),
            "truncated": queue["truncated"],
            "actions": value["actions"] if latest["status"] == "ready" else [],
            "valid_until": wall_now + remaining,
            "physical_result_verified": False,
        }

    async def prepare(self, hass, request):
        from .commands import ROOM_QUEUE_TURN_S, CommandRejected

        rejected = {
            "ok": False,
            "error_kind": "room_queue_unavailable",
            "retry_allowed": False,
            "physical_result_verified": False,
        }
        commands = self.commands
        self.preparations = {
            key: value
            for key, value in self.preparations.items()
            if time.monotonic() < value["deadline"]
        }
        active = False
        stage = "request"

        def reject(reason, level=logging.WARNING):
            _LOGGER.log(
                level,
                "room_queue_prepare event=rejected reason=%s "
                "physical_result_verified=false",
                reason,
            )
            return rejected

        start = commands.data.start  # A song chosen before this press; one chosen after it is a newer wish.
        try:
            if not await commands.idle(ROOM_QUEUE_TURN_S):
                return reject("control_busy", logging.INFO)
            ctx = {
                k: request[k]
                for k in ("room_id", "homepod_id", "native", "route", "purpose")
            }
            action = request["action"]
            if not context(ctx, request["target_id"], request["args"], action=action):
                return reject("request_invalid")
            sequence = request["command_sequence"]
            reason = _first(
                (
                    type(sequence) is not int or not 1 <= sequence < 2**53,
                    "sequence_invalid",
                ),
                (sequence != commands.command_sequence + 1, "sequence_not_next"),
                (
                    request["request_id"] != f"{request['owner_epoch']}:{sequence}",
                    "request_id_invalid",
                ),
                (len(self.preparations) >= 64, "preparations_full"),
            )
            if reason:
                return reject(reason)
            record = self.observations.get(request["args"]["observation_id"])
            if record is None:
                return reject("observation_unknown")
            if time.monotonic() >= record["deadline"]:
                return reject("observation_expired")
            value, scope = record["value"], record["scope"]
            reason = _first(
                (record["entry"] != request["config_entry_id"], "entry_changed"),
                (record["epoch"] != request["owner_epoch"], "epoch_changed"),
                (record["poll"] != request["expected_poll_sequence"], "poll_mismatch"),
                (value["native"] != ctx["native"], "native_mismatch"),
                (value["route"] != ctx["route"], "route_mismatch"),
                (action not in value["actions"], "action_unavailable"),
                (
                    request["args"]["queue_revision"]
                    != value["queue"]["queue_revision"],
                    "revision_mismatch",
                ),
                (
                    action == ACTION
                    and request["args"]["occurrence_id"]
                    not in (
                        *(row["id"] for key in ("items", "played") for row in value["queue"].get(key, ())),
                        *value["queue"].get("passed", ()),
                    ),
                    "occurrence_missing",
                ),
            )
            if reason:
                return reject(reason)
            stage = "fresh_before_speakers"
            self._fresh(hass, request, scope)
            self.observations.pop(request["args"]["observation_id"])
            commands.busy = active = True
            started = time.monotonic()
            stage = "speakers_prepare"
            staged = await commands.data.speakers.prepare_room_queue(
                scope, ctx["native"], ctx["route"], request["args"]
            )
            # Speakers and the engine hold one preparation: this one took the place of any unused older one.
            for prepare_id, old in self.preparations.items():
                jumps = action == ACTION and old["request"]["action"] == ACTION
                self._aside[prepare_id] = "room_queue_superseded" if jumps else "room_queue_not_sent"
            self.preparations = {}
            while len(self._aside) > 64:
                del self._aside[next(iter(self._aside))]
            stage = "fresh_after_speakers"
            self._fresh(hass, request, scope)
            keys = {
                "schema",
                "ok",
                "purpose",
                "prepare_id",
                "native",
                "route",
                "queue",
                "writer_proof",
                "expires_after_ms",
                "physical_result_verified",
            }
            if (
                not isinstance(staged, dict)
                or set(staged) != keys
                or staged["schema"] != "podconnect.room_queue_prepare.v1"
                or staged["ok"] is not True
                or staged["purpose"] != PURPOSE
                or staged["physical_result_verified"] is not False
                or not _hex(staged["prepare_id"], _H32)
                or staged["native"] != ctx["native"]
                or staged["route"] != ctx["route"]
                or staged["queue"] != request["args"]
                or not writer(staged["writer_proof"], staged["route"])
                or not _int(staged["expires_after_ms"], 1, 5000)
            ):
                return reject("speakers_response_invalid")
            deadline = min(
                record["deadline"], started + staged["expires_after_ms"] / 1000
            )
            if (
                time.monotonic() >= deadline
                or sequence != commands.command_sequence + 1
            ):
                return reject("expired_after_speakers")
            remaining_ms = int((deadline - time.monotonic()) * 1000)
            if remaining_ms < 1:
                return reject("expired_after_speakers")
            self.preparations[staged["prepare_id"]] = {
                "request": copy.deepcopy(request),
                "start": start,
                "scope": scope,
                "deadline": deadline,
                "fingerprint": _fingerprint(request),
                "proof": copy.deepcopy(staged),
            }
            return {
                "ok": True,
                "schema": "podconnect.room_queue_preparation.v1",
                "purpose": PURPOSE,
                "config_entry_id": request["config_entry_id"],
                "owner_epoch": request["owner_epoch"],
                "request_id": request["request_id"],
                "command_sequence": sequence,
                "prepare_id": staged["prepare_id"],
                "expires_after_ms": remaining_ms,
                "native": staged["native"],
                "route": staged["route"],
                "queue": staged["queue"],
                "writer_proof": staged["writer_proof"],
                "physical_result_verified": False,
            }
        except (
            KeyError,
            ValueError,
            TypeError,
            SpeakersError,
            CommandRejected,
            HomeAssistantError,
        ) as err:
            detail = (
                str(err)
                if isinstance(err, CommandRejected) and str(err) in _REJECT_KINDS
                else type(err).__name__
            )
            # Speakers refusing to prepare (its engine busy with another command, a
            # stale read) has no effect and Speakers logs its own reason; the caller
            # reads and prepares again or reports the choice as not played.
            refused = stage == "speakers_prepare" and isinstance(err, SpeakersError)
            return reject(
                f"{stage}:{detail}", logging.INFO if refused else logging.WARNING
            )
        finally:
            if active:
                commands.busy = False

    def put_aside(self, prepare_id):
        """Why a preparation that a newer one replaced must not be sent, or None."""
        return self._aside.get(prepare_id)

    async def commit(self, hass, request, ctx, guard, sending):
        from .commands import CommandNotSent, CommandRejected

        record = self.preparations.pop(ctx["prepare_id"], None)
        original = {**request, **{k: v for k, v in ctx.items() if k != "prepare_id"}}
        reason = _first(
            (record is None, "preparation_unknown"),
            (
                record is not None and time.monotonic() >= record["deadline"],
                "preparation_expired",
            ),
            (
                record is not None
                and _fingerprint(original) != record["fingerprint"],
                "request_changed",
            ),
        )
        if reason:
            _LOGGER.warning(
                "room_queue_commit event=rejected reason=%s "
                "physical_result_verified=false",
                reason,
            )
            raise CommandRejected("room_queue_expired")
        self._fresh(hass, request, record["scope"])
        guard()
        jump, start, taken_back = request["action"] == ACTION, self.commands.data.start, False
        if jump and start is not None:
            if start is not record["start"] and not start.over:
                raise CommandNotSent("room_queue_superseded")
            if not start.withdraw_unsent():
                raise CommandNotSent("room_queue_not_sent")
            taken_back = not start.wanted
        sending()
        try:
            ack = await self.commands.data.speakers.commit_room_queue(ctx["prepare_id"])
        except SpeakersError as err:
            if may_have_acted(err):
                raise
            # The start taken back here may have reached Speakers after the row was prepared, which then takes the start
            # for the newer one. It was the older: the row may be made again.
            overtaken = jump and err.reason == "superseded" and not taken_back
            raise CommandNotSent("room_queue_superseded" if overtaken else "room_queue_not_sent") from err
        keys = {
            "schema",
            "ok",
            "prepare_id",
            "outcome",
            "accepted_native",
            "retry_allowed",
            "physical_result_verified",
        }
        if (
            not isinstance(ack, dict)
            or set(ack) != keys
            or ack["schema"] != "podconnect.room_queue_commit.v1"
            or ack["prepare_id"] != ctx["prepare_id"]
            or ack["ok"] is not True
            or ack["outcome"] != "accepted"
            or ack["accepted_native"] is not True
            or ack["retry_allowed"] is not False
            or ack["physical_result_verified"] is not False
        ):
            raise SpeakersError("Room queue outcome unknown")
        guard()

    def retire_before(self, hass, sequence):
        self.preparations = {
            key: value
            for key, value in self.preparations.items()
            if value["request"]["command_sequence"] >= sequence
            and time.monotonic() < value["deadline"]
        }

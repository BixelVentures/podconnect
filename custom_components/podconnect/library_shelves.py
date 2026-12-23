"""Bounded, exact-account library reads for PodView's Find musik shelves.

Response-only and read-only: no playback credit, no provider rows, no invented
names or images. Every Spotify send is re-checked against the selected account
and its owner epoch, and a rate limit is one honest failure (never retried).
"""

import asyncio
import json
import re

import voluptuous as vol
from aiohttp import ClientError
from homeassistant.core import SupportsResponse
from homeassistant.exceptions import HomeAssistantError

from .accounts import library_api, library_scope
from .api import SpotifyApiError
from .artwork import spotify_image_artwork, spotify_playlist_artwork
from .const import DOMAIN
from .observations import current
from .reasons import unread

SHELF_MAX_LIMIT = 20
COLLECTION_MAX_TOTAL = 10000
_COLLECTION_URI = re.compile(r"spotify:(album|playlist):[A-Za-z0-9]{22}")
RECENT_CONTEXT_MAX_LIMIT = 12
RECENT_PLAYS_READ = 50
READ_TIMEOUT_S = 8
RECENT_TIMEOUT_S = 12
REPLY_MAX_BYTES = 65536
TIME_RANGES = ("short_term", "medium_term", "long_term")
CONTEXT_KINDS = ("playlist", "album", "artist", "show")

_ID = re.compile(r"^[A-Za-z0-9]{22}$")
_PLAYED_AT = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,6})?Z$")


class RateLimited(HomeAssistantError):
    """Spotify asked us to slow down; the caller decides when to read again."""


def _malformed(kind):
    return HomeAssistantError("Malformed Spotify " + kind)


def _name(value, limit=256):
    return isinstance(value, str) and 1 <= len(value) <= limit


def _object(row, kind):
    """Exact id/uri/name of one Spotify object of `kind`, or None when invalid."""
    if (
        not isinstance(row, dict)
        or row.get("type") != kind
        or not isinstance(row.get("id"), str)
        or not _ID.fullmatch(row["id"])
        or row.get("uri") != "spotify:" + kind + ":" + row["id"]
        or not _name(row.get("name"))
    ):
        return None
    return {"id": row["id"], "uri": row["uri"], "name": row["name"]}


def _artist_text(artists):
    if not isinstance(artists, list) or not 1 <= len(artists) <= 20:
        return None
    names = [a.get("name") for a in artists if isinstance(a, dict)]
    if len(names) != len(artists) or not all(_name(n, 128) for n in names):
        return None
    text = ", ".join(names)
    return text if len(text) <= 512 else None


def _page_rows(raw, limit, kind):
    """Validate one first page; Spotify may null an unavailable row (skipped)."""
    if not isinstance(raw, dict):
        raise _malformed(kind)
    rows, next_page = raw.get("items"), raw.get("next")
    if (
        not isinstance(rows, list)
        or len(rows) > limit
        or (next_page is not None and not _name(next_page, 2048))
    ):
        raise _malformed(kind)
    total = raw.get("total")
    more = next_page is not None or (type(total) is int and total > len(rows))
    return [row for row in rows if row is not None], more


def _bounded(body):
    if len(json.dumps(body, allow_nan=False).encode()) > REPLY_MAX_BYTES:
        raise HomeAssistantError("Library reply too large")
    return body


def _envelope(schema, account, epoch, limit, key, items, more, **extra):
    return _bounded(
        {
            "ok": True,
            "schema": "podconnect." + schema + ".v1",
            "config_entry_id": account,
            "owner_epoch": epoch,
            "source": "spotify_web_api",
            "coverage": "first_page",
            **extra,
            "limit": limit,
            "returned_count": len(items),
            "source_has_more": more,
            key: items,
        }
    )


def _unique(items, kind):
    if len({item["uri"] for item in items}) != len(items):
        raise _malformed(kind)
    return items


def project_top_artists(raw, account, epoch, limit, time_range):
    rows, more = _page_rows(raw, limit, "top artists")
    artists = []
    for row in rows:
        item = _object(row, "artist")
        if item is None:
            raise _malformed("top artists")
        artwork = spotify_image_artwork(row, "artist_image")
        if artwork is not None:
            item["artwork"] = artwork
        artists.append(item)
    return _envelope(
        "top_artists",
        account,
        epoch,
        limit,
        "artists",
        _unique(artists, "top artists"),
        more,
        time_range=time_range,
    )


def project_saved_albums(raw, account, epoch, limit):
    rows, more = _page_rows(raw, limit, "saved albums")
    albums = []
    for row in rows:
        album = row.get("album") if isinstance(row, dict) else None
        item = _object(album, "album")
        artist = _artist_text(album.get("artists")) if item else None
        if item is None or artist is None:
            raise _malformed("saved albums")
        item["artist"] = artist
        artwork = spotify_image_artwork(album, "album_cover")
        if artwork is not None:
            item["artwork"] = artwork
        albums.append(item)
    return _envelope(
        "saved_albums",
        account,
        epoch,
        limit,
        "albums",
        _unique(albums, "saved albums"),
        more,
    )


def _collection_offset(value):
    if type(value) is not int or not 0 <= value < COLLECTION_MAX_TOTAL:
        raise vol.Invalid("offset must be an integer from 0 to 9999")
    return value


def _collection_uri(value):
    if not isinstance(value, str) or not _COLLECTION_URI.fullmatch(value):
        raise vol.Invalid("Expected a Spotify album or playlist URI")
    return value


def project_collection_tracks(raw, account, epoch, uri, offset, limit):
    """Preserve provider order and duplicates. Only raw positions advance the cursor."""
    if not isinstance(raw, dict):
        raise _malformed("collection")
    rows, total, next_page = raw.get("items"), raw.get("total"), raw.get("next")
    if (
        not isinstance(rows, list)
        or len(rows) > limit
        or type(raw.get("offset")) is not int
        or raw["offset"] != offset
        or type(raw.get("limit")) is not int
        or raw["limit"] != limit
        or type(total) is not int
        or not offset + len(rows) <= total <= COLLECTION_MAX_TOTAL
        or "next" not in raw
        or (next_page is not None and not _name(next_page, 2048))
    ):
        raise _malformed("collection")
    end = offset + len(rows)
    if (next_page is not None) != (end < total) or (not rows and end < total):
        raise _malformed("collection")
    tracks = []
    for row in rows:
        if row is None:
            continue
        if not isinstance(row, dict):
            raise _malformed("collection")
        if row.get("is_local"):
            continue
        if uri.startswith("spotify:playlist:"):
            # Current Spotify wraps every entry in item. Older responses use
            # track. An explicit null item is unavailable, never a fallback.
            if "item" not in row and "track" not in row:
                raise _malformed("playlist item")
            row = row.get("item", row.get("track"))
            if row is None:
                continue
            if not isinstance(row, dict):
                raise _malformed("playlist item")
        if (
            row.get("type") == "episode"
            or row.get("is_local")
            or row.get("is_playable", True) is not True
            or row.get("restrictions")
        ):
            continue
        item = _object(row, "track")
        artist = _artist_text(row.get("artists"))
        if not item or not artist or not artist.strip() or not item["name"].strip():
            raise _malformed("collection track")
        track = {"uri": item["uri"], "name": item["name"], "artist": artist}
        artwork = spotify_image_artwork(row.get("album"), "album_cover")
        if artwork:
            track["artwork"] = {"url": artwork["url"]}
        tracks.append(track)
    return _bounded(
        {
            "ok": True,
            "schema": "podconnect.collection_tracks.v1",
            "config_entry_id": account,
            "owner_epoch": epoch,
            "source": "spotify_web_api",
            "uri": uri,
            "offset": offset,
            "limit": limit,
            "tracks": tracks,
            "next_offset": end if end < total else None,
            "total": total,
        }
    )


def project_saved_shows(raw, account, epoch, limit):
    rows, more = _page_rows(raw, limit, "saved shows")
    shows = []
    for row in rows:
        show = row.get("show") if isinstance(row, dict) else None
        item = _object(show, "show")
        if item is None:
            raise _malformed("saved shows")
        # Spotify removed `publisher` in February 2026; null, never invented.
        publisher = show.get("publisher")
        item["publisher"] = publisher if _name(publisher) else None
        artwork = spotify_image_artwork(show, "show_cover")
        if artwork is not None:
            item["artwork"] = artwork
        shows.append(item)
    return _envelope(
        "saved_shows",
        account,
        epoch,
        limit,
        "shows",
        _unique(shows, "saved shows"),
        more,
    )


def recent_context_candidates(raw, limit):
    """Distinct playable contexts, newest first, with the newest play of each."""
    if not isinstance(raw, dict):
        raise _malformed("recently played")
    rows = raw.get("items")
    if not isinstance(rows, list) or len(rows) > RECENT_PLAYS_READ:
        raise _malformed("recently played")
    plays = []  # (row, kind, uri) for every play with a playable context
    for row in rows:
        if not isinstance(row, dict):
            continue
        context = row.get("context")
        if not isinstance(context, dict):
            continue  # A play without a context (e.g. a single track) is skipped.
        kind, uri = context.get("type"), context.get("uri")
        if (
            kind not in CONTEXT_KINDS
            or not isinstance(uri, str)
            or not uri.startswith("spotify:" + kind + ":")
            or not _ID.fullmatch(uri.rsplit(":", 1)[1])
            or uri.count(":") != 2
        ):
            continue
        plays.append((row, kind, uri))
    # play_count: the plays in this same read (the last RECENT_PLAYS_READ tracks)
    # that belong to the context. No further Spotify call.
    counts = {}
    for _row, _kind, uri in plays:
        counts[uri] = counts.get(uri, 0) + 1
    seen, candidates = set(), []
    for row, kind, uri in plays:
        if uri in seen:
            continue
        seen.add(uri)
        played_at = row.get("played_at")
        candidates.append(
            {
                "type": kind,
                "uri": uri,
                "track": row.get("track"),
                "played_at": played_at
                if isinstance(played_at, str) and _PLAYED_AT.fullmatch(played_at)
                else None,
                "play_count": counts[uri],
            }
        )
        if len(candidates) == limit:
            break
    return candidates, len(rows)


def resolved_context(candidate, value):
    """Project a resolved object only when it is exactly the played context."""
    kind = candidate["type"]
    item = _object(value, kind)
    if item is None or item["uri"] != candidate["uri"]:
        return None
    projected = {"type": kind, "uri": item["uri"], "name": item["name"]}
    artwork = (
        spotify_playlist_artwork(value)
        if kind == "playlist"
        else spotify_image_artwork(
            value,
            {"album": "album_cover", "artist": "artist_image", "show": "show_cover"}[
                kind
            ],
        )
    )
    if artwork is not None:
        projected["artwork"] = artwork
    if candidate["played_at"] is not None:
        projected["last_played_at"] = candidate["played_at"]
    projected["play_count"] = candidate["play_count"]
    return projected


def project_context(uri, value):
    """One playlist's or album's name, maker and picture. What Spotify does not say is null, never invented."""
    kind = uri.split(":")[1]
    found = resolved_context(
        {"type": kind, "uri": uri, "played_at": None, "play_count": 0}, value
    )
    if found is None:
        raise _malformed("context")
    if kind == "album":
        byline = _artist_text(value.get("artists"))
    else:
        maker = value.get("owner")
        byline = maker.get("display_name") if isinstance(maker, dict) else None
    artwork = found.get("artwork")
    return _bounded(
        {
            "ok": True,
            "item": {
                "uri": found["uri"],
                "type": kind,
                "name": found["name"],
                "byline": byline if _name(byline, 512) and byline.strip() else None,
                "image": artwork["url"] if artwork else None,
            },
        }
    )


def project_recent_contexts(contexts, account, epoch, limit, scanned, dropped):
    return _bounded(
        {
            "ok": True,
            "schema": "podconnect.recent_contexts.v1",
            "config_entry_id": account,
            "owner_epoch": epoch,
            "source": "spotify_web_api",
            "coverage": "recently_played_window",
            "limit": limit,
            "scanned_play_count": scanned,
            "dropped_count": dropped,
            "returned_count": len(contexts),
            "contexts": contexts,
        }
    )


# Cheapest still-available lookups (February 2026): one single-object GET each.
_RESOLVE = {
    "album": ("/albums/", None, 262144),
    "artist": ("/artists/", None, 65536),
    "playlist": ("/playlists/", {"fields": "type,id,uri,name,images"}, 262144),
    "show": ("/shows/", None, 524288),
}


def _limit(maximum):
    def validate(value):
        if type(value) is not int or not 1 <= value <= maximum:
            raise vol.Invalid("limit must be an integer from 1 to " + str(maximum))
        return value

    return validate


def _time_range(value):
    if value not in TIME_RANGES:
        raise vol.Invalid("time_range must be short_term, medium_term or long_term")
    return value


def _owner_scope(hass, library_owner, account, label):
    entry, owner = library_owner(hass, account)
    epoch, scope = owner.coordinator.owner_epoch, library_scope(entry, owner)
    if not all(_name(part, 1024) for part in (epoch, *scope)):
        raise HomeAssistantError(label + " account unavailable")

    def check_owner():
        current(hass, account, owner)
        if (
            hass.config_entries.async_get_entry(account) is not entry
            or library_scope(entry, owner) != scope
        ):
            raise HomeAssistantError(label + " owner replaced")

    async def before_send():
        check_owner()

    check_owner()
    return owner, epoch, check_owner, before_send


def _provider_error(err, label):
    if isinstance(err, SpotifyApiError) and err.status == 429:
        return RateLimited("Spotify rate limited " + label + "; try again later")
    return unread("Spotify " + label + " unavailable", err)


async def _read(owner, check_owner, before_send, label, path, params, max_bytes):
    try:
        async with asyncio.timeout(READ_TIMEOUT_S):
            raw = await library_api(owner).library_read(
                path, params, owner_guard=before_send, max_bytes=max_bytes
            )
    except (SpotifyApiError, ClientError, TimeoutError, ValueError) as err:
        check_owner()
        raise _provider_error(err, label) from err
    check_owner()
    return raw


async def _resolve(owner, check_owner, before_send, candidate):
    """Resolve one context's name/image; None drops it, a rate limit aborts."""
    kind, uri = candidate["type"], candidate["uri"]
    track = candidate["track"]
    if kind == "album" and isinstance(track, dict):
        found = resolved_context(candidate, track.get("album"))
        if found is not None:  # The played track already carries its album.
            return found
    path, params, max_bytes = _RESOLVE[kind]
    try:
        value = await library_api(owner).library_read(
            path + uri.rsplit(":", 1)[1],
            params,
            owner_guard=before_send,
            max_bytes=max_bytes,
        )
    except SpotifyApiError as err:
        check_owner()
        if err.status == 429:
            raise _provider_error(err, "recent contexts") from err
        return None
    except (ClientError, ValueError):
        check_owner()
        return None
    check_owner()
    return resolved_context(candidate, value)


def register_library_shelves(hass, library_owner):
    """Register the response-only Find musik reads once."""
    account_field = vol.All(str, vol.Length(min=1, max=1024))

    async def top_artists(call):
        account, limit, time_range = (
            call.data[k] for k in ("config_entry_id", "limit", "time_range")
        )
        owner, epoch, check, send = _owner_scope(
            hass, library_owner, account, "Top artists"
        )
        raw = await _read(
            owner,
            check,
            send,
            "top artists",
            "/me/top/artists",
            {"limit": limit, "offset": 0, "time_range": time_range},
            262144,
        )
        return project_top_artists(raw, account, epoch, limit, time_range)

    async def saved_albums(call):
        account, limit = (call.data[k] for k in ("config_entry_id", "limit"))
        owner, epoch, check, send = _owner_scope(
            hass, library_owner, account, "Saved albums"
        )
        raw = await _read(
            owner,
            check,
            send,
            "saved albums",
            "/me/albums",
            {"limit": limit, "offset": 0},
            524288,
        )
        return project_saved_albums(raw, account, epoch, limit)

    async def collection_tracks(call):
        account, uri, offset, limit = (
            call.data[k] for k in ("config_entry_id", "uri", "offset", "limit")
        )
        owner, epoch, check, send = _owner_scope(
            hass, library_owner, account, "Collection tracks"
        )
        _, kind, identifier = uri.split(":")
        # No fallback to a different account or endpoint on a restricted playlist.
        path = (
            f"/albums/{identifier}/tracks"
            if kind == "album"
            else f"/playlists/{identifier}/items"
        )
        raw = await _read(
            owner,
            check,
            send,
            "collection tracks",
            path,
            {"offset": offset, "limit": limit},
            524288,
        )
        return project_collection_tracks(raw, account, epoch, uri, offset, limit)

    async def get_context(call):
        account, uri = (call.data[k] for k in ("config_entry_id", "uri"))
        owner, _epoch, check, send = _owner_scope(
            hass, library_owner, account, "Context"
        )
        _, kind, identifier = uri.split(":")
        path, params, max_bytes = _RESOLVE[kind]
        if kind == "playlist":
            params = {"fields": params["fields"] + ",owner(display_name)"}
        raw = await _read(
            owner, check, send, "context", path + identifier, params, max_bytes
        )
        return project_context(uri, raw)

    async def saved_shows(call):
        account, limit = (call.data[k] for k in ("config_entry_id", "limit"))
        owner, epoch, check, send = _owner_scope(
            hass, library_owner, account, "Saved shows"
        )
        raw = await _read(
            owner,
            check,
            send,
            "saved shows",
            "/me/shows",
            {"limit": limit, "offset": 0},
            262144,
        )
        return project_saved_shows(raw, account, epoch, limit)

    async def recent_contexts(call):
        account, limit = (call.data[k] for k in ("config_entry_id", "limit"))
        owner, epoch, check, send = _owner_scope(
            hass, library_owner, account, "Recent contexts"
        )
        try:
            async with asyncio.timeout(RECENT_TIMEOUT_S):
                raw = await _read(
                    owner,
                    check,
                    send,
                    "recent contexts",
                    "/me/player/recently-played",
                    {"limit": RECENT_PLAYS_READ},
                    524288,
                )
                candidates, scanned = recent_context_candidates(raw, limit)
                contexts = []
                for candidate in candidates:
                    found = await _resolve(owner, check, send, candidate)
                    if found is not None:
                        contexts.append(found)
        except TimeoutError as err:
            check()
            raise HomeAssistantError("Spotify recent contexts unavailable") from err
        return project_recent_contexts(
            contexts, account, epoch, limit, scanned, len(candidates) - len(contexts)
        )

    shelf_limit = vol.Optional("limit", default=SHELF_MAX_LIMIT)
    services = {
        "top_artists": (
            top_artists,
            {
                vol.Required("config_entry_id"): account_field,
                shelf_limit: _limit(SHELF_MAX_LIMIT),
                vol.Optional("time_range", default="medium_term"): _time_range,
            },
        ),
        "saved_albums": (
            saved_albums,
            {
                vol.Required("config_entry_id"): account_field,
                shelf_limit: _limit(SHELF_MAX_LIMIT),
            },
        ),
        "get_collection_tracks": (
            collection_tracks,
            {
                vol.Required("config_entry_id"): account_field,
                vol.Required("uri"): _collection_uri,
                vol.Optional("offset", default=0): _collection_offset,
                shelf_limit: _limit(SHELF_MAX_LIMIT),
            },
        ),
        "get_context": (
            get_context,
            {
                vol.Required("config_entry_id"): account_field,
                vol.Required("uri"): _collection_uri,
            },
        ),
        "saved_shows": (
            saved_shows,
            {
                vol.Required("config_entry_id"): account_field,
                shelf_limit: _limit(SHELF_MAX_LIMIT),
            },
        ),
        "recent_contexts": (
            recent_contexts,
            {
                vol.Required("config_entry_id"): account_field,
                vol.Optional("limit", default=RECENT_CONTEXT_MAX_LIMIT): _limit(
                    RECENT_CONTEXT_MAX_LIMIT
                ),
            },
        ),
    }
    for name, (handler, schema) in services.items():
        if not hass.services.has_service(DOMAIN, name):
            hass.services.async_register(
                DOMAIN,
                name,
                handler,
                schema=vol.Schema(schema),
                supports_response=SupportsResponse.ONLY,
            )

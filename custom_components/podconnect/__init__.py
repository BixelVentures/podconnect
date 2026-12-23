"""The PodConnect integration (Spotify control for HA)."""

from __future__ import annotations

import asyncio
import json
import re
from dataclasses import dataclass, field

import aiohttp
import voluptuous as vol
from homeassistant.config_entries import ConfigEntry
from homeassistant.const import CONF_TOKEN, Platform
from homeassistant.core import (
    HomeAssistant,
    ServiceCall,
    ServiceResponse,
    SupportsResponse,
)
from homeassistant.exceptions import (
    ConfigEntryAuthFailed,
    ConfigEntryNotReady,
    HomeAssistantError,
    OAuth2TokenRequestReauthError,
)
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.config_entry_oauth2_flow import (
    ImplementationUnavailableError,
    OAuth2Session,
    async_get_config_entry_implementation,
)
from homeassistant.helpers.storage import Store

from .accounts import library_api, library_scope
from .account_diagnostic_service import register_account_diagnostic_service
from .api import SpotifyApi, SpotifyApiError
from .artwork import spotify_album_artwork
from .commands import PlaybackCommands, register_command_services
from .const import CONF_HOME_PROFILE, CONF_SPEAKERS_URL, DOMAIN, SPOTIFY_SCOPES
from .const import LOGGER as LOGGER
from .coordinator import PodConnectCoordinator
from .library_shelves import register_library_shelves
from .observations import ObservationReader, current, register_observation_services
from .playlist_catalogue import register_playlist_search
from .profiles import (
    Profiles,
    async_setup_profile,
    is_profile,
    register_profile_service,
    removed,
)
from .reasons import unread
from .speaker_rules import OPTION as SPEAKER_RULES
from .speaker_rules_service import register_speaker_rules_services
from .speakers import SpeakersClient
from .targets import register_target_services

PLATFORMS: list[Platform] = [Platform.MEDIA_PLAYER]


@dataclass
class PodConnectData:
    """Runtime data stored on the config entry."""

    api: SpotifyApi
    coordinator: PodConnectCoordinator
    session: OAuth2Session
    speakers: SpeakersClient | None = None
    active: bool = False
    observations: ObservationReader | None = None
    commands: PlaybackCommands | None = None
    configuration_identity: tuple[str | None, str, str] | None = None
    # Speakers' room observation (room_player.RoomStatus); the speaker rules read it.
    rooms: object | None = None
    # The start the family wants now (room_player._Start): one engine per account, so one start in all its rooms.
    start: object | None = None
    start_lock: asyncio.Lock = field(default_factory=asyncio.Lock)
    # The family's Spotify accounts; `api`, `session`, `observations` and `commands` are those of the one who plays.
    profiles: Profiles | None = None

    @property
    def library_api(self) -> SpotifyApi:
        """The chosen person's login, for lists and searches."""
        return library_api(self)

    @property
    def account_key(self) -> str | None:
        """Whose lists PodConnect answers with; None in a home with one account."""
        return self.profiles.chosen if self.profiles is not None and self.profiles.on else None


PodConnectConfigEntry = ConfigEntry[PodConnectData]

# Listening-history "data tools" for an AI assist. Browse exposes these too, but browse is
# WebSocket-only — these are response-returning REST services so a generic caller (PodVoice's
# home_call, scripts) can FETCH the user's top tracks / recent / liked and then play a chosen URI.
# Account-wide (not per-speaker), so they're domain services, not entity services.
_LIBRARY_SERVICES = ("top_tracks", "recently_played", "liked")
_SEARCH_URI = re.compile(r"^spotify:track:[A-Za-z0-9]{22}$")
_SEARCH_MAX_LIMIT = 20
_SEARCH_MAX_REPLY_BYTES = 65536


def _search_query(value: object) -> str:
    """Normalize and bound an actual Spotify search query."""
    if not isinstance(value, str):
        raise vol.Invalid("query must be text")
    query = value.strip()
    if not query or len(query) > 160:
        raise vol.Invalid("query must contain 1 to 160 characters")
    return query


def _search_limit(value: object) -> int:
    """Reject bools and coercions; search limits are exact integers."""
    if type(value) is not int or not 1 <= value <= _SEARCH_MAX_LIMIT:
        raise vol.Invalid("limit must be an integer from 1 to 20")
    return value


def _search_projection(
    result: object, entry_id: str, query: str, limit: int
) -> ServiceResponse:
    """Return a bounded, closed Spotify search sample, never provider rows."""
    if not isinstance(result, dict):
        raise HomeAssistantError("Spotify search returned malformed data")
    container = result.get("tracks")
    rows = container.get("items") if isinstance(container, dict) else None
    if not isinstance(rows, list):
        raise HomeAssistantError("Spotify search returned malformed data")
    sample = rows[:limit]
    projected = []
    for track in sample:
        if (
            not isinstance(track, dict)
            or track.get("type") != "track"
            or not isinstance(track.get("uri"), str)
            or not _SEARCH_URI.fullmatch(track["uri"])
            or not isinstance(track.get("name"), str)
            or not 1 <= len(track["name"]) <= 256
        ):
            raise HomeAssistantError("Spotify search returned malformed track data")
        artists = track.get("artists")
        if not isinstance(artists, list) or not 1 <= len(artists) <= 20:
            raise HomeAssistantError("Spotify search returned malformed artist data")
        names = [artist.get("name") for artist in artists if isinstance(artist, dict)]
        if len(names) != len(artists) or any(
            not isinstance(name, str) or not 1 <= len(name) <= 128 for name in names
        ):
            raise HomeAssistantError("Spotify search returned malformed artist data")
        artist = ", ".join(names)
        if len(artist) > 512:
            raise HomeAssistantError("Spotify search returned oversized artist data")
        item = {"name": track["name"], "artist": artist, "uri": track["uri"]}
        artwork = spotify_album_artwork(track)
        if artwork is not None:
            item["artwork"] = artwork
        projected.append(item)

    total = container.get("total")
    if len(rows) > len(sample):
        more = True
    elif type(total) is int and total >= len(sample):
        more = total > len(sample)
    else:
        more = None
    response = {
        "ok": True,
        "schema": "podconnect.search_tracks.v1",
        "config_entry_id": entry_id,
        "source": "spotify_web_api",
        "query": query,
        "coverage": "spotify_search_sample",
        "limit": limit,
        "source_sample_count": len(sample),
        "returned_count": len(projected),
        "source_has_more": more,
        "tracks": projected,
    }
    if len(json.dumps(response, allow_nan=False).encode()) > _SEARCH_MAX_REPLY_BYTES:
        raise HomeAssistantError("Spotify search reply exceeds size limit")
    return response


def _track_list(
    items: list[dict], config_entry_id: str | None = None
) -> ServiceResponse:
    """Map raw Spotify tracks to a closed list with optional validated album art."""
    tracks = []
    for track in items:
        if not isinstance(track, dict) or not track.get("uri"):
            continue
        projected = {
            "name": track.get("name"),
            "artist": ", ".join(
                artist.get("name")
                for artist in (track.get("artists") or [])
                if isinstance(artist, dict) and artist.get("name")
            ),
            "uri": track["uri"],
        }
        artwork = spotify_album_artwork(track)
        if artwork is not None:
            projected["artwork"] = artwork
        tracks.append(projected)
    result = {"tracks": tracks}
    if config_entry_id is not None:
        result["config_entry_id"] = config_entry_id
    return result


def _library_owner(hass, config_entry_id=None):
    """Select an exact owner; retain omission only for one active account."""
    if config_entry_id is not None:
        entry = hass.config_entries.async_get_entry(config_entry_id)
        data = current(hass, config_entry_id)
        return entry, data
    active = [
        entry
        for entry in hass.config_entries.async_entries(DOMAIN)
        if getattr(getattr(entry, "runtime_data", None), "active", False)
    ]
    if len(active) != 1:
        raise HomeAssistantError("Select one PodConnect account")
    entry = active[0]
    data = current(hass, entry.entry_id, entry.runtime_data)
    return entry, data


def _same_person(hass, entry, owner, scope) -> None:
    """An answer read for one person is never given as another's."""
    current(hass, entry.entry_id, owner)
    if library_scope(entry, owner) != scope:
        raise HomeAssistantError("The chosen profile changed")


def _register_services(hass: HomeAssistant) -> None:
    """Register the response-returning library services once (idempotent across config entries)."""

    def _make(method_name: str):
        async def _handler(call: ServiceCall) -> ServiceResponse:
            entry, owner = _library_owner(hass, call.data.get("config_entry_id"))
            try:
                scope = library_scope(entry, owner)
                items = await getattr(library_api(owner), method_name)()
            except (SpotifyApiError, OAuth2TokenRequestReauthError) as err:
                if getattr(err, "status", None) == 429:
                    raise HomeAssistantError(
                        f"Spotify rate limited {method_name}; try again later"
                    ) from err
                raise unread(f"Spotify library request failed: {err}", err) from err
            _same_person(hass, entry, owner, scope)
            return _track_list(items, entry.entry_id)

        return _handler

    # service name -> SpotifyApi method
    for svc, method in (
        ("top_tracks", "top_tracks"),
        ("recently_played", "recently_played"),
        ("liked", "saved_tracks"),
    ):
        if not hass.services.has_service(DOMAIN, svc):
            hass.services.async_register(
                DOMAIN,
                svc,
                _make(method),
                schema=vol.Schema(
                    {
                        vol.Optional("config_entry_id"): vol.All(
                            str, vol.Length(min=1, max=1024)
                        )
                    }
                ),
                supports_response=SupportsResponse.ONLY,
            )

    if not hass.services.has_service(DOMAIN, "search_tracks"):

        async def _search(call: ServiceCall) -> ServiceResponse:
            entry_id = call.data["config_entry_id"]
            query = call.data["query"]
            limit = call.data["limit"]
            entry, owner = _library_owner(hass, entry_id)
            scope = library_scope(entry, owner)
            try:
                result = await library_api(owner).search(query, types="track", limit=limit)
            except (SpotifyApiError, OAuth2TokenRequestReauthError) as err:
                current(hass, entry.entry_id, owner)
                if getattr(err, "status", None) == 429:
                    raise HomeAssistantError(
                        "Spotify rate limited search; try again later"
                    ) from err
                raise unread("Spotify search failed", err) from err
            _same_person(hass, entry, owner, scope)
            return _search_projection(result, entry.entry_id, query, limit)

        hass.services.async_register(
            DOMAIN,
            "search_tracks",
            _search,
            schema=vol.Schema(
                {
                    vol.Required("config_entry_id"): vol.All(
                        str, vol.Length(min=1, max=1024)
                    ),
                    vol.Required("query"): _search_query,
                    vol.Optional("limit", default=3): _search_limit,
                }
            ),
            supports_response=SupportsResponse.ONLY,
        )


def _configuration_identity(
    entry: PodConnectConfigEntry,
) -> tuple[str | None, str, str]:
    """Configuration requiring a new owner; OAuth token refresh retains its session."""
    return (
        entry.unique_id,
        # Speaker rules and the home's own profile are read when they are used and never need a new owner.
        json.dumps(
            {k: v for k, v in entry.options.items() if k not in (SPEAKER_RULES, CONF_HOME_PROFILE)},
            sort_keys=True,
        ),
        json.dumps(
            {key: value for key, value in entry.data.items() if key != CONF_TOKEN},
            sort_keys=True,
        ),
    )


async def async_migrate_entry(hass: HomeAssistant, entry: PodConnectConfigEntry) -> bool:
    """Version 2 only marks an added person, so that an older Control leaves the entry alone. Nothing is rewritten:
    the home stays version 1 and loads in an older Control too."""
    return entry.version in (1, 2)


async def async_remove_entry(hass: HomeAssistant, entry: PodConnectConfigEntry) -> None:
    """A person who is removed is also forgotten by the speaker."""
    if is_profile(entry):
        removed(hass, entry)


async def async_setup_entry(hass: HomeAssistant, entry: PodConnectConfigEntry) -> bool:
    """Set up PodConnect from a config entry."""
    if is_profile(entry):
        try:
            return await async_setup_profile(hass, entry)
        except ImplementationUnavailableError as err:
            raise ConfigEntryNotReady("OAuth2 implementation not available yet") from err
    configuration_identity = _configuration_identity(entry)
    try:
        implementation = await async_get_config_entry_implementation(hass, entry)
    except ImplementationUnavailableError as err:
        raise ConfigEntryNotReady("OAuth2 implementation not available yet") from err

    session = OAuth2Session(hass, entry, implementation)
    # The family's speakers do not need Spotify's answer: their rooms, volume, pause and next come up whatever
    # Spotify says, and the poll finds Spotify again by itself. Without Speakers there is nothing to load yet.
    base = entry.options.get(CONF_SPEAKERS_URL)

    def ask_for_login(reason: str, err: Exception | None = None) -> None:
        if not base:
            raise ConfigEntryAuthFailed(reason) from err
        entry.async_start_reauth(hass)

    try:
        async with asyncio.timeout(SpotifyApi.ANSWER_BUDGET_S):
            await session.async_ensure_token_valid()
    except OAuth2TokenRequestReauthError as err:  # a login lasts six months; also an aiohttp.ClientError
        ask_for_login("Spotify asks for a new login", err)
    except (aiohttp.ClientError, TimeoutError) as err:
        if not base:
            raise ConfigEntryNotReady from err

    # Spotify returns granted scopes space-separated in the token.
    if not set(session.token["scope"].split(" ")).issuperset(SPOTIFY_SCOPES):
        ask_for_login("Spotify scopes changed; please re-authenticate")

    # Spotify's Retry-After survives a restart: no call before its deadline (Green
    # 29 Nov: a restart during an 8395 s backoff called again and got 7229 s more).
    api = SpotifyApi(
        hass, session, Store(hass, 1, f"{DOMAIN}.rate_limit.{entry.entry_id}")
    )
    await api.async_restore_rate_limit()
    coordinator = PodConnectCoordinator(hass, entry, api)
    try:
        await coordinator.async_config_entry_first_refresh()
    except ConfigEntryAuthFailed as err:
        ask_for_login("Spotify asks for a new login", err)
    except ConfigEntryNotReady:
        # A Spotify rate limit is not a broken setup either; the poll resumes after Retry-After.
        if not base and api.rate_limit_remaining() <= 0:
            raise
        LOGGER.warning("PodConnect loaded without Spotify's answer; Spotify state follows when it answers")

    speakers = SpeakersClient(async_get_clientsession(hass), base) if base else None
    if configuration_identity != _configuration_identity(entry):
        raise ConfigEntryNotReady("PodConnect configuration changed during setup")
    entry.runtime_data = PodConnectData(
        api=api,
        coordinator=coordinator,
        session=session,
        speakers=speakers,
        configuration_identity=configuration_identity,
    )
    entry.runtime_data.observations = ObservationReader(coordinator, api)
    entry.runtime_data.commands = PlaybackCommands(entry.runtime_data)
    if speakers is not None:
        entry.runtime_data.profiles = Profiles(
            hass, entry, entry.runtime_data, Store(hass, 1, f"{DOMAIN}.profiles.{entry.entry_id}")
        )
        await entry.runtime_data.profiles.load()
    _register_services(hass)
    register_playlist_search(hass, _library_owner, _search_query, _search_limit)
    register_library_shelves(hass, _library_owner)
    register_command_services(hass)
    register_observation_services(hass)
    register_account_diagnostic_service(hass)
    register_target_services(hass)
    register_speaker_rules_services(hass)
    register_profile_service(hass)
    entry.async_on_unload(entry.add_update_listener(_options_updated))
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    entry.runtime_data.active = True
    coordinator.set_native_playback_client(speakers)
    return True


async def async_unload_entry(hass: HomeAssistant, entry: PodConnectConfigEntry) -> bool:
    """Unload a config entry."""
    if is_profile(entry):
        return True  # The home keeps the login; removing the person is async_remove_entry.
    data = entry.runtime_data
    previously_active = data.active
    data.active = False  # Retire new admission before the platform unload can yield.
    data.start = None  # A song that is not sent yet is never sent by an owner that is gone.
    await data.coordinator.async_stop_native_playback()
    unloaded = await hass.config_entries.async_unload_platforms(entry, PLATFORMS)
    if not unloaded:
        data.active = previously_active
        data.coordinator.set_native_playback_client(data.speakers, restore_poll=True)
    elif (profiles := getattr(data, "profiles", None)) is not None:
        profiles.close()
    return unloaded


async def _options_updated(hass: HomeAssistant, entry: PodConnectConfigEntry) -> None:
    """Replace owners for configuration changes, never routine OAuth token renewal."""
    data = getattr(entry, "runtime_data", None)
    if data is None:
        return
    if data.configuration_identity == _configuration_identity(entry):
        if data.active:
            data.coordinator.set_native_playback_client(data.speakers)
            if data.profiles is not None and data.profiles.on:
                data.profiles.publish()  # Perhaps another profile is the home's own now.
        return
    await hass.config_entries.async_reload(entry.entry_id)

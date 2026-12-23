"""Why a start, a room command or a move did not do what was asked: one short fixed code, all the way to the panel.

Home Assistant sends these with the error (websocket ``call_service``; ``HomeAssistantError`` in a bridge):

``translation_domain``  ``podconnect``
``translation_key``     one of ``CODES``. The family's rules keep their own keys (``room_action_not_allowed``,
                        ``other_account_playing``, ``room_unknown``); those always mean that nothing happened.
``translation_placeholders``
    ``outcome``  ``nothing_happened``: the music is as it was, and the person may simply press again.
                 ``unknown``: it may have happened or may still happen. Show »ikke bekræftet« and let the room's own
                 state tell; it is never sent again by itself.
    ``account``  only with ``spotify_login_needed``: whose login it is, as the wall shows the name. Left out when
                 the home has one account.
    ``until``    only with ``spotify_paused``: when Spotify takes calls again (ISO 8601, UTC).

The message text is unchanged, so a panel that does not know the codes keeps working as before.
"""

from __future__ import annotations

from datetime import timedelta

from aiohttp import ClientConnectorError, ClientError, ConnectionTimeoutError
from homeassistant.exceptions import HomeAssistantError, OAuth2TokenRequestReauthError
from homeassistant.util import dt as dt_util

from .api import LoginNeeded, ProfileRefused, SpotifyApiError
from .const import DOMAIN
from .speakers import SpeakersError

CODES = {
    "spotify_paused": "Spotify has asked for a pause in calls, or PodConnect's own budget is spent; see until",
    "spotify_unreachable": "no connection to Spotify, or its login did not answer",
    "spotify_login_needed": "Spotify's login has run out; Home Assistant asks for a new one",
    "spotify_refused": "Spotify answered no",
    "speaker_not_on_spotify": "Spotify does not see the speaker",
    "speaker_unreachable": "PodConnect Speakers, or its player, does not answer",
    "speaker_not_ready": "the room's HomePod could not be made ready",
    "other_room_busy": "the speaker engine is playing in another room",
    "room_not_playing": "nothing plays in the room",
    "not_for_radio": "radio has no such command",
    "superseded": "a newer press replaced this one",
    "profile_plays_elsewhere": "the account plays on somebody's own device; name says whose",
    "profile_unconfirmed": "Spotify did not say whether somebody listens on the account, so nothing was sent",
    "profile_login_failed": "the speaker could not log in as the chosen profile",
    "home_cannot_play": "Spotify does not let the home's own profile play what somebody hears elsewhere",
    "offer_gone": "the music somebody left here is not offered any more: something else plays, or it is too old",
    "no_answer": "sent, but no answer came; the outcome is unknown",
}
NOTHING_HAPPENED, UNKNOWN = "nothing_happened", "unknown"

# Raised before a connection exists: the request never left Home Assistant.
NOT_SENT = (ClientConnectorError, ConnectionTimeoutError)

_SPEAKERS = {
    "other_room_busy": "other_room_busy",
    "room_not_playing": "room_not_playing",
    "unsupported_for_radio": "not_for_radio",
    "speaker_unavailable": "speaker_unreachable",
    "timeout": "speaker_unreachable",
    "transport_error": "speaker_unreachable",
}


def may_have_acted(err: SpeakersError) -> bool:
    """Whether a failed request to Speakers can have had an effect: not when it refused or was never reached."""
    return not err.rejected and not isinstance(err.__cause__, NOT_SENT)


def code_of(cause: BaseException | None, *, unknown: bool = False) -> str:
    """The code for what a call to Spotify or Speakers raised."""
    other = "no_answer" if unknown else "speaker_not_ready"
    if isinstance(cause, SpeakersError):
        if isinstance(cause.__cause__, (ClientError, TimeoutError)):
            return "speaker_unreachable"
        return _SPEAKERS.get(cause.reason, other)
    if isinstance(cause, ProfileRefused):
        return cause.code
    if isinstance(cause, LoginNeeded):
        return "spotify_login_needed"
    if isinstance(cause, SpotifyApiError):
        status = cause.status
        if status == 429:
            return "spotify_paused"
        if status == 404:
            return "speaker_not_on_spotify"
        if status is None:
            return other  # PodConnect itself stopped before sending
        if status >= 500:
            return "no_answer" if unknown else "spotify_unreachable"
        return "spotify_refused"
    if isinstance(cause, OAuth2TokenRequestReauthError):
        return "spotify_login_needed"
    if isinstance(cause, (ClientError, TimeoutError)):
        return "no_answer" if unknown else "spotify_unreachable"
    return other


def explain(error, cause: BaseException | None = None, *, code: str | None = None, unknown: bool = False):
    """Put the code on a HomeAssistantError (never over one it already has) and return it."""
    if error.translation_key is None:
        refused = isinstance(cause, ProfileRefused)
        unknown = unknown and not refused
        placeholders = {"outcome": UNKNOWN if unknown else NOTHING_HAPPENED}
        code = code or code_of(cause, unknown=unknown)
        if code == "spotify_login_needed":
            if whose := cause.name if refused else getattr(cause, "account", ""):
                placeholders["account"] = whose
        elif refused:
            placeholders["name"] = cause.name
        wait = getattr(cause, "retry_after", None)
        if code == "spotify_paused" and wait is not None:
            placeholders["until"] = (dt_util.utcnow() + timedelta(seconds=wait)).isoformat(timespec="seconds")
        error.translation_domain, error.translation_key = DOMAIN, code
        error.translation_placeholders = placeholders
    return error


def unread(message: str, cause: BaseException) -> HomeAssistantError:
    """A list or a search that failed: its own words, and a code only when a login has ended."""
    failed = HomeAssistantError(message)
    return explain(failed, cause) if code_of(cause) == "spotify_login_needed" else failed

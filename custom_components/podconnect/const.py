"""Constants for the PodConnect integration."""

from __future__ import annotations

import logging

DOMAIN = "podconnect"
LOGGER = logging.getLogger(__package__)

SPOTIFY_API = "https://api.spotify.com/v1"

# OAuth scopes: playback state + control + playlists, plus profile insights (top/recent/liked)
# so Assist and Browse can suggest music from the user's own taste.
# (Sent comma-joined in the authorize URL to match Spotify, see config_flow.)
# NOTE: adding scopes requires existing users to re-authorize (reauth / remove + re-add).
SPOTIFY_SCOPES = [
    "user-read-playback-state",
    "user-modify-playback-state",
    "user-read-currently-playing",
    "user-read-private",
    "playlist-read-private",
    "playlist-read-collaborative",
    "user-top-read",
    "user-read-recently-played",
    "user-library-read",
]

# How often to poll Spotify's Web API for playback state + devices.
# Gentle on dev-mode rate limits; HomePod push-state (go-librespot events) lands in a later phase.
POLL_INTERVAL_SECONDS = 10
# While music plays on another Spotify device (a phone), read Spotify more often so
# changes from other apps show quickly. Music on PodConnect's own engine is followed
# by Speakers' playback revisions instead, so it keeps the 10 s poll.
ACTIVE_POLL_INTERVAL_SECONDS = 5
# The device list changes rarely: read it at most once a minute (and after commands);
# in between the playback read's own device row keeps it current.
DEVICES_MAX_AGE_SECONDS = 60
# A room's music changing asks for one account read; changes closer than this are one.
ACCOUNT_READ_GAP_SECONDS = 5
# Fired once per real playback change (state, track, device, volume, shuffle, repeat).
EVENT_PLAYBACK_CHANGED = "podconnect_playback_changed"

CONF_SPEAKERS_URL = "speakers_url"

CONF_ROOM_AREAS = "room_areas"

# In the home's options: which of its Spotify accounts (sha256 of the account id) the family uses as the home's own.
# Without it, it is the home's first account.
CONF_HOME_PROFILE = "home_profile"

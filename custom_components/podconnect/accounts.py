"""Whose Spotify account: the one that plays (`account_id`) and the one whose lists are shown (`library_*`).

With one account both are the entry's own. With profiles they are answered by the home's Profiles (profiles.py). No
other module reads an entry's `unique_id` as »our account«.
"""

from __future__ import annotations


def _profiles(data):
    profiles = getattr(data, "profiles", None)
    return profiles if profiles is not None and profiles.on else None


def account_id(entry) -> str | None:
    """The Spotify user our engine plays as: the only »own account« for rooms, queue, transport and moves."""
    profiles = _profiles(getattr(entry, "runtime_data", None))
    return getattr(entry, "unique_id", None) if profiles is None else profiles.playing_account.entry.unique_id


def of_the_home(entry, digest: str) -> bool:
    """Whether a Spotify user (sha256) is one of the home's people."""
    profiles = _profiles(getattr(entry, "runtime_data", None))
    return profiles is not None and profiles.knows(digest)


def library_api(data):
    """The login the wall's lists and searches are read with: the chosen person's."""
    profiles = _profiles(data)
    return data.api if profiles is None else profiles.account(profiles.chosen).api


def library_scope(entry, data) -> tuple:
    """What a list answer belongs to. An answer read under another scope is never shown."""
    profiles = _profiles(data)
    if profiles is None:
        return data.coordinator.owner_epoch, entry.unique_id
    return profiles.chosen, profiles.account(profiles.chosen).entry.unique_id


def other_account_chosen(data) -> bool:
    """The next start needs another login first."""
    profiles = _profiles(data)
    return profiles is not None and profiles.supported and profiles.playing != profiles.chosen

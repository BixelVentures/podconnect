"""Config flow for PodConnect (Spotify OAuth2 via Application Credentials)."""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from contextlib import suppress
import logging
import re
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import SOURCE_REAUTH, ConfigFlowResult, OptionsFlow
from homeassistant.core import callback
from homeassistant.const import CONF_ACCESS_TOKEN, CONF_NAME, CONF_TOKEN
from homeassistant.data_entry_flow import AbortFlow, FlowResultType, UnknownFlow
from homeassistant.helpers import area_registry as ar, config_entry_oauth2_flow
from homeassistant.helpers.selector import AreaSelector
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .const import (
    CONF_HOME_PROFILE,
    CONF_ROOM_AREAS,
    CONF_SPEAKERS_URL,
    DOMAIN,
    LOGGER,
    SPOTIFY_API,
    SPOTIFY_SCOPES,
)
from .profiles import (
    PICTURE,
    PROFILE_OF,
    home_confirmed,
    home_of,
    home_profile_options,
    homes,
    is_home_profile,
    is_profile,
)
from .speakers import SpeakersClient, SpeakersError, speakers_url
from .targets import configured_alias_targets


# The speaker knows a person by the hash of the user name it logs in with, PodConnect by the hash of the id. Nothing
# promises that Spotify spells both alike, but letter case and escaping cannot change a name of these characters.
_SAME_NAME = re.compile(r"[a-z0-9._-]+")

# A page that fell asleep on the way to Spotify and back missed Home Assistant's call and would show the old step for
# ever. It is called this often, for this long, until it asks how the login went.
CALL_S = 2
STAY_S = 300


def _home_profile_schema(chosen: bool) -> vol.Schema:
    return vol.Schema({vol.Required(CONF_HOME_PROFILE, default=chosen): bool})


def _choose_home_profile(hass, home, user: str | None, wanted: bool) -> None:
    hass.config_entries.async_update_entry(home, options=home_profile_options(home, user, wanted))


class PodConnectFlowHandler(config_entry_oauth2_flow.AbstractOAuth2FlowHandler, domain=DOMAIN):
    """Handle the PodConnect (Spotify) OAuth2 config flow."""

    DOMAIN = DOMAIN
    # The newest version PodConnect loads: an added person. A home is made, and stays, version 1 (__init__).
    VERSION = 2

    _saving: asyncio.Task[ConfigFlowResult] | None = None  # keeps the login; its answer is what the page is told
    _calling: asyncio.Task[None] | None = None

    @staticmethod
    @callback
    def async_get_options_flow(config_entry):
        return (ProfileOptionsFlow if is_profile(config_entry) else PodConnectOptionsFlow)(config_entry)

    @property
    def logger(self) -> logging.Logger:
        """Return the logger."""
        return LOGGER

    @property
    def extra_authorize_data(self) -> dict[str, Any]:
        """Append the Spotify scopes to the authorize URL.

        Spotify (as used by HA core) takes comma-joined scopes here.
        """
        # Always ask who: the browser is often still logged in as the last person who was added.
        return {"scope": ",".join(SPOTIFY_SCOPES), "show_dialog": "true"}

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Say before the login, not after it, when another person can't be added yet."""
        if len(found := homes(self.hass)) == 1 and not home_confirmed(found[0]):
            return self.async_abort(reason="home_not_confirmed")
        return await super().async_step_user(user_input)

    async def async_step_auth(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The trip to Spotify. Whoever says yes there has added the account: it is saved at once, whether the page is
        there, asleep or closed. Home Assistant alone would wait for the page, and lose the login with it."""
        if user_input is not None and self._saving is not None:  # A second trip: the first one's login is kept.
            return self.async_external_step_done(next_step_id="creation")
        result = await super().async_step_auth(user_input)
        if user_input is not None:
            if "code" in user_input:
                self._saving = self.hass.async_create_background_task(self._save(), "podconnect login")
            if self._calling is None:
                self._calling = self.hass.async_create_background_task(self._call_page(), "podconnect login page")
        return result

    async def _save(self) -> ConfigFlowResult:
        """Finish the login without the page; the dialog may be closed before or while this runs."""
        try:
            result = await super().async_step_creation()
            if result["type"] is FlowResultType.CREATE_ENTRY:
                result = await self.hass.config_entries.flow.async_finish_flow(self, result)
        except AbortFlow as err:
            result = self.async_abort(reason=err.reason)
        if result["type"] is FlowResultType.CREATE_ENTRY:
            result = self.async_abort(reason="account_saved")
        elif result["reason"] != "reauth_successful":
            self.logger.warning("login event=not_saved reason=%s", result["reason"])
        await self.async_set_unique_id(None)  # Nothing is on its way any more: the same person can begin again.
        return result

    async def _call_page(self) -> None:
        flows = self.hass.config_entries.flow
        with suppress(UnknownFlow):  # The page has asked, or somebody closed it.
            for _ in range(int(STAY_S // CALL_S)):
                await asyncio.sleep(CALL_S)
                flows.async_get(self.flow_id)
                self.async_notify_flow_changed()
            flows.async_abort(self.flow_id)

    async def async_step_creation(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The page asks how it went."""
        return await (asyncio.shield(self._saving) if user_input is None else self.async_step_auth(user_input))

    async def async_step_authorize_rejected(self, data: dict[str, Any] | None = None) -> ConfigFlowResult:
        """The page asks after a no; or somebody went to Spotify again."""
        return await (super().async_step_authorize_rejected() if data is None else self.async_step_auth(data))

    async def async_oauth_create_entry(self, data: dict[str, Any]) -> ConfigFlowResult:
        """Create or update the entry, keyed on the Spotify account. An added person begins as a guest: which account
        is the home's own is chosen afterwards, never on the way in."""
        token = data[CONF_TOKEN][CONF_ACCESS_TOKEN]
        web = async_get_clientsession(self.hass)
        try:
            async with web.get(
                f"{SPOTIFY_API}/me", headers={"Authorization": f"Bearer {token}"}
            ) as resp:
                if resp.status == 403:
                    return self.async_abort(reason="user_not_registered")
                if resp.status != 200:
                    return self.async_abort(reason="connection_error")
                me = await resp.json()
        except Exception:  # noqa: BLE001
            self.logger.exception("Error connecting to Spotify")
            return self.async_abort(reason="connection_error")

        name = me.get("display_name") or me["id"]
        await self.async_set_unique_id(me["id"])

        if self.source == SOURCE_REAUTH:
            self._abort_if_unique_id_mismatch(reason="reauth_account_mismatch")
            entry = self._get_reauth_entry()
            if is_profile(entry):  # It keeps its home, name and picture.
                data = {**entry.data, **data}
            return self.async_update_reload_and_abort(entry, title=name, data=data)

        self._abort_if_unique_id_configured()
        data = {**data, CONF_NAME: name}
        found = homes(self.hass)
        if len(found) != 1:
            self.VERSION = 1
            return self.async_create_entry(title=name, data=data)
        if not home_confirmed(found[0]):
            return self.async_abort(reason="home_not_confirmed")
        if not _SAME_NAME.fullmatch(me["id"]):
            return self.async_abort(reason="user_name_unsupported")
        # Somebody else in the home that already has the speakers.
        images = me.get("images")
        picture = next((i["url"] for i in images if isinstance(i, dict) and isinstance(i.get("url"), str)), None) if (
            isinstance(images, list)
        ) else None
        return self.async_create_entry(title=name, data={**data, PROFILE_OF: found[0].entry_id, PICTURE: picture})

    async def async_step_reauth(self, entry_data: Mapping[str, Any]) -> ConfigFlowResult:
        """Start reauth."""
        return await self.async_step_reauth_confirm()

    async def async_step_reauth_confirm(
        self, user_input: dict[str, Any] | None = None
    ) -> ConfigFlowResult:
        """Confirm reauth, then re-run OAuth with the stored implementation."""
        if user_input is None:
            return self.async_show_form(step_id="reauth_confirm")
        return await self.async_step_pick_implementation(
            user_input={"implementation": self._get_reauth_entry().data["auth_implementation"]}
        )


class ProfileOptionsFlow(OptionsFlow):
    """An added person has no speakers of their own: only whether theirs is the home's own Spotify."""

    def __init__(self, entry) -> None:
        self._entry = entry

    async def async_step_init(self, user_input=None):
        return await self.async_step_home_profile(user_input)

    async def async_step_home_profile(self, user_input=None):
        home = home_of(self.hass, self._entry)
        if home is None:
            return self.async_abort(reason="configuration_changed")
        if user_input is not None:
            _choose_home_profile(self.hass, home, self._entry.unique_id, user_input[CONF_HOME_PROFILE])
            return self.async_create_entry(title="", data=dict(self._entry.options))
        return self.async_show_form(
            step_id="home_profile",
            data_schema=_home_profile_schema(is_home_profile(home, self._entry.unique_id)),
            description_placeholders={"name": self._entry.title},
        )


class PodConnectOptionsFlow(OptionsFlow):
    """Account connection and explicit room language metadata for existing targets."""

    def __init__(self, entry) -> None:
        self._entry = entry
        self._original_options = dict(entry.options)
        self._options = dict(entry.options)
        self._targets = []
        self._index = 0

    async def _targets_now(self):
        value = self._options.get(CONF_SPEAKERS_URL)
        if not value:
            return []
        client = SpeakersClient(async_get_clientsession(self.hass), value)
        return [t for t in await configured_alias_targets(client) if t["homepod_id"]]

    def _unchanged(self):
        return dict(self._entry.options) == self._original_options

    def _shares_the_home(self):
        """Only a home with more than one Spotify account has something to choose."""
        profiles = getattr(getattr(self._entry, "runtime_data", None), "profiles", None)
        return profiles is not None and profiles.on

    async def async_step_init(self, user_input=None):
        errors = {}
        if user_input is not None:
            value = user_input.get(CONF_SPEAKERS_URL, "").strip()
            try:
                value = speakers_url(value) if value else ""
            except ValueError:
                errors[CONF_SPEAKERS_URL] = "invalid_url"
            else:
                if not self._unchanged():
                    return self.async_abort(reason="configuration_changed")
                if CONF_HOME_PROFILE in user_input:
                    self._options = home_profile_options(
                        self._entry, self._entry.unique_id, user_input[CONF_HOME_PROFILE]
                    )
                self._options.pop(CONF_SPEAKERS_URL, None)
                if value:
                    self._options[CONF_SPEAKERS_URL] = value
                try:
                    self._targets = await self._targets_now()
                except SpeakersError:
                    # Keep the existing connection-only save available while offline.
                    self._targets = []
                if not self._unchanged():
                    return self.async_abort(reason="configuration_changed")
                if not self._targets:
                    return self.async_create_entry(title="", data=self._options)
                return await self.async_step_room()
        return self.async_show_form(
            step_id="init",
            data_schema=vol.Schema(
                {
                    vol.Optional(
                        CONF_SPEAKERS_URL, default=self._options.get(CONF_SPEAKERS_URL, "")
                    ): str,
                    **(
                        _home_profile_schema(is_home_profile(self._entry, self._entry.unique_id)).schema
                        if self._shares_the_home()
                        else {}
                    ),
                }
            ),
            errors=errors,
        )

    async def async_step_room(self, user_input=None):
        target = self._targets[self._index]
        errors = {}
        if user_input is not None:
            if not self._unchanged():
                return self.async_abort(reason="configuration_changed")
            try:
                fresh = await self._targets_now()
            except SpeakersError:
                errors["base"] = "speakers_unavailable"
            else:
                if not self._unchanged():
                    return self.async_abort(reason="configuration_changed")
                matches = [
                    t
                    for t in fresh
                    if t["target_id"] == target["target_id"]
                    and t["homepod_id"] == target["homepod_id"]
                ]
                if len(matches) != 1:
                    return self.async_abort(reason="speaker_changed")
                area_id = user_input.get("area_id")
                if area_id and (
                    not isinstance(area_id, str)
                    or ar.async_get(self.hass).async_get_area(area_id) is None
                ):
                    errors["area_id"] = "area_unavailable"
                else:
                    existing = self._options.get(CONF_ROOM_AREAS, {})
                    associations = dict(existing) if isinstance(existing, dict) else {}
                    associations.pop(target["target_id"], None)
                    if area_id:
                        associations[target["target_id"]] = {
                            "homepod_id": target["homepod_id"],
                            "area_id": area_id,
                        }
                    self._options.pop(CONF_ROOM_AREAS, None)
                    if associations:
                        self._options[CONF_ROOM_AREAS] = associations
                    self._index += 1
                    if self._index == len(self._targets):
                        identities = {(t["target_id"], t["homepod_id"]) for t in fresh}
                        if any(
                            (t["target_id"], t["homepod_id"]) not in identities
                            for t in self._targets
                        ):
                            return self.async_abort(reason="speaker_changed")
                        # Areas chosen on an earlier form can also be deleted meanwhile.
                        if any(
                            ar.async_get(self.hass).async_get_area(a["area_id"]) is None
                            for key, a in associations.items()
                            if key in {t["target_id"] for t in self._targets}
                            and isinstance(a, dict)
                            and "area_id" in a
                        ):
                            return self.async_abort(reason="configuration_changed")
                        return self.async_create_entry(title="", data=self._options)
                    return await self.async_step_room()
        saved = self._options.get(CONF_ROOM_AREAS, {})
        saved = saved.get(target["target_id"]) if isinstance(saved, dict) else None
        suggested = {}
        if (
            isinstance(saved, dict)
            and saved.get("homepod_id") == target["homepod_id"]
            and isinstance(saved.get("area_id"), str)
            and ar.async_get(self.hass).async_get_area(saved["area_id"]) is not None
        ):
            suggested = {"suggested_value": saved["area_id"]}
        return self.async_show_form(
            step_id="room",
            data_schema=vol.Schema(
                {vol.Optional("area_id", description=suggested): AreaSelector()}
            ),
            description_placeholders={"speaker": target["name"]},
            errors=errors,
        )

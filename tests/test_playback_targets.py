"""Execute actual service/client bodies with inert HA/HTTP boundaries, no provider.

Like the existing control tests these load shipped AST bodies, not a HA runtime.
Registration/schema data, async client arguments and entry lifetime are observed;
actual HA core integration and physical playback require their separate gates.
"""

import ast
import asyncio
import copy
import json
import re
import secrets
import sys
import unittest
from pathlib import Path
from types import ModuleType, SimpleNamespace
from unittest.mock import ANY, AsyncMock, Mock
from urllib.parse import urlsplit, urlunsplit

ROOT = Path(__file__).parents[1] / "custom_components/podconnect"
PKG = "inert_playback_targets"
package = ModuleType(PKG)
package.__path__ = [str(ROOT)]
sys.modules[PKG] = package


class HAError(Exception):
    pass


class SpotifyError(Exception):
    pass


class ClientError(Exception):
    pass


def load_body(file, namespace=None, names=None):
    tree = ast.parse((ROOT / file).read_text())
    body = [n for n in tree.body if not isinstance(n, (ast.Import, ast.ImportFrom))]
    if names is not None:
        body = [n for n in body if getattr(n, "name", None) in names]
    future = ast.ImportFrom(module="__future__", names=[ast.alias(name="annotations")], level=0)
    ns = dict(
        __name__=PKG + "." + Path(file).stem,
        __package__=PKG,
        asyncio=asyncio,
        copy=copy,
        secrets=secrets,
        json=json,
        re=re,
        urlsplit=urlsplit,
        urlunsplit=urlunsplit,
        ClientError=ClientError,
        ClientTimeout=lambda **kw: kw,
    )
    ns.update(namespace or {})
    exec(
        compile(
            ast.fix_missing_locations(ast.Module(body=[future, *body], type_ignores=[])),
            str(ROOT / file),
            "exec",
        ),
        ns,
    )
    module = ModuleType(ns["__name__"])
    module.__dict__.update(ns)
    sys.modules[module.__name__] = module
    return ns


# Preserve shipped exception identity and entry-currentness during local imports.
C = load_body("commands.py", names={"CommandRejected"})
load_body(
    "observations.py",
    dict(DOMAIN="podconnect", HomeAssistantError=HAError),
    names={"current"},
)
S = load_body("speakers.py")
V = SimpleNamespace(
    Required=lambda key: key,
    Optional=lambda key: key,
    In=lambda vals: vals,
    All=lambda *args: args,
    Length=lambda **kw: kw,
    Schema=lambda schema: schema,
)
# Registry boundaries for extracted service bodies; the HA cohort uses real registries.
ER = SimpleNamespace(
    async_get=lambda hass: hass.entity_registry,
    async_entries_for_config_entry=lambda registry, ident: [
        row for row in registry.values() if row.config_entry_id == ident
    ],
    async_get_full_entity_name=lambda hass, entity: entity.full_name,
    async_get_entity_aliases=lambda hass, entity: list(entity.aliases),
)
DR = SimpleNamespace(async_get=lambda hass: SimpleNamespace(async_get=hass.device_registry.get))
AR = SimpleNamespace(async_get=lambda hass: SimpleNamespace(async_get_area=hass.area_registry.get))

T = load_body(
    "targets.py",
    dict(
        vol=V,
        SupportsResponse=SimpleNamespace(ONLY="only"),
        HomeAssistantError=HAError,
        SpotifyApiError=SpotifyError,
        SpeakersError=S["SpeakersError"],
        explain=lambda error, cause=None, **code: error,  # tests/ha_framework/test_reasons.py
        may_have_acted=lambda err: not err.rejected,
        room_account=lambda row, account: "unknown",
        account_id=lambda entry: entry.unique_id,  # tests/ha_framework/test_profiles.py
        DOMAIN="podconnect", CONF_ROOM_AREAS="room_areas",
        er=ER, dr=DR, ar=AR,
    ),
)


def device(id="device-B", name="Room B", restricted=False):
    return dict(id=id, name=name, is_restricted=restricted)


def catalog():
    return {
        "binding": dict(ready=True, incarnation="inc-A", registry="registry-A", room_id="A"),
        "aliases": [dict(id=1, room_id="A", name="Same"), dict(id=2, room_id="B", name="Same")],
    }


class Response:
    def __init__(self, value=None, status=200, raw=None):
        self.status = status
        self.raw = raw if raw is not None else json.dumps(value).encode()
        self.content = self

    async def __aenter__(self):
        return self

    async def __aexit__(self, *args):
        return False

    async def iter_chunked(self, size):
        for i in range(0, len(self.raw), size):
            yield self.raw[i : i + size]


class Web:
    def __init__(self, replies):
        self.replies = list(replies)
        self.calls = []

    def request(self, *args, **kwargs):
        self.calls.append((args, kwargs))
        return self.replies.pop(0)


def services(api=None, speakers=None):
    api = api or SimpleNamespace(
        devices=AsyncMock(return_value=[device()]),
        playback_state=AsyncMock(return_value={"is_playing": False}),
        transfer=AsyncMock(),
        async_restore_rate_limit=AsyncMock(),
    )
    data = SimpleNamespace(api=api, speakers=speakers, active=True)
    entries = [
        SimpleNamespace(
            entry_id="account-A",
            domain="podconnect",
            unique_id="spotify-account-A",
            title="Account A",
            runtime_data=data,
            options={},
        )
    ]
    api._session, api._web = object(), object()
    api.rate_limit_remaining = lambda: 0  # Spotify takes calls
    data.session, data.observations = object(), object()
    data.commands = SimpleNamespace(room_transport=SimpleNamespace(observe=AsyncMock()))
    data.coordinator = SimpleNamespace(
        api=api, config_entry=entries[0], owner_epoch="epoch-A", poll_sequence=1
    )
    registered = type("RegisteredServices", (dict,), {})()
    registry = SimpleNamespace(
        has_service=lambda domain, name: name in registered,
        async_register=lambda domain, name, handler, **kw: registered.__setitem__(
            name, (handler, kw)
        ),
    )
    hass = SimpleNamespace(
        services=registry,
        config_entries=SimpleNamespace(
            async_entries=lambda domain: entries,
            async_get_entry=lambda key: next(
                (entry for entry in entries if entry.entry_id == key), None
            ),
        ),
        entity_registry={},
        device_registry={},
        area_registry={},
    )
    data.coordinator.hass = hass
    T["register_target_services"](hass)
    registered.fixture_data = data
    return hass, data, entries, registered


def selection_context(data):
    """Inert existing Speakers owners; actual target admission remains shipped code."""
    if data.speakers is None:
        data.speakers = SimpleNamespace(
            aliases=AsyncMock(
                return_value={
                    **catalog(),
                    "aliases": [dict(id=1, room_id="A", name="Native room")],
                }
            ),
            rooms=AsyncMock(return_value=[dict(id="A", homepod_id="native-A")]),
            ensure_no_owned_session=AsyncMock(),
        )
    data.speakers.start_identity = AsyncMock(return_value="native-player")
    if isinstance(data.speakers, S["SpeakersClient"]):
        data.speakers.rooms = AsyncMock(
            return_value=[
                dict(id="A", homepod_id="native-A"),
                dict(id="B", homepod_id="native-B"),
            ]
        )


async def invoke(reg, name, **kw):
    if name == "move_playback":
        selection_context(reg.fixture_data)
    return await reg[name][0](SimpleNamespace(data={"config_entry_id": "account-A", **kw}))


class TargetTests(unittest.IsolatedAsyncioTestCase):
    def registry_context(self, hass):
        entity = SimpleNamespace(
            domain="media_player",
            platform="podconnect",
            config_entry_id="account-A",
            unique_id="account-A_device-B",
            entity_id="media_player.room_b",
            device_id="ha-B",
            disabled_by=None,
            area_id=None,
            full_name="Speaker B",
            aliases=["Bedside speaker"],
        )
        dev = SimpleNamespace(
            config_entry_id="account-A",
            disabled_by=None,
            identifiers={("podconnect", "device-B")},
            area_id="bedroom",
        )
        area = SimpleNamespace(id="bedroom", name="Child's bedroom", aliases={"Child's room"})
        hass.entity_registry[entity.entity_id] = entity
        hass.device_registry["ha-B"] = dev
        hass.area_registry[area.id] = area
        return entity, dev, area

    async def test_legacy_catalog_shape_is_unchanged_when_context_exists(self):
        hass, _, _, reg = services()
        self.registry_context(hass)
        legacy = await invoke(reg, "get_targets")
        contextual = await invoke(reg, "get_targets_with_context")
        self.assertIn("ha_context", contextual["targets"][0])
        stripped = {**contextual, "targets": [
            {key: value for key, value in row.items() if key != "ha_context"}
            for row in contextual["targets"]
        ]}
        self.assertEqual(legacy, stripped)
        self.assertEqual(set(legacy["targets"][0]), {"kind", "target_id", "name", "restricted"})
        self.assertEqual(reg["get_targets"][1]["schema"], reg["get_targets_with_context"][1]["schema"])
        self.assertEqual(reg["get_targets"][1]["supports_response"], "only")
        self.assertEqual(reg["get_targets_with_context"][1]["supports_response"], "only")

    async def test_room_profile_keeps_legacy_profiles_exact_and_fences_native_identity(self):
        speakers = SimpleNamespace(
            aliases=AsyncMock(return_value=catalog()),
            rooms=AsyncMock(
                return_value=[
                    {"id": "A", "homepod_id": "native-A"},
                    {"id": "B", "homepod_id": "native-B"},
                ]
            ),
            outputs=AsyncMock(return_value={"owntone_up": True, "devices": []}),
        )
        hass, _, entries, reg = services(speakers=speakers)
        entry = entries[0]
        area = SimpleNamespace(id="freja", name="Freja's Room", aliases={"Frejas værelse"})
        hass.area_registry[area.id] = area
        before = {n: await invoke(reg, n) for n in ("get_targets", "get_targets_with_context")}
        entry.options = {"room_areas": {"B": {"homepod_id": "native-B", "area_id": area.id}}}
        for n, expected in before.items():
            self.assertEqual(await invoke(reg, n), expected)
        profile = await invoke(reg, "get_targets_with_room_context")
        row = next(t for t in profile["targets"] if t["target_id"] == "B")
        self.assertEqual(
            row["ha_area"], {"id": area.id, "name": area.name, "aliases": ["Frejas værelse"]}
        )
        self.assertEqual(
            reg["get_targets_with_room_context"][1], reg["get_targets_with_context"][1]
        )
        entries.append(
            SimpleNamespace(
                entry_id="account-B", title="Other", runtime_data=entry.runtime_data, options={}
            )
        )
        other = await invoke(reg, "get_targets_with_room_context", config_entry_id="account-B")
        self.assertFalse(any("ha_area" in t for t in other["targets"]))
        speakers.rooms.return_value[1]["homepod_id"] = "replacement-B"
        self.assertFalse(
            any(
                "ha_area" in t
                for t in (await invoke(reg, "get_targets_with_room_context"))["targets"]
            )
        )
        speakers.rooms.return_value[1]["homepod_id"] = "native-B"
        del hass.area_registry[area.id]
        self.assertFalse(
            any(
                "ha_area" in t
                for t in (await invoke(reg, "get_targets_with_room_context"))["targets"]
            )
        )
        speakers.aliases.side_effect = S["SpeakersError"]("offline")
        self.assertFalse(
            any(
                t["kind"] == "configured_alias"
                for t in (await invoke(reg, "get_targets_with_room_context"))["targets"]
            )
        )


    async def test_fresh_provider_target_has_exact_current_ha_metadata_without_move(self):
        hass, data, _, reg = services()
        entity, dev, _ = self.registry_context(hass)
        result = await invoke(reg, "get_targets_with_context")
        row = result["targets"][0]
        self.assertEqual(row["target_id"], "device-B")
        self.assertEqual(
            row["ha_context"],
            {
                "entity_id": entity.entity_id,
                "name": "Speaker B",
                "aliases": ["Bedside speaker"],
                "area": {"id": "bedroom", "name": "Child's bedroom", "aliases": ["Child's room"]},
            },
        )
        entity.area_id = "override"
        hass.area_registry["override"] = SimpleNamespace(id="override", name="Study", aliases=set())
        self.assertEqual(
            (await invoke(reg, "get_targets_with_context"))["targets"][0]["ha_context"]["area"]["id"], "override"
        )
        del hass.area_registry["override"]
        self.assertIsNone((await invoke(reg, "get_targets_with_context"))["targets"][0]["ha_context"]["area"])
        self.assertEqual(dev.area_id, "bedroom")
        data.api.transfer.assert_not_awaited()
        data.api.playback_state.assert_not_awaited()

    async def test_registry_identity_disabled_and_ambiguity_never_invent_context(self):
        for invalid in (
            "entity-disabled",
            "device-disabled",
            "wrong-entry",
            "wrong-device-entry",
            "wrong-identifier",
            "missing-device",
            "ambiguous",
            "wrong-unique-id",
        ):
            with self.subTest(invalid=invalid):
                hass, _, _, reg = services()
                entity, dev, _ = self.registry_context(hass)
                if invalid == "entity-disabled":
                    entity.disabled_by = "user"
                elif invalid == "device-disabled":
                    dev.disabled_by = "user"
                elif invalid == "wrong-entry":
                    entity.config_entry_id = "account-B"
                elif invalid == "wrong-device-entry":
                    dev.config_entry_id = "account-B"
                elif invalid == "wrong-identifier":
                    dev.identifiers = {("podconnect", "other")}
                elif invalid == "missing-device":
                    hass.device_registry.clear()
                elif invalid == "ambiguous":
                    hass.entity_registry["duplicate"] = entity
                else:
                    entity.unique_id = "account-B_device-B"
                row = (await invoke(reg, "get_targets_with_context"))["targets"][0]
                self.assertNotIn("ha_context", row)
                self.assertEqual(row["target_id"], "device-B")

    async def test_no_offline_registry_target_and_metadata_reads_after_backend_awaits(self):
        hass, data, _, reg = services()
        _, _, area = self.registry_context(hass)
        data.api.devices.return_value = []
        self.assertEqual((await invoke(reg, "get_targets_with_context"))["targets"], [])

        async def devices():
            area.name = "Current room"
            return [device()]

        data.api.devices.side_effect = devices
        self.assertEqual(
            (await invoke(reg, "get_targets_with_context"))["targets"][0]["ha_context"]["area"]["name"],
            "Current room",
        )
        data.api.transfer.assert_not_awaited()

    async def test_oversize_metadata_is_omitted_not_a_new_route_or_catalog_error(self):
        for invalid in ("name", "entity-aliases", "area-aliases"):
            hass, _, _, reg = services()
            entity, _, area = self.registry_context(hass)
            if invalid == "name":
                entity.full_name = "x" * 1025
            elif invalid == "entity-aliases":
                entity.aliases = ["same"] * 17
            else:
                area.aliases = {str(n) for n in range(17)}
            row = (await invoke(reg, "get_targets_with_context"))["targets"][0]
            self.assertNotIn("ha_context", row)
            self.assertEqual(set(row), {"kind", "target_id", "name", "restricted"})

    async def test_explicit_entry_and_response_schemas_no_first_account_fallback(self):
        _, data, entries, reg = services()
        other = SimpleNamespace(api=SimpleNamespace(transfer=AsyncMock()), active=True)
        entries.append(SimpleNamespace(entry_id="account-B", runtime_data=other))
        self.assertEqual(set(reg), {"get_targets", "get_targets_with_context", "get_targets_with_room_context", "move_playback"})
        self.assertEqual(reg["get_targets"][1]["supports_response"], "only")
        self.assertIn("config_entry_id", reg["move_playback"][1]["schema"])
        with self.assertRaises(HAError):
            await invoke(
                reg,
                "move_playback",
                config_entry_id="absent",
                kind="spotify_device",
                target_id="device-B",
            )
        data.api.devices.assert_not_awaited()
        other.api.transfer.assert_not_awaited()

    async def test_stable_spotify_id_and_known_paused_state(self):
        _, data, _, reg = services()
        reply = await invoke(reg, "move_playback", kind="spotify_device", target_id="device-B")
        data.api.transfer.assert_awaited_once_with(
            "device-B", play=False, execution_guard=ANY, async_execution_guard=ANY
        )
        self.assertTrue(
            callable(data.api.transfer.await_args.kwargs["execution_guard"])
        )
        self.assertTrue(
            callable(data.api.transfer.await_args.kwargs["async_execution_guard"])
        )
        self.assertTrue(reply["provider_request_accepted"])
        self.assertNotIn("playing", reply)

    async def test_restricted_disappeared_duplicate_and_unknown_playback_refuse(self):
        for rows, pb in (
            ([device(restricted=True)], {"is_playing": True}),
            ([], {"is_playing": True}),
            ([device(), device()], {"is_playing": False}),
            ([device()], None),
            ([device()], {"is_playing": 1}),
        ):
            with self.subTest(rows=rows, pb=pb):
                _, data, _, reg = services()
                data.api.devices.return_value = rows
                data.api.playback_state.return_value = pb
                with self.assertRaises(HAError):
                    await invoke(reg, "move_playback", kind="spotify_device", target_id="device-B")
                data.api.transfer.assert_not_awaited()

    async def test_fresh_name_lookup_refuses_duplicates_and_accepts_unique_changed_id(self):
        api = SimpleNamespace(
            devices=AsyncMock(return_value=[device("new-ID", "Same")]),
            playback_state=AsyncMock(return_value={"is_playing": True}),
        )
        self.assertEqual(await T["spotify_transfer_target"](api, name="Same"), ("new-ID", True))
        api.devices.return_value = [device("one", "Same"), device("two", "Same")]
        with self.assertRaises(HAError):
            await T["spotify_transfer_target"](api, name="Same")

    async def test_entity_select_source_uses_actual_fresh_helper_and_send(self):
        tree = ast.parse((ROOT / "media_player.py").read_text())
        method = next(
            n
            for n in ast.walk(tree)
            if isinstance(n, ast.AsyncFunctionDef) and n.name == "async_select_source"
        )
        ns = dict(
            select_playback_source=T["select_playback_source"],
            SpotifyApiError=SpotifyError,
            ClientError=ClientError,
            HomeAssistantError=HAError,
        )
        exec(
            compile(ast.Module(body=[method], type_ignores=[]), "actual select_source", "exec"), ns
        )
        _, data, _, _ = services()

        async def send(coro):
            await coro

        entry = SimpleNamespace(
            entry_id="account-A",
            domain="podconnect",
            unique_id="spotify-account-A",
            runtime_data=data,
        )
        hass = SimpleNamespace(config_entries=SimpleNamespace(async_get_entry=lambda key: entry))
        coordinator = SimpleNamespace(
            api=data.api,
            config_entry=entry,
            hass=hass,
            owner_epoch="epoch-A",
            poll_sequence=1,
        )
        data.coordinator = coordinator
        selection_context(data)
        obj = SimpleNamespace(
            coordinator=coordinator,
            _send=send,
            _device_id="entity-device",
            _entry_id="account-A",
        )
        await ns["async_select_source"](obj, "Room B")
        data.api.transfer.assert_awaited_once_with(
            "device-B", play=False, execution_guard=ANY, async_execution_guard=ANY
        )
        self.assertTrue(
            callable(data.api.transfer.await_args.kwargs["execution_guard"])
        )
        self.assertTrue(
            callable(data.api.transfer.await_args.kwargs["async_execution_guard"])
        )
        data.api.devices.return_value = [device("1"), device("2")]
        with self.assertRaises(HAError):
            await ns["async_select_source"](obj, "Room B")
        self.assertEqual(data.api.transfer.await_count, 1)

    async def test_unload_or_replaced_entry_during_lookup_cannot_admit(self):
        for replace in (False, True):
            _, data, entries, reg = services()

            async def playback():
                if replace:
                    entries[0].runtime_data = SimpleNamespace(active=True)
                else:
                    data.active = False
                return {"is_playing": True}

            data.api.playback_state.side_effect = playback
            with self.assertRaises(HAError):
                await invoke(reg, "move_playback", kind="spotify_device", target_id="device-B")
            data.api.transfer.assert_not_awaited()

    async def test_account_discovery_never_queries_or_chooses_a_backend(self):
        _, data, entries, reg = services()
        entries.extend(
            [
                SimpleNamespace(
                    entry_id="account-B", title="Same", runtime_data=SimpleNamespace(active=True)
                ),
                SimpleNamespace(
                    entry_id="unloaded", title="Gone", runtime_data=SimpleNamespace(active=False)
                ),
            ]
        )
        entries[0].title = "Same"
        result = await reg["get_targets"][0](SimpleNamespace(data={}))
        self.assertEqual(
            result,
            {
                "accounts": [
                    {"config_entry_id": "account-A", "title": "Same"},
                    {"config_entry_id": "account-B", "title": "Same"},
                ]
            },
        )
        data.api.devices.assert_not_awaited()
        data.api.playback_state.assert_not_awaited()
        data.api.transfer.assert_not_awaited()
        entries.append(entries[0])
        with self.assertRaises(HAError):
            await reg["get_targets"][0](SimpleNamespace(data={}))

    async def test_entity_held_lookup_retirement_and_replacement_veto_actual_transfer(self):
        tree = ast.parse((ROOT / "media_player.py").read_text())
        method = next(
            n
            for n in ast.walk(tree)
            if isinstance(n, ast.AsyncFunctionDef) and n.name == "async_select_source"
        )
        ns = dict(
            select_playback_source=T["select_playback_source"],
            SpotifyApiError=SpotifyError,
            ClientError=ClientError,
            HomeAssistantError=HAError,
        )
        exec(
            compile(ast.Module(body=[method], type_ignores=[]), "actual select_source", "exec"), ns
        )
        for phase in ("devices", "playback_state"):
            for retirement in ("unload", "runtime", "entry"):
                with self.subTest(phase=phase, retirement=retirement):
                    _, data, _, _ = services()
                    entry = SimpleNamespace(
                        entry_id="account-A",
                        domain="podconnect",
                        unique_id="spotify-account-A",
                        runtime_data=data,
                    )
                    current_entry = [entry]
                    hass = SimpleNamespace(
                        config_entries=SimpleNamespace(async_get_entry=lambda key: current_entry[0])
                    )
                    coordinator = SimpleNamespace(
                        api=data.api,
                        config_entry=entry,
                        hass=hass,
                        owner_epoch="epoch-A",
                        poll_sequence=1,
                    )
                    data.coordinator = coordinator
                    entered, release = asyncio.Event(), asyncio.Event()

                    async def held():
                        entered.set()
                        await release.wait()
                        return [device()] if phase == "devices" else {"is_playing": False}

                    getattr(data.api, phase).side_effect = held

                    async def send(coro):
                        await coro

                    selection_context(data)
                    obj = SimpleNamespace(
                        coordinator=coordinator,
                        _send=send,
                        _device_id="entity-device",
                        _entry_id="account-A",
                    )
                    task = asyncio.create_task(ns["async_select_source"](obj, "Room B"))
                    try:
                        await asyncio.wait_for(entered.wait(), 1)
                        if retirement == "unload":
                            data.active = False
                        elif retirement == "runtime":
                            entry.runtime_data = SimpleNamespace(
                                active=True, coordinator=coordinator
                            )
                        else:
                            current_entry[0] = SimpleNamespace(
                                entry_id="account-A",
                                domain="podconnect",
                                unique_id="spotify-account-A",
                                runtime_data=data,
                            )
                        release.set()
                        with self.assertRaises(HAError):
                            await asyncio.wait_for(task, 1)
                        data.api.transfer.assert_not_awaited()
                    finally:
                        release.set()
                        if not task.done():
                            task.cancel()
                        await asyncio.gather(task, return_exceptions=True)

    async def test_local_stable_room_same_name_no_oauth_and_exact_claim(self):
        c = catalog()
        reply = {
            "accepted_local": True,
            "idle_only": True,
            "binding": {**c["binding"], "room_id": "B"},
        }
        web = Web([Response(c), Response(reply)])
        _, data, _, reg = services(speakers=S["SpeakersClient"](web, "http://local:8099"))
        result = await invoke(reg, "move_playback", kind="configured_alias", target_id="B")
        self.assertTrue(result["accepted_local"])
        data.api.transfer.assert_not_awaited()
        self.assertEqual(web.calls[1][0], ("POST", "http://local:8099/api/room-switch"))
        self.assertEqual(
            web.calls[1][1]["json"],
            {
                "room_id": "B",
                "expected_incarnation": "inc-A",
                "expected_registry": "registry-A",
                "idle_only": True,
            },
        )
        for _, kw in web.calls:
            self.assertEqual(kw["headers"], {"Accept": "application/json"})
            self.assertFalse(kw["allow_redirects"])
            self.assertEqual(kw["timeout"], {"total": 4})

    async def test_local_malformed_duplicate_missing_target_zero_post(self):
        for change in ("duplicate", "missing", "retired", "malformed"):
            c = catalog()
            if change == "duplicate":
                c["aliases"].append(c["aliases"][1])
            if change == "missing":
                c["aliases"].pop()
            if change == "retired":
                c["binding"]["ready"] = False
            if change == "malformed":
                c["aliases"][1]["id"] = True
            web = Web([Response(c)])
            _, _, _, reg = services(speakers=S["SpeakersClient"](web, "http://local"))
            with self.assertRaises(HAError):
                await invoke(reg, "move_playback", kind="configured_alias", target_id="B")
            self.assertEqual(len(web.calls), 1)

    async def test_local_stale_rejection_or_unknown_commit_never_retries(self):
        for response in (
            Response(status=409),
            Response({"accepted_local": False, "binding": catalog()["binding"]}),
            Response(raw=b"not-json"),
        ):
            web = Web([Response(catalog()), response])
            _, _, _, reg = services(speakers=S["SpeakersClient"](web, "http://local"))
            with self.assertRaises(HAError):
                await invoke(reg, "move_playback", kind="configured_alias", target_id="B")
            self.assertEqual(len(web.calls), 2)

    async def test_read_only_observed_kind_zero_dispatch(self):
        web = Web([])
        _, data, _, reg = services(speakers=S["SpeakersClient"](web, "http://local"))
        with self.assertRaises(HAError):
            await invoke(reg, "move_playback", kind="observed_output", target_id="42")
        self.assertEqual(web.calls, [])
        data.api.devices.assert_not_awaited()

    async def test_cloud_failure_keeps_local_observation_and_configured_not_physical(self):
        web = Web(
            [
                Response(catalog()),
                Response(
                    {"rooms": [{"id": "A", "homepod_id": "42"}, {"id": "B", "homepod_id": "43"}]}
                ),
                Response(
                    {
                        "owntone_up": True,
                        "devices": [
                            {"id": "43", "name": "Same", "selected": False, "needs_auth": True}
                        ],
                    }
                ),
            ]
        )
        _, data, _, reg = services(speakers=S["SpeakersClient"](web, "http://local"))
        data.api.devices.side_effect = ClientError()
        result = await invoke(reg, "get_targets")
        self.assertEqual(result["errors"], {"spotify_device": "unavailable"})
        self.assertEqual(
            [r["kind"] for r in result["targets"]],
            ["configured_alias", "configured_alias", "observed_output"],
        )
        self.assertEqual(result["targets"][1]["homepod_id"], "43")
        self.assertNotIn("playing", result["targets"][1])
        self.assertTrue(result["targets"][2]["read_only"])

    async def test_local_failure_keeps_cloud_and_missing_option_spotify_only(self):
        for local in (
            None,
            S["SpeakersClient"](Web([Response(status=503), Response(status=503)]), "http://local"),
        ):
            _, _, _, reg = services(speakers=local)
            result = await invoke(reg, "get_targets")
            self.assertEqual(result["targets"][0]["kind"], "spotify_device")
            self.assertIn("configured_alias", result["errors"])

    async def test_local_redirect_oversize_duplicate_json_and_cancellation(self):
        for response in (
            Response(status=302),
            Response(raw=b"x" * 65537),
            Response(raw=b'{"binding":{},"binding":{}}'),
        ):
            client = S["SpeakersClient"](Web([response]), "http://local")
            with self.assertRaises(S["SpeakersError"]):
                await client.aliases()

        class CancelWeb:
            def request(self, *a, **kw):
                raise asyncio.CancelledError

        with self.assertRaises(asyncio.CancelledError):
            await S["SpeakersClient"](CancelWeb(), "http://local").aliases()

    def test_url_has_no_credential_token_or_default(self):
        self.assertEqual(S["speakers_url"]("http://local:8099/base/"), "http://local:8099/base")
        for value in (
            "",
            "ftp://host",
            "http://user:pass@host",
            "http://host/?token=x",
            "http://host/#x",
            "http://host:bad",
        ):
            with self.subTest(value=value), self.assertRaises(ValueError):
                S["speakers_url"](value)

    async def test_options_preserve_oauth_and_other_options_and_allow_clear(self):
        class Flow:
            def async_create_entry(self, **kw):
                return kw

            def async_show_form(self, **kw):
                return kw

        flow = load_body(
            "config_flow.py",
            dict(
                OptionsFlow=Flow,
                CONF_SPEAKERS_URL="speakers_url",
                CONF_HOME_PROFILE="home_profile",
                vol=SimpleNamespace(Optional=lambda key, **kw: key, Schema=lambda s: s),
                speakers_url=S["speakers_url"],
            ),
            names={"PodConnectOptionsFlow"},
        )["PodConnectOptionsFlow"]
        entry = SimpleNamespace(options={"unrelated": 1}, data={"token": "secret"})
        obj = flow(entry)
        obj._targets_now = AsyncMock(return_value=[])
        result = await obj.async_step_init({"speakers_url": "http://local/"})
        self.assertEqual(result["data"], {"unrelated": 1, "speakers_url": "http://local"})
        self.assertEqual(entry.data, {"token": "secret"})
        self.assertEqual(entry.options, {"unrelated": 1})
        self.assertEqual(
            (await obj.async_step_init({"speakers_url": ""}))["data"], {"unrelated": 1}
        )
        self.assertEqual(
            (await obj.async_step_init({"speakers_url": "http://user@host"}))["errors"],
            {"speakers_url": "invalid_url"},
        )

    async def test_actual_unload_and_options_reload_owners(self):
        ns = load_body(
            "__init__.py",
            dict(
                PLATFORMS=["media_player"],
                json=json,
                CONF_TOKEN="token",
                SPEAKER_RULES="speaker_rules",
                CONF_HOME_PROFILE="home_profile",
                is_profile=lambda entry: False,
            ),
            names={"async_unload_entry", "_options_updated", "_configuration_identity"},
        )
        hass, data, entries, reg = services()
        data.coordinator.async_stop_native_playback = AsyncMock()
        data.coordinator.set_native_playback_client = AsyncMock()
        hass.config_entries.async_unload_platforms = AsyncMock(return_value=False)
        hass.config_entries.async_reload = AsyncMock()
        self.assertFalse(await ns["async_unload_entry"](hass, entries[0]))
        self.assertTrue(data.active)
        hass.config_entries.async_unload_platforms.return_value = True
        self.assertTrue(await ns["async_unload_entry"](hass, entries[0]))
        self.assertFalse(data.active)
        with self.assertRaises(HAError):
            await invoke(reg, "get_targets")
        entries[0].data = {"token": "old", "auth_implementation": "spotify"}
        data.configuration_identity = ns["_configuration_identity"](entries[0])
        entries[0].data["token"] = "renewed"
        await ns["_options_updated"](hass, entries[0])
        hass.config_entries.async_reload.assert_not_awaited()
        entries[0].options["speakers_url"] = "http://changed"
        await ns["_options_updated"](hass, entries[0])
        hass.config_entries.async_reload.assert_awaited_once_with("account-A")

    async def test_actual_setup_admits_only_after_platforms_and_owns_option_listener(self):
        for failure in (False, True):
            _, data, _, _ = services()
            registered = []
            command_owners = []
            command_registrations = []
            diagnostic_registrations = []

            def command_owner(runtime):
                owner = SimpleNamespace(runtime=runtime)
                command_owners.append(owner)
                return owner

            entry = SimpleNamespace(
                entry_id="account-A",
                unique_id="spotify-account-A",
                data={"token": "old", "auth_implementation": "spotify"},
                options={"speakers_url": "http://local"},
                async_on_unload=lambda fn: registered.append(fn),
                add_update_listener=lambda fn: ("listener", fn),
            )

            async def forward(e, platforms):
                self.assertFalse(e.runtime_data.active)
                if failure:
                    raise RuntimeError("platform failed")

            hass = SimpleNamespace(
                config_entries=SimpleNamespace(async_forward_entry_setups=forward)
            )
            token = SimpleNamespace(
                token={"scope": "scope-A"}, async_ensure_token_valid=AsyncMock()
            )
            coord = SimpleNamespace(
                async_config_entry_first_refresh=AsyncMock(),
                set_native_playback_client=AsyncMock(),
            )
            ns = load_body(
                "__init__.py",
                dict(
                    async_get_config_entry_implementation=AsyncMock(return_value=object()),
                    ImplementationUnavailableError=type(
                        "ImplementationUnavailableError", (Exception,), {}
                    ),
                    OAuth2Session=lambda *a: token,
                    aiohttp=SimpleNamespace(ClientError=ClientError),
                    ConfigEntryNotReady=RuntimeError,
                    ConfigEntryAuthFailed=RuntimeError,
                    SPOTIFY_SCOPES=["scope-A"],
                    SpotifyApi=Mock(return_value=data.api, ANSWER_BUDGET_S=8),
                    OAuth2TokenRequestReauthError=type("Reauth", (ClientError,), {}),
                    asyncio=asyncio,
                    Store=lambda *a: None,
                    DOMAIN="podconnect",
                    PodConnectCoordinator=lambda *a: coord,
                    ObservationReader=lambda c, a: SimpleNamespace(coordinator=c, api=a),
                    PlaybackCommands=command_owner,
                    register_command_services=lambda h: command_registrations.append(h),
                    register_account_diagnostic_service=lambda h: diagnostic_registrations.append(h),
                    CONF_SPEAKERS_URL="speakers_url",
                    CONF_TOKEN="token",
                    json=json,
                    SpeakersClient=S["SpeakersClient"],
                    async_get_clientsession=lambda h: Web([]),
                    PodConnectData=lambda **kw: SimpleNamespace(**kw, active=False),
                    _register_services=lambda h: None,
                    register_playlist_search=lambda *args: None,
                    register_library_shelves=lambda *args: None,
                    _library_owner=object(), _search_query=object(), _search_limit=object(),
                    register_target_services=lambda h: None,
                    register_observation_services=lambda h: None,
                    register_speaker_rules_services=lambda h: None,
                    register_profile_service=lambda h: None,
                    is_profile=lambda entry: False,
                    Profiles=lambda *args: SimpleNamespace(load=AsyncMock()),
                    SPEAKER_RULES="speaker_rules",
                    CONF_HOME_PROFILE="home_profile",
                    _options_updated=object(),
                    PLATFORMS=["media_player"],
                ),
                names={"async_setup_entry", "_configuration_identity"},
            )
            if failure:
                with self.assertRaisesRegex(RuntimeError, "platform failed"):
                    await ns["async_setup_entry"](hass, entry)
                self.assertFalse(entry.runtime_data.active)
            else:
                self.assertTrue(await ns["async_setup_entry"](hass, entry))
                self.assertTrue(entry.runtime_data.active)
            self.assertEqual(len(command_owners), 1)
            self.assertIs(entry.runtime_data.commands, command_owners[0])
            self.assertIs(command_owners[0].runtime, entry.runtime_data)
            self.assertEqual(command_registrations, [hass])
            self.assertEqual(diagnostic_registrations, [hass])
            self.assertEqual(len(registered), 1)
            self.assertEqual(registered[0][0], "listener")

    def test_reauth_remains_exact_original_options_preserving_hook(self):
        tree = ast.parse((ROOT / "config_flow.py").read_text())
        oauth = next(
            n
            for n in ast.walk(tree)
            if isinstance(n, ast.AsyncFunctionDef) and n.name == "async_oauth_create_entry"
        )
        calls = [
            n
            for n in ast.walk(oauth)
            if isinstance(n, ast.Call)
            and isinstance(n.func, ast.Attribute)
            and n.func.attr == "async_update_reload_and_abort"
        ]
        self.assertEqual(len(calls), 1)
        self.assertEqual({k.arg for k in calls[0].keywords}, {"title", "data"})

    def test_idempotent_registration_and_no_library_override(self):
        hass, _, _, reg = services()
        old = dict(reg)
        T["register_target_services"](hass)
        self.assertEqual(reg, old)


if __name__ == "__main__":
    unittest.main()

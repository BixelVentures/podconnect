"""Where the music comes from: the room entity, each row of the queue, and the list's own name and picture."""

import asyncio
import hashlib
import unittest

import test_library_shelves_framework as shelves
import test_room_player as players
from aiohttp import web
from homeassistant.core import SupportsResponse
from homeassistant.exceptions import HomeAssistantError
from test_room_queue import RoomQueueFrameworkTests

LIST = "spotify:playlist:37i9dQZF1DX0Yxoavh5qJV"
ALBUM = "spotify:album:4aawyAB9vmqN3uQ7FjRGTy"
OPTIONS = [f"{i + 1:024x}" for i in range(4)]


def sha(user):
    return hashlib.sha256(user.encode()).hexdigest()


class QueueOriginTests(RoomQueueFrameworkTests):
    async def asyncSetUp(self):
        self.row = {"source": "spotify", "state": "playing", "account_sha256": sha("account-alpha")}
        self.queued, self.uris = {0}, [1, 2, 3, 4]
        await super().asyncSetUp()

    def queue(self):
        value = super().queue()
        value["items"] = [
            {"id": option, "position": i, "uri": f"spotify:track:{self.uris[i]:022d}", "queued": i in self.queued}
            for i, option in enumerate(OPTIONS)
        ]
        return value

    async def _backend(self, request):
        if request.path == "/api/rooms":
            return web.json_response({"rooms": [{"id": "room-alpha", "homepod_id": "123", **self.row}]})
        return await super()._backend(request)

    async def read(self, autoplay=None, *, ids=None, **row):
        self.row = {k: v for k, v in {**self.row, **row}.items() if v is not None}
        await self.entries[0].runtime_data.rooms.async_refresh()

        def corrupt(value):
            if autoplay == "pending":
                value["autoplay"] = {"kind": "pending"}
                value["queue"]["items"], value["actions"] = [], []
            elif autoplay is not None:
                value["autoplay"] = {"kind": autoplay, "display_ids": {i: "display-" + i for i in ids or OPTIONS}}

        self.queue_corrupt_state = corrupt
        reply = await self.queue_read(autoplay_preview=True)
        self.assertTrue(reply["ok"])
        return reply.get("context"), [row.get("origin") for row in reply["items"]]

    async def test_a_playlist_with_a_queued_song_says_so_row_by_row(self):
        self.assertEqual(
            await self.read(context_uri=LIST),
            ({"uri": LIST, "type": "playlist"}, ["queued", "context", "context", "context"]),
        )
        context, _ = await self.read(context_uri=ALBUM)
        self.assertEqual(context, {"uri": ALBUM, "type": "album"})

    async def test_the_end_of_a_list_followed_by_autoplay_is_told_apart(self):
        # The same song may stand in the list and in Spotify's own rows: the row counts, not the song.
        self.uris = [1, 2, 2, 1]
        context, origins = await self.read("promotion", ids=OPTIONS[2:], context_uri=LIST)
        self.assertEqual(context, {"uri": LIST, "type": "playlist"})
        self.assertEqual(origins, ["queued", "context", "autoplay", "autoplay"])

    async def test_the_last_song_of_a_list_has_only_autoplay_after_it(self):
        self.queued = set()
        self.assertEqual(
            await self.read("preview", context_uri=LIST), ({"uri": LIST, "type": "playlist"}, ["autoplay"] * 4)
        )

    async def test_autoplay_playing_is_no_list(self):
        self.assertEqual(await self.read(context_autoplay=True), (None, ["queued", *["autoplay"] * 3]))
        # Rows shown before Spotify took over keep their ids; the ones after them are Spotify's too.
        self.assertEqual(
            await self.read("promotion", ids=OPTIONS[1:2], context_autoplay=True),
            (None, ["queued", *["autoplay"] * 3]),
        )

    async def test_only_what_is_certain_without_a_known_list(self):
        # One song started, or a Speakers from before this.
        self.assertEqual(await self.read(), (None, ["queued", None, None, None]))
        self.assertEqual(
            await self.read("promotion", ids=OPTIONS[3:]), (None, ["queued", None, None, "autoplay"])
        )
        self.assertEqual(await self.read("pending", context_uri=LIST), ({"uri": LIST, "type": "playlist"}, []))

    async def test_a_field_we_do_not_know_never_costs_the_queue(self):
        for value in (5, ["x"], {"uri": LIST}, "spotify:playlist:short", LIST + "\n", "spotify:artist:" + "a" * 22, ""):
            with self.subTest(value=value):
                self.assertEqual(
                    await self.read(context_uri=value, context_autoplay="yes"), (None, ["queued", None, None, None])
                )
        for row in ({"account_sha256": sha("somebody")}, {"account_sha256": None}, {"source": "radio"}):
            with self.subTest(row=row):
                before = self.row
                self.assertEqual(await self.read(context_uri=LIST, **row), (None, ["queued", None, None, None]))
                self.row = before

    async def test_rows_read_while_the_list_changed_are_not_given_one(self):
        await self.read(context_uri=LIST)
        self.queue_state_entered.clear()
        self.queue_state_release.clear()
        self.queue_state_hold = True
        pending = self._task(self.queue_read(autoplay_preview=True))
        await self.queue_state_entered.wait()
        self.row["context_uri"] = ALBUM
        await self.entries[0].runtime_data.rooms.async_refresh()
        self.queue_state_release.set()
        reply = await pending
        self.assertTrue(reply["ok"])
        self.assertNotIn("context", reply)
        self.assertEqual([row.get("origin") for row in reply["items"]], ["queued", None, None, None])

    async def test_rows_of_a_speakers_that_does_not_answer_are_old(self):
        await self.read(context_uri=LIST)
        self.entries[0].runtime_data.rooms.last_update_success = False
        reply = await self.queue_read(autoplay_preview=True)
        self.assertTrue(reply["ok"])
        self.assertNotIn("context", reply)

    async def test_a_jump_to_a_labelled_row_is_the_same_command(self):
        await self.read(context_uri=LIST)
        self.queue_corrupt_state = None
        _, prepared = await self.stage()
        self.assertTrue(prepared["ok"])


class RoomContextAttributeTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = players.RoomPlayerFrameworkTests.engine_identity
    asyncSetUp = players.RoomPlayerFrameworkTests.asyncSetUp
    _backend = players.RoomPlayerFrameworkTests._backend
    _cleanup = players.RoomPlayerFrameworkTests._cleanup
    _task = players.RoomPlayerFrameworkTests._task
    _writes = players.RoomPlayerFrameworkTests._writes
    entity_id = players.RoomPlayerFrameworkTests.entity_id

    async def attribute(self, room="room-alpha", name="podconnect_context", **row):
        self.room_rows[room].update(row)
        entry = self.hass.config_entries.async_get_entry("account-alpha")
        await entry.runtime_data.rooms.async_refresh()
        return self.hass.states.get(self.entity_id(room)).attributes.get(name, "absent")

    async def test_the_room_says_that_its_queue_changed(self):
        name = "podconnect_queue"
        self.assertEqual(await self.attribute(name=name), "absent")
        for mark in ("m1-1", "m1-2"):  # The same song plays on: only the queue is another.
            self.assertEqual(await self.attribute(name=name, queue_mark=mark), mark)
        for wrong in ("", 7, None, "x" * 41):
            self.assertEqual(await self.attribute(name=name, queue_mark=wrong), "absent")
        self.assertEqual(await self.attribute(name=name, queue_mark="m1-3", source="radio"), "absent")

    async def test_the_room_says_its_list_only_for_our_own_account(self):
        own = sha(self.hass.config_entries.async_get_entry("account-alpha").unique_id)
        self.assertEqual(await self.attribute(account_sha256=own), "absent")
        self.assertEqual(await self.attribute(context_uri=LIST), LIST)
        self.assertEqual(await self.attribute(context_uri=ALBUM), ALBUM)
        self.assertEqual(await self.attribute(account_sha256=sha("a guest")), "absent")
        self.assertEqual(await self.attribute(account_sha256="not a digest"), "absent")
        self.assertEqual(await self.attribute(account_sha256=own), ALBUM)
        for wrong in (7, "", "spotify:station:" + "a" * 22, LIST + "x"):
            self.assertEqual(await self.attribute(context_uri=wrong), "absent")
        self.assertEqual(await self.attribute(context_uri=LIST, source="radio"), "absent")
        self.assertEqual(await self.attribute("room-beta"), "absent")


class GetContextTests(unittest.IsolatedAsyncioTestCase):
    engine_identity = shelves.LibraryShelvesFrameworkTests.engine_identity
    asyncSetUp = shelves.LibraryShelvesFrameworkTests.asyncSetUp
    _cleanup = shelves.LibraryShelvesFrameworkTests._cleanup
    _task = shelves.LibraryShelvesFrameworkTests._task
    _writes = shelves.LibraryShelvesFrameworkTests._writes
    _service = shelves.LibraryShelvesFrameworkTests._service
    _backend = shelves.LibraryShelvesFrameworkTests._backend
    reads = shelves.LibraryShelvesFrameworkTests.reads
    call = shelves.LibraryShelvesFrameworkTests.call
    LIST = shelves.playlist(1)["uri"]
    ALBUM = shelves.album(6)["uri"]

    def provider(self):
        return {
            "/spotify/playlists/" + shelves.sid("P", 1): {**shelves.playlist(1), "owner": {"display_name": "Emil"}},
            "/spotify/albums/" + shelves.sid("A", 6): shelves.album(6),
        }

    async def test_a_list_says_its_name_maker_and_picture(self):
        self.calls.clear()
        self.assertEqual(
            await self.call("get_context", uri=self.LIST),
            {
                "ok": True,
                "item": {
                    "uri": self.LIST,
                    "type": "playlist",
                    "name": "Playlist 1",
                    "byline": "Emil",
                    "image": "https://i.scdn.co/image/playlist",
                },
            },
        )
        self.assertEqual(
            await self.call("get_context", uri=self.ALBUM),
            {
                "ok": True,
                "item": {
                    "uri": self.ALBUM,
                    "type": "album",
                    "name": "Album 6",
                    "byline": "First, Second",
                    "image": shelves.IMAGE,
                },
            },
        )
        self.assertEqual(
            self.reads(),
            [
                (
                    "/spotify/playlists/" + shelves.sid("P", 1),
                    {"fields": "type,id,uri,name,images,owner(display_name)"},
                ),
                ("/spotify/albums/" + shelves.sid("A", 6), {}),
            ],
        )
        self.assertEqual(self._writes(), [])

    async def test_what_spotify_does_not_say_is_null(self):
        path = "/spotify/playlists/" + shelves.sid("P", 1)
        for owner in (None, {}, {"display_name": None}, {"display_name": ""}, {"display_name": " "}, "x"):
            with self.subTest(owner=owner):
                self.overrides = {path: {**shelves.playlist(1), "images": None, "owner": owner}}
                item = (await self.call("get_context", uri=self.LIST))["item"]
                self.assertEqual((item["byline"], item["image"]), (None, None))
        self.overrides = {"/spotify/albums/" + shelves.sid("A", 6): {**shelves.album(6), "artists": []}}
        self.assertIsNone((await self.call("get_context", uri=self.ALBUM))["item"]["byline"])

    async def test_closed_fields_and_response_only(self):
        self.assertIs(self.hass.services.supports_response("podconnect", "get_context"), SupportsResponse.ONLY)
        response = await self.client.get("/api/services")
        services = next(row["services"] for row in await response.json() if row["domain"] == "podconnect")
        self.assertEqual(set(services["get_context"]["fields"]), {"config_entry_id", "uri"})
        self.calls.clear()
        for bad in (
            {},
            {"uri": "spotify:artist:" + "a" * 22},
            {"uri": "spotify:playlist:short"},
            {"uri": self.LIST + "/../x"},
            {"uri": 5},
            {"uri": self.LIST, "limit": 5},
        ):
            with self.subTest(bad=bad):
                status, _ = await self._service("get_context", {"config_entry_id": "account-alpha", **bad})
                self.assertEqual(status, 400)
        self.assertEqual(self.reads(), [])

    async def test_a_list_that_cannot_be_read_is_an_honest_failure(self):
        path = "/spotify/playlists/" + shelves.sid("P", 1)
        for status in (403, 404, 500):
            with self.subTest(status=status):
                self.statuses = {path: status}
                with self.assertRaisesRegex(HomeAssistantError, "context unavailable") as err:
                    await self.call("get_context", uri=self.LIST)
                self.assertNotIn("PRIVATE", str(err.exception))
        self.statuses = {}
        for body in (shelves.playlist(5), {**shelves.playlist(1), "name": ""}, []):
            with self.subTest(body=body):
                self.overrides = {path: body}
                with self.assertRaises(HomeAssistantError):
                    await self.call("get_context", uri=self.LIST)
        self.overrides = {}
        self.calls.clear()
        self.statuses = {path: 429}
        with self.assertRaisesRegex(HomeAssistantError, "rate limited"):
            await self.call("get_context", uri=self.LIST)
        self.assertEqual(len(self.reads()), 1)

    async def test_an_answer_for_a_replaced_account_is_not_given(self):
        owner = self.entries[0].runtime_data
        self.entered, self.release = asyncio.Event(), asyncio.Event()
        self.holds.append(self.release)
        self.hold_path = "/spotify/playlists/" + shelves.sid("P", 1)
        pending = self._task(self.call("get_context", uri=self.LIST))
        await self.entered.wait()
        owner.coordinator.owner_epoch = "replaced-owner"
        self.release.set()
        with self.assertRaisesRegex(HomeAssistantError, "owner replaced"):
            await pending


def load_tests(loader, tests, pattern):
    # The inherited queue tests run from test_room_queue.py.
    suite = unittest.TestSuite(
        QueueOriginTests(name) for name in vars(QueueOriginTests) if name.startswith("test_")
    )
    for case in (RoomContextAttributeTests, GetContextTests):
        suite.addTests(loader.loadTestsFromTestCase(case))
    return suite

"""The queue contract PodVoice reads (podvoice.music_queue → PodView's Kø), from the actual Control services.

PodVoice reads a room's queue in two calls: get_playback_snapshot (include_output) for the room's binding, then
get_room_queue_controls with autoplay_preview for the rows. This test runs both through a real HA core against the
Speakers wire shapes (the manager's /api/room-queue/state with metadata and an autoplay preview) and compares the
answers with tests/fixtures/podvoice_queue_contract.json. PodVoice keeps the same file in its own tests
(tests/fixtures/podconnect_queue_contract.json): a change here that is not made there breaks the Kø screen.
Set PODCONNECT_WRITE_CONTRACT=1 to rewrite the file after an intended change.
"""

import json
import os
import unittest
from pathlib import Path

from test_room_queue import RoomQueueFrameworkTests

CONTRACT = Path(__file__).resolve().parents[1] / "fixtures" / "podvoice_queue_contract.json"
# Values that differ per run (clocks, deadlines, hashes of them): their type is the contract, not their value.
VOLATILE = {"observed_at", "age_ms", "valid_until", "expires_in_ms", "owner_epoch", "binding_id"}


def shape(value):
    if isinstance(value, dict):
        return {k: (type(v).__name__ if k in VOLATILE else shape(v)) for k, v in sorted(value.items())}
    if isinstance(value, list):
        return [shape(v) for v in value]
    return value


class QueueContractTests(RoomQueueFrameworkTests):
    _skip_base = True

    def queue(self):
        value = super().queue()
        value["items"] = [
            {"id": f"{i + 1:024x}", "position": i, "uri": f"spotify:track:{i + 1:022d}", "queued": False}
            for i in range(2)
        ]
        value["metadata"] = {
            f"spotify:track:{i + 1:022d}": {
                "name": name,
                "artist": "Bon Iver",
                "artwork": f"https://i.scdn.co/image/ab67616d0000b273{i + 1:024x}",
            }
            for i, name in enumerate(("Holocene", "Re: Stacks"))
        }
        return value

    async def test_podvoice_queue_contract(self):
        self.output_observation = True
        snapshot = await self.hass.services.async_call(
            "podconnect",
            "get_playback_snapshot",
            {"config_entry_id": "account-alpha", "include_output": True},
            blocking=True,
            return_response=True,
        )
        self.assertEqual(snapshot["output"]["status"], "observed")

        def preview(value):
            value["autoplay"] = {
                "kind": "preview",
                "display_ids": {row["id"]: f"display-{row['id']}" for row in value["queue"]["items"]},
            }

        self.queue_corrupt_state = preview
        ready = await self.queue_read(autoplay_preview=True)
        self.assertTrue(ready["ok"])

        def pending(value):
            value["autoplay"] = {"kind": "pending"}
            value["queue"]["items"] = []
            value["queue"].pop("metadata", None)
            value["actions"] = []

        self.queue_corrupt_state = pending
        waiting = await self.queue_read(autoplay_preview=True)
        self.assertTrue(waiting["ok"])
        self.queue_corrupt_state = None
        # Without the opt-in, Speakers' autoplay makes the whole read fail (PodVoice must always opt in).
        self.queue_corrupt_state = preview
        self.assertFalse((await self.queue_read())["ok"])

        found = {
            "get_playback_snapshot": shape(snapshot),
            "get_room_queue_controls": shape(ready),
            "get_room_queue_controls_pending": shape(waiting),
        }
        if os.environ.get("PODCONNECT_WRITE_CONTRACT") == "1":
            CONTRACT.write_text(json.dumps(found, indent=2, ensure_ascii=False, sort_keys=True) + "\n")
        self.assertEqual(found, json.loads(CONTRACT.read_text()))


def load_tests(loader, tests, pattern):
    # Only the contract test runs from this file (the inherited queue tests run from test_room_queue.py).
    return unittest.TestSuite([QueueContractTests("test_podvoice_queue_contract")])

"""Bounded local Speakers requests, separate from the Spotify OAuth client."""

from __future__ import annotations

import asyncio
import json
import logging
import re
import secrets
from urllib.parse import urlencode, urlsplit, urlunsplit

from aiohttp import ClientError, ClientTimeout

# How long a room control (resume, pause, ...) may take: Speakers answers a healing resume within 2.5 s.
ROOM_CONTROL_BUDGET_S = 10

PLAYBACK_CURSOR = re.compile(r"^[0-9a-f]{32}:(0|[1-9][0-9]{0,19})$")
ROOMS_REVISION_HEADER = "X-Podconnect-Rooms-Revision"
ROOMS_REVISION = re.compile(r"^[0-9a-f]{32}$")
ROOM_READ_REASONS = frozenset(
    {
        "claim_unavailable",
        "receiver_proof_unavailable",
        "output_proof_unavailable",
        "route_owner_unavailable",
    }
)


class SpeakersError(Exception):
    """Local contract is unavailable, unknown, or rejected."""

    def __init__(self, message, *, room_read_reason=None):
        super().__init__(message)
        # For a room command or a room choice: Speakers' own reason code, and whether it refused (nothing happened).
        self.reason: str | None = None
        self.rejected = False
        self.room_read_reason = (
            room_read_reason
            if isinstance(room_read_reason, str)
            and room_read_reason in ROOM_READ_REASONS
            else None
        )


def _refusal(raw: bytes) -> str | None:
    """The fixed reason code in a refused room choice; None from an older Speakers, which sends no body."""
    try:
        reason = json.loads(raw)["error"]
    except (ValueError, TypeError, KeyError):
        return None
    known = ("other_room_busy", "room_output_unavailable", "speaker_unavailable")
    return reason if reason in known else None


_HASH = re.compile(r"[0-9a-f]{64}\Z")


def _login_refusal(status: int, raw: bytes) -> tuple[str | None, bool]:
    """Why Speakers did not change the login, and whether it surely did not: only 502 is an unknown outcome."""
    if status == 404:
        return "unsupported", True  # an older Speakers
    try:
        reason = json.loads(raw)["error"]
    except (ValueError, TypeError, KeyError):
        reason = None
    return reason if isinstance(reason, str) else None, status in (400, 405, 409, 415, 503)


class _ControlAttempt:
    """One anonymous reference per command, shared with Speakers but never reused."""

    def __init__(self, action: str) -> None:
        allowed = {"pause", "resume", "next", "previous", "volume", "seek", "claim_interruption"}
        self.action = action if action in allowed else "other"
        self.ref = secrets.token_hex(16)
        self.started = asyncio.get_running_loop().time()
        self.status: int | None = None
        self.reason = "http_error"
        self.outcome = "unknown"

    def classify(self, reply) -> None:
        if not isinstance(reply, dict) or reply.get("ok") is not False:
            return
        reason = reply.get("error")
        if not isinstance(reason, str):
            return
        if self.status == 502 and reason == "speaker_unavailable":
            # The engine may have acted before Speakers lost the response.
            self.reason = reason
        elif (
            (self.status == 400 and reason in {"invalid_request", "invalid_arguments", "unsupported_action"})
            or (self.status == 404 and reason == "unknown_room")
            or (self.status == 409 and reason in {
                "room_output_unavailable", "room_not_playing", "unsupported_for_radio", "interruption_unavailable",
            })
            # Speakers rejects a skip before dispatch when the routing read fails.
            or (self.status == 503 and reason == "room_output_unavailable" and self.action in {"next", "previous"})
        ):
            self.outcome, self.reason = "rejected", reason

    def log_failure(self, err: SpeakersError) -> None:
        if isinstance(err.__cause__, TimeoutError):
            self.reason = "timeout"
        elif isinstance(err.__cause__, ClientError):
            self.reason = "transport_error"
        elif self.status == 200:
            self.reason = "invalid_response"
        elapsed = round((asyncio.get_running_loop().time() - self.started) * 1000)
        logging.getLogger(__name__).warning(
            "room_control event=failed attempt=%s action=%s outcome=%s reason=%s status=%s elapsed_ms=%d",
            self.ref, self.action, self.outcome, self.reason, self.status or "none", elapsed,
        )


def speakers_url(value: str) -> str:
    """Accept one explicit HTTP base URL without credentials or query tokens."""
    value = value.strip()
    if any(char.isspace() or ord(char) < 32 for char in value):
        raise ValueError("Invalid Speakers URL")
    parts = urlsplit(value)
    if (
        parts.scheme not in ("http", "https")
        or not parts.hostname
        or parts.username is not None
        or parts.password is not None
        or parts.query
        or parts.fragment
    ):
        raise ValueError("Invalid Speakers URL")
    _ = parts.port  # Validate malformed ports before storing the option.
    return urlunsplit((parts.scheme, parts.netloc, parts.path.rstrip("/"), "", ""))


def _text(value) -> bool:
    return isinstance(value, str) and bool(value) and len(value) <= 1024


class SpeakersClient:
    """Use HA's shared HTTP session; own neither OAuth nor a background worker."""

    def __init__(self, web, base: str) -> None:
        self._web = web
        self._base = speakers_url(base)

    async def _request(
        self,
        method: str,
        path: str,
        body=None,
        *,
        budget: int = 5,
        room_read_reason: bool = False,
        queue_metadata: bool = False,
        queue_autoplay: bool = False,
        queue_edit: bool = False,
        start: bool = False,
        playback_cursor: str | None = None,
        control: _ControlAttempt | None = None,
    ):
        headers = {"Accept": "application/json"}
        if control is not None:
            headers["X-Podconnect-Attempt"] = control.ref
        if playback_cursor is not None:
            headers["X-Podconnect-Playback-Revision"] = playback_cursor
            headers["Cache-Control"] = "no-store"
        if queue_metadata:
            headers["X-Podconnect-Queue-Metadata"] = "1"
            headers["X-Podconnect-Queue-Passed"] = "1"
            headers["X-Podconnect-Queue-Played"] = "1"
        if start:
            headers["X-Podconnect-Start"] = "1"
        if queue_edit:
            headers["X-PodConnect-Queue-Edit"] = "1"
        if queue_autoplay:
            headers["X-Podconnect-Queue-Autoplay"] = "1"
        try:
            async with asyncio.timeout(budget):
                async with self._web.request(
                    method,
                    self._base + path,
                    json=body,
                    headers=headers,
                    allow_redirects=False,
                    timeout=ClientTimeout(total=budget - 1),
                ) as response:
                    if control is not None:
                        control.status = response.status
                    if playback_cursor is not None and response.status == 204:
                        return None
                    diagnostic = (
                        room_read_reason
                        and method == "GET"
                        and path.startswith("/api/room-transport/state?")
                        and response.status == 409
                    )
                    control_failure = control is not None and response.status in {400, 404, 409, 502, 503}
                    if response.status != 200 and not diagnostic and not control_failure:
                        refused = SpeakersError(f"Speakers returned HTTP {response.status}")
                        if (method, path) == ("POST", "/api/room-switch"):
                            refused.reason = _refusal(await anext(response.content.iter_chunked(512), b""))
                            refused.rejected = response.status == 409
                        elif (method, path) == ("POST", "/api/room-queue/commit") and response.status == 409:
                            # Speakers refuses a queue press only before it asks the engine: nothing was sent.
                            refused.rejected = True
                            if (await anext(response.content.iter_chunked(512), b"")).strip() == b"superseded":
                                refused.reason = "superseded"
                        elif path.startswith("/api/accounts"):
                            refused.reason, refused.rejected = _login_refusal(
                                response.status, await anext(response.content.iter_chunked(512), b"")
                            )
                        raise refused
                    raw = bytearray()
                    max_bytes = 512 if playback_cursor is not None or control_failure else 65536
                    async for chunk in response.content.iter_chunked(8192):
                        raw.extend(chunk)
                        if len(raw) > max_bytes:
                            raise SpeakersError("Speakers response exceeds budget")

                    def pairs(items):
                        result = {}
                        for key, value in items:
                            if key in result:
                                raise ValueError("Duplicate JSON key")
                            result[key] = value
                        return result

                    value = json.loads(raw, object_pairs_hook=pairs)
                    if control_failure:
                        control.classify(value)
                        raise SpeakersError(f"Speakers returned HTTP {response.status}")
                    if diagnostic:
                        reason = None
                        if (
                            isinstance(value, dict)
                            and set(value)
                            == {"ok", "error_kind", "retry_allowed", "reason"}
                            and value["ok"] is False
                            and value["error_kind"] == "room_transport_unavailable"
                            and value["retry_allowed"] is False
                            and isinstance(value["reason"], str)
                            and value["reason"] in ROOM_READ_REASONS
                        ):
                            reason = value["reason"]
                        raise SpeakersError(
                            "Speakers returned HTTP 409", room_read_reason=reason
                        )
                    return value
        except (ClientError, TimeoutError, ValueError) as err:
            # No response body, URL, or credential material enters the public error.
            raise SpeakersError("Speakers request failed; outcome unknown") from err

    async def aliases(self, *, idle_only: bool = False) -> dict:
        data = await self._request(
            "GET", "/api/room-switch" + ("?idle_only=1" if idle_only else "")
        )
        if idle_only and (
            not isinstance(data, dict)
            or set(data) != {"binding", "aliases", "idle_only"}
            or data["idle_only"] is not True
        ):
            raise SpeakersError("Native idle owner unavailable")
        if not isinstance(data, dict):
            raise SpeakersError("Invalid alias catalog")
        binding = data.get("binding")
        rows = data.get("aliases")
        if (
            not isinstance(binding, dict)
            or binding.get("ready") is not True
            or not all(
                _text(binding.get(k)) for k in ("incarnation", "registry", "room_id")
            )
            or not isinstance(rows, list)
            or not rows
        ):
            raise SpeakersError("Alias owner unavailable")
        ids, rooms = set(), set()
        for row in rows:
            if (
                not isinstance(row, dict)
                or type(row.get("id")) is not int
                or not 1 <= row["id"] <= 4294967295
                or not _text(row.get("room_id"))
                or not _text(row.get("name"))
                or row["id"] in ids
                or row["room_id"] in rooms
            ):
                raise SpeakersError("Ambiguous alias catalog")
            ids.add(row["id"])
            rooms.add(row["room_id"])
        if binding["room_id"] not in rooms:
            raise SpeakersError("Current alias missing from registry")
        return {
            "binding": {
                k: binding[k] for k in ("ready", "incarnation", "registry", "room_id")
            },
            "aliases": [{k: r[k] for k in ("id", "room_id", "name")} for r in rows],
        }

    async def move(
        self,
        target: str,
        catalog: dict,
        *,
        idle_only: bool = False,
        start: bool = False,
        execution_guard=None,
    ) -> dict:
        """Select the room. ``start``: a new song follows, so Speakers drops what it is still doing for an older press."""
        matches = [row for row in catalog["aliases"] if row["room_id"] == target]
        if len(matches) != 1:
            raise SpeakersError("Configured alias is unavailable")
        binding = catalog["binding"]
        body = {
            "room_id": target,
            "expected_incarnation": binding["incarnation"],
            "expected_registry": binding["registry"],
        }
        if idle_only:
            body["idle_only"] = True
        if execution_guard is not None:
            execution_guard()
        reply = await self._request("POST", "/api/room-switch", body, start=start)
        if execution_guard is not None:
            execution_guard()
        if (
            not isinstance(reply, dict)
            or reply.get("accepted_local") is not True
            or idle_only
            and reply.get("idle_only") is not True
            or reply.get("binding") != {**binding, "room_id": target}
        ):
            raise SpeakersError("Local selection outcome unknown")
        return {"accepted_local": True, "binding": reply["binding"]}

    async def ensure_no_owned_session(
        self, room_id: str, request_id: str, *, execution_guard=None, owner_guard=None
    ) -> dict:
        """Release exactly the observed Native writer before an external transfer."""
        if (
            not _text(room_id)
            or not isinstance(request_id, str)
            or not re.fullmatch(r"[0-9a-f]{32}", request_id)
        ):
            raise SpeakersError("Invalid release request")
        data = await self._request("GET", "/api/rooms?include_release=1")
        rows = (
            data.get("rooms")
            if isinstance(data, dict) and set(data) == {"rooms"}
            else None
        )
        if not isinstance(rows, list) or any(not isinstance(row, dict) for row in rows):
            raise SpeakersError("Release owner unavailable")
        matches = [row for row in rows if row.get("id") == room_id]
        release = matches[0].get("release") if len(matches) == 1 else None
        if release is None:
            catalog = await self.aliases(idle_only=True)
            if execution_guard is not None:
                execution_guard()
            if catalog["binding"]["room_id"] != room_id:
                raise SpeakersError("Native idle owner changed")
            return {"idle_only": True}
        if owner_guard is None:
            raise SpeakersError("Release account owner unavailable")
        await owner_guard()
        if (
            not isinstance(release, dict)
            or set(release) != {"owner_binding_id"}
            or not isinstance(release["owner_binding_id"], str)
            or not re.fullmatch(r"[0-9a-f]{64}", release["owner_binding_id"])
        ):
            raise SpeakersError("Release owner unavailable")
        if execution_guard is not None:
            execution_guard()
        result = await self._request(
            "POST",
            "/api/release",
            {
                "room_id": room_id,
                "expected_binding_id": release["owner_binding_id"],
                "request_id": request_id,
            },
            budget=17,
        )
        if execution_guard is not None:
            execution_guard()
        if (
            not isinstance(result, dict)
            or set(result)
            != {
                "schema",
                "ok",
                "prepare_id",
                "outcome",
                "terminal",
                "contexts_drained",
                "retry_allowed",
                "physical_result_verified",
            }
            or result["schema"] != "podconnect.release_result.v1"
            or result["ok"] is not True
            or result["outcome"] != "retired"
            or result["terminal"] is not True
            or result["contexts_drained"] is not True
            or result["retry_allowed"] is not False
            or result["physical_result_verified"] is not False
            or not isinstance(result["prepare_id"], str)
            or not re.fullmatch(r"[0-9a-f]{32}", result["prepare_id"])
        ):
            raise SpeakersError("Release rejected or outcome unknown")
        return result

    async def rooms(self) -> list:
        return _rooms(await self._request("GET", "/api/rooms"))

    async def rooms_read(self, since: str | None = None, *, budget: int = 5):
        """The rooms and Speakers' revision of them (None from a Speakers without room events).

        With ``since`` the read waits until a room changes (an engine or OwnTone event) and answers then; a quiet
        wait ends with None after ~20 s. Rooms are never asked for on a timer while Speakers sends events.
        """
        headers = {"Accept": "application/json"}
        if since is not None:
            headers[ROOMS_REVISION_HEADER] = since
            headers["Cache-Control"] = "no-store"
        try:
            async with asyncio.timeout(budget):
                async with self._web.request(
                    "GET",
                    self._base + "/api/rooms",
                    headers=headers,
                    allow_redirects=False,
                    timeout=ClientTimeout(total=budget - 1),
                ) as response:
                    if since is not None and response.status == 204:
                        return None
                    if response.status != 200:
                        raise SpeakersError(f"Speakers returned HTTP {response.status}")
                    raw = bytearray()
                    async for chunk in response.content.iter_chunked(8192):
                        raw.extend(chunk)
                        if len(raw) > 65536:
                            raise SpeakersError("Speakers response exceeds budget")
                    revision = response.headers.get(ROOMS_REVISION_HEADER)
                    if revision is not None and not ROOMS_REVISION.fullmatch(revision):
                        raise SpeakersError("Invalid rooms revision")
                    return _rooms(json.loads(raw)), revision
        except (ClientError, TimeoutError, ValueError) as err:
            raise SpeakersError("Speakers rooms unavailable") from err

    async def name_accounts(self, hashes: list[str], forget: list[str]) -> dict:
        """Who belongs to the home (sha256 of each Spotify user), »Standard« first, and whose saved login to delete."""
        body = {"accounts": hashes, **({"forget": forget} if forget else {})}
        return await self._accounts("/api/accounts", body, budget=5)

    async def login_account(self, digest: str) -> dict:
        """Change the engine to one of the home's accounts. Speakers' answer is the final one: at most 10 s for a
        conversation to end and 15 s for Spotify."""
        return await self._accounts("/api/accounts/login", {"account_sha256": digest}, budget=30)

    async def _accounts(self, path: str, body: dict, *, budget: int) -> dict:
        reply = await self._request("POST", path, body, budget=budget)
        if (
            not isinstance(reply, dict)
            or not isinstance(reply.get("account_sha256"), str)
            or not isinstance(reply.get("saved"), list)
            or not all(isinstance(digest, str) and _HASH.match(digest) for digest in reply["saved"])
        ):
            raise SpeakersError("Speakers account answer is invalid")
        return reply

    async def claim_interruption(self, room_id: str, key: str) -> None:
        """Atomically consume the exact saved pause. This never starts the engine."""
        await self._send_control({
            "room_id": room_id, "action": "claim_interruption", "interruption_id": key,
        }, budget=5)

    async def room_control(
        self,
        room_id: str,
        action: str,
        *,
        position_ms: int | None = None,
        volume: int | None = None,
    ) -> None:
        """One direct control of a room's current source; last command wins."""
        body: dict = {"room_id": room_id, "action": action}
        if position_ms is not None:
            body["position_ms"] = int(position_ms)
        if volume is not None:
            body["volume"] = int(volume)
        # A resume may heal (reload the track at its position) before it answers; Speakers replies within 2.5 s
        # and finishes a longer heal in the background. The old 4 s timeout turned such a resume into HA's 500
        # while the music then played (Green 30 Nov 09:19).
        await self._send_control(body, budget=ROOM_CONTROL_BUDGET_S)

    async def _send_control(self, body: dict, *, budget: int) -> None:
        attempt = _ControlAttempt(body["action"])
        try:
            reply = await self._request(
                "POST", "/api/room-control", body, budget=budget, control=attempt,
            )
            if not isinstance(reply, dict) or reply.get("ok") is not True:
                if attempt.action == "claim_interruption":
                    raise SpeakersError("Interruption claim rejected")
                raise SpeakersError("Room control rejected")
        except SpeakersError as err:
            attempt.log_failure(err)
            err.reason, err.rejected = attempt.reason, attempt.outcome == "rejected"
            raise

    async def pause_native_engine(self) -> None:
        """Account-agnostic local pause of the primary Native engine and its AirPlay.

        Speakers' /api/stop only pauses (it can never start or move audio), so it
        is the always-available stop when no exact room route can be bound, e.g.
        after a failed move (issue #140).
        """
        rows = await self.rooms()
        primary = [row for row in rows if row.get("alias") is False]
        if len(primary) != 1:
            raise SpeakersError("Native engine room unavailable")
        reply = await self._request(
            "POST", "/api/stop?" + urlencode({"room": primary[0]["id"]})
        )
        if not isinstance(reply, dict) or reply.get("ok") is not True:
            raise SpeakersError("Native local pause failed")

    async def set_spotify_room_volume(self, percent: int) -> None:
        """Volume for the one room Spotify plays in, through /api/room-control.

        The always-available volume when no exact Native room route can be
        bound (Green 13 Nov 16:08, after a selection start): last command wins.
        """
        rows = await self.rooms()
        rooms = [row for row in rows if row.get("source") == "spotify"]
        if len(rooms) != 1:
            raise SpeakersError("Spotify room unavailable")
        await self.room_control(rooms[0]["id"], "volume", volume=int(percent))

    async def outputs(self) -> dict:
        data = await self._request("GET", "/api/state")
        if not isinstance(data, dict) or type(data.get("owntone_up")) is not bool:
            raise SpeakersError("Invalid observed output state")
        rows = data.get("devices")
        if not isinstance(rows, list):
            raise SpeakersError("Invalid observed outputs")
        seen = set()
        for row in rows:
            if (
                not isinstance(row, dict)
                or not _text(row.get("id"))
                or not _text(row.get("name"))
                or type(row.get("selected")) is not bool
                or type(row.get("needs_auth")) is not bool
                or row["id"] in seen
            ):
                raise SpeakersError("Ambiguous observed outputs")
            seen.add(row["id"])
        return data

    async def wait_playback_revision(self, account, target, cursor):
        """Wait on the existing state read for a bounded, content-free hint."""
        path = "/api/state?" + urlencode(
            {"account_user_id": account, "target_id": target}
        )
        reply = await self._request("GET", path, budget=23, playback_cursor=cursor)
        if reply is None:
            return None
        if (
            not isinstance(reply, dict)
            or set(reply) != {"schema", "cursor", "changed"}
            or reply["schema"] != "podconnect.playback_revision.v1"
            or type(reply["changed"]) is not bool
            or not isinstance(reply["cursor"], str)
            or (match := PLAYBACK_CURSOR.fullmatch(reply["cursor"])) is None
            or int(match[1]) > 2**64 - 1
        ):
            raise SpeakersError("Playback revision unavailable")
        return reply["cursor"], reply["changed"]

    async def start_readiness(self, room_id: str, target_id: str) -> dict:
        """Read the native owner's exact engine, room, output and start policy."""
        if not _text(room_id) or not _text(target_id):
            raise SpeakersError("Invalid native start identity")
        path = "/api/start-volume?" + urlencode(
            {"room_id": room_id, "target_id": target_id}
        )
        proof = await self._request("GET", path)
        if not _start_proof(proof, room_id, target_id):
            raise SpeakersError("Native start owner unavailable")
        return proof

    async def account_identity(self) -> dict:
        """One explicit bounded native diagnostic read; never forwards OAuth."""
        return await self._request(
            "GET", "/api/start-volume/identity?account=1", budget=5
        )

    async def start_identity(self) -> str:
        """The configured native Spotify ID, independent of a browser/device name."""
        reply = await self._request("GET", "/api/start-volume/identity")
        if (
            not isinstance(reply, dict)
            or reply.get("schema") != "podconnect.start_identity.v1"
            or not isinstance(reply.get("engine_device_id"), str)
            or not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", reply["engine_device_id"])
        ):
            raise SpeakersError("Native engine identity unavailable")
        return reply["engine_device_id"]

    async def prepare_start(self, proof: dict) -> dict:
        """Prime the exact output; the owner issues a short one-use lease."""
        if not isinstance(proof, dict) or not _start_proof(
            proof, proof.get("room_id"), proof.get("engine_device_id")
        ):
            raise SpeakersError("Invalid native start proof")
        reply = await self._request(
            "POST",
            "/api/start-volume",
            {
                "room_id": proof["room_id"],
                "target_id": proof["engine_device_id"],
                "policy_revision": proof["policy_revision"],
                "alias_incarnation": proof["alias_binding"]["incarnation"],
            },
            budget=10,
        )
        if (
            not isinstance(reply, dict)
            or reply.get("schema") != "podconnect.start_lease.v1"
            or not isinstance(reply.get("lease_id"), str)
            or len(reply["lease_id"]) != 32
            or reply.get("expires_in_ms") != 5000
            or not _start_proof(
                reply.get("proof"), proof["room_id"], proof["engine_device_id"]
            )
            or any(
                reply["proof"].get(key) != proof.get(key)
                for key in (
                    "engine_device_id",
                    "room_id",
                    "homepod_id",
                    "policy_revision",
                    "start_volume_percent",
                    "mode",
                )
            )
            or any(
                reply["proof"]["alias_binding"].get(key)
                != proof["alias_binding"].get(key)
                for key in ("incarnation", "registry")
            )
            or reply["proof"]["alias_binding"]["room_id"] != proof["room_id"]
        ):
            raise SpeakersError("Native start lease outcome unknown")
        return reply

    async def commit_start(
        self, lease_id: str, policy_revision: str, max_volume: int | None = None
    ) -> None:
        """Consume readiness immediately before the one provider send."""
        if not isinstance(lease_id, str) or len(lease_id) != 32:
            raise SpeakersError("Invalid native start lease")
        if max_volume is not None and (
            type(max_volume) is not int or not 0 <= max_volume <= 100
        ):
            raise SpeakersError("Invalid approved volume limit")
        body = {"lease_id": lease_id}
        if max_volume is not None:
            body["max_volume"] = max_volume
        reply = await self._request("POST", "/api/start-volume/commit", body)
        if (
            not isinstance(reply, dict)
            or reply.get("ok") is not True
            or reply.get("schema") != "podconnect.start_commit.v1"
            or reply.get("policy_revision") != policy_revision
        ):
            raise SpeakersError("Native start lease outcome unknown")

    async def room_content_state(self, scope):
        return await self._request(
            "GET", "/api/room-content/state?" + urlencode(scope), budget=9
        )

    async def prepare_room_content(self, scope, request):
        return await self._request(
            "POST",
            "/api/room-content/prepare",
            {
                "scope": scope,
                "start_offer": request["start_offer"],
                "action": request["action"],
                "args": request["args"],
            },
            budget=33,
        )

    async def room_content_result(self, offer_id, binding_id):
        return await self._request(
            "GET",
            "/api/room-content/result?"
            + urlencode({"offer_id": offer_id, "binding_id": binding_id}),
            budget=17,
        )

    async def room_content_current(self, offer_id, binding_id):
        return await self._request(
            "GET",
            "/api/room-content/result?"
            + urlencode(
                {"offer_id": offer_id, "binding_id": binding_id, "include_current": "1"}
            ),
            budget=4,
        )

    async def commit_room_content(self, offer_id, binding_id):
        return await self._request(
            "POST",
            "/api/room-content/commit",
            {"offer_id": offer_id, "binding_id": binding_id},
            # Outer selected-content commit owns the16s bound; aiohttp total is16s.
            budget=17,
        )

    async def cancel_room_content(self, offer_id, binding_id):
        return await self._request(
            "POST",
            "/api/room-content/cancel",
            {"offer_id": offer_id, "binding_id": binding_id},
            budget=1,
        )

    async def room_move_state(self, scope):
        return await self._request(
            "GET", "/api/room-move/state?" + urlencode(scope), budget=9
        )

    async def prepare_room_move(self, scope, request):
        return await self._request(
            "POST",
            "/api/room-move/prepare",
            {
                "scope": scope,
                "move_offer": request["move_offer"],
                "action": request["action"],
                "args": request["args"],
            },
            budget=9,
        )

    async def room_move_result(self, offer_id, binding_id):
        return await self._request(
            "GET",
            "/api/room-move/result?"
            + urlencode({"offer_id": offer_id, "binding_id": binding_id}),
            budget=17,
        )

    async def room_move_current(self, offer_id, binding_id):
        return await self._request(
            "GET",
            "/api/room-move/result?"
            + urlencode(
                {"offer_id": offer_id, "binding_id": binding_id, "include_current": "1"}
            ),
            budget=4,
        )

    async def commit_room_move(self, offer_id, binding_id):
        return await self._request(
            "POST",
            "/api/room-move/commit",
            {"offer_id": offer_id, "binding_id": binding_id},
            # Outer retained-session commit owns the16s bound; aiohttp total is16s.
            budget=17,
        )

    async def cancel_room_move(self, offer_id, binding_id):
        return await self._request(
            "POST",
            "/api/room-move/cancel",
            {"offer_id": offer_id, "binding_id": binding_id},
            budget=1,
        )

    async def room_volume_state(self, scope):
        return await self._request(
            "GET", "/api/room-volume/state?" + urlencode(scope), budget=2
        )

    async def prepare_room_volume(self, scope, context, percent):
        return await self._request(
            "POST",
            "/api/room-volume/prepare",
            {
                "scope": scope,
                "native": context["native"],
                "route": context["route"],
                "volume_state": context["volume_state"],
                "action": "volume",
                "volume_percent": percent,
            },
            budget=2,
        )

    async def commit_room_volume(self, prepare_id):
        return await self._request(
            "POST", "/api/room-volume/commit", {"prepare_id": prepare_id}, budget=4
        )

    async def cancel_room_volume(self, prepare_id):
        return await self._request(
            "POST", "/api/room-volume/cancel", {"prepare_id": prepare_id}, budget=1
        )

    async def room_volume_result(self, prepare_id):
        return await self._request(
            "GET",
            "/api/room-volume/result?" + urlencode({"prepare_id": prepare_id}),
            budget=2,
        )

    async def room_transport_state(self, scope):
        """Read both native and exact OwnTone route capabilities; no legacy fallback."""
        return await self._request(
            "GET",
            "/api/room-transport/state?" + urlencode(scope),
            room_read_reason=True,
        )

    async def prepare_room_transport(
        self,
        scope,
        native,
        route,
        action,
        *,
        position_ms=None,
        shuffle_enabled=None,
        repeat_mode=None,
    ):
        body = {
            "scope": scope,
            "native": native,
            "route": route,
            "action": action,
            "volume_percent": 0,
        }
        if action == "seek":
            body["position_ms"] = position_ms
        elif action == "shuffle":
            body["shuffle_enabled"] = shuffle_enabled
        elif action == "repeat":
            body["repeat_mode"] = repeat_mode
        return await self._request(
            "POST",
            "/api/room-transport/prepare",
            body,
            budget=10,
        )

    async def commit_room_transport(self, prepare_id):
        return await self._request(
            "POST", "/api/room-transport/commit", {"prepare_id": prepare_id}, budget=7
        )

    async def queue_occurrences(self, room_id, target_id, account_user_id):
        query = urlencode(
            {
                "room_id": room_id,
                "target_id": target_id,
                "account_user_id": account_user_id,
            }
        )
        return await self._request("GET", "/api/queue-occurrences?" + query, budget=13)

    async def play_queue_occurrence(self, target_id, account_user_id, args):
        return await self._request(
            "POST",
            "/api/queue-occurrence",
            {**args, "target_id": target_id, "account_user_id": account_user_id},
            budget=7,
        )

    async def room_queue_state(self, scope, *, autoplay_preview=False, queue_edit=False):
        return await self._request(
            "GET",
            "/api/room-queue/state?" + urlencode(scope),
            queue_metadata=True,
            queue_autoplay=autoplay_preview,
            queue_edit=queue_edit,
        )

    async def prepare_room_queue(self, scope, native, route, queue):
        return await self._request(
            "POST",
            "/api/room-queue/prepare",
            {"scope": scope, "native": native, "route": route, "queue": queue},
            budget=13,
        )

    async def commit_room_queue(self, prepare_id):
        return await self._request(
            "POST", "/api/room-queue/commit", {"prepare_id": prepare_id}, budget=8
        )


def _start_proof(value, room_id, target_id) -> bool:
    if (
        not isinstance(value, dict)
        or value.get("schema") != "podconnect.start_volume.v1"
    ):
        return False
    binding = value.get("alias_binding")
    return (
        value.get("ready") is True
        and value.get("engine_device_id") == target_id
        and value.get("room_id") == room_id
        and _text(value.get("homepod_id"))
        and isinstance(value.get("policy_revision"), str)
        and len(value["policy_revision"]) == 64
        and type(value.get("start_volume_percent")) is int
        and 0 <= value["start_volume_percent"] <= 100
        and value.get("mode") in ("fresh_start", "same_session")
        and type(value.get("output_volume_percent")) is int
        and 0 <= value["output_volume_percent"] <= 100
        and type(value.get("output_selected")) is bool
        and (value["mode"] != "same_session" or value["output_selected"])
        and isinstance(binding, dict)
        and binding.get("ready") is True
        and _text(binding.get("room_id"))
        and (value["mode"] != "same_session" or binding["room_id"] == room_id)
        and all(_text(binding.get(key)) for key in ("incarnation", "registry"))
    )


def _rooms(data) -> list:
    rows = data.get("rooms") if isinstance(data, dict) else None
    if not isinstance(rows, list):
        raise SpeakersError("Invalid configured rooms")
    seen = set()
    for row in rows:
        if (
            not isinstance(row, dict)
            or not _text(row.get("id"))
            or row["id"] in seen
            or not isinstance(row.get("homepod_id"), str)
        ):
            raise SpeakersError("Invalid configured rooms")
        seen.add(row["id"])
    return rows

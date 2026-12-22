"""Retained owned-session MOVE through the shared canonical preparation seam."""

from .room_content import (
    _HEX32,
    _HEX64,
    RoomContent,
    _hex,
    valid_manager_result,
    valid_selected_receipt,
)


def valid_move_offer(value):
    return (
        isinstance(value, dict)
        and set(value)
        == {
            "schema",
            "offer_id",
            "binding_id",
            "native_incarnation",
            "policy_revision",
            "session_volume_percent",
            "expires_after_ms",
        }
        and value["schema"] == "podconnect.room_output_move_offer.v1"
        and all(_hex(value[k], _HEX32) for k in ("offer_id", "native_incarnation"))
        and all(_hex(value[k], _HEX64) for k in ("binding_id", "policy_revision"))
        and type(value["session_volume_percent"]) is int
        and 0 <= value["session_volume_percent"] <= 100
        and type(value["expires_after_ms"]) is int
        and 1 <= value["expires_after_ms"] <= 5000
    )


def valid_move_arguments(action, value):
    return action == "move_existing_session" and isinstance(value, dict) and not value


def valid_move_receipt(value, identity):
    return valid_selected_receipt(
        value,
        identity,
        accepted_key="accepted_room_move",
        operation_key="move_operation_id",
        volume_key="session_volume_percent",
        actions=("move_existing_session",),
        volume_valid=lambda volume: type(volume) is int and 0 <= volume <= 100,
    )


def valid_move_result(value, request, suffix):
    return valid_manager_result(
        value,
        request,
        suffix,
        namespace="room_move",
        accepted_key="accepted_room_move",
        operation_key="move_operation_id",
        volume_key="session_volume_percent",
        offer_key="move_offer",
        expected_volume=request["move_offer"]["session_volume_percent"],
    )


class RoomMove(RoomContent):
    """Only the purpose/wire differ; highwater and execution owner remain shared."""

    namespace = "room_move"
    offer_key = "move_offer"
    accepted_key = "accepted_room_move"
    operation_key = "move_operation_id"
    volume_key = "session_volume_percent"
    actions = ("move_existing_session",)
    retired_actions = ()
    staging_timeout = 8
    valid_offer = staticmethod(valid_move_offer)
    valid_arguments = staticmethod(valid_move_arguments)
    valid_result = staticmethod(valid_move_result)

    def _observed(self, entry_id):
        """While Spotify has asked for a pause in calls the account cannot be read, for hours at worst. The move is
        local, and Speakers offers one only for a session its own engine holds for exactly this account
        (roomMoveStateHandler), once and for five seconds. That offer is then the proof."""
        observed = super()._observed(entry_id)
        data = self.commands.data
        if observed.get("ok") or data.api.rate_limit_remaining() <= 0:
            return observed
        return {
            "ok": True,
            "local": True,
            "owner_epoch": data.coordinator.owner_epoch,
            "poll_sequence": data.coordinator.poll_sequence,
            "observation": {"source": "native_move_offer"},
        }

    async def _may_sound(self) -> None:
        """Music that already plays on our engine only changes room."""

    def expected_volume(self, request):
        return request["move_offer"]["session_volume_percent"]

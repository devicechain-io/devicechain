# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Device protocol types and JSON codecs. MQTT identity belongs to CONNECT."""

from __future__ import annotations

import json
import math
import re
from collections.abc import Mapping
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from typing import Literal, TypeAlias
from uuid import uuid4


def _token(value: str) -> str:
    # backend/core/core/token.go
    if not isinstance(value, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,127}", value):
        raise ValueError("invalid DeviceChain token")
    return value


@dataclass(frozen=True)
class Device:
    instance: str
    tenant: str
    token: str

    def __post_init__(self) -> None:
        for part in (self.instance, self.tenant, self.token):
            _token(part)

    def client_id(self, discriminator: str = "") -> str:
        if re.search(r"[.*>\s\x00]", discriminator):
            raise ValueError("invalid MQTT client ID discriminator")
        base = f"{self.instance}:{self.tenant}:{self.token}"
        return f"{base}:{discriminator}" if discriminator else base

    @property
    def events(self) -> str:
        return f"{self.instance}/{self.tenant}/devices/{self.token}/events"

    @property
    def commands(self) -> str:
        return f"{self.instance}/{self.tenant}/device-commands/{self.token}"

    @property
    def responses(self) -> str:
        return f"{self.instance}/{self.tenant}/command-responses/{self.token}"


@dataclass(frozen=True)
class Measurements:
    values: Mapping[str, str | float | int]


@dataclass(frozen=True)
class Alert:
    type: str
    level: int = 0
    message: str | None = None
    source: str | None = None


@dataclass(frozen=True)
class Location:
    """WGS84 degrees, ellipsoid elevation and both accuracies in m, speed in m/s.

    Leave vertical_accuracy out when the receiver reports a negative one (altitude unknown).
    """

    latitude: float
    longitude: float
    elevation: float | None = None
    accuracy: float | None = None
    speed: float | None = None
    heading: float | None = None
    vertical_accuracy: float | None = None


@dataclass(frozen=True)
class NewRelationship:
    relationship_type: str
    target_type: Literal["device", "asset", "area", "customer", "group"]
    target: str


Event: TypeAlias = Measurements | Alert | Location | NewRelationship


def _number(value: float) -> str:
    if type(value) is int:
        return str(value)
    if type(value) is not float or not math.isfinite(value):
        raise ValueError("expected a finite number")
    return format(Decimal(str(value)), "f")


def _entry(event: Measurements | Alert | Location) -> tuple[str, dict[str, object]]:
    if isinstance(event, Measurements):
        if not 1 <= len(event.values) <= 256:
            raise ValueError("send 1 to 256 measurements per event")
        values = {}
        for key, value in event.values.items():
            if not isinstance(key, str) or not key:
                raise ValueError("expected a measurement name")
            values[key] = value if isinstance(value, str) else _number(value)
        return "Measurement", {"measurements": values}

    if isinstance(event, Alert):
        if not isinstance(event.type, str) or not event.type:
            raise ValueError("expected an alert type")
        if type(event.level) is not int or not 0 <= event.level <= 2_147_483_647:
            raise ValueError("alert level must be a nonnegative 32-bit signed integer")
        entry: dict[str, object] = {"type": event.type, "level": event.level}
        for key, field in (("message", event.message), ("source", event.source)):
            if field is not None:
                if not isinstance(field, str):
                    raise ValueError(f"expected text for {key}")
                entry[key] = field
        return "Alert", entry

    if not isinstance(event, Location):
        raise TypeError("unsupported event")
    # Match validateLocationEntry in event-sources/processor/decoders.go.
    fix: dict[str, object] = {}
    for key, coordinate, low, high in (
        ("latitude", event.latitude, -90, 90),
        ("longitude", event.longitude, -180, 180),
        ("elevation", event.elevation, -99_999_999, 99_999_999),
        ("accuracy", event.accuracy, 0, 99_999_999),
        ("verticalAccuracy", event.vertical_accuracy, 0, 99_999_999),
        ("speed", event.speed, 0, 99_999_999),
        ("heading", event.heading, 0, 360),
    ):
        if coordinate is None and key not in ("latitude", "longitude"):
            continue
        if coordinate is None or not low <= coordinate <= high:
            raise ValueError(f"invalid {key}")
        if key == "heading" and coordinate >= 359.99995:
            raise ValueError("heading rounds to 360 degrees")
        fix[key] = _number(coordinate)
    return "Location", fix


# event-sources refuses a reading dated more than 366 days before it receives it, AFTER the
# broker has acknowledged the publish. Refuse a little earlier so a reading that waits in an
# application queue is never acknowledged and then dropped.
MAX_EVENT_AGE = timedelta(days=366) - timedelta(hours=1)


def _encode(body: object) -> bytes:
    return json.dumps(body, allow_nan=False, separators=(",", ":")).encode("utf-8")


def encode_event(device: Device, event: Event, *, occurred_time: datetime | None = None,
                 alt_id: str | None = None) -> bytes:
    when = occurred_time if occurred_time is not None else datetime.now(timezone.utc)
    if when.utcoffset() is None:
        raise ValueError("occurred_time must include a time zone")
    utc = when.astimezone(timezone.utc)
    if utc == datetime.min.replace(tzinfo=timezone.utc):
        raise ValueError("the zero instant is reserved")
    if utc < datetime.now(timezone.utc) - MAX_EVENT_AGE:
        raise ValueError("occurred_time is older than the platform accepts (366 days)")
    stamp = utc.isoformat().replace("+00:00", "Z")
    if alt_id is None:
        alt_id = str(uuid4())
    if not isinstance(alt_id, str) or not alt_id:
        raise ValueError("expected a nonempty alt_id")

    payload: dict[str, object]
    if isinstance(event, NewRelationship):
        if event.target_type not in ("device", "asset", "area", "customer", "group"):
            raise ValueError("unknown relationship target type")
        kind = "NewRelationship"
        payload = {"relationshipType": _token(event.relationship_type),
                   "targetType": event.target_type, "target": _token(event.target)}
    else:
        kind, entry = _entry(event)
        entry["occurredTime"] = stamp
        payload = {"entries": [entry]}
    return _encode({"device": device.token, "eventType": kind, "occurredTime": stamp,
                    "altId": alt_id, "payload": payload})


@dataclass(frozen=True)
class Command:
    """One delivered command. Non-integer numbers in ``payload`` arrive as ``Decimal``."""

    token: str
    name: str
    payload: object
    dispatch_nonce: str


@dataclass(frozen=True)
class Outcome:
    """Return the actual result of running a command. Payload may be any JSON value.

    A ``str`` payload is a literal string: the SDK JSON-encodes it, because the platform
    otherwise reads the text ``"false"`` or ``"42"`` back as a boolean or number. To send
    structured data pass the parsed value (``dict``, ``list``, number, ``bool``).
    """

    success: bool
    payload: object = None
    error: str | None = None

    def __post_init__(self) -> None:
        if type(self.success) is not bool:
            raise TypeError("success must be a bool")
        if self.error is not None and (self.success or not isinstance(self.error, str)):
            raise ValueError("only a failed command can carry an error string")


def _invalid_number(value: str) -> None:
    raise ValueError("non-JSON number")


def decode_command(device: Device, data: bytes) -> Command:
    # Decimal keeps every fractional digit; Python ints are already exact.
    body = json.loads(data.decode("utf-8"), parse_constant=_invalid_number, parse_float=Decimal)
    if not isinstance(body, dict) or body.get("deviceToken") != device.token:
        raise ValueError("expected a command for this device")
    for key in ("token", "name", "dispatchNonce"):
        if not isinstance(body.get(key), str) or not body[key]:
            raise ValueError(f"missing or invalid {key}")
    return Command(body["token"], body["name"], body.get("payload"), body["dispatchNonce"])


def encode_response(command: Command, outcome: Outcome) -> bytes:
    body: dict[str, object] = {
        "commandToken": command.token, "dispatchNonce": command.dispatch_nonce,
        "success": outcome.success,
    }
    if outcome.payload is not None:
        body["payload"] = (json.dumps(outcome.payload, allow_nan=False)
                           if isinstance(outcome.payload, str) else outcome.payload)
    if outcome.error is not None:
        body["error"] = outcome.error
    return _encode(body)

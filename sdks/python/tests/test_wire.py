# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Literal device protocol fixtures from the server tests under backend/."""

import json
import unittest
from decimal import Decimal
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch

from devicechain import Alert, Command, Location, Measurements, NewRelationship, Outcome
from devicechain.wire import Device, decode_command, encode_event, encode_response


class WireTests(unittest.TestCase):
    def test_client_ids(self):
        # core/messaging/mqtt_clientid_test.go, TestDeviceClientID
        self.assertEqual(Device("prod-1", "acme-corp", "sensor-001").client_id(),
                         "prod-1:acme-corp:sensor-001")
        device = Device("dc_2", "plant_07", "VIN_1HGCM82633A004352")
        self.assertEqual(device.client_id(), "dc_2:plant_07:VIN_1HGCM82633A004352")
        self.assertEqual(device.client_id("rx"), "dc_2:plant_07:VIN_1HGCM82633A004352:rx")
        for bad in ("a.b", "a b", "*", ">", "\x00"):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                device.client_id(bad)

    def test_unsafe_tokens(self):
        for bad in ("", "é", "-a", "a/b", "a:", "a.b", "#", "+", "a\n", "x" * 129):
            for index in range(3):
                args = ["inst", "acme", "d1"]
                args[index] = bad
                with self.subTest(args=args), self.assertRaises(ValueError):
                    Device(*args)

    def test_mqtt_topics(self):
        # core/messaging/device_events_test.go and stream_subject_test.go
        device = Device("inst", "acme", "d1")
        self.assertEqual(device.events, "inst/acme/devices/d1/events")
        self.assertEqual(device.commands, "inst/acme/device-commands/d1")
        device = Device("inst-1", "acme", "sensor-001")
        self.assertEqual(device.commands.replace("/", "."), "inst-1.acme.device-commands.sensor-001")
        self.assertEqual(device.responses, "inst-1/acme/command-responses/sensor-001")

    def test_event_fixtures(self):
        # services/event-sources/processor/decoders_equivalence_test.go, equivCases.
        # The SDK also sets altId and the same instant on entry and envelope.
        day = datetime.now(timezone.utc)
        stamp = f"{day.date()}T11:00:00Z"
        when = day.replace(hour=13, minute=0, second=0, microsecond=0,
                           tzinfo=timezone(timedelta(hours=2)))
        for event, kind, entry in [
            (Measurements({"temperature": 21.5}), "Measurement",
             {"measurements": {"temperature": "21.5"}}),
            (Location(33.749, -84.388, elevation=10, accuracy=3.5, speed=0, heading=359.9999),
             "Location", {"latitude": "33.749", "longitude": "-84.388", "elevation": "10",
                          "accuracy": "3.5", "speed": "0", "heading": "359.9999"}),
            (Location(1, 2, 3, 4, 5, 6, 0.35), "Location",
             {"latitude": "1", "longitude": "2", "elevation": "3", "accuracy": "4",
              "verticalAccuracy": "0.35", "speed": "5", "heading": "6"}),
            (Location(0, 0), "Location", {"latitude": "0", "longitude": "0"}),
            (Alert("overheat", 3, "hot", "s1"), "Alert",
             {"type": "overheat", "level": 3, "message": "hot", "source": "s1"}),
            (Alert("t", 2147483647), "Alert", {"type": "t", "level": 2147483647}),
        ]:
            with self.subTest(kind=kind):
                data = encode_event(Device("i", "t", "dev-1"), event, occurred_time=when, alt_id="x")
                self.assertEqual(json.loads(data), {
                    "device": "dev-1", "eventType": kind, "occurredTime": stamp, "altId": "x",
                    "payload": {"entries": [{**entry, "occurredTime": stamp}]},
                })

    def test_relationship_has_no_entries(self):
        event = NewRelationship("member", "group", "building-7-sensors")
        data = json.loads(encode_event(Device("i", "t", "d"), event))
        self.assertEqual(data["eventType"], "NewRelationship")
        self.assertEqual(data["payload"], {"relationshipType": "member", "targetType": "group",
                                           "target": "building-7-sensors"})

    def test_precision_and_retries(self):
        device = Device("i", "t", "dev-1")
        when = datetime.now(timezone.utc).replace(hour=11, minute=59, second=0, microsecond=123456)
        event = Measurements({"a": "2.50", "b": 9007199254740993, "c": 1e-8})
        first = encode_event(device, event, occurred_time=when)
        data = json.loads(first)
        self.assertEqual(data["occurredTime"], f"{when.date()}T11:59:00.123456Z")
        self.assertEqual(data["payload"]["entries"][0]["measurements"],
                         {"a": "2.50", "b": "9007199254740993", "c": "0.00000001"})
        self.assertTrue(data["altId"])
        self.assertEqual(first, encode_event(device, event, occurred_time=when, alt_id=data["altId"]))
        self.assertNotEqual(first, encode_event(device, event, occurred_time=when))
        with self.assertRaises(ValueError):
            encode_event(device, event, occurred_time=when.replace(tzinfo=None))

    def test_decoder_boundaries(self):
        device = Device("i", "t", "dev-1")
        encode_event(device, Measurements({str(i): i for i in range(256)}))
        for event in (
            Measurements({}), Measurements({str(i): i for i in range(257)}),
            Measurements({"a": float("inf")}), Measurements({"a": False}),
            Alert(""), Alert("t", -1), Alert("t", 2147483648), Alert("t", True),
            Alert("t", "3"), Alert("t", 1.0), Location(91, 0), Location(1, 181),
            Location(float("nan"), 1), Location(0, 0, heading=359.99995),
            Location(0, 0, elevation=100000000), Location(0, 0, accuracy=-1),
            Location(0, 0, vertical_accuracy=-1),
        ):
            with self.subTest(event=event), self.assertRaises(ValueError):
                encode_event(device, event)

    def test_commands(self):
        # sims/dc-simulator/cmdreceiver/handler_test.go, boostFrame
        command = decode_command(Device("i1", "t1", "probe-1"),
                                 b'{"token":"cmd-1","deviceToken":"probe-1","name":"boost-cooling",'
                                 b'"payload":{"minutes":15},"dispatchNonce":"n-1"}')
        self.assertEqual(command, Command("cmd-1", "boost-cooling", {"minutes": 15}, "n-1"))
        self.assertEqual(json.loads(encode_response(command, Outcome(False, error="busy"))),
                         {"commandToken": "cmd-1", "dispatchNonce": "n-1",
                          "success": False, "error": "busy"})

    def test_json_response_payload(self):
        # services/command-delivery/processor/contract_test.go, TestResponsePayloadMayBeAnyJSONValue
        for value in ({"ok": True, "n": [1, 2]}, [1, "two", None], 42.5, False):
            data = encode_response(Command("c", "reset", None, "n"), Outcome(True, value))
            self.assertEqual(json.loads(data), {"commandToken": "c", "dispatchNonce": "n",
                                                "success": True, "payload": value})

    def test_command_numbers_are_exact(self):
        command = decode_command(Device("i1", "t1", "probe-1"),
                                 b'{"token":"c","deviceToken":"probe-1","name":"n","dispatchNonce":"x",'
                                 b'"payload":{"setpoint":0.1234567890123456789,'
                                 b'"big":12345678901234567890123,"tiny":1E-30,"whole":2.0}}')
        self.assertEqual(command.payload["setpoint"], Decimal("0.1234567890123456789"))
        self.assertEqual(command.payload["big"], 12345678901234567890123)
        self.assertEqual(command.payload["tiny"], Decimal("1E-30"))
        self.assertEqual(command.payload["whole"], Decimal("2.0"))

    def test_string_payload_stays_a_string(self):
        # The platform unwraps a top-level JSON string and stores its text as JSON when it
        # parses (command-delivery responsePayloadText, rdb.JSONTextOf), so a literal string
        # must reach it JSON-encoded.
        def stored(data):
            payload = json.loads(data)["payload"]
            if isinstance(payload, str):
                try:
                    return json.loads(payload)
                except ValueError:
                    return payload
            return payload

        for value in ("false", "null", "42", '{"a":1}', "[1]", "hello", "", '"q"', "rebooting in 5s"):
            with self.subTest(value=value):
                data = encode_response(Command("c", "reset", None, "n"), Outcome(True, value))
                self.assertEqual(stored(data), value)
        for value in ({"ok": 1}, [1], 42.5, False, True):
            data = encode_response(Command("c", "reset", None, "n"), Outcome(True, value))
            self.assertEqual(stored(data), value)

    def test_event_age_matches_shared_boundaries(self):
        device = Device("i1", "t1", "probe-1")
        now = datetime(2026, 10, 1, tzinfo=timezone.utc)

        class FixedDatetime(datetime):
            @classmethod
            def now(cls, tz):
                return now.astimezone(tz)

        root = Path(__file__).resolve().parents[3]
        fixtures = root / "backend/core/eventtime/testdata/age-boundaries.json"
        cases = json.loads(fixtures.read_text(encoding="utf-8"))
        self.assertTrue(cases)
        with patch("devicechain.wire.datetime", FixedDatetime):
            for case in cases:
                when = now - timedelta(seconds=case["ageSeconds"])
                for event in (Measurements({"n": 1}), Location(1, 2)):
                    with self.subTest(case=case["name"], event=type(event).__name__):
                        if case["sdkAccepts"]:
                            encode_event(device, event, occurred_time=when)
                        else:
                            with self.assertRaisesRegex(ValueError, "older than"):
                                encode_event(device, event, occurred_time=when)

    def test_incomplete_or_misaddressed_commands(self):
        device = Device("i1", "t1", "probe-1")
        valid = {"token": "cmd-9", "deviceToken": "probe-1", "name": "reset", "dispatchNonce": "nonce-42"}
        for key in valid:
            for value in (None, "", 42):
                with self.subTest(key=key), self.assertRaises(ValueError):
                    decode_command(device, json.dumps({**valid, key: value}).encode())
        for bad in (b"bad", b"[]", b"\xff", json.dumps({**valid, "deviceToken": "other"}).encode()):
            with self.assertRaises(ValueError):
                decode_command(device, bad)

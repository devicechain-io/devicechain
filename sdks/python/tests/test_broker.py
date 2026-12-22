# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Opt-in smoke test for a dedicated DeviceChain test device."""

import json
import os
import ssl
import unittest
from datetime import datetime, timedelta, timezone
from time import monotonic, sleep
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen
from uuid import uuid4

from devicechain import DeviceClient, Measurements, Outcome


STORED_EVENT = """
query StoredEvent($criteria: EventSearchCriteria!) {
    events(criteria: $criteria) { results { altId } }
}
"""

CREATE_COMMAND = """
mutation SmokeCommand($request: CommandCreateRequest!) {
    createCommand(request: $request) { command { token } }
}
"""

COMMAND_STATUS = """
query SmokeCommandStatus($tokens: [String!]!) {
    commandsByToken(tokens: $tokens) { status respondedTime responsePayload }
}
"""

TERMINAL_STATUSES = {"SUCCESSFUL", "FAILED", "TIMEOUT", "EXPIRED", "CANCELLED"}


@unittest.skipUnless(os.getenv("DEVICECHAIN_MQTT_HOST"),
                     "set DEVICECHAIN_MQTT_HOST to run the live broker smoke test")
class BrokerTests(unittest.TestCase):
    def setUp(self):
        self.base_url = os.environ["DEVICECHAIN_API_URL"].rstrip("/")
        url = urlsplit(self.base_url)
        self.assertTrue(url.scheme == "https" and url.hostname and url.username is None
                        and not url.path and not url.query and not url.fragment,
                        "DEVICECHAIN_API_URL must be an HTTPS origin without credentials")
        self.api_token = os.environ["DEVICECHAIN_API_TOKEN"]
        self.api_tls = ssl.create_default_context(cafile=os.getenv("DEVICECHAIN_API_CA_FILE"))

    def graphql(self, area, query, variables):
        request = Request(
            f"{self.base_url}/api/{area}/graphql",
            data=json.dumps({"query": query, "variables": variables}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        request.add_unredirected_header("Authorization", f"Bearer {self.api_token}")
        try:
            with urlopen(request, context=self.api_tls, timeout=10) as response:
                result = json.load(response)
        except HTTPError as error:
            raise AssertionError(f"{area} GraphQL returned HTTP {error.code}") from None
        except (OSError, ValueError):
            raise AssertionError(f"{area} GraphQL request or JSON decoding failed") from None
        self.assertTrue(isinstance(result, dict) and not result.get("errors")
                        and isinstance(result.get("data"), dict),
                        f"{area} GraphQL returned errors or no data")
        return result["data"]

    def poll(self, read, failure):
        deadline = monotonic() + 60
        while monotonic() < deadline:
            result = read()
            if result:
                return result
            sleep(1)
        self.fail(failure)

    def test_stored_event_and_command_round_trip(self):
        env = os.environ
        device_token = env["DEVICECHAIN_DEVICE"]
        command_name = env["DEVICECHAIN_COMMAND_NAME"]
        event_alt_id = str(uuid4())
        command_token = str(uuid4())
        response_payload = {"smoke": command_token}

        def on_command(command):
            if command.token == command_token and command.name == command_name:
                return Outcome(True, payload=response_payload)
            return Outcome(False, error="unexpected smoke test command")

        def completed_command():
            result = self.graphql("command-delivery", COMMAND_STATUS, {"tokens": [command_token]})
            return next((row for row in result["commandsByToken"]
                         if row["status"] in TERMINAL_STATUSES), None)

        with DeviceClient(
            env["DEVICECHAIN_MQTT_HOST"], env["DEVICECHAIN_INSTANCE"],
            env["DEVICECHAIN_TENANT"], device_token,
            port=int(env.get("DEVICECHAIN_MQTT_PORT", "1883")),
            access_token=env.get("DEVICECHAIN_ACCESS_TOKEN"),
            cert_file=env.get("DEVICECHAIN_CERT_FILE"), key_file=env.get("DEVICECHAIN_KEY_FILE"),
            ca_file=env.get("DEVICECHAIN_CA_FILE"),
            on_command=on_command,
        ) as device:
            self.assertTrue(device.ready)
            occurred_at = datetime.now(timezone.utc).replace(microsecond=0)
            criteria = {
                "deviceToken": device_token, "eventTypes": [2],
                "startTime": occurred_at.isoformat(), "pageNumber": 1, "pageSize": 100,
                "includeTotal": False,
            }
            device.publish_event(Measurements({"temperature": 21.5}),
                                 occurred_time=occurred_at, alt_id=event_alt_id)

            def stored_event():
                events = self.graphql("event-management", STORED_EVENT, {"criteria": criteria})
                return any(row["altId"] == event_alt_id for row in events["events"]["results"])

            self.poll(stored_event, "the published event did not appear in the event store")

            expires_at = datetime.now(timezone.utc) + timedelta(minutes=2)
            result = self.graphql("command-delivery", CREATE_COMMAND, {"request": {
                "token": command_token, "deviceToken": device_token, "name": command_name,
                "expiresAt": expires_at.isoformat(timespec="seconds"),
            }})
            command = result["createCommand"]["command"]
            self.assertTrue(command and command["token"] == command_token,
                            "the platform did not accept the smoke test command")
            completed = self.poll(completed_command, "the command did not reach a terminal state")
            self.assertTrue(completed["status"] == "SUCCESSFUL" and completed["respondedTime"],
                            "the platform did not record a successful device response")
            self.assertTrue(completed["responsePayload"] is not None,
                            "the recorded response has no payload")
            try:
                actual_payload = json.loads(completed["responsePayload"])
            except ValueError:
                raise AssertionError("the recorded response payload is invalid JSON") from None
            self.assertTrue(actual_payload == response_payload,
                            "the recorded response payload does not match the device response")
        self.assertFalse(device.ready)

# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Opt-in smoke test for a dedicated DeviceChain test device."""

import os
import unittest

from devicechain import DeviceClient, Measurements, Outcome


@unittest.skipUnless(os.getenv("DEVICECHAIN_MQTT_HOST"),
                     "set DEVICECHAIN_MQTT_HOST to run the live TLS broker test")
class BrokerTests(unittest.TestCase):
    def test_subscription_and_publish(self):
        env = os.environ
        with DeviceClient(
            env["DEVICECHAIN_MQTT_HOST"], env["DEVICECHAIN_INSTANCE"],
            env["DEVICECHAIN_TENANT"], env["DEVICECHAIN_DEVICE"],
            port=int(env.get("DEVICECHAIN_MQTT_PORT", "1883")),
            access_token=env.get("DEVICECHAIN_ACCESS_TOKEN"),
            cert_file=env.get("DEVICECHAIN_CERT_FILE"), key_file=env.get("DEVICECHAIN_KEY_FILE"),
            ca_file=env.get("DEVICECHAIN_CA_FILE"),
            on_command=lambda command: Outcome(False, error="test device"),
        ) as device:
            self.assertTrue(device.ready)
            device.publish_event(Measurements({"temperature": 21.5}))
        self.assertFalse(device.ready)

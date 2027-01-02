# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Drive Paho's callback sequence without a socket or broker."""

import json
import ssl
import sys
import unittest
from queue import Queue
from threading import Event
from types import SimpleNamespace
from unittest.mock import Mock, patch

from devicechain import DeviceClient, Measurements, Outcome

OK = SimpleNamespace(is_failure=False)
REFUSED = SimpleNamespace(is_failure=True)
TOPIC = "i1/plant_07/device-commands/probe-1"
# backend/sims/dc-simulator/cmdreceiver/handler_test.go
BOOST = {"token": "cmd-1", "deviceToken": "probe-1", "name": "boost-cooling",
         "payload": {"minutes": 15}, "dispatchNonce": "n-1"}


class ClientTests(unittest.TestCase):
    def setUp(self):
        self.mqtt = Mock()
        self.mqtt.subscribe.return_value = (0, 12)
        self.mqtt.loop_start.side_effect = self.grant
        self.published = Queue()
        self.info = Mock(rc=0)
        self.info.is_published.return_value = True
        self.mqtt.publish.side_effect = self.publish
        module = SimpleNamespace(Client=Mock(return_value=self.mqtt), MQTTv311=4)
        enums = SimpleNamespace(CallbackAPIVersion=SimpleNamespace(VERSION2=2))
        self.factory = module.Client
        modules = patch.dict(sys.modules, {"paho.mqtt.client": module, "paho.mqtt.enums": enums})
        modules.start()
        self.addCleanup(modules.stop)
        self.handler = Mock(return_value=Outcome(True, {"ok": True}))

    def publish(self, topic, data, *, qos, retain):
        self.published.put((topic, json.loads(data), qos, retain))
        return self.info

    def client(self, *, tenant="plant_07", timeout=1, **credentials):
        device = DeviceClient("broker.example", "i1", tenant, "probe-1",
                              on_command=self.handler, timeout=timeout,
                              **(credentials or {"access_token": "tok-abc"}))
        self.addCleanup(device.close)
        return device

    def grant(self):
        self.mqtt.on_connect(self.mqtt, None, None, OK, None)
        self.mqtt.on_subscribe(self.mqtt, None, 12, [OK], None)
        return 0

    def drop(self):
        self.mqtt.on_disconnect(self.mqtt, None, None, REFUSED, None)

    def deliver(self, body=BOOST, topic=TOPIC):
        message = SimpleNamespace(topic=topic, payload=json.dumps(body).encode())
        self.mqtt.on_message(self.mqtt, None, message)

    def test_timeout_names_the_failed_connection_attempt(self):
        # A wrong CA or host name never reaches CONNACK; paho only retries.
        def fail():
            try:
                raise ssl.SSLCertVerificationError("certificate verify failed")
            except OSError:
                self.mqtt.on_connect_fail(self.mqtt, None)
            return 0

        self.mqtt.loop_start.side_effect = fail
        device = self.client(timeout=0.05)
        with self.assertLogs("devicechain.client", "WARNING"), \
                self.assertRaisesRegex(TimeoutError, "attempt failed: .*certificate verify failed"):
            device.connect()

    def test_token_tls_and_shutdown(self):
        # services/device-management/processor/callout_test.go, TestParseDeviceCredential
        device = self.client()
        self.mqtt.connect_async.assert_not_called()
        self.factory.assert_called_once_with(2, client_id="i1:plant_07:probe-1",
                                             protocol=4, clean_session=False)
        self.mqtt.username_pw_set.assert_called_once_with("plant_07:tok-abc", "")
        tls = self.mqtt.tls_set_context.call_args.args[0]
        self.assertEqual(tls.verify_mode, ssl.CERT_REQUIRED)
        self.assertTrue(tls.check_hostname)
        with device:
            self.mqtt.connect_async.assert_called_once_with("broker.example", 1883, keepalive=60)
            self.mqtt.reconnect_delay_set.assert_called_once_with(min_delay=1, max_delay=60)
            self.mqtt.subscribe.assert_called_once_with(TOPIC, qos=1)
            device.publish_event(Measurements({"temperature": 21.5}))
            topic, body, qos, retain = self.published.get_nowait()
            self.assertEqual((topic, qos, retain), ("i1/plant_07/devices/probe-1/events", 1, False))
            self.assertEqual(body["device"], "probe-1")
            self.assertFalse(any(key.startswith("credential") for key in body))
            self.info.wait_for_publish.assert_called_once_with(timeout=1)
        device.close()
        self.assertFalse(device.ready)
        self.assertFalse(device._worker.is_alive())
        self.mqtt.disconnect.assert_called_once()
        self.mqtt.loop_stop.assert_called_once()
        with self.assertRaises(RuntimeError):
            device.connect()

    @patch("devicechain.client.ssl.create_default_context")
    def test_certificate(self, context):
        self.client(tenant="acme-corp", ca_file="ca.pem", cert_file="leaf.pem",
                    key_file="key.pem", key_password="phrase")
        context.assert_called_once_with(cafile="ca.pem")
        args, kwargs = context.return_value.load_cert_chain.call_args
        self.assertEqual(args, ("leaf.pem", "key.pem"))
        self.assertEqual(kwargs["password"](), "phrase")
        self.mqtt.username_pw_set.assert_called_once_with("acme-corp:@x509", None)
        self.mqtt.tls_set_context.assert_called_once_with(context.return_value)

    @patch("devicechain.client.ssl.create_default_context")
    def test_reject_ambiguous_credentials(self, context):
        for credentials in ({"access_token": ""}, {"access_token": "@x509"},
                            {"cert_file": "only"}, {"access_token": "t", "key_file": "k"}):
            with self.subTest(credentials=credentials), self.assertRaises(ValueError):
                self.client(**credentials)
        self.factory.assert_not_called()

    def test_refused_connect(self):
        def refused():
            self.mqtt.on_connect(self.mqtt, None, None, REFUSED, None)
            return 0

        self.mqtt.loop_start.side_effect = refused
        with self.assertRaisesRegex(ConnectionError, "connection refused"):
            self.client().connect()
        self.mqtt.subscribe.assert_not_called()
        self.mqtt.loop_stop.assert_called_once()

    def test_refused_suback(self):
        def refused():
            self.mqtt.on_connect(self.mqtt, None, None, OK, None)
            self.mqtt.on_subscribe(self.mqtt, None, 12, [REFUSED], None)
            return 0

        self.mqtt.loop_start.side_effect = refused
        with self.assertLogs("devicechain"), self.assertRaisesRegex(ConnectionError, "subscription"):
            self.client().connect()
        self.mqtt.loop_stop.assert_called_once()

    def test_wrong_suback_times_out(self):
        def wrong_mid():
            self.mqtt.on_connect(self.mqtt, None, None, OK, None)
            self.mqtt.on_subscribe(self.mqtt, None, 99, [OK], None)
            return 0

        self.mqtt.loop_start.side_effect = wrong_mid
        with self.assertRaises(TimeoutError):
            self.client(timeout=0.01).connect()
        self.mqtt.loop_stop.assert_called_once()

    def test_reconnect_requires_fresh_grant(self):
        with self.client() as device:
            self.drop()
            self.assertFalse(device.ready)
            with self.assertRaises(ConnectionError):
                device.publish_event(Measurements({"n": 1}))
            self.mqtt.subscribe.return_value = (0, 15)
            self.mqtt.on_connect(self.mqtt, None, None, OK, None)
            self.assertEqual(self.mqtt.subscribe.call_count, 2)
            self.assertFalse(device.ready)
            self.mqtt.on_subscribe(self.mqtt, None, 12, [OK], None)
            self.assertFalse(device.ready)
            self.mqtt.on_subscribe(self.mqtt, None, 15, [OK], None)
            self.assertTrue(device.ready)

    def test_publish_needs_puback(self):
        with self.client() as device:
            self.info.is_published.return_value = False
            with self.assertRaises(TimeoutError):
                device.publish_event(Measurements({"n": 1}))
            self.info.rc = 4
            with self.assertRaises(ConnectionError):
                device.publish_event(Measurements({"n": 2}))

    def test_unconfirmed_response_retried_once_per_grant(self):
        failed = Event()

        def fail_once(*args, **kwargs):
            failed.set()
            raise ConnectionError("lost publish")

        self.mqtt.publish.side_effect = fail_once
        with self.assertLogs("devicechain"), self.client():
            self.deliver()
            self.assertTrue(failed.wait(2))
            self.mqtt.publish.side_effect = self.publish
            self.drop()
            self.grant()
            self.assertEqual(self.published.get(timeout=2)[1]["dispatchNonce"], "n-1")
            self.drop()
            self.grant()
            self.deliver({**BOOST, "dispatchNonce": "n-2"})
            self.assertEqual(self.published.get(timeout=2)[1]["dispatchNonce"], "n-2")
            self.handler.assert_called_once()

    def test_command_history_is_bounded_and_copies_results(self):
        payload = {"value": 3}
        self.handler.return_value = Outcome(True, payload)
        with patch("devicechain.client._CAPACITY", 2), self.client():
            # The first repeat sees the snapshot, the second follows eviction.
            for token, expected in [("a", 3), ("b", 4), ("a", 3), ("c", 4), ("a", 4)]:
                self.deliver({**BOOST, "token": token})
                result = self.published.get(timeout=2)[1]
                self.assertEqual(result["payload"]["value"], expected)
                payload["value"] = 4
            self.assertEqual(self.handler.call_count, 4)

    def block_handler(self):
        started, release = Event(), Event()

        def handle(command):
            started.set()
            release.wait(5)
            return Outcome(True, {"token": command.token})

        self.handler.side_effect = handle
        return started, release

    def test_repeat_of_running_command_answers_with_newest_nonce(self):
        started, release = self.block_handler()
        with self.client():
            self.deliver()
            self.assertTrue(started.wait(2))
            self.deliver({**BOOST, "dispatchNonce": "n-2"})
            release.set()
            self.assertEqual(self.published.get(timeout=2)[1]["dispatchNonce"], "n-2")
            self.handler.assert_called_once()
            self.assertTrue(self.published.empty())

    def test_repeats_of_queued_command_coalesce_and_keep_newest(self):
        started, release = self.block_handler()
        with patch("devicechain.client._CAPACITY", 2), self.client():
            self.deliver()
            self.assertTrue(started.wait(2))
            for n in range(1, 6):
                self.deliver({**BOOST, "token": "cmd-b", "dispatchNonce": f"b-{n}"})
            self.deliver({**BOOST, "token": "cmd-c", "dispatchNonce": "c-1"})
            release.set()
            answers = {}
            for _ in range(3):
                body = self.published.get(timeout=2)[1]
                answers[body["commandToken"]] = body["dispatchNonce"]
            self.assertEqual(answers, {"cmd-1": "n-1", "cmd-b": "b-5", "cmd-c": "c-1"})
            self.assertEqual(self.handler.call_count, 3)

    def test_close_does_not_start_a_queued_command(self):
        started, release = self.block_handler()
        device = self.client()
        device.connect()
        self.deliver()
        self.assertTrue(started.wait(2))
        self.deliver({**BOOST, "token": "cmd-2"})
        release.set()
        device.close()
        self.assertLessEqual(self.handler.call_count, 2)
        self.assertFalse(device._worker.is_alive())

    def test_handler_can_close_its_session(self):
        stopped = Event()
        device = self.client()

        def stop(command):
            device.close()
            stopped.set()
            return Outcome(True)

        self.handler.side_effect = stop
        device.connect()
        self.deliver()
        self.assertTrue(stopped.wait(2))
        device._worker.join(2)
        self.assertFalse(device._worker.is_alive())
        self.mqtt.publish.assert_not_called()

    def test_duplicate_during_handler_and_reconnect(self):
        started, release, finished = Event(), Event(), Event()

        def handle(command):
            started.set()
            release.wait(2)
            finished.set()
            return Outcome(True, {"ok": True})

        self.handler.side_effect = handle
        with self.client():
            self.deliver()
            self.assertTrue(started.wait(2))
            self.deliver({**BOOST, "dispatchNonce": "n-2"})
            self.drop()
            release.set()
            self.assertTrue(finished.wait(2))
            self.assertTrue(self.published.empty())
            self.grant()
            # The repeat coalesced onto the running command: one answer, the newest nonce.
            for nonce in ("n-2",):
                self.assertEqual(self.published.get(timeout=2), (
                    "i1/plant_07/command-responses/probe-1",
                    {"commandToken": "cmd-1", "dispatchNonce": nonce,
                     "success": True, "payload": {"ok": True}}, 1, False,
                ))
            self.assertTrue(self.published.empty())
            self.handler.assert_called_once()
            self.assertEqual(self.handler.call_args.args[0].payload, {"minutes": 15})

    def test_bad_frames_and_handler_failure(self):
        self.handler.side_effect = [RuntimeError("private details"), Outcome(False, error="jammed")]
        with self.client(), self.assertLogs("devicechain"):
            self.deliver(topic="i1/plant_07/device-commands/other")
            self.deliver({**BOOST, "deviceToken": "other"})
            self.deliver({**BOOST, "dispatchNonce": ""})
            self.deliver()
            self.deliver({**BOOST, "token": "cmd-2"})
            for token, error in (("cmd-1", "command handler failed"), ("cmd-2", "jammed")):
                self.assertEqual(self.published.get(timeout=2)[1], {
                    "commandToken": token, "dispatchNonce": "n-1", "success": False, "error": error,
                })
            self.assertEqual(self.handler.call_count, 2)

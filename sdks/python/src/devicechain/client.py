# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""A single-device, persistent MQTT session."""

from __future__ import annotations

import logging
import math
import ssl
import sys
from collections import OrderedDict
from collections.abc import Callable
from copy import deepcopy
from dataclasses import replace
from datetime import datetime
from threading import Condition, Thread, current_thread
from types import TracebackType
from typing import TYPE_CHECKING

from .wire import Command, Device, Event, Outcome, decode_command, encode_event, encode_response

if TYPE_CHECKING:
    from paho.mqtt.client import Client, MQTTMessage
    from paho.mqtt.reasoncodes import ReasonCode

_log = logging.getLogger(__name__)
_CAPACITY = 256


def _new_client(client_id: str) -> Client:
    from paho.mqtt.client import Client, MQTTv311
    from paho.mqtt.enums import CallbackAPIVersion

    return Client(CallbackAPIVersion.VERSION2, client_id=client_id,
                  protocol=MQTTv311, clean_session=False)


class DeviceClient:
    """A single-use TLS session. Enter it as a context manager or call connect and close.

    Supply either an access token or a PEM certificate and key. The command callback
    runs serially on a worker thread, independent of MQTT keepalives and acknowledgements.
    """

    def __init__(
        self,
        host: str,
        instance: str,
        tenant: str,
        device: str,
        *,
        on_command: Callable[[Command], Outcome],
        access_token: str | None = None,
        cert_file: str | None = None,
        key_file: str | None = None,
        key_password: str | None = None,
        ca_file: str | None = None,
        port: int = 1883,
        discriminator: str = "",
        timeout: float = 30,
    ) -> None:
        if not host or "://" in host or not 1 <= port <= 65535:
            raise ValueError("supply a broker hostname and a separate port")
        if not math.isfinite(timeout) or timeout <= 0:
            raise ValueError("timeout must be positive and finite")
        if not callable(on_command):
            raise TypeError("on_command must be callable")
        self._device = Device(instance, tenant, device)
        client_id = self._device.client_id(discriminator)
        context = ssl.create_default_context(cafile=ca_file)
        password: str | None
        if access_token is not None:
            if not access_token or access_token == "@x509" or "\x00" in access_token:
                raise ValueError("invalid device access token")
            if cert_file is not None or key_file is not None or key_password is not None:
                raise ValueError("supply only one device credential")
            username, password = f"{tenant}:{access_token}", ""
        else:
            if not cert_file or not key_file:
                raise ValueError("supply an access token or both PEM files")
            # A callback prevents OpenSSL prompting on stdin for an encrypted key.
            context.load_cert_chain(cert_file, key_file, password=lambda: key_password or "")
            username, password = f"{tenant}:@x509", None

        self._host, self._port, self._timeout = host, port, timeout
        self._handler = on_command
        self._state = Condition()
        self._started = self._closed = self._ready = False
        self._grant = 0
        self._failure: str | None = None
        self._attempt_error: str | None = None
        self._subscription: int | None = None
        self._commands: OrderedDict[str, Command] = OrderedDict()
        self._running: str | None = None
        self._running_nonce = ""
        self._worker = Thread(target=self._run_commands, name="devicechain-commands", daemon=True)

        self._mqtt = _new_client(client_id)
        self._mqtt.tls_set_context(context)
        self._mqtt.username_pw_set(username, password)
        self._mqtt.reconnect_delay_set(min_delay=1, max_delay=60)
        self._mqtt.max_queued_messages_set(_CAPACITY)
        self._mqtt.on_connect = self._on_connect
        self._mqtt.on_connect_fail = self._on_connect_fail
        self._mqtt.on_subscribe = self._on_subscribe
        self._mqtt.on_disconnect = self._on_disconnect
        self._mqtt.on_message = self._on_message

    @property
    def ready(self) -> bool:
        """True only after the current connection's command SUBACK."""
        with self._state:
            return self._ready

    def connect(self) -> None:
        """Start the network loop and wait for a confirmed command subscription."""
        starting = False
        try:
            with self._state:
                if self._started or self._closed:
                    raise RuntimeError("create a new client for another session")
                self._started = starting = True
                self._worker.start()
                self._mqtt.connect_async(self._host, self._port, keepalive=60)
                if self._mqtt.loop_start() != 0:
                    raise ConnectionError("could not start the MQTT network loop")
            self.wait_ready()
        except BaseException:
            if starting:
                self.close()
            raise

    def wait_ready(self) -> None:
        """Wait up to timeout seconds for the initial grant or a reconnect."""
        with self._state:
            if not self._started:
                raise RuntimeError("call connect first")
            if not self._state.wait_for(
                lambda: self._ready or self._closed or self._failure is not None, self._timeout
            ):
                message = "MQTT command subscription not confirmed"
                if self._attempt_error:
                    message += f"; the last connection attempt failed: {self._attempt_error}"
                raise TimeoutError(message)
            if not self._ready:
                raise ConnectionError(self._failure or "session closed")

    def _on_connect_fail(self, client: Client, userdata: object) -> None:
        # Paho calls this from the except block of a failed TCP or TLS attempt and passes
        # no reason, so read it from there. It is retried, so keep it for wait_ready.
        error = sys.exc_info()[1]
        with self._state:
            self._attempt_error = str(error) if error else None
        _log.warning("MQTT connection attempt failed: %s", error)

    def _on_connect(self, client: Client, userdata: object, flags: object,
                    reason: ReasonCode, properties: object) -> None:
        with self._state:
            self._ready = False
            self._subscription = None
            self._attempt_error = None
            if self._closed:
                return
            if reason.is_failure:
                self._failure = f"MQTT connection refused: {reason}"
            else:
                rc, mid = client.subscribe(self._device.commands, qos=1)
                if rc or mid is None:
                    self._failure = "could not subscribe to device commands"
                else:
                    self._failure = None
                    self._subscription = mid
            self._state.notify_all()

    def _on_subscribe(self, client: Client, userdata: object, mid: int,
                      reasons: list[ReasonCode], properties: object) -> None:
        with self._state:
            if self._closed or mid != self._subscription:
                return
            self._subscription = None
            self._ready = len(reasons) == 1 and not reasons[0].is_failure
            if self._ready:
                self._grant += 1
            else:
                self._failure = "broker refused the command subscription"
                _log.error(self._failure)
            self._state.notify_all()

    def _on_disconnect(self, client: Client, userdata: object, flags: object,
                       reason: ReasonCode, properties: object) -> None:
        with self._state:
            self._ready = False
            self._subscription = None
            self._state.notify_all()

    def publish_event(self, event: Event, *, occurred_time: datetime | None = None,
                      alt_id: str | None = None) -> None:
        """Wait for MQTT PUBACK. Reuse both time and alt_id for application retries."""
        data = encode_event(self._device, event, occurred_time=occurred_time, alt_id=alt_id)
        self._publish(self._device.events, data)

    def _publish(self, topic: str, data: bytes) -> None:
        if not self.ready:
            raise ConnectionError("device is not subscribed")
        info = self._mqtt.publish(topic, data, qos=1, retain=False)
        if info.rc:
            raise ConnectionError(f"MQTT publish failed ({info.rc})")
        info.wait_for_publish(timeout=self._timeout)
        if not info.is_published():
            raise TimeoutError("MQTT publish not acknowledged")

    def _on_message(self, client: Client, userdata: object, message: MQTTMessage) -> None:
        if message.topic != self._device.commands:
            return
        try:
            command = decode_command(self._device, bytes(message.payload))
        except (ValueError, RecursionError):
            _log.warning("ignoring malformed or misaddressed command")
            return
        with self._state:
            if self._closed or self._failure:
                return
            if command.token == self._running:
                # A redispatch of the running command carries the nonce the platform now
                # expects; the answer, when it comes, echoes the newest one.
                self._running_nonce = command.dispatch_nonce
            elif command.token in self._commands:
                self._commands[command.token] = command  # keep the place, newest delivery
            elif len(self._commands) >= _CAPACITY:
                _log.warning("device command queue full, skipping delivery")
                return
            else:
                self._commands[command.token] = command
            self._state.notify_all()

    def _run_commands(self) -> None:
        # A single worker owns the history. A duplicate queued during execution
        # sees the saved result, but must answer with its own dispatch nonce.
        history: OrderedDict[str, Outcome] = OrderedDict()
        # At most one failed response per token. Try each once per fresh grant,
        # even when there are no further commands to wake the worker.
        pending: OrderedDict[str, tuple[int, bytes]] = OrderedDict()

        def has_retry() -> bool:
            return bool(pending) and next(iter(pending.values()))[0] < self._grant

        while True:
            with self._state:
                self._state.wait_for(
                    lambda: self._closed or (self._ready and (bool(self._commands) or has_retry()))
                )
                if self._closed:
                    return
                grant = self._grant
                command = None
                if not has_retry():
                    _, command = self._commands.popitem(last=False)
                    self._running, self._running_nonce = command.token, command.dispatch_nonce
            if command is None:
                token, (_, response) = pending.popitem(last=False)
            else:
                token = command.token
                pending.pop(token, None)
                outcome = self._answer(command, history)
            with self._state:
                if command is not None:
                    self._running = None
                    command = replace(command, dispatch_nonce=self._running_nonce)
                    response = self._encode(command, outcome)
                if self._closed:
                    return
            try:
                self._publish(self._device.responses, response)
            except (OSError, RuntimeError, ValueError):
                pending[token] = (grant, response)
                if len(pending) > _CAPACITY:
                    pending.popitem(last=False)
                _log.warning("command response not confirmed, holding for reconnect")

    @staticmethod
    def _encode(command: Command, outcome: Outcome) -> bytes:
        return encode_response(command, outcome)

    def _answer(self, command: Command, history: OrderedDict[str, Outcome]) -> Outcome:
        outcome = history.get(command.token)
        try:
            if outcome is None:
                # Preserve the result even if the application reuses a mutable payload.
                outcome = deepcopy(self._handler(command))
                if not isinstance(outcome, Outcome):
                    raise TypeError("command handler must return Outcome")
            encode_response(command, outcome)  # an unencodable result becomes a failure
        except Exception:
            _log.error("command handler failed or returned an invalid outcome")
            outcome = Outcome(False, error="command handler failed")
        history[command.token] = outcome
        if len(history) > _CAPACITY:
            history.popitem(last=False)
        return outcome

    def close(self) -> None:
        """Stop reconnecting and discard queued commands. Safe to call repeatedly."""
        with self._state:
            if self._closed:
                return
            self._closed = True
            self._ready = False
            self._commands.clear()
            self._state.notify_all()
        if self._started:
            try:
                self._mqtt.disconnect()
            finally:
                self._mqtt.loop_stop()
                if self._worker.is_alive() and current_thread() is not self._worker:
                    self._worker.join(timeout=5)

    def __enter__(self) -> DeviceClient:
        self.connect()
        return self

    def __exit__(self, exc_type: type[BaseException] | None,
                 exc: BaseException | None, tb: TracebackType | None) -> None:
        self.close()

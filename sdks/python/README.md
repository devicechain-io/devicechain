<!--
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
-->

# DeviceChain Python device SDK

> **Preview (beta).** The API may change in a minor release and is not covered by the
> [versioning policy](https://docs.devicechain.io/deployment/versioning-policy).

Connect one device to the DeviceChain MQTT 3.1.1 listener over TLS. Requires Python 3.10+
and `paho-mqtt` 2.1 or later in the 2.x series. Importing `devicechain` opens no connections.

## Install

From DeviceChain v2.3, install the package from PyPI in a virtual environment.

```sh
python -m pip install devicechain-device
```

Release candidates are installed only when you ask for them, with `--pre`. To install from
source instead, for example to use an unreleased change:

```sh
git clone https://github.com/devicechain-io/devicechain.git
python -m pip install ./devicechain/sdks/python
```

## Quickstart

Use a test device with the default `PUBLISH` command channel. Set `DEVICECHAIN_MQTT_HOST`
to the hostname on the broker certificate, `DEVICECHAIN_ACCESS_TOKEN` to the device's
access token and, for a private CA, `DEVICECHAIN_CA_FILE` to its PEM file. Replace `inst`,
`acme` and `sensor-001` with your instance ID, tenant and device token. The example sends
three sample events, including an alert, and answers commands for a minute.

```python
import os
from threading import Event

from devicechain import Alert, Command, DeviceClient, Location, Measurements, Outcome


def handle(command: Command) -> Outcome:
    if command.name == "ping":
        return Outcome(True, payload={"status": "online"})
    return Outcome(False, error="unsupported command")


with DeviceClient(
    os.environ["DEVICECHAIN_MQTT_HOST"], "inst", "acme", "sensor-001",
    access_token=os.environ["DEVICECHAIN_ACCESS_TOKEN"],
    ca_file=os.getenv("DEVICECHAIN_CA_FILE"),
    on_command=handle,
) as device:
    device.publish_event(Measurements({"temperature": 21.5}))
    device.publish_event(Location(33.749, -84.388, speed=0))
    device.publish_event(Alert("overheat", level=3, message="hot", source="s1"))
    Event().wait(60)
```

For an X.509 device, replace `access_token=...` with
`cert_file="device.pem", key_file="device-key.pem"`. Pass `key_password` for an encrypted key. The certificate
chain goes in the certificate file, leaf first. The SDK checks the broker hostname and
uses system trust roots unless you supply `ca_file`. The default port is `1883`, which a local
install serves over TLS. A cloud instance that accepts devices from outside uses `8883`, so pass
`port=8883` there.

## Delivery and shutdown

- `connect()` waits for the broker to grant the command subscription. A refusal raises
  `ConnectionError`. The default timeout is 30 seconds. If no connection is made in that time
  (for example a wrong CA or host name), `TimeoutError` names the last failed attempt. The client uses a persistent
  session keyed by `instance:tenant:device`. To run another session for this device,
  give it a different stable `discriminator`.
- The MQTT username is `tenant:accessToken` with an empty password or `tenant:@x509`
  with no password. No event carries a body credential.
- `publish_event` waits for QoS 1 PUBACK. This acknowledges broker receipt only.
  The SDK supplies a UUID `altId` and a UTC timestamp by default. To retry an uncertain
  publish, pass the same `alt_id` and timezone-aware `occurred_time` on **both** calls.
  The fourth event shape is `NewRelationship("member", "group", "building-7-sensors")`.
- After a drop, the network loop backs off from 1 to 60 seconds and subscribes again.
  Check `device.ready` or call `device.wait_ready()` before resuming publication.
  Publishing while disconnected raises `ConnectionError`.
- The command worker runs one handler at a time. Return `Outcome` after the action finishes.
  A handler exception produces a generic failure. The last 256 outcomes are cached in
  memory by command token. Each reply echoes its delivery's `dispatchNonce`.
  The SDK holds up to 256 unconfirmed replies in memory, one per token, and retries
  them on the next grant. A lost acknowledgement can cause a duplicate reply.
  Keep actions idempotent across restarts and history eviction. Commands are live only.
  When 256 deliveries are waiting, additional deliveries are dropped with a warning.
- Exiting the context or calling `close()` stops reconnects, discards queued work and
  waits up to five seconds for the handler thread. A running action can outlive this wait.
  Keep handlers bounded. Use a new client after close.

This release covers device MQTT. HTTP telemetry, HTTP command pull, user login,
GraphQL and parallel command lanes are outside this package. Neither this SDK nor
the C# MQTT session handles desired/reported configuration.

See the [Python SDK guide](https://docs.devicechain.io/reference/python-sdk), the
[device protocol](https://docs.devicechain.io/reference/device-protocol) and the
[source](https://github.com/devicechain-io/devicechain/tree/main/sdks/python).

## Tests

The tests are in the source repository. With the package installed from a checkout, run
`python -m unittest discover -s sdks/python/tests -v` from the checkout's top directory. The unit
tests use server fixtures and simulated MQTT callbacks.

Run the live smoke test with `python -m unittest discover -s sdks/python/tests -p test_broker.py -v`.
It skips unless `DEVICECHAIN_MQTT_HOST` is set. Use a dedicated test device on the `PUBLISH`
command channel and a profile with a harmless command that accepts no arguments. The test waits
for the command subscription, publishes one temperature event and finds its unique `altId` in the
event store. It then issues one command and checks that the API records the device's successful
reply and its payload.

- Set `DEVICECHAIN_INSTANCE`, `DEVICECHAIN_TENANT`, `DEVICECHAIN_DEVICE` and
  `DEVICECHAIN_ACCESS_TOKEN` for the MQTT connection. For X.509, unset the token and set
  `DEVICECHAIN_CERT_FILE` and `DEVICECHAIN_KEY_FILE` (unencrypted test key).
  `DEVICECHAIN_MQTT_PORT` and `DEVICECHAIN_CA_FILE` are optional.
- Set `DEVICECHAIN_API_URL` to the instance's HTTPS origin and `DEVICECHAIN_API_TOKEN` to a
  tenant bearer token with `event:read`, `command:read` and `command:write` access to that device.
  Set `DEVICECHAIN_API_CA_FILE` if the API uses a private CA.
- Set `DEVICECHAIN_COMMAND_NAME` to the test command in the device profile.

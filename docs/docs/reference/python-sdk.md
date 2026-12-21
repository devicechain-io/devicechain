---
sidebar_position: 4.5
title: Python device SDK
---

# Python device SDK {#python-device-sdk}

:::note This feature is in preview
The Python SDK's API may change in a minor release, and it is not covered by the versioning policy. A live-broker interoperability check against a running DeviceChain instance is pending.
:::

Use Python 3.10 or later to send events and answer commands from one device over MQTT 3.1.1 with TLS.
Install the SDK from the root of the [DeviceChain repository](https://github.com/devicechain-io/devicechain).
The package includes type information and installs `paho-mqtt`.

```sh
python -m pip install ./sdks/python
```

## Connect and send events {#connect}

Use a test device with the `PUBLISH` command channel. Set `DEVICECHAIN_MQTT_HOST` to the hostname
on the broker certificate and `DEVICECHAIN_ACCESS_TOKEN` to the device's access token.
For a private CA, set `DEVICECHAIN_CA_FILE` to its PEM file. Replace `inst`, `acme` and
`sensor-001` with your instance ID, tenant and device token.

This example sends three sample events, including an alert, and handles commands for one minute.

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

The SDK's default port is `1883`; the Helm chart's Gateway and LoadBalancer expose MQTT over TLS
on `8883`, so pass `port=8883` when you connect through them. The SDK checks the hostname and trusts system roots unless
you supply `ca_file`. For a [certificate device](../guides/device-x509.md), replace
`access_token=...` with `cert_file="device.pem", key_file="device-key.pem"`.
Use `key_password` for an encrypted key.

The client ID is `instance:tenant:device`. A second connection with the same ID disconnects
the first. To keep both, give the second a stable `discriminator`, such as `"rx"`.
Every client on a device subscribes to the same command topic, so a dispatch can run the
handlers of both. Use a second client for publishing only, or keep the handlers idempotent.
The SDK sends credentials only at connection time.

## Event delivery {#events}

`publish_event` accepts `Measurements`, `Location`, `Alert` or `NewRelationship`.
For example, `device.publish_event(NewRelationship("member", "group", "building-7-sensors"))`
requests membership in an existing group. The SDK encodes measurements and coordinates
as strings and alert levels as integers. See the [event fields and limits](./device-protocol.md#device-event).

A return from `publish_event` confirms that the broker acknowledged the QoS 1 publish.
Ingestion may still fail. The SDK generates a unique `altId` and a UTC timestamp by default.
For application retries, supply the same `alt_id` and timezone-aware `occurred_time` from the
first attempt onward so the platform can recognize duplicates.

The platform refuses a reading dated more than 366 days before it receives it, after the
broker has already acknowledged the publish. `publish_event` therefore raises `ValueError`
for an `occurred_time` older than `MAX_EVENT_AGE` (366 days minus one hour). Drain offline
queues and backfills before that horizon.

## Commands and reconnects {#commands}

`connect()` and entering the context wait for the broker to grant the command subscription.
The default timeout is 30 seconds. After a disconnect the client retries with exponential
backoff from 1 to 60 seconds. Call `wait_ready()` to wait for a new grant. Publishing while
`ready` is false raises `ConnectionError`.

The worker calls `on_command` one command at a time. Return `Outcome` after the action finishes.
An exception produces a failure response. Non-integer numbers in `command.payload` arrive
as `decimal.Decimal`, so no digits are lost; integers stay exact `int`s. A `str` result
payload is sent as a literal string. To report structured data, return a `dict`, `list`,
number or `bool` instead. A command already started when `close()` is called runs to the end,
but no response is sent for it. The SDK remembers the last 256 command outcomes in
memory by token and answers a repeat delivery with its new `dispatchNonce`.
A repeat of a command that is queued or running is merged into it, and the one answer
carries the newest `dispatchNonce`.
Make operations idempotent across restarts. Commands sent while offline can be missed.

Leaving the context calls `close()`, stops reconnects and discards queued commands.
A handler still running after five seconds may continue without sending a response.
For HTTP command pull or configuration, see the [device protocol](./device-protocol.md#topics).

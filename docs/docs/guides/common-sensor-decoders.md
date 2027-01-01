---
sidebar_position: 3.85
title: Decoders for common sensors
---

# Decoders for common sensors {#common-sensor-decoders}

The DeviceChain repository has ready [payload decoders](./payload-decoders.md) for common LoRaWAN sensors, in [`examples/decoders`](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders). Each one was written from the manufacturer's published datasheet or user manual and is run against its test frames by the platform's own decoder engine.

:::note Check it against your device
A manufacturer can change a frame layout with a firmware release or a hardware variant. Compare the first real uplinks with what the device should report before you rely on the readings. DeviceChain is not affiliated with or endorsed by any of these manufacturers; their names only say what each decoder is for.
:::

## The decoders {#devices}

| Device | Sensor | Metrics | Decoder |
| --- | --- | --- | --- |
| Dragino LHT65N | Temperature and humidity | `temperature`, `humidity`, `probe_temperature` (°C, %), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lht65n) |
| Decentlab DL-SHT35 | Temperature and humidity | `temperature` (°C), `humidity` (%), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-sht35) |
| Decentlab DL-LP8P | CO2 | `co2`, `co2_filtered` (ppm), `temperature`, `barometer_temperature` (°C), `humidity` (%), `air_pressure` (Pa), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-lp8p) |
| Browan TBDW100 | Door contact | `door_open`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbdw100) |
| Dragino LDS02 | Door contact | `door_open`, `open_count`, `last_open_duration` (min), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lds02) |
| Netvox R311A | Door contact | `door_open`, `battery` (V), `battery_low` | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r311a) |
| Browan TBWL100 | Water leak | `leak`, `temperature`, `board_temperature` (°C), `humidity` (%), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbwl100) |
| Dragino LWL02 | Water leak | `leak`, `leak_alarm`, `leak_count`, `last_leak_duration` (min), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lwl02) |
| Dragino LSE01 | Soil | `soil_moisture` (%), `soil_temperature` (°C), `soil_conductivity` (µS/cm), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lse01) |
| Netvox R809A | Power meter | `switch_on`, `over_current`, `surge_current`, `voltage` (V), `current` (mA), `power` (W), `energy` (Wh) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r809a) |
| Browan TBOL100 | GPS tracker | `latitude`, `longitude` (°), `position_accuracy` (m), `gnss_fix`, `button_pressed`, `temperature` (°C), `battery` (V), `battery_level` (%) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbol100) |
| Browan TBMS100 | Motion and occupancy | `occupied`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [files](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbms100) |

Each folder holds `decoder.json` (the decoder document with its test vectors) and `metadata.json` (the metrics to declare with their types and units, the fPort, a link to the datasheet, notes, and for each vector whether its frame is printed in the datasheet or was built from the byte table). Units in `metadata.json` are [UCUM](https://ucum.org) codes, such as `Cel`.

## Use one {#use}

1. On a [device profile](../user-guide/device-types-and-profiles.md), declare every metric listed in the decoder's `metadata.json`, with the key, the type and the unit given there. Saving is refused while a metric the decoder writes is not declared.
2. Open the profile's **Decoder** tab and choose **Import decoder**. Paste the contents of `decoder.json`, or choose the file, then choose **Import**. The dialog names anything it cannot import and any metric the profile does not declare yet. The decoder fills the tab's rows and test vectors, replacing what was there. Choose **Save decoder**: nothing is stored until you do.

   To send the document from a script instead, use [GraphQL](./payload-decoders.md#graphql), with a token that may edit devices:

   ```bash
   # HOST, TOKEN (a tenant access token) and PROFILE (the device profile's token) are yours.
   jq -n --arg token "$PROFILE" \
     --rawfile document examples/decoders/dragino-lht65n/decoder.json \
     '{query: "mutation($token: String!, $document: String!) { setDeviceProfileDecoder(profileToken: $token, document: $document) { token } }",
       variables: {token: $token, document: $document}}' |
   curl -sS "https://$HOST/api/device-management/graphql" \
     -H "Authorization: Bearer $TOKEN" \
     -H "Content-Type: application/json" \
     -d @-
   ```

3. In the **Decoder** tab the decoder is there as editable rows, and every test vector is listed as passing or failing.
4. In the **Test** panel choose **Frame**, paste a frame from your device (hex or base64), set its `fPort`, and run it. Nothing is stored. Check the readings against what the device should report.
5. **Publish** the profile. Live uplinks of an [inbound integration](./inbound-integrations.md) are then decoded with it.

For a short decoder you can also copy it into the tab by hand: choose the input **Binary frame**, then add each section's condition, its rows as **Expression** rows, and any shared values.

A decoder that names a port **ignores** uplinks on other ports, which devices use for status or configuration messages. A frame on the expected port whose layout the decoder does not know fails with `no_section`, and is recorded as a failed event.

## Contribute one {#contribute}

1. Write the decoder yourself from the manufacturer's datasheet or user manual. Do not copy or translate an existing decoder: it has its own licence.
2. Add `examples/decoders/<vendor>-<model>/` with `decoder.json` and `metadata.json`, in the shape of the folders there.
3. Give it test vectors: frames printed in the datasheet where it has them, frames you build from the byte table otherwise, and say which is which. Cover negative values and any "no sensor" value the datasheet defines. Every metric needs at least one vector that expects it.
4. Run the check, from `backend/core`: `go test ./payloaddecode/ -run ExampleDecoder`.

The decoder language has no loops, so a format made of a variable number of channels in any order cannot be written in it. A device that sends [Cayenne LPP](./payload-decoders.md#example-lpp) needs no decoder from this library.

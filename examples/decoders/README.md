# Payload decoders for common sensors

Ready [payload decoders](../../docs/docs/guides/payload-decoders.md) for common LoRaWAN sensors.
How to load, preview and contribute one:
[Decoders for common sensors](../../docs/docs/guides/common-sensor-decoders.md).

DeviceChain is not affiliated with or endorsed by any manufacturer named here. The names only say
which device each decoder reads. Every decoder was written from the manufacturer's published
datasheet or user manual, and is licensed with the rest of this repository.

One folder per device, `<vendor>-<model>`:

- `decoder.json`: the decoder document, with its test vectors.
- `metadata.json`: `vendor`, `model`, `kind`, `fPort` (null when the datasheet names none),
  `metrics` (`key`, `type` of DOUBLE, INT or BOOLEAN, and a UCUM `unit`), `datasheet` (`title`,
  `url`), optional `notes`, and `vectors`: for each vector name, `datasheet` when the manual prints
  that whole frame, `built` when it was assembled from the byte table.

`go test ./payloaddecode/ -run ExampleDecoder` in `backend/core` runs every decoder through the
decoder engine and refuses a folder without vectors, an unknown unit, or a decoder over the limits.

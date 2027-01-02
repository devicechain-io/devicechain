---
title: Parquet export
---

# Parquet export

Parquet export is in Preview and off by default. It sends your tenant's measurements to your own
S3-compatible bucket. The schedule uses UTC. Choose delivery on the hour or daily at midnight.

Coverage starts when you start the tenant export. It includes every measurement stored from then on.
Earlier history stays out. A late reading stored today counts even if it occurred last month.

## What it costs to store readings {#write-cost}

If you’ve never enabled export on the instance, writes have no extra cost. The first time you enable
export, DeviceChain installs a database component that tracks readings for export. If you turn export
off again, that component stays installed.

We measured the impact on one machine without a replica. With export enabled on the instance,
writes for a tenant that didn’t export were about 3–4% slower. With 50 other tenants exporting,
they were about 6% slower.

For a tenant that exported, writes were slowest when one connection wrote nonstop. They were
about 9–12% slower. With the default of ten writers per replica, the slowdown stayed under 10%.
At light load, each insert took about 0.3 ms longer. Throughput stayed the same.

With batches, the database wrote up to about 6% more log data (WAL) per reading.
With one reading per insert for an exporting tenant, it wrote about 39% more per reading.

## Enable export on the instance {#enable}

First upgrade every event-management pod to a release that supports Parquet. Leave the new settings
out during that upgrade. Then run a separate upgrade with these [instance values](./tuning-an-instance.md).
List at least one exact HTTPS host. Include the port if the endpoint specifies one.

```yaml
functionalAreas:
  event-management:
    parquetExport:
      enabled: true
      hosts: [storage.example, storage.example:9443]
```

Setting `enabled` back to `false` stops delivery once the rollout finishes. Saved settings, credentials
and history stay. Active and paused exports still track new readings in the database. Retention still applies.

## Prepare the bucket {#bucket}

As tenant administrator, provide the HTTPS endpoint, region, bucket, access key ID and secret key.
Use an approved endpoint such as `https://storage.example:9443`. The store must support S3 path-style
requests. Reserve the generated `exports/<destinationId>/` prefix for DeviceChain.

Allow conditional creation (`PutObject` with `If-None-Match: *`) and reads (`GetObject`) under that
prefix. Allow bucket listing (`ListBucket`) within it. The connection test creates an object under
`_probe/` and reads it immediately. It tries to replace it with another conditional write.
It checks that the store refuses the write, returns the original bytes and lists the object.

You cannot read the saved credential back. To rotate it, keep the endpoint, region and bucket.
Save the new key pair and test again. A successful test of the current key is required to start.

## Read a complete export {#files}

Start with the manifest. **Never select Parquet files by a pattern.** A file can appear before the
export finishes. A later delivery can add files to an older UTC day.

Under `exports/<destinationId>/<exportId>/` you will find these paths.

```text
manifests/<runId>.manifest
indexes/<runId>/<ordinal>-<sha256>
measurements/v1/day=YYYY-MM-DD/<runId>/<ordinal>-<sha256>.parquet
```

The folder date comes from `occurred_time` in UTC. Each row holds one measurement.

| Columns | Type | Nullable |
| --- | --- | --- |
| `tenant_id`, `device_token`, `name` | UTF-8 | No |
| `occurred_time` | UTC timestamp, microseconds | No |
| `payload_id`, `event_id` | Binary | No |
| `event_type` | INT64 | No |
| `value` | DECIMAL(20,8) | Yes |
| `text_value`, `unit`, `data_type` | UTF-8 | Yes |
| `classifier` | INT64 | Yes |

List every page of `manifests/`. Each JSON manifest covers one run. Check its `exportId` and
`incarnation` against the export you want. Save the manifest key and SHA-256 with each import so
you can skip it on retry.

Start with `index.files`. Follow `index.next` until it is `null`. Each page adds `files` and has its own
`next`. Each file has a relative `key`, a row count (`rows`), a size (`bytes`) and a digest (`sha256`).

This Python example checks one V1 manifest from a trusted prefix. Use a Boto3 bucket object for
`bucket`. Set `prefix` to the export folder including the final slash. Use the complete `rootKey` from
`parquetExport` or a published run as `manifest_key`.

```python
import json
from hashlib import sha256

m = json.loads(bucket.Object(manifest_key).get()["Body"].read())
if (m["version"], m["schema"]) != (1, 1):
    raise ValueError("V1")
if manifest_key != prefix + f"manifests/{m['runId']}.manifest":
    raise ValueError(manifest_key)
page = m["index"]
files = []
for i in range(1, int(m["pages"]) + 1):
    files.extend(page["files"])
    link = page["next"]
    if int(link["ordinal"]) != i:
        raise ValueError(link)
    key = f"indexes/{m['runId']}/{i}-{link['sha256']}"
    data = bucket.Object(prefix + key).get()["Body"].read()
    if len(data) != int(link["bytes"]) or sha256(data).hexdigest() != link["sha256"]:
        raise ValueError(key)
    page = json.loads(data)
files.extend(page["files"])
if page["next"] is not None or len(files) != int(m["fileCount"]):
    raise ValueError(manifest_key)
for f in files:
    data = bucket.Object(prefix + f["key"]).get()["Body"].read()
    if len(data) != int(f["bytes"]) or sha256(data).hexdigest() != f["sha256"]:
        raise ValueError(f["key"])
print([prefix + f["key"] for f in files], int(m["missing"]))
```

Read only the returned keys. Reject the run if any check fails. A complete set of files can still
have missing readings. The second result gives their count.

## Handle repeated readings {#duplicates}

If a device sends a reading again after retention removed its stored copy, the same export leaves it
out and keeps the value it published first. To check this it reads the files it published earlier, so
keep them where they are. If one is missing, delivery goes on hold.

A new export does not know what an earlier one published. When you combine exports of one tenant, use
the pair `(occurred_time, payload_id)` to count each reading once.

## Pause, resume or stop {#pause}

Pause keeps collecting readings and suspends delivery. Resume sends the pending readings that
still exist. Retention can remove readings during a pause.

Stop ends collection immediately. The export sends what remains and then closes. A new start
uses a new folder. Readings stored between stop and the next start fall outside both exports.

## Resolve a held run {#hold}

If a run shows `HOLD`, check `holdReason`, the conflicting object and the source readings.
Use the latest `expected` from `parquetExport` for each `setParquetExport` call.

- After fixing the cause, use `RESUME` to retry the same run. This also works while an export is stopping. A persistent problem puts it back on hold.
- To discard pending deliveries, use `ABANDON` in `ACTIVE`, `PAUSED` or `DRAINING`. Capture stops immediately. Published files and receipts stay. After a timeout, retry if the state is `RESTORE_HOLD`. Once closed, use `ENABLE` for new readings.

## Check for missing readings {#gaps}

Check `missing` in each manifest. Each non-null entry in `gaps` gives the earliest and latest
times of a group stored together, then the counts expected, newly written, previously published and
missing. The final code `1` means the source readings were gone. The interval covers the whole
group. It cannot tell you which readings disappeared, their exact times or why they disappeared.

Keep readings for longer than the delivery interval plus the longest outage or pause you expect.
A late reading may already be close to expiry when it arrives.

## Restore a backup {#restore}

For the first recovery bootstrap, use the `dcctl` from the release that supports Parquet export.
Before the services start, `dcctl bootstrap` automatically puts every open export in
`RESTORE_HOLD`, including paused and draining exports. This stops capture and delivery.
Bootstrap also deletes every saved destination credential and invalidates its last test result.

As a tenant administrator with `event:export`, review `parquetExport` and use its latest `expected`
value for each change.

1. For an export in `RESTORE_HOLD`, call `setParquetExport` with action `ABANDON`.
   This closes the export and abandons all pending deliveries. Files already written
   stay in the bucket and [published manifests](#files) remain valid. If the request times out,
   check the state and retry if it still says `RESTORE_HOLD`.
2. To export again, re-enter the bucket credentials with `saveParquetDestination` and run
   `testParquetDestination`. Once the test succeeds, use `ENABLE` to start a new export.
   It writes to a new folder and covers only readings stored from that point on.

Use a full dump and restore whenever you can. Loading only the data with ordinary inserts can
resend history or lose the record of what was sent.

If you can load only the readings:

1. Make sure no Parquet export is open in the target database. Close an open one with `ABANDON`.
2. Do not copy any `parquet_*` table.
3. Copy `measurement_events` with a column list that leaves out `batch_id`. On an instance with
   Parquet export switched on, rows that bring a `batch_id` are refused.

   ```sql
   COPY "event-management".measurement_events
     (tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
      name, value, classifier, unit, data_type, text_value)
   FROM STDIN;
   ```

4. Rebuild the one-minute rollup over the period you loaded, then the one-hour rollup, which is built
   from it. `force` is needed because a normal refresh can skip a period that was refreshed before.
   `<from>` and `<to>` must be full hours.

   ```sql
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups',
     '<from>', '<to>', force => true);
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups_1h',
     '<from>', '<to>', force => true);
   ```

5. Save and test the destination, then use `ENABLE` to start a new export. It covers only readings
   stored from that point on, not the history you loaded.

## Delete a tenant {#delete}

Files already written stay in the customer's bucket. The customer owns them and decides when to delete them.

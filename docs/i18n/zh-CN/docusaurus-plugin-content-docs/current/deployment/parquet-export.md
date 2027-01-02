---
title: Parquet 导出
---

# Parquet 导出

Parquet 导出目前为预览版，默认关闭。它会将租户的测量数据发送到你自己的 S3 兼容存储桶。
你可以选择每小时整点发送，也可以选择每天零点发送。两种计划都使用 UTC。

租户启动导出后，系统会纳入此后存入的每一条测量数据。此前已存储的历史数据不在导出范围内。
即使读数来自上个月，只要今天才存入，也会纳入导出。

## 写入读数的开销 {#write-cost}

如果你从未在实例上启用过导出，数据库就不会安装用于跟踪读数的组件，写入也没有额外开销。
一旦启用，即使你随后关闭导出，这些组件也会保留。

以下数据是在一台机器上测得的，测试时没有配置副本。在实例上启用导出后，
即使租户自己不导出，写入该租户读数的速度也会下降约 3% 到 4%。
如果有另外 50 个租户在导出，写入速度会下降约 6%。

对于正在导出的租户，单个连接连续写入时降幅最大，写入速度下降了约 9% 到 12%。
默认情况下，每个副本有 10 个并行写入任务，此时写入速度降幅不到 10%。
负载较低时，每次写入多花约 0.3 毫秒，吞吐量没有下降。

批量写入时，每条读数产生的数据库预写日志（WAL）最多增加约 6%。
如果每次只写入正在导出的租户的一条读数，每条读数产生的日志量会增加约 39%。

## 在实例上启用导出 {#enable}

先将所有 event-management Pod 升级到支持 Parquet 的版本。这次升级时请省略新增的配置项。
等所有 Pod 都升级完毕，再用以下[实例配置](./tuning-an-instance.md)单独升级一次。
至少列出一个完整的 HTTPS 主机名。如果端点显式指定了端口，也要写上端口。

```yaml
functionalAreas:
  event-management:
    parquetExport:
      enabled: true
      hosts: [storage.example, storage.example:9443]
```

将 `enabled` 改回 `false` 后，所有 Pod 更新完毕时，系统就会停止发送文件。
已保存的设置、凭据和历史记录都会保留。正在运行或已暂停的导出仍会在数据库中记录新读数。
数据保留策略仍然生效。

## 准备存储桶 {#bucket}

租户管理员需要提供 HTTPS 端点、区域、存储桶、访问密钥 ID 和秘密访问密钥。
使用运维人员允许的端点，例如 `https://storage.example:9443`。
存储服务必须支持在路径中指定存储桶的 S3 请求。请将系统生成的前缀
`exports/<destinationId>/` 留给 DeviceChain 专用。

允许在此前缀下有条件地创建对象（`PutObject` 搭配 `If-None-Match: *`）、读取对象（`GetObject`）
以及列出对象（`ListBucket`）。连接测试会在 `_probe/` 下创建一个对象并立即读取它。
随后，测试会尝试再次有条件地写入不同内容。它会检查存储服务是否拒绝覆盖、读回的内容是否与原来一致，
并确认对象出现在列表中。

保存后，你无法再查看凭据。更换密钥时，请保留原来的端点、区域和存储桶。
保存新的密钥对后重新测试。当前密钥必须通过测试才能启动导出。

## 读取完整的导出文件 {#files}

先读清单。**切勿用通配符匹配 Parquet 文件。** 导出完成前，部分文件可能已经可见。
后续导出也可能向较早的 UTC 日期目录添加文件。

在 `exports/<destinationId>/<exportId>/` 下可以看到以下路径。

```text
manifests/<runId>.manifest
indexes/<runId>/<ordinal>-<sha256>
measurements/v1/day=YYYY-MM-DD/<runId>/<ordinal>-<sha256>.parquet
```

目录日期取自 `occurred_time` 对应的 UTC 日期。每行是一条测量数据。

| 列 | 类型 | 允许为空 |
| --- | --- | --- |
| `tenant_id`、`device_token`、`name` | UTF-8 | 否 |
| `occurred_time` | UTC 时间戳，微秒精度 | 否 |
| `payload_id`、`event_id` | 二进制 | 否 |
| `event_type` | INT64 | 否 |
| `value` | DECIMAL(20,8) | 是 |
| `text_value`、`unit`、`data_type` | UTF-8 | 是 |
| `classifier` | INT64 | 是 |

列出 `manifests/` 下的所有对象，记得读取所有分页。每份 JSON 清单对应一次导出任务。
核对 `exportId` 和 `incarnation`，确认它们属于你要读取的导出。
每次导入时一并保存清单的对象键和 SHA-256，以便重试时跳过已导入的数据。

先读取 `index.files`，再沿着 `index.next` 逐页读取，直到 `next` 为 `null`。每页都有自己的 `files` 和 `next`。
每个文件条目都列出相对路径 `key`、行数 `rows`、大小 `bytes` 和校验值 `sha256`。

以下 Python 示例检查可信前缀下的一份 V1 清单。将 `bucket` 设为 Boto3 的 Bucket 对象，
将 `prefix` 设为以斜杠结尾的导出目录。将 `manifest_key` 设为
`parquetExport` 或已发布任务返回的完整 `rootKey`。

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

只读取返回的列表中的文件。任何一项检查失败，就放弃本次导入。
即使文件齐全，也可能有读数缺失。第二个结果给出缺失的读数总数。

## 处理重复读数 {#duplicates}

如果保留策略已经清除了某条读数，而设备又重发了它，同一次导出会跳过它，并保留最先发布的值。
为此，导出需要读取之前发布的文件，因此请勿移动或删除这些文件。如果缺少某个文件，交付会挂起。

新导出不知道之前的导出发布过什么。合并同一租户的多次导出时，请用 `(occurred_time, payload_id)`
这对字段去重，确保每条读数只计一次。

## 暂停、恢复或停止导出 {#pause}

暂停后，系统继续收集读数，暂停发送文件。恢复后，系统会发送仍然保留的待导出读数。
暂停期间，保留策略可能会清除部分读数。

停止导出后，系统立即停止收集，发完剩余的数据后关闭此次导出。再次启动时会使用新目录。
从停止到重新启动之间存入的读数，两次导出都不会包含。

## 处理挂起的任务 {#hold}

如果任务处于 `HOLD`，请检查 `holdReason`、冲突的对象和源读数。每次调用 `setParquetExport` 时，都要使用 `parquetExport` 返回的最新 `expected`。

- 排除故障后，用 `RESUME` 重试同一任务。导出正在停止时也可以这样做。若问题仍在，任务会再次挂起。
- 如需放弃待发送的数据，可在 `ACTIVE`、`PAUSED` 或 `DRAINING` 状态下执行 `ABANDON`。系统立即停止收集，保留已发布的文件及回执。若请求超时且状态为 `RESTORE_HOLD`，请重试。关闭后可用 `ENABLE` 导出新读数。

## 检查缺失的读数 {#gaps}

查看每份清单中的 `missing`。`gaps` 中每个非空条目先给出同一次写入的整组读数的最早和最晚时间，
随后依次列出预期、新写入、已发布和缺失的读数数量。最后的代码 `1` 表示在数据源中已找不到这些读数。
这个时间范围涵盖整组读数。你无法据此确定具体缺了哪些读数、它们的准确时间或缺失原因。

保留期应长于导出间隔与预计最长中断或暂停时间之和。延迟到达的读数在存入时可能就快过期了。

## 从备份恢复 {#restore}

首次执行恢复引导时，运维人员必须使用支持 Parquet 导出的版本随附的 `dcctl`。
服务启动前，`dcctl bootstrap` 会自动将所有尚未关闭的导出置于 `RESTORE_HOLD` 状态，
包括已暂停和正在发送剩余读数的导出。此时系统停止为这些导出收集和发送读数。
系统还会删除各目标已保存的凭据，并使连接测试结果失效。

作为拥有 `event:export` 权限的租户管理员，请查询 `parquetExport`，每次操作都使用最新的 `expected` 值。

1. 如果导出状态为 `RESTORE_HOLD`，请调用 `setParquetExport`，将 `action` 设为 `ABANDON`。
   执行后，系统会关闭此次导出，放弃发送所有待发送的读数。已写入的文件会留在存储桶中，
   [已发布的清单](#files)仍然有效。如果请求超时，请重新查询状态。若仍为 `RESTORE_HOLD`，请重试此操作。
2. 如需再次导出，请用 `saveParquetDestination` 重新输入并保存存储桶凭据，然后调用
   `testParquetDestination` 测试连接。测试通过后，使用 `ENABLE` 启动新的导出。
   系统会使用新目录，只导出从此时起存入的读数。

请尽可能完整转储并恢复数据库。如果仅用普通插入操作加载数据，可能会导致系统重复发送历史数据或丢失发送记录。

如果只能加载读数，请按以下步骤操作：

1. 确认目标数据库中没有尚未关闭的 Parquet 导出。如果有，请用 `ABANDON` 将其关闭。
2. 不要复制任何 `parquet_*` 表。
3. 复制 `measurement_events` 时，请明确列出各列，并去掉 `batch_id`。在已启用 Parquet 导出的实例上，
   带有 `batch_id` 的行会被拒绝。

   ```sql
   COPY "event-management".measurement_events
     (tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
      name, value, classifier, unit, data_type, text_value)
   FROM STDIN;
   ```

4. 先重新计算所加载时间段的分钟汇总，再重新计算由它生成的小时汇总。必须使用 `force`，
   因为普通刷新可能会跳过之前已刷新的时间段。`<from>` 和 `<to>` 必须是整点。

   ```sql
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups',
     '<from>', '<to>', force => true);
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups_1h',
     '<from>', '<to>', force => true);
   ```

5. 保存并测试目标，然后使用 `ENABLE` 启动新的导出。新的导出只包含从此时起存入的读数，不包含之前加载的历史数据。

## 删除租户 {#delete}

已写入的文件仍保存在客户的存储桶中。文件归客户所有，由客户决定何时删除。

---
title: 以服务形式运营 DeviceChain
---

# 以服务形式运营 DeviceChain {#running-devicechain-as-a-service}

如果你为多个客户运营 DeviceChain，每个客户都在你的实例上拥有自己的**租户**。租户共享实例的服务，各自拥有自己的设备、事件、设置和成员（参见[多租户](../concepts/multi-tenancy.md)）。

作为**实例操作员**，你决定接纳哪些租户、每个租户享有哪些权益，以及谁可以进入该租户。你还可以导出每个租户每日使用情况的记录。

本页以租户 `acme` 为例，从它加入的那天一直讲到它的服务结束。文中提到的界面在[实例管理](../user-guide/administering-the-instance.md)中有完整说明；本页按操作员使用这些界面的顺序加以串联，并补充介绍使用记录及其导出。

## 生命周期概览 {#the-lifecycle-at-a-glance}

| 阶段 | 位置 | 详情 |
| --- | --- | --- |
| 决定你提供什么 | **租户 → 层级** | [层级](../user-guide/administering-the-instance.md#tiers) |
| 接纳租户 | **租户 → 列表**，然后 **身份 → 列表** | [创建租户](../user-guide/administering-the-instance.md#creating-a-tenant) |
| 调整其服务 | 租户页面 | [租户的设置](../user-guide/administering-the-instance.md#a-tenants-settings) |
| 报告其使用情况 | `dcctl usage export` | 见下文[导出使用情况](#exporting-usage) |
| 结束其服务 | 租户页面，然后 **租户 → 租户删除记录** | [租户删除](./tenant-deletion.md) |

以超级用户身份登录即可进入这些界面。登录后会直接进入管理控制台，无需选择租户。

## 决定租户获得什么 {#deciding-what-a-tenant-gets}

**层级**是一组有名称的限制与权益，由你自行定义。例如，你可以为评估提供*试点*层级，为生产环境中的客户提供*标准*层级。

层级包含其租户继承的默认**上限**：数据接入、出站和 AI 起草的速率与突发量、待投递指令上限、地理围栏限制以及其他单值限制。字段留空即使用平台默认值；平台默认值是实际存在的限制，绝不是无限制。层级还可以：

- 设置**降载优先级**，决定平台承压时哪些租户能保持运行最久。它是一种偏好，而不是限制；
- 要求密码登录使用双因素认证，该层级上的租户无法关闭此要求；
- 在运行可选 AI 服务的实例上，选择其租户可以使用哪些 AI 模型。

层级的颜色及其在列表中的位置仅用于显示。定义层级本身不会改变任何东西，直到有租户在该层级上创建或被移到该层级。参见[租户层级与服务组合](../concepts/tenant-tiers.md)和[治理与配额](../concepts/governance.md)。

## 接纳租户 {#bringing-a-tenant-on-board}

创建租户只是在实例的租户注册表中添加一条记录，无需为每个客户单独安装任何东西。

1. 打开 **租户 → 列表**，选择 **新建租户**。
2. 输入客户名称。DeviceChain 会生成**租户 ID**（UUID），它在整个平台中标识该租户，之后不可更改；请从租户页面复制它。本页其余部分为便于阅读，将示例租户称为 `acme`。
3. 选择其**层级**。
4. 凡是租户应继承其层级值的单项限制，都留空即可。
5. 选择 **创建租户**。

要让某人进入，请打开 **身份 → 列表**，打开已有身份或通过 **新建身份** 创建一个，然后在 **成员资格** 下的 **添加到租户** 中选择该租户，选择此人的租户角色，再选择 **添加成员资格**。一个人可以属于多个租户，并在每个租户中拥有不同的角色；普通成员不需要任何系统角色。

此后，客户自己的管理员可以自行管理其成员、邀请和角色。参见[成员、角色与客户用户](../user-guide/members-roles-and-customer-users.md)。

## 调整租户的服务 {#changing-a-tenants-service}

在 **租户 → 列表** 中打开 `acme`。其 **基本信息** 选项卡可将它移到另一个层级。其 **设置** 选项卡可仅为该租户设置例外：例如提高其数据接入突发量，而同一层级的其他租户保持不变。**保存更改** 会同时保存这两个选项卡，层级变更会在一分钟内生效，无需重启。

设置按以下顺序解析：

1. 租户自身的覆盖值。
2. 租户的层级。
3. 平台默认值。

**生效设置** 选项卡针对每项限制显示层级值、租户覆盖值和当前生效值。清除覆盖值并保存，即可让租户重新继承。修改层级时，所有继承该设置的租户都会随之变更；设置了自身覆盖值的租户则保留其覆盖值。只要还有租户在某个层级上，该层级就无法删除。

如需暂停访问而不结束服务，请在租户页面上选择 **禁用**。在你选择 **启用** 之前，其成员无法进入该租户。实例超级用户仍可进入已禁用的租户，且每次进入都会被审计。

## 查看租户的使用情况 {#reading-a-tenants-usage}

DeviceChain 为每个租户保留每日记录，记录平台收到的事件以及发送这些事件的设备。一天从 UTC 午夜到次日午夜，每个事件数字都按平台**收到**事件的时间计算，而不是事件所标注的时间：标注为周一、在周二收到的读数计入周二。

可以通过 `dcctl usage export`（见下文）读取该记录，也可以使用 event-management 管理 API（位于 `/api/event-management/admin/graphql`）上的 `tenantEventUsage` 查询，该查询接受具有 `usage:read` 权限的身份令牌。参见 [GraphQL API](../reference/graphql-api.md)。

每天包含四个由这些事件得出的数字。

| 字段 | 统计内容 |
| --- | --- |
| `eventsIngested` | 当天收到的事件数。包含多个读数的事件只计一次；重复投递的事件只存储一次、只计一次。 |
| `devicesActive` | 当天至少发送过一个事件的不同设备数。 |
| `devicesPeak` | 当天任一 UTC 小时内发送过事件的不同设备数的最大值。 |
| `devicesAvg` | 当天 24 个每小时不同设备数的平均值。没有事件的小时，或尚未最终确定的小时，按零计算。 |

设备每次连接和每次断开时，DeviceChain 也会各记录一个事件，这些事件与其他事件一样计数。因此，仅建立过连接的设备当天也算作活跃设备。已注册但既未连接也未发送任何内容的设备不会出现在这四个数字中；它计入 [`registeredDevices`](#dimensions)。

例如，如果同样的十台设备保持连接，并在一整天的每个小时各发送一个事件，则当天记录为 240 个事件、10 台活跃设备、峰值 10、平均值 10。当天每发生一次连接或断开，事件数就增加一。

该记录只做报告，从不强制执行：它不会限制、限流或向任何人计费。

### 已注册设备与已接受的指令 {#dimensions}

同一天还有两个并非来自事件的数字。`tenantEventUsage` 会返回它们，`dcctl usage export` 加上 `--include-dimensions` 后会包含它们，[发布的报告](#publishing-usage)中也有它们。

| 字段 | 统计内容 |
| --- | --- |
| `registeredDevices` | 该 UTC 日结束时注册在该租户下的设备数，包括没有发送任何内容的设备和已禁用的设备。 |
| `commandsAccepted` | 当天为该租户接受的指令数。一个批次按其准入的每台设备各计一条；被拒绝的请求、幂等重放和投递尝试都不计数。 |

没有可用值的数字留空（在 API 和 JSON 中为 `null`），绝不记为零；`complete` 与这两个数字无关。对于开始统计之前的日期，或错过了午夜快照的日期，`registeredDevices` 为空。

已接受的指令从计数器安装后的第一个完整 UTC 日开始统计：即安装实例的次日，或从不带该计数器的版本升级的次日。安装或升级当天没有数字，因此采集你[发布的报告](#publishing-usage)的提供方会显示该月缺少一天。

已准入的 AI 推理调用和已尝试的连接器分发单独统计，且为下限值（预览）：`--include-admissions ai,connectors` 会将它们加入导出结果。没有存储方面的数字。

### 一天的数字何时最终确定 {#complete}

每天还包含 `complete`。在使用当天的事件数字之前，请先检查它。

- **`true`** 表示当天的 24 个小时都已最终确定。完整一天的事件数字永远不会再改变。
- **`false`** 表示当天仍在进行中，或尚未完整统计。这样的一天中出现的零表示*尚未统计*，而不是*没有使用*。

每个小时在结束十分钟后最终确定，平台每五分钟检查一次可以最终确定的小时，因此进行中的一天会滞后一个多小时。中断之后，它会每次补算几个小时，逐步追上。

有两类事件会像其他事件一样被存储和提供，但不计入该记录：

- 在其所属小时结束十分钟之后才存储的事件，因为该小时已经最终确定；
- 在从较早版本升级而来的实例上，升级后收到、但所标注时间落在较早版本已压缩的事件存储部分之内的事件。

因此，`complete` 表示统计已经完成；它并不保证每个已存储的事件都被计入。制作月度报表时，请检查该月的每一天；如果最后一天仍在进行中，请在其完成后重新导出该时段。

## 导出使用情况 {#exporting-usage}

`dcctl usage export` 以 CSV 或 JSON 格式写出所有租户或单个租户的记录。你登录所用的身份需要在 user-management 上具有 `tenant:read`，在 event-management 上具有 `usage:read`。

以 `YYYY-MM-DD` 格式给出第一天和最后一天，两天都包含在内。一次导出最多涵盖 366 天，起始日期不早于 1970-01-01。要导出所有已注册租户（包括已禁用的租户）的十一月数据：

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --from 2026-11-01 --to 2026-11-30 \
  --output november.csv
```

如果你的登录需要第二因素，请加上 `--otp`。要以 JSON 导出单个租户，请用 `--tenant` 给出其确切令牌：

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --tenant acme \
  --from 2026-11-01 --to 2026-11-30 \
  --format json --output acme-november.json
```

默认格式为 CSV；不指定 `--output` 时，结果写到标准输出。每个租户每天一行，先按租户令牌、再按日期排序。CSV 表头为：

```csv
tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete
```

使用 `--include-dimensions` 时，`registeredDevices` 和 `commandsAccepted` 两列排在最后，位于准入计数列（如有）之后。请在所有提供服务的 Pod 均完成升级后使用它。

:::note 导出中显示的是哪个层级？

`tier` 列是命令读取注册表时租户所在的层级，而不是当天所在的层级。如果你把 `acme` 从试点移到标准，然后导出上个月的数据，每一行都会显示标准。如果你的收费取决于某一天生效的层级，请记录你何时更改了租户的层级。

:::

只有在每个选定的租户和日期都已读取并核对之后，导出结果才会发布。如果某个选定租户的删除在导出之前或期间已经开始，命令会失败：以状态 1 退出，不向标准输出写入任何内容，并保留已有的输出文件不变。成功的导出仍可能包含 `complete=false` 的行，因此请检查该列。

所有参数见 [`dcctl usage export` 参考](../reference/dcctl.md#dcctl-usage-export)。

## 结束租户的服务 {#ending-a-tenants-service}

如果客户可能回来，请**禁用**该租户。服务结束时再**删除**它；删除无法撤销。

:::caution 删除之前先导出

删除会连同租户的其他数据一起清除其使用记录，并且 `dcctl usage export` 会拒绝已开始删除的租户。请先导出并核对你需要的每个时段。

:::

1. 移除该租户的成员资格：在每个成员的身份页面上，于 **成员资格** 下选择 **移除**，已禁用的成员资格也要移除。仍有成员资格的租户会被拒绝删除。由身份提供商连接管理的成员资格，在该连接仍服务于该租户时无法移除；请先让该连接停止服务于该租户。
2. 在 **租户 → 列表** 中打开 `acme`，选择 **删除** 并确认。

租户会被禁用并标记为 **正在删除**，其成员无法再登录该租户或刷新会话。已签发的访问令牌可能在过期前继续有效，默认自签发起 15 分钟。随后租户数据在后台清除，其令牌永久停用。按默认设置，删除完成至少需要 12 小时。

### 跟踪删除进度 {#following-a-deletion}

租户的 **删除** 选项卡以及 **租户 → 租户删除记录** 会显示删除正在等待什么，以及每个存储系统的状态；参见[删除租户](../user-guide/administering-the-instance.md#deleting-a-tenant)。关闭客户账户时，有两个里程碑很重要：

- **已清除**（*erased*）：每个存储系统都已报告已清空，并在静默窗口（默认五分钟）内保持清空。令牌仍被保留。
- **已完成**（*complete*）：删除已经结束，令牌永久停用。该记录保留在 **租户 → 租户删除记录** 中，可通过 **已完成** 筛选。

同样的检查也可以在命令行中运行，除非达到目标，否则以非零状态退出：

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD"
```

默认检查是否已清除。要等待删除完成并以 JSON 打印记录：

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --wait --until complete --timeout 24h -o json
```

旧版记录可能包含多次删除。租户不复存在后，该命令会报告该令牌最近一次已完成的删除，并打印其 epoch。传入 `--epoch` 可绑定到某一次特定的删除。完整的时间线以及哪些情况会阻碍删除完成，参见[租户删除](./tenant-deletion.md)。

## 让提供方采集用量（预览） {#publishing-usage}

实例可以发布其已封存的每日用量，供负责多个实例的提供方采集。提供方不需要登录你实例上的 DeviceChain，而是使用其已有的清单只读访问权限，从 Kubernetes 读取这些数据。

1. 将以下内容加入你的 values 文件，并使用 `dcctl upgrade --values` 应用。该文件会替换实例之前的 values 文件，因此请在其中保留你的其他设置。

   ```yaml
   usageReports:
     enabled: true
   ```

2. 允许提供方的 Kubernetes 身份读取报告。请将实例 ID `acme` 和用户名替换为你自己的值。

   ```bash
   kubectl create rolebinding provider-usage --namespace dci-acme \
     --role dc-acme-usage-reader --user provider@example.com
   ```

event-management 每小时将每个已结束的 UTC 日写入 62 个 ConfigMap 之一，名称为 `dc-<实例 ID>-usage-00` 至 `-61`，因此最近 62 天始终可读。报告包含每个租户的 ID，以及其接收的事件数、已注册设备数和已接受的命令数。尚未最终确定的数据留空，绝不会写成零。租户从其创建当日起出现在报告中。AI 调用和连接器分发只是下限值，因此不包含在报告中。

任何能够读取实例命名空间中 ConfigMap 的人都可以读取这些报告。租户开始删除后，大约一小时内会从报告中移除。要停止发布，请设置 `enabled: false` 并再次升级；这会删除这些 ConfigMap。

如果其中一个 ConfigMap 被删除，其他日期仍会照常发布和读取，提供方会将该实例标记为 `damaged`。event-management 无权创建 ConfigMap。请使用同一个 values 文件运行 `dcctl upgrade` 来恢复缺失的 ConfigMap，该日的数据会在下一次每小时运行时写回。

如果某一天的租户超过 10,000 个，或一个 ConfigMap 放不下，则该日不会发布。event-management 日志会指明该日期。

## 跨实例查看（预览） {#looking-across-instances-preview}

如果你负责多个 DeviceChain 实例，舰队提供方预览版可提供这些实例的清单。实例所有者允许后，还可以从其控制台升级实例或更改其功能区域。参见[提供方清单与纳管规划](./kubernetes-operator.md#provider-inventory)和[从提供商控制台更改实例](./kubernetes-operator.md#provider-changes)。

## 操作员检查清单 {#operator-checklist}

1. **删除租户之前**，导出并核对其使用情况，然后移除其成员资格。
2. **结束一个报告周期之前**，检查每一天的 `complete`，确认你所依赖的已注册设备数和指令数没有留空，并核对每个租户在该周期内所在的层级。
3. **修改层级之后**，检查受影响租户的 **生效设置**，包括所有覆盖值。
4. **创建替代租户时**，请选择新令牌。

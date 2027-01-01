---
title: 设备
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# 设备

设备是连接到 DeviceChain 并上报数据的一个实体：恒温器、电表、追踪器等。本章介绍设备列表、添加设备的几种方式（逐台添加、批量添加或从 CSV 文件导入）、导出列表、禁用设备，以及设备页面的每个部分。

本章面向注册和维护设备的租户用户与管理员。每台设备都属于某个设备类型，因此添加设备之前，至少需要有一个设备类型。设备类型在[下一章](/user-guide/device-types-and-profiles)介绍。

## 设备列表 {#the-device-list}

在侧边栏中打开 **Devices**（设备），再打开其下的 **Devices**。

<GuideShot id="devices-list" alt="Devices 页面。右上角的按钮依次为 Export CSV、Import、Bulk create 和 New device。下方是搜索框、Status 和 Device type 筛选器以及 More filters 按钮，再往下的表格包含 Status、Name、Type、Description、Provisioning 和 Created 列。第一行 Boiler room thermostat 的状态显示为短横线，其下各行显示 Online。每一行的类型都是 Building Pulse Thermostat。" />

列表每页显示 20 台设备。选择某一行即可打开该设备的页面。各列含义如下：

- **Status**（状态）：设备当前是否已连接。**Online**（在线）表示它已连接或最近有上报。**Disconnected**（已断开）表示它的连接报告自己已断开。**Offline**（离线）表示已经有一段时间没有收到它的消息。短横线表示目前还不知道其状态：设备从未上报，或者你无权查看其状态。
- **Name**（名称）：便于阅读的名称，下方是设备的 **ID**。ID 在此租户中唯一，不可更改。API 和 `dcctl` 称之为 `token`，是同一个值。被禁用的设备在名称旁带有 **Disabled**（已禁用）徽章。
- **Type**（类型）：设备类型，以该类型设置的颜色和图标显示。
- **Provisioning**（预配）：设备自行注册时所用的配置文件（如有）。
- **Description**（描述）和 **Created**（创建时间）。

DeviceChain 如何判断设备是否在线，参见[设备在线状态](/concepts/device-presence)。

## eSIM 清单 {#esim-inventory}

在设备页面打开 **eSIM**，即可查看连接服务提供商、活动配置文件、EID、ICCID、来源和记录时间。设备通过 MQTT 上报或操作员录入后会显示清单。拥有 `device:esim:identifiers:read` 权限的用户可以查看完整标识符，其他用户只能看到末四位。

拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限时，可选择 **录入 eSIM**，并输入至少一个标识符。留空的字段会清除操作员此前录入的值。设备上报始终优先，包括对话框打开期间收到的上报。

在设备列表中打开**更多筛选**，设置 **有 eSIM** 或输入连接服务提供商，然后选择 **应用 eSIM 筛选条件**。提供商必须与清单中的名称完全匹配。有标识符读取权限时，也可以按完整 EID 或 ICCID 搜索。**更多筛选**会显示正在使用的条件数量。完整标识符不会进入页面网址或浏览器历史记录。**导出 CSV** 会使用已应用的筛选条件。

全部 user-management 副本升级完成后，向需要完整标识符的角色授予 `device:esim:identifiers:read`。GraphQL 客户端可凭普通设备访问权限读取 `Device.esim`。使用与录入 eSIM 相同的权限调用 `seedDeviceEsim`，可为单台设备录入清单。未写入清单时返回 false，包括设备已上报清单的情况。MCP 设备工具使用已登录调用者的权限读取 eSIM 清单，遵循相同的标识符限制。更换硬件会清除旧设备的清单。若写入或精确筛选被拒绝，请参阅[数据库检查](../deployment/troubleshooting.md#database-checks-v20)。

## 添加单台设备 {#adding-one-device}

选择 **New device**（新建设备）。

<GuideShot id="devices-new" alt="设备列表上方打开的 New device 面板。包含 Name 输入框、显示“Select a device type…”的 Device type 选择器、带重新生成按钮的 ID 输入框、Description 输入框、设为 None 的 Expected provisioning profile 选择器、带 Add alias 按钮的 Aliases 部分，以及 Create device 按钮。" />

1. 选择 **Device type**（设备类型）。
2. 输入 **Name**，也可以填写 **Description**。
3. **ID** 会按安装环境的模式根据名称自动填入。你可以自己输入，也可以用输入框旁的按钮换一个。
4. 如果设备不是自行连接，而是通过 LoRaWAN 网络服务器或其他发送方上报，请添加它的[别名](#aliases)。
5. 选择 **Create device**（创建设备）。

自行连接的新设备在拥有凭据之前无法上报任何数据。请在它的 [Credentials](#credentials) 部分中添加凭据。通过[入站集成](/guides/inbound-integrations)上报的设备则需要别名。

### 别名 {#aliases}

**别名**是其他系统对设备的称呼，例如它的 LoRaWAN DevEUI。设备表单的 **Aliases** 字段最多可保存 8 个，每个方案一个值：

1. 选择 **Add alias**。
2. 选择方案：**LoRaWAN DevEUI**（16 位十六进制数字）、**Network server device id**（设备在 The Things Stack 中的设备 ID）或 **Custom scheme**（你自己的名称和值）。
3. 输入值。无论你怎样书写，DevEUI 都以大写形式存储。

一个别名只属于租户内的一台设备。入站集成通过别名找出消息所属的设备。参见[入站集成](/guides/inbound-integrations#aliases)。

## 批量创建设备 {#creating-many-devices-at-once}

**Bulk create**（批量创建）会创建一批类型相同、按序编号的设备。

<GuideShot id="devices-bulk" alt="Bulk create devices 面板。包含 Device type 选择器、设为 10 的 Count（1–1000）和设为 1 的 Start index、值为 device-{n:04d} 的 ID template、值为“Device {n}”的 Name template，以及占位符为 VIN-{random} 的空 External ID template。Preview 框列出 device-0001 Device 1 至 device-0003 Device 3、省略号，以及 device-0010 Device 10。Create 10 devices 按钮不可用，并提示“Choose a device type.”。" />

- **Device type**：这批设备都使用此类型。
- **Count**（数量）：要创建的设备数，范围为 1 到 1000。
- **Start index**（起始编号）：使用的第一个编号。
- **ID template**（ID 模板）：必须包含 `{n}`，或使用 `{n:0Wd}` 将编号用零补齐到 W 位宽度。`device-{n:04d}` 会生成 `device-0001`、`device-0002`，依此类推。
- **Name template**（名称模板，可选）：可使用 `{n}` 或 `{n:0Wd}`。
- **External ID template**（外部 ID 模板，可选）：每台设备你自己的业务 ID。也可以使用 `{random}` 为每台设备生成随机 ID。创建多台设备时，它必须包含 `{n}`、`{n:0Wd}` 或 `{random}`，以保证每台设备的 ID 各不相同。

**Preview**（预览）框显示这批设备将得到的首尾 ID 和名称。确认无误后，选择 **Create N devices**（创建 N 台设备）。

## 从 CSV 文件导入设备 {#importing-devices-from-a-csv-file}

**Import**（导入）会根据 CSV 文件创建设备。可用它加载你已在电子表格中维护的设备清单，或制造商提供的文件。

<GuideShot id="devices-import" alt="Import devices from CSV 面板。Credentials 控件提供 None（已选中）和 Factory credentials，提示“Create the devices only. Add credentials afterwards.”。下方是限制说明“A CSV file up to 5 MiB and 10000 rows, with a header row. UTF-8; comma, semicolon or tab separated.”、Choose a CSV file 按钮、带示例表头和示例行的“Or paste the rows”文本框，以及 Use pasted rows 按钮。" />

1. 在 **Credentials**（凭据）下，选择 **None** 表示只创建设备，或选择 **Factory credentials**（出厂凭据），在创建每台设备的同时创建工厂为其提供的凭据。
2. 通过 **Choose a CSV file**（选择 CSV 文件）选择文件，或粘贴行内容并选择 **Use pasted rows**（使用粘贴的行）。文件需要包含表头行，最多 10,000 行、5 MiB。
3. 在 **Map the columns**（映射列）下，检查文件中的哪一列对应哪个字段。必须映射 ID 列，并且每一行都需要设备类型：映射一个类型列，或选择 **Device type for the whole file**（整个文件使用同一设备类型）。选择 **Factory credentials** 时，还必须映射凭据类型列和凭据 ID 列。预览会显示将要发送的前几行。
4. 选择 **Check the file**（检查文件）。这是一次试运行：服务器对每一行的判定与真实导入完全一致，但不会创建任何内容。
5. 阅读 **What an import would do**（导入将会执行的操作）。每一行都有一个结果：**Created**（已创建）、**Already exists**（已存在）、**Conflict**（冲突）、**Invalid**（无效）或 **Refused**（被拒绝），未创建的行附有详细说明。可以按结果筛选行。
6. 选择 **Import N devices**（导入 N 台设备），其中 N 是检查发现将被创建的行数。进度条显示当前进度。**Stop after this batch**（本批完成后停止）会在批次之间干净地停止。再次导入同一文件会从停止处继续。
7. 完成后，摘要会说明创建了多少台设备、多少台已存在、多少台需要处理。**Download results**（下载结果）会保存每一行的结果，**Download failed rows**（下载失败行）只保存需要修正的行。修正后导入该文件即可。已创建的设备会被报告为已存在，不受影响。

选择 **Factory credentials**（出厂凭据）时，文件中包含密钥。你检查文件和导入文件时，控制台都会发送密钥。密钥不会显示，也不会写入结果，导入结束后会从页面中清除。文件本身需要你自行妥善保管。

列、凭据模式和各种结果的完整说明见[从 CSV 导入设备](/guides/importing-devices)。

## 导出列表 {#exporting-the-list}

**Export CSV**（导出 CSV）会把列表中的所有设备下载为 CSV 文件。文件包含每台设备的 ID、名称、类型、类型 ID、描述和创建时间，时间采用 ISO-8601 格式。文件不包含实时状态。表头与 **Import** 所需的一致，因此导出的文件可以原样再次导入。

导出过程中，按钮会显示已收集的行数，并附有 **Cancel export**（取消导出）按钮。导出完成后会有提示说明导出了多少行。导出最多 10,000 行。如果达到上限，控制台会告知文件只包含前 10,000 行。

## 禁用和启用设备 {#disabling-and-enabling-a-device}

禁用设备会切断它的连接，但不会删除它。可用它来隔离行为异常或可能已被入侵的设备，修复后再重新启用。

打开设备，选择右上角的 **Disable**（禁用）。控制台会请你确认。设备被禁用期间：

- 它的事件会被丢弃而不是存储，启用后也不会恢复；
- 它无法建立新连接，已有的连接也会被结束（如果平台无法确认这一点，禁用已保存，系统会提示你重复操作）。该连接结束时，设备会显示为已断开；
- 发给它的新命令会被拒绝；
- 此前已排队等待它的命令会被**暂扣**：既不发送，也不取消。

它的数据、凭据和配置都会保留。被禁用的设备在其页面和设备列表中带有 **Disabled** 徽章。

有命令被暂扣时，设备的 **Commands** 选项卡会显示数量，例如“2 queued commands held while this device is disabled”（设备被禁用期间暂扣了 2 条排队命令）。启用设备后，这些命令就可以发出。它们也可能在等待期间过期。如果它们永远不应发送，请选择 **Cancel all**（全部取消）。已经发出的命令无法召回。

要让设备恢复，请选择 **Enable**（启用）。它的事件会重新被存储，也可以再次连接并接收命令。

禁用设备的完整影响（包括配置和告警）参见[禁用设备](/guides/device-credentials#disabling-a-device)。

## 删除设备的影响 {#deleting-a-device}

删除设备无法撤销。设备及其凭据、别名、属性、分组成员关系和关系会立即删除。其 ID 会保留一段时间，参见[何时可以重用设备 ID](#reusing-a-deleted-device-token)。使用相同 ID 的新设备不会继承旧设备的任何记录：

- **实时状态、最新读数和位置**会被删除。新设备所有者的成员看不到旧设备的最后位置或读数。
- 平台仍为旧设备保留的**命令**（排队、保持或暂存状态）会被取消。为旧设备创建的命令绝不会发送给新设备，即使已交给传输通道但尚未确认。您发送给新设备的命令照常发送。
- 旧设备待处理的**更新分配**会被终止，相应的发布目标显示为已取消。新设备不会收到这些分配，也无法下载其制品。
- 旧设备上产生的**告警**会被删除，其检测规则也会清除状态，因此新设备第一次符合规则的读数会产生新的告警。仍处于活动状态的每个告警都会以一条说明设备已被删除的清除事件结束，因此其通知会停止升级。
- **事件历史**会保留。平台从旧设备收到的事件仍然存储，但不再显示在该设备所属的客户、区域或资产下。新设备发送的事件照常显示，即使其报告的时间早于删除时间。

各服务通过消息代理获知删除操作。如果消息代理不可用，删除仍会成功，其他服务会在代理恢复后同步。在此之前，旧设备的记录可能仍然可见。

此版本之前的删除操作遗留的记录也会得到处理。定期检查会清除已不存在设备的实时状态；为使用相同 ID 的旧设备创建的更新分配，不会提供给当前持有该 ID 的设备。对于升级后的服务首次启动时消息代理仍保留的删除操作（涵盖最近几天），相关命令会被取消。更早的删除操作遗留的待发送命令，如果早于当前持有该 ID 的设备，会被取消而不会发送。

### 何时可以重用设备 ID {#reusing-a-deleted-device-token}

删除设备后，清理任务移除删除记录时，同一租户内才能按常规流程重用该 ID。删除记录仍存在时，
创建、导入、批量创建和自动注册都会返回 `TOKEN_QUARANTINED`。清理任务会等待会话关闭，并根据
摄取流当前的保留设置核实到期时间。默认保留期最长约 21 天。启用严格 MQTT 交付时，保留期从消息
代理确认 MQTT 队列已清空后开始计算。响应中显示的重试时间是根据缓存的保留设置估算的，
拒绝响应可能省略该估计时间。

要立即创建设备，请使用其他 ID。如果你打算提前重用这个 ID，
拥有 `device:write` 权限的操作员可以查询 `deviceTokenQuarantine`，将其返回的 `deletionGeneration`
与 `overrideQuarantine: true` 一起传给 `createDevice`。使用 dcctl 时，请运行
`dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`，
并带上实例和租户的登录参数。操作会记入审计日志，
并且仍需等待会话关闭，若严格 MQTT 交付有要求，还需等待队列清空。对于证书设备，请参阅[证书恢复](../concepts/device-certificates.md#certificate-reset-and-recovery)。

### 限制 {#deleting-a-device-limits}

- **已知限制。** 显式恢复令牌后，已删除设备在删除前发送的库存报告仍可能更新新设备的 OTA 库存。
  请等旧设备停止上报后再恢复令牌。
- 平台在删除前接受但在删除后才处理的读数，可能会短暂恢复旧设备的实时状态。如果没有设备持有该 ID，定期检查会将其清除。如果已用该 ID 创建了新设备，新设备的第一条读数会将其替换，旧设备的读数绝不会应用到新设备上。
- 在再次发送告警通知之前，平台会检查该告警是否仍然存在。如果检查失败，仍会发送通知，以免故障导致真实告警被静默。请参阅[已删除设备的告警](../guides/notification-channels.md#deleted-originator)。
- 在升级期间，新旧版本的服务并存时，由旧版本处理的删除操作仍按旧行为执行，直到该版本被替换。请参阅[发布与升级](../deployment/releases-and-upgrades.md#v170-upgrade)。

## 设备页面 {#the-device-page}

在列表中选择一台设备即可打开其页面。页眉显示设备名称、ID（带复制按钮）、类型，以及被禁用时的 **Disabled** 徽章，还显示设备是否在线及起始时间、最近一次上报、所属客户和区域。星形按钮会把设备加入收藏夹。右侧是 **Start maintenance**（开始维护）、**Disable**（或 **Enable**）和 **Delete**（删除）。删除设备无法撤销。

页面有六个选项卡。含有多个部分的选项卡会将它们依次排列：选择某个部分的标题即可打开或关闭它。每个部分在首次打开时加载，关闭后仍保留你输入的内容。

| 选项卡 | 部分 |
| --- | --- |
| **Overview**（概览） | 当前需要关注的内容 |
| **Readings and events**（读数和事件） | 已存储的事件历史 |
| **Alarms**（告警） | 该设备上产生的告警 |
| **Commands**（命令） | **Commands**、**Configuration**、**Updates** |
| **Connection**（连接设置） | **Connectivity**、**Credentials**、**Send data**、**Gateway**、**eSIM**、**Replacement** |
| **Details**（详细信息） | **Basic**、**Assignment**、**Facets** |

你可能看不到全部内容：**Credentials**、**Send data** 和 **Replacement** 需要修改设备的权限，**Updates** 只在你的安装环境运行了更新服务且你有权查看更新时才会出现。**Alarms**（告警）需要 `alarm:read` 权限。访问权限仅限于租户部分范围的成员看不到 **Assignment**、**Gateway**、**Facets** 或 **Configuration**。

### 概览 {#device-overview}

使用 `device:read` 权限打开设备。**概览**根据你的角色显示连接状态、最新读数、活动告警、位置、待处理工作和近期活动。读数需要 `state:read`，读数历史需要 `event:read`。命令需要 `command:read`，配置需要租户范围的 `device:read`，更新需要 `artifact:read` 和更新功能区。上报位置需要 `location:read`。拥有 `location:read` 或 `location:installed:read` 即可查看安装位置。

概览初始显示四条读数和最多六条近期活动。每一部分都有链接通向相应的选项卡，可查看更多详情。拥有 `alarm:read` 时，可以查看活动告警。另有 `alarm:write` 时，可以对尚未确认的告警选择**确认**。

<GuideShot id="device-detail-overview" alt="Lobby thermostat 的 Overview 选项卡。Current readings 以卡片显示 co2、humidity、setpoint 和 temperature，每张卡片都有数值、距今时间和最近 6 小时的趋势线。旁边的 Active alarms 显示 No active alarms，Pending work 列出一项等待确认的配置和一项已排队的固件更新。下方是 Location（Building 1）以及列出最新测量的 Recent activity。" />

#### 此设备为什么没有上报？ {#device-silence}

当设备离线或从未上报时，**概览**顶部会显示**此设备为什么没有上报？**。它沿着读数从设备到存储值的路径依次检查，遇到第一个问题即停止，并给出解决该问题的链接：

1. 设备已启用；
2. 设备有有效的凭据；
3. 设备已连接；
4. 自最近一次存储的读数以来没有事件被拒绝（最多查看最近 7 天）；如果没有存储任何读数，则查看最近 24 小时；
5. 最近一次存储的读数之后没有指标键被丢弃。

已连接的设备只有在十分钟内没有存储读数且事件被拒绝时才显示此部分。如果设备在最近十分钟内有活动，但从未存储过读数（例如只发送位置的追踪器），则不显示。凭据缺失或过期只是可能的原因，因为可能由集成代设备发送，所以后面的检查仍会进行。控制台无法完成的检查会标明**未检查**及原因。例如，网关后面的设备使用网关的凭据；不通知断开的连接也无法判定为已断开。凭据和被拒绝事件的检查需要 `device:write`。如果在能够进行的检查中没有发现问题，此部分会列出无法检查的项目，并为读取失败的项目提供**重试**。这时请检查设备一侧：电源、网络或它发送的目标地址。

<GuideShot id="device-silence" alt="从未上报过数据的 Boiler room thermostat 的 Overview 选项卡。Why is this device silent? 列出五项检查：设备已启用；有有效凭据；无法检查其连接；过去 24 小时内没有事件被拒绝；无法检查其指标键。结论建议检查设备的电源、网络和发送地址，并链接到 How to send data。" />

### Basic {#basic}

**Basic**（基本信息）包含设备的类型、ID、名称和描述。

<GuideShot id="device-detail-basic" alt="设备 Lobby thermostat 的页面，ID bp-therm-001，类型为 Building Pulse Thermostat。页眉显示设备为 Online 及其起始时间、上次上报时间、所属客户和区域。右上角是实心星标以及 Start maintenance、Disable 和 Delete 按钮。选项卡依次为 Overview、Readings and events、Alarms、Commands、Connection 和 Details。Details 中的 Basic 部分已打开，显示 Name、Device type、灰色的 ID 输入框、Description、Aliases 和 Save changes 按钮。" />

你可以修改类型、名称和描述，然后选择 **Save changes**（保存更改）。ID 不可更改。

### Assignment {#assignment}

**Assignment**（分配）把设备与它服务的客户、区域或资产关联起来，用于组织设备的数据。它不决定设备能否上报：没有任何分配的设备仍然可以上报。

<GuideShot id="device-detail-assignment" alt="Assignment 部分。顶部是设为 Customer 的 Target type 选择器、显示“Select a target…”的 Target 选择器和 Assign 按钮。下方的表格列出三条分配，每条都有 Unassign 按钮：资产 bp-hvac-01、客户 bp-acme 和区域 bp-bldg-01。" />

选择 **Target type**（目标类型，**Customer**、**Area** 或 **Asset**），选取 **Target**（目标），然后选择 **Assign**（分配）。一台设备可以同时有多条分配。**Unassign**（取消分配）会移除其中一条。设备已经上报的事件会保留其记录时的分配。

参见[管理设备分配](/guides/managing-assignments)。

### Gateway {#gateway}

**Gateway**（网关）显示此设备所连接的网关，以及连接在此设备后面的设备。拥有修改设备的权限时，输入 **Gateway device ID**（网关设备 ID）并选择 **Assign gateway**（分配网关），或选择 **Move**（移动）更换已有网关。**Clear gateway**（清除网关）会移除该关系；旧网关下次为此设备发布数据时将被拒绝。网关本身不能再连接在另一个网关后面。

### Facets {#facets}

**Facets**（分面）包含描述这台设备的值，例如它所在的区域或楼层。**Browse** 和动态分组正是按这些值查找设备。

<GuideShot id="device-detail-facets" alt="Facets 部分。在“Facet values”下有两个分面：值为 lobby 的 Zone（STRING）和值为 1 的 Floor（LONG），各带 Save 和 Clear 按钮。Zone 下方有提示“Changing this value moves this entity in or out of: Rooftop units”。再下方，“Other attributes”列出 schedule（SHARED，STRING，weekday-standard）和 setpoint（SHARED，DOUBLE，22.5），各带 Delete 按钮，另有 Add attribute 按钮。" />

- **Facet values**（分面值）列出租户已声明的分面。输入值并选择 **Save**，或选择 **Clear**（清除）。当某个值决定动态分组的成员资格时，该部分会告诉你更改会让设备进入或退出哪些分组。
- **Other attributes**（其他属性）列出设备上存储的其余所有内容。你可以通过 **Add attribute**（添加属性）添加共享属性，也可以删除属性。设备上报的值（**CLIENT**）或平台设置的值（**SERVER**）仅供参考。共享属性同时也是设备[配置](#configuration)值所在的位置。

分面和浏览有单独的章节。

### Connectivity {#connectivity}

**Connectivity**（连接状态）显示设备是否已连接，以及它最近的读数。

<GuideShot id="device-detail-connectivity" alt="Connectivity 部分。显示 Online 徽章、Presence source 为“Inferred from activity”，以及 Last presence report、Last connect、Last activity 和 Last disconnect 行，截图中隐藏了时间。Presence timeline 显示“No connect or disconnect has been reported for this device.”。Latest readings 列出测量值 co2、humidity、setpoint 和 temperature，其值和更新时间已隐藏。" />

- 徽章显示 **Online**、**Disconnected** 或 **Offline**。
- **Presence source**（状态来源）说明状态是如何得知的。**Reported by the transport**（由传输层报告）表示连接本身告知了 DeviceChain。**Inferred from activity**（根据活动推断）表示 DeviceChain 根据设备最近一次发送数据的时间做出判断。
- **Last connect**（最近连接）、**Last activity**（最近活动）和 **Last disconnect**（最近断开）给出相应的时间。
- **Latest readings**（最新读数）列出每个测量值的最新取值及其到达时间。

当一台通过推断判断状态的设备安静了一段时间后，该部分会增加一条“No recent activity”（近期无活动）的提示：它已有一段时间没有发送任何数据，而上报间隔较长的健康设备看起来也是如此。

如果设备的配置文件声明了位置，或者设备上报过位置，还会出现 **Last known position**（最后已知位置）部分，其中包含纬度、经度，以及已上报时的海拔、精度、速度和航向。截图中的恒温器两者都不满足，因此不显示该部分。

### Readings and events {#events}

**Readings and events**（读数和事件）是设备已存储的事件历史，按时间从新到旧排列，每页 25 条。可以在表格上方缩小范围：

- **Time range**（时间范围）：最近 1 小时、24 小时、7 天或 30 天、全部时间，或自定义范围。自定义范围包含两端，其 **To**（至）涵盖所指的整分钟。时间以你的时区显示。
- **Event types**（事件类型）：选择一个或多个类型，如 **Alert** 或 **Location**。**All types**（全部类型）清除选择。
- **Recorded against**（记录对象）：选择 **Asset**、**Area**、**Customer** 或 **Group** 并输入其 ID，只查看设备分配给该实体期间记录的事件。

各页读取至你选定时间范围的那一刻，因此翻页时新事件不会使行发生移动。选择 **Refresh**（刷新）可包含之后到达的事件。更改任何筛选条件都会回到第一页。

<GuideShot id="device-detail-events" alt="Readings and events 选项卡。顶部是时间范围（已选 All time）和 Refresh 按钮，其下是事件类型（已选 All types）以及设为 Anything 的 Recorded against 筛选器。下方的表格列为 Occurred、Type 和 Source。每行的类型都是 Measurement，来源都是 http1，截图中隐藏了时间。" />

每一行显示事件发生的时间、类型（如 **Measurement**）以及事件到达时使用的来源。**Monitor → Event history**（事件历史）以相同方式在你可读取的所有设备中搜索，并可按单个设备筛选。

### Alarms {#alarms}

**Alarms**（告警）列出此设备上触发的告警，每页 10 条，每 30 秒刷新一次。拥有 `alarm:write` 权限时，你可以在这里确认尚未确认的活动告警。表格上方的链接会打开租户告警列表，以执行其他告警操作。

### Commands {#commands}

**Commands**（命令）用于向这一台设备发送命令，并跟踪已发给它的命令。

<GuideShot id="device-detail-commands" alt="Commands 选项卡中的 Commands 部分，其下的 Configuration 和 Updates 处于收起状态。Command 选择器显示“Select a command”，提示为“The commands this device's published profile declares.”，Issue command 按钮不可用。下方的表格列为 Queued、Name、Status 和 Result，显示一条命令 set-setpoint，状态为 Sent，尚无结果。" />

**Command** 选择器会列出设备配置文件声明的命令。选择一条后，控制台会显示其参数表单。

<GuideShot id="device-commands-parameter-form" alt="已选择“Set temperature setpoint (set-setpoint)”的 Commands 部分。出现两个参数字段：标记为必填的 setpoint，提示为“Target temperature · in Cel · 10–30”；以及显示“Select a value”的 mode 选择器，提示为“Operating mode”。Issue command 按钮现在可用。" />

填写参数并选择 **Issue command**（下发命令）。表单会在发送之前按配置文件检查每个值，例如允许的范围。如果配置文件没有声明任何命令，你可以改为输入任意命令名称和可选的载荷。

下方的表格列出设备的命令及其状态（如 **Queued**（已排队）、**Sent**（已发送）或 **Successful**（成功））和设备上报的结果。尚未到达设备的命令（**Queued**、**Held**（已挂起）或 **Parked**（已暂存））带有 **Cancel**（取消）按钮。已经发出的命令无法取消。

各状态的含义参见[命令](/concepts/commands#command-lifecycle)，发送和跟踪命令的方法参见[发送命令](/guides/sending-commands)。若要一次向多台设备发送命令，请使用命令批次。

### Configuration {#configuration}

**Configuration**（配置）显示 DeviceChain 为设备保存、供其应用的设置，以及设备是否已应用。

<GuideShot id="device-detail-configuration" alt="Configuration 部分。一个 Pending 徽章和文字“Revision #3 is waiting to be applied; the device has not reported a revision.”。下方是带 sha256 摘要的 Desired revision #3、显示“Never reported”的 Reported revision，以及 Report status、Reported 和 Last synchronized 的短横线。Declared keys 表列出 setpoint（DOUBLE）、schedule（STRING）和 reportIntervalSeconds（LONG）及其说明。“Undeclared shared attributes”显示 floor 和 zone。接着是 Desired document（一行包含 schedule 和 setpoint 的 JSON）、Copy from another device 选择器和 Revision history。" />

设备的配置是由其共享属性构成的一个小型文档，只包含其配置文件声明的键。每次变更都会生成一个带编号的**修订版本**，并发送给设备。

- 顶部的徽章说明设备是否是最新的。**In sync**（已同步）表示它已应用最新修订版本。**Pending**（待应用）表示有修订版本正等待应用。**Out of date**（已过期）表示自最新修订版本以来数值已发生变化。下一次写入声明的键或设备下一次同步时，会生成新的修订版本。**No revision yet**（尚无修订版本）表示还没有生成过任何修订版本。
- **Desired revision**（期望修订版本）是最新的一个，**Reported revision**（已上报修订版本）是设备最后一次声明其持有的版本。**Report status**（上报状态）是设备对它的处理结果：**Received**（已接收）、**Applied**（已应用）或 **Rejected**（已拒绝）。设备拒绝配置时，会列出原因。
- **Declared keys**（已声明的键）列出配置文件在其生效的已发布版本中声明的键。你在 [Facets](#facets) 部分中以共享属性的方式修改它们的值。
- **Undeclared shared attributes**（未声明的共享属性）是配置文件未提及的共享属性，它们永远不会发送给设备。
- **Desired document**（期望文档）是发送给设备的确切文档。
- **Revision history**（修订历史）按从新到旧的顺序列出设备的修订版本，并显示每个修订版本由谁生成。

你可以让设备恢复到较早的配置，或给它套用另一台设备的配置。两种情况下，控制台都会先显示预览，只有选择 **Apply**（应用）后才会生效。

要恢复较早的修订版本，请在 **Revision history** 中选择该行的 **Restore**（恢复）。

<GuideShot id="device-configuration-restore" alt="向下滚动后的 Configuration 部分。“Restore revision #2”预览写着“Applying changes 1 key. It creates a new revision and sends it to the device; earlier revisions are kept unchanged.”。其表格列为 Key、Current、After 和 Change：schedule 保持 weekday-standard，setpoint 从 22.5 变为 21，标记为 Changed。随后是 Apply 和 Cancel 按钮。下方是 Revision history 表，列出修订版本 #3 和 #2、它们的摘要、创建时间和修改者，#2 上带有 Restore 按钮。" />

要复制另一台设备的配置，请在 **Copy from another device**（从另一台设备复制）下选取该设备，然后选择 **Preview changes**（预览更改）。复制的是那台设备的最新修订版本。

<GuideShot id="device-configuration-copy" alt="已选择 Rooftop AHU 1 return air 的 Copy from another device 部分。标题为“Copy the configuration of “bp-therm-002””的预览写着“Applying changes 3 keys.”。其表格显示 reportIntervalSeconds 新增为 300，schedule 被移除，setpoint 从 22.5 变为 19.5。随后是 Apply 和 Cancel 按钮。" />

预览会列出每个键的 **Current**（当前值）、应用后的 **After**（新值），以及它是 **Added**（新增）、**Changed**（变更）还是 **Removed**（移除）。应用后会生成新的修订版本并发送给设备，较早的修订版本保持不变。如果该设备的配置文件没有声明配置中包含的每一个键，变更会被拒绝。

设备如何接收和上报配置，参见[恢复或复制配置](/guides/connecting-a-device#restore-copy-configuration)。

### Updates {#updates}

**Updates**（更新）显示分配给设备的空中升级及其更新历史，相关内容见空中升级一章。

### Credentials {#credentials}

**Credentials** 保存设备连接时用来证明自身身份的凭据。

<GuideShot id="device-detail-credentials" alt="设备 Rooftop AHU 2 return air 的 Credentials 部分。顶部是一个表单，包含设为 Access token 的 Type 选择器、带 Generate 按钮的 Access token 输入框和 Add credential 按钮。下方的表格列出两条已启用的凭据：ID 为 rooftop-ahu-2 的 MQTT password，附带说明“Password is set. It cannot be shown.”，带 Set new password 和 Delete 按钮；以及 Access token，附带说明“Access token is set. It cannot be shown.”，带 Set new token 和 Delete 按钮。" />

有三种类型：

- **Access token**（访问令牌，API 中为 `ACCESS_TOKEN`）：设备出示一个令牌。可以粘贴自己的令牌，或选择 **Generate**（生成）。之后可用 **Set new token**（设置新令牌）更换。
- **MQTT password**（MQTT 密码，`MQTT_BASIC`）：设备使用用户名和密码连接。
- **X.509 certificate**（X.509 证书，`X509_CERTIFICATE`）：设备出示客户端证书。你登记证书并指明它必须链接到的信任锚（参见[预配与信任锚](./provisioning-and-trust-anchors.md)）。

选择 **Type**（类型），填写字段，然后选择 **Add credential**（添加凭据）。一台设备可以有多个凭据。**Delete** 会移除其中一个，此后设备无法再用它进行认证。

MQTT 密码只显示一次：在你添加凭据之后，或选择 **Set new password**（设置新密码）更改之后。平台只保存单向摘要，因此永远无法再次显示该密码。

<GuideShot id="device-credentials-shown-once" alt="Credentials 部分，其中有一个高亮框，标题为“New password set”。内容写着“Copy it now. You won't see this password again; the old one no longer works.”，随后显示用户名 rooftop-ahu-2 和带复制按钮的新密码（截图中已隐藏），以及 Done 按钮。" />

复制密码并交给设备，然后选择 **Done**（完成）。设置新密码后，旧密码在保存的那一刻就会失效。

参见[设备凭据](/guides/device-credentials)。

### Send data {#send-data}

**Send data**（发送数据）会生成一条可直接运行的命令，用来发送设备的第一条测量数据：MQTT 使用 `mosquitto_pub`，HTTP 使用 `curl`。选择传输方式（设备有多个凭据时还要选择凭据），然后用复制按钮复制命令。

命令使用设备的令牌和凭据（对访问令牌，它显示 `<access-token>` 以代替令牌，因为控制台无法读回令牌：请粘贴你签发的那个，丢失时请替换令牌），以及其配置文件**已发布**版本中的指标，并填入配置文件接受的示例值。只存在于草稿中的指标不会被使用，因为平台按已发布版本校验读数。如果已发布版本中没有示例可用的指标，命令会改为发送一个未声明的读数；只要其值是数字，就会被存储。最多包含八个指标。

这些命令是为 bash 或 zsh 等 POSIX shell 编写的。在 Windows 上，请在 WSL 或 Git Bash 中运行：PowerShell 和 `cmd.exe` 对引号和换行的解释不同，命令发送的内容将与显示的不一致。

控制台无法得知某些值，因此命令为每个这样的值留下一个占位符：

| 占位符 | 替换为 |
| --- | --- |
| `<instance-id>` | 安装实例时选定的实例 ID，即去掉 `dci-` 前缀后的实例 Kubernetes 命名空间。 |
| `<mqtt-host>` | MQTT 监听器对外暴露的主机。该监听器使用 TLS，因此请将实例 CA 证书保存为 `instance-ca.crt`。 |
| `<ingest-host>` | HTTP 摄取监听器的主机，端口 8081。默认安装不会将其暴露到集群之外，唯一例外是实例 HTTPS 地址上的入站集成 webhook `/api/integrations/{tenant}/{integration}`；参见[你的第一台设备](/quickstart/first-device#5-open-a-path-to-the-ingest-endpoint)。 |
| `<password>` | `MQTT_BASIC` 凭据的密码。它只在设置时显示一次。如果遗失，请在 **Credentials** 部分中设置新密码。 |

当命令不可能成功时，该部分不提供命令，而是说明需要修正什么：

- 设备已**禁用**。已禁用设备的事件在到达时即被丢弃。
- 示例命令需要已启用且未过期的**Access token**（访问令牌）或 **MQTT password**（MQTT 密码）。请先在 **Credentials**（凭据）中添加其中一种。示例命令无法使用 X.509 证书。

未分配给任何对象的设备也可以发送数据，其事件会被存储。

与 **Credentials** 一样，该部分需要修改设备的权限。

HTTP 返回 `202` 或收到 MQTT 确认，只表示事件已被接收，并不表示已被存储。请在 **Readings and events** 选项卡中查看。

参见[连接设备](/guides/connecting-a-device)。

### Replacement {#replacement}

**Replacement**（更换）用于更换硬件：某台设备已损坏，由新设备接替。设备保留其身份、历史、告警、分配和分组成员资格。有两项会改变：旧设备能够使用的所有凭据都会被禁用，并为新设备签发新凭据；旧设备的 [eSIM 清单](#esim-inventory)会被清除，直到新设备上报自己的清单或由操作员记录。

填写原因以及新设备的序列号（如有），然后选择 **Replace unit**（更换设备）。新凭据只显示一次，请在离开页面前复制。在新设备接替之前，平台会关闭发给旧设备的命令和固件更新，并结束其连接。这可能需要几分钟。

- **如果页面要求您接受某些情况**，请阅读该消息。在未强制执行声明（claims）的租户中，平台无法排除所有发给旧设备的内容，例如旧设备在更换前通过 HTTP 获取的命令。请填写原因，勾选复选框，然后再次选择 **Replace unit**。历史会记录您已确认。如果消息列出了尚未结束的固件消息，请稍后重试。如果无法等待，请先停止消息中所列每个 pod 所在的节点并删除该 pod，否则发给旧设备的固件仍可能到达新设备。然后通过 API 确认列出的每个票据（ticket）。只要票据所属的 pod 仍然存在，该票据就不会被接受。
- **如果更换中途停止**，在完成之前该设备不会收到命令或更新。请打开该部分并再次选择 **Replace unit**。任何有权修改设备的人员都可以执行此操作。device-management 重启后约两分钟内，平台可能会拒绝；请在此之后重试。
- **如果旧设备使用 LwM2M 或 Sparkplug 适配器，请先将其从适配器中移除。** 否则其读数仍会以此设备的名义到达。
- **在 v2.0 之前更换过的设备无法再次更换。** 请将新硬件注册为新设备。
- **更换需要 update-management**（默认安装已包含），以及平台自带的、启用了设备认证的 MQTT 代理。
- **更换还需要写入者普查**，它默认关闭。未开启时，平台会拒绝所有更换请求（包括已确认的请求），并且不做任何更改。请由平台运维人员[开启普查](../guides/enforcing-control-holds.md#census)。它需要 Kubernetes 1.30 或更高版本，以及由 `dcctl` 安装的正式发布镜像。

请勿自行为现有设备签发新凭据来接入新硬件。这样会跳过更换操作所执行的收尾工作：发给旧设备的命令和更新仍可能到达新设备，旧设备的 eSIM 清单也会保留在该设备上。如需隔离故障或丢失的设备，请在设备页面选择 **Disable**（禁用）并确认。平台会阻止新连接、丢弃传入事件并暂存排队中的命令。重新启用设备后，这些命令仍可能发出。

更换之后，旧设备以 QoS 2 发送的读数，或被您自己的代理（broker）滞留的读数，仍可能为新设备触发规则。

<GuideShot id="device-detail-replacement" alt="设备 Boiler room thermostat 的 Replacement 部分。表单要求填写原因和新设备标识符，其下方是 Replace unit 按钮，再下方的历史部分显示尚无更换记录。" />

表格列出此前的更换记录：时间、操作人、原因、新设备以及停用了多少条凭据。

## 相关内容 {#related}

- [设备类型与配置文件](/user-guide/device-types-and-profiles)
- [领域模型](/concepts/domain-model)
- [设备在线状态](/concepts/device-presence)
- [命令](/concepts/commands)
- [从 CSV 导入设备](/guides/importing-devices)
- [设备凭据](/guides/device-credentials)
- [管理设备分配](/guides/managing-assignments)
- [连接设备](/guides/connecting-a-device)
- [入站集成](/guides/inbound-integrations)

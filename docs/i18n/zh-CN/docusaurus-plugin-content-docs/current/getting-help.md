---
sidebar_position: 6
title: 获取帮助
---

# 获取帮助 {#getting-help}

DeviceChain 的开发过程是公开的。如果某个功能无法正常工作，或某篇文档没有提供你需要的信息，请告诉我们。尽早提交一份不够完善的报告，比迟迟提交一份精心整理的报告更有价值，因为路线图和这些文档会根据大家遇到的问题调整。

遇到运维事故时，请先查阅[故障排查与日常运维](./deployment/troubleshooting.md)，按症状找到相关检查和恢复步骤。

## 去哪里反馈 {#where-to-go}

| 反馈内容 | 反馈渠道 |
| --- | --- |
| 问题，或让你困惑的内容 | [Discussions](https://github.com/devicechain-io/devicechain/discussions) |
| 想法或功能请求 | [Discussions → Ideas](https://github.com/devicechain-io/devicechain/discussions/categories/ideas) |
| 功能出现故障 | [提交 Issue](https://github.com/devicechain-io/devicechain/issues/new/choose) |
| 安全漏洞 | [在 GitHub 上私下报告](https://github.com/devicechain-io/devicechain/security/advisories/new)；如果无法使用 GitHub，请发送邮件至 **admin@devicechain.io**。请不要公开提交 |

无需确定问题一定是缺陷才反馈。如果你无法判断观察到的行为是否符合设计，这种不明确之处本身就值得报告。

## 如何提交有用的 Issue {#filing-a-good-issue}

Issue 表单会询问我们原本需要再向你索取的信息。以下两项最能节省时间：

- **使用的版本。** 运行 `dcctl version`，或者提供你安装的 Chart 或镜像标签。
- **在哪一步停住。** 不必讲述整个过程：指出最后一个成功的步骤和第一个失败的步骤。对于始终没有到达的数据，请依次说明设备是否连接、事件是否被记录，以及控制台是否显示了任何内容。

安装问题尤其需要环境信息。初次启动是我们最难复现的环节，因为我们只有自己的机器。请提供：

- Kubernetes 发行版和版本
- 主机操作系统和 CPU 架构
- `kubectl get pods -A` 的输出

`dcctl preflight` 本身就能发现许多环境问题。即使检查通过，也请粘贴其输出。

:::caution 粘贴前先隐藏敏感信息
日志和命令输出可能包含令牌、连接字符串和内部主机名。
Issue 和 Discussions 都是公开的。
:::

## 遥测数据缺失的三个常见原因 {#things-that-silently-swallow-data}

大多数遥测数据缺失的报告都源于以下三个原因。先排除它们，通常比等待回复更快。

- **设备令牌未注册，或凭据被拒绝。** *未分配*并不是问题：未分配设备的事件仍会被存储并投影，只是没有可归属的客户、区域或资产。平台不认识的令牌，或被拒绝的凭据，才是问题。MQTT 可能拒绝连接，HTTP 可能立即返回 `401`。如果检查没有明确结果，HTTP 可能返回 `202`，之后 device-management 仍可能拒绝事件。重试结束后，你可以查看它的日志和 `failed-events` 流。
- **配置文件没有声明这项测量，而且它的值不是数字。** 平台按数字处理未声明的测量值：
  - 未声明、但值为数字的测量会原样存储，不产生任何警告。例外是 `NaN`、`Inf` 以及绝对值达到或超过 1,000,000,000,000 的值，存储无法保存这些值：仅丢弃这一条，并在 device-management 日志中记录警告。
  - 未声明且值不是数字的测量会被丢弃，仅丢弃这一条，并在 device-management 日志中记录警告。这包括 `"ok"` 之类的文本值，也包括写成 `true` 或 `false` 的布尔值：`true` 转为 1、`false` 转为 0 的转换只适用于声明为布尔数据类型的指标。同一条消息中的其他读数会被存储，设备也会收到正常的确认，因此发送方看不到这次丢弃。每条被丢弃的测量都会按原因计入 `devicechain_devicemanagement_resolve_measurement_dropped_total`；警告日志会指明租户、设备、指标和原因。只要这组信息还在缓存中，每个进程就只警告一次。

    同样的信息也能在控制台的设备页面上查看：设备丢失键时，标签页上方的提示会说明丢失了多少个键，**Connectivity**（连接）部分会列出每个键、丢弃原因、最后丢弃的值（最多 64 字节）、丢弃次数和最近一次的时间。同一份列表也可以通过 device-state GraphQL 端点的 `droppedMeasurements` 获取。每个设备最多保留 32 组键和丢弃原因，凡是能读取该设备最新读数的用户都能看到。
  - 如果值无法按声明的类型解析，整个事件会被送入死信队列。对于数值指标，这包括 `NaN`、无穷大和绝对值达到或超过 1,000,000,000,000 的值。如果 `STRING` 值超过 4,096 字节或含有 NUL 字节，平台只会丢弃这一项。

  在配置文件中把该指标声明为 `BOOLEAN`，可以解决布尔值的问题。`"ok"` 这样的文本只有在配置文件中把该键声明为 `STRING` 指标时才会被存储，未声明的文本会被丢弃。如果你将指标声明为数值类型，超出范围的值会导致整个事件被拒绝。用 `STRING` 可以把相同的数字保存为文本。
- **你查看的租户与设备上报的租户不同。**

## 可以期待什么 {#what-to-expect}

DeviceChain 由一个小团队维护，因此回复可能需要几天。Issue 暂时没有得到答复，并不意味着被忽略。包含版本和明确失败步骤的报告通常能最快解决，因为维护者无需先往返询问就能开始排查。

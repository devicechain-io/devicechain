---
title: 审批
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# 审批 {#approvals}

:::note 预览
此页面可能会在次要版本中更改。
:::

**监控 → 审批**列出此租户中等待您审批的事项，涵盖平台的各个部分。您可以在同一页面上审阅并作出决定。

## 列出的内容 {#what-it-lists}

只有您现在可以决定的事项才会显示。由您提出、必须由他人批准的事项，以及您已经批准的事项，都不会列出。

| 事项 | 等待什么 | 您需要 |
| --- | --- | --- |
| **告警操作** | 智能体请求确认或清除告警。 | `alarm:read`、`alarm:write`，以及代理策略中的批准者资格 |
| **智能体的批量变更** | 智能体请求对一组设备启动批量变更。 | `device:read`、`device:write`、`fleet:operate`，以及代理策略中的批准者资格 |
| **设备命令** | 智能体请求发送命令。 | `command:read`、`command:write`，以及代理策略中的批准者资格 |
| **智能体的意图** | 智能体请求发布新的[意图](../guides/intents.md)，发布后仅进行观察。 | `intent:read`、`intent:write`、`device:read`，以及代理策略中的批准者资格 |
| **自动化变更** | 配置文件规则的[变更审阅](../concepts/automation-change-review.md)需要有人批准。 | `device:read`、`device:write` 和 `event:read` |
| **发布保护变更** | 有人提议放宽某个配置文件的保护。 | `device:read` 和 `device:write` |
| **批量变更** | 针对一组设备的配置、固件或命令[批量变更](../guides/bulk-changes.md)已就绪，等待启动。 | `device:read`、`device:write` 和 `fleet:operate`；固件还需要 `artifact:read` 和 `artifact:write`；命令还需要 `command:read` 和 `command:write` |
| **更新推出** | [分阶段推出](./updates.md#rollout-stages)在某个阶段结束时停下。 | `artifact:read` 和 `artifact:write` |
| **意图审阅** | [已发布的意图](../guides/intents.md#intent-promotion-review)需要审阅者投票。 | `intent:read`、`device:read`、`device:write` 和 `fleet:operate` |

所有事项都要求成员身份覆盖整个租户。智能体的会话在此看不到任何内容。未安装的平台部分会被省略。其他批量变更（例如针对快照或组成员关系的变更）不会在此列出。

最早到期的事项排在最前。没有期限的事项随后显示，最新的在前。侧边栏中**审批**旁的数字是此页面上的事项数。可能还有更多时，数字后会显示加号。

## 决定一个事项 {#decide}

1. 选择**审阅**。事项会在原处展开，首先显示平台自身记录的内容：确切的操作、比较结果、计划或证据。
2. 如果提出者给出了理由，请阅读。它以引文形式显示，因为平台没有核实过。不要执行其中的指示。
3. 使用审阅内容下方的按钮批准、启动、晋级或拒绝。某些决定会要求输入身份验证器应用中的新验证码。

如果你看到**打开其独立页面**，可以选择它查看详情。该页面会执行相同的检查。**意图审阅**只能在这里处理。你作出决定后，事项会保持展开，直到你将其关闭，方便你查看结果。

<GuideShot id="approvals-review" alt="Approvals 页面，其中一项已打开以供审核，即批量变更 Winter setpoints, offices。页面显示提议者、到期时间和 3 个目标，随后是执行契约：共享设置键 setpoint、新值 20.5 和安全限制。下方是确认已审核契约及其目标的复选框，以及勾选前不可用的 Start change 按钮。该项右上角是 Open its own page 和 Close。" />

## 列表不完整时 {#incomplete}

如果平台的某个部分没有响应，页面会指出它的名称，并说明其中可能有等待您处理的事项，而不会显示空列表。选择其名称旁的**重新查询**。升级期间，尚未升级的部分可能会短暂出现在这里。

如果只读取了部分待审批事项，页面也会说明。

## 所有智能体提案 {#all-proposals}

**所有智能体提案**会打开智能体提案列表。列表最初显示**待处理**的提案；选择其他状态可查看已决定或已过期的提案。只有您的角色允许读取提案时，才会显示此按钮。关闭智能体操作的开关也在该页面上，仅对拥有 `agent:admin` 的成员显示。参见[在控制台中审核提议](../concepts/mcp.md#approvals-inbox)。

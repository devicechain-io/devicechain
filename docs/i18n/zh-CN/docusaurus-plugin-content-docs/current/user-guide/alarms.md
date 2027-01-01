---
title: 告警
sidebar_position: 6
---

import GuideShot from '@site/src/components/GuideShot';

# 告警

告警是检测规则在某件事需要人来关注时触发的内容。**Alarms**（告警）页面列出租户中的所有告警，并随着告警的触发、变化和解除而实时更新。本章面向监视和处理告警的运维人员：阅读列表、筛选、确认和清除告警，以及导出列表。

## 告警列表 {#the-alarm-list}

在侧边栏中选择 **Monitor → Alarms**。每一行是一条告警。

<GuideShot id="alarms-list" alt="Alarms 页面，带有 All states、All severities、Any acknowledgement 和 Any maintenance history 筛选器以及 Export CSV 按钮。描述旁有一个绿色的 Live 指示。表格列出 temperature 指标上的 Warning 级 Early heat warning 告警和 Major 级 Building Pulse over-temperature 告警，每条都有对应的恒温器、数值和触发时间。最新的几条为 Active，带 Acknowledge 和 Clear 按钮，其余为 Cleared。" />

各列含义：

- **Severity**（严重程度）：Critical（严重）、Major（主要）、Minor（次要）、Warning（警告）或 Indeterminate（不确定），由触发告警的规则设定。
- **Status**（状态）：条件成立期间为 **Active**（活动），条件解除或有人清除后为 **Cleared**（已清除），已有人接手的活动告警为 **Acknowledged**（已确认）。
- **Originator**（来源）：触发告警的设备。
- **Alarm**（告警）：显示告警名称。如果没有名称，就显示告警键。下方是指标。
- **Value**（值）：告警看到的最新读数。
- **Raised**（触发时间）：告警被触发的时间。
- **Actions**（操作）：针对活动告警的 **Acknowledge**（确认）和 **Clear**（清除）。

描述旁的 **Live**（实时）指示表示页面正在实时接收变化。如果连接中断，它会显示正在重新连接，恢复后页面会自行追上。页面还会每 30 秒自动刷新一次，因此遗漏的变化不会长期滞留。

一条告警始终是一行。如果条件停止后又重新出现，同一条告警会再次变为活动，而不会新增一行。共用同一告警键的规则还可以提高或降低同一条告警的严重程度。[告警生命周期](/concepts/event-processing#the-alarm-lifecycle)对这两点都有说明。

控制台首页会显示可用的告警名称和设备名称。设备概览使用告警名称，仪表板上的告警表格和时间线还可以显示设备名称及读数单位。缺少告警名称时，这些视图会显示告警键。滚动升级期间，旧版 Pod 触发告警后，名称或读数详情可能为空，直到 v2.0 再次触发告警并提供相关信息。控制台刷新时会重试读取新字段。告警表格组件的严重程度和状态筛选仅应用于已加载的行。

在 device-management GraphQL 中，可在告警字段选择中加入 `alarmName`、`originatorName`、`lastValueMetricKey` 和 `unit`。这些字段允许为空，除告警访问权限外，还需要租户范围的 `device:read`。较早的记录和未包含读数详情的告警可能返回空值。

## 筛选 {#filtering}

你可以按状态（**Active** 或 **Cleared**）、严重程度、确认情况（**Unacknowledged**（未确认）或 **Acknowledged**）以及维护历史筛选告警。每个筛选器都会打开一个可搜索的简短列表。

<GuideShot id="alarms-filter" alt="Alarms 页面，状态筛选器已展开，提供 Active 和 Cleared，位于告警列表上方。" />

筛选器可以组合。例如，选择 **Active** 和 **Unacknowledged** 可以看到仍待确认的活动告警。点击筛选器内的 × 即可清除该筛选。

## 确认与清除 {#acknowledging-and-clearing}

**Acknowledge** 表示“我来处理”。告警保持活动状态，状态变为 **Acknowledged**，平台会记录谁在何时确认了它。确认还会停止对该告警的重复通知。

**Clear** 用于手动关闭告警。大多数告警会在规则条件不再成立时自行清除，所以你很少需要它，但对于你确知已经解决的告警，可以用它来关闭。

<GuideShot id="alarms-acknowledged" alt="筛选为 Acknowledged 的 Alarms 页面，显示一条 Major 告警，即某台恒温器上的 Building Pulse over-temperature，状态为 Acknowledged，带 Clear 按钮。显示“Showing 1–1 of 1 result.”。" />

需要了解的几点：

- 已确认的告警保留 **Clear** 按钮，但不再有 **Acknowledge**。
- 如果已确认的告警被清除，之后其条件又重新出现，平台会重新打开同一条告警，并清除其确认状态，因此需要再次确认。
- 只有你的角色允许修改告警时才会出现这些按钮。没有该权限时，页面是只读的。

## 告警负责人（v2.3 预览版） {#alarm-owners}

**Owner**（负责人）一列显示谁在处理当前的活动告警。
接手告警不会改变告警的确认状态。
通知和升级流程仍按策略继续。
成为负责人不会让你获得额外权限。
告警清除后再次触发时，起初没有负责人。

只有登录后能访问整个租户的用户才能使用这项功能。
有了 `alarm:read` 权限，你就能看到告警由你负责、由别人负责，还是无人负责。
你可以按负责人筛选出自己负责或无人负责的活动告警。
负责人变更记录会记下谁在什么时候更改了指派。
只要系统还保留之前各次告警的历史，你就能查看当时的变更记录。

要接手、转交活动告警或取消指派，你需要同时拥有 `alarm:read` 和 `alarm:write` 权限。

- 如果告警无人负责，点击 **Take**（接手） 就能成为负责人。
- 点击 **Assign to...**（指派给...），就能把告警交给同一租户中符合条件的其他成员。
  对方也需要在整个租户内拥有 `alarm:read` 和 `alarm:write` 权限。
  要选择其他成员或在列表和历史记录中查看姓名，你需要 `member:read` 权限。
- 点击 **Release**（取消指派） 后，告警就无人负责了。
  任何有权更改指派的人都可以取消指派。

要成为基于位置数据或尚未分类的告警的负责人，你还需要 `location:read` 权限。
如果负责人的账号被停用，或负责人被移出租户，告警仍归原负责人。
有了 `member:read` 权限，你就能看到该负责人已不可用。
这时你可以取消指派或把告警交给其他人。

如果两个人同时接手同一条告警，只有第一个操作会成功。
如果系统提示指派已变更，说明你看到的信息已经过时。
告警也可能已经清除或进入了新一轮告警周期。
请刷新列表，核对当前负责人后再试。

**运维设置**

这项预览功能默认关闭。
请等到 `device-management` 和 `user-management` 的所有 Pod 都运行 v2.3 或更高版本。
请在 `values.yaml` 中保留现有设置，因为 `--values` 会替换已保存的设置。
在文件顶层加入 `alarmOwnersPreview: {enabled: true}`。
单独执行一次 `dcctl upgrade <provider> <instance> --values values.yaml` 来启用这项功能。
要关闭预览功能，请将 `enabled` 改为 `false` 后再次执行该命令。
关闭后，系统会保留已有的负责人变更记录。

## 导出列表 {#exporting-the-list}

**Export CSV**（导出 CSV）会保存所有符合当前筛选条件的告警，而不仅是你正在查看的这一页，最多 10,000 行。如果符合条件的告警更多，控制台会提示导出在上限处停止，你可以收窄筛选条件来获取其余部分。文件包含每条告警的 ID、严重程度、状态、是否已确认、来源、告警键、指标、值，以及触发和清除的时间。

## 相关内容 {#related}

- [检测规则](/user-guide/detection-rules)，这些告警由它触发
- [事件处理与告警](/concepts/event-processing#the-alarm-lifecycle)：告警生命周期与升级
- [配置通知渠道](/guides/notification-channels)，让告警通过邮件发送或发布到 Webhook
- [通知策略](/user-guide/notification-policies)，用于在静默时段内暂存策略的通知

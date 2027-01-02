---
title: 控制台概览
sidebar_position: 2
---

import GuideShot from '@site/src/components/GuideShot';

# 控制台概览

本章简要介绍每个页面都会出现的部分：主页、侧边栏、带租户标识的页眉，以及当控制台的某个部分在你的安装环境中不可用时看到的提示。

本章面向刚接触控制台的读者。读完这一章，后面的章节会更容易理解。

## 主页 {#the-home-page}

登录后，主页会按姓名问候你。如果你拥有整个租户的 `device:read` 权限，主页会显示租户的 **Devices**（设备）总数。如果你拥有整个租户的 `state:read` 权限，还会显示 **Online**（在线）和 **Offline**（离线）的设备数量。从未上报过数据的设备不计入这两项。拥有 `alarm:read` 权限时，会显示每种严重程度的活动告警数量。选择任一数字即可打开对应列表。

数字下方依次是 **Active alarms**（活动告警）、**Recent disconnects**（近期断开连接）、**Dashboards**（仪表板）、**Bulk changes in progress**（进行中的批量变更）和 **Update rollouts**（更新发布）面板。你只会看到自己的角色有权读取的面板。

<GuideShot id="console-home" alt="控制台主页。左侧是侧边栏。页眉显示 Home，右上角是租户标识“Acme Properties”。页面标题为“Welcome, Dana Okafor”。一行计数显示 13 台设备、12 台在线、0 台离线以及各严重程度的活动告警数。下方是 Active alarms、Recent disconnects、Dashboards、Bulk changes in progress 和 Update rollouts 面板。" />

侧边栏顶部的 **Home**（主页）始终会带你回到这里。它与 **Dashboards** 不同，后者存放团队创建的仪表板。

最近断开需要 `state:read` 和 `event:read`，显示过去 24 小时内有断开记录且仍离线的设备。拥有 `device:read` 时，列表会显示可用的设备名称。连接状态总数中的短横线表示无法获取计数。

批量变更需要租户范围的 `device:read`。更新发布需要租户范围的 `artifact:read` 和更新功能区。启用代理审批且你拥有相应权限时，才会显示告警审批和命令审批。拥有 `dashboard:read` 时，可从首页直接打开仪表板。设备注册表为空且你拥有租户范围的 `device:read` 时，首页会显示连接首台设备的步骤。

### 实时演示 {#live-demo}

在空租户中，选择**开始实时演示**，然后选择**打开演示仪表板**，即可看到 12 台冷库传感器上报温度和门的读数并触发告警。请使用拥有 `device:read`、`device:write`、`dashboard:read`、`dashboard:write`、`alarm:read` 和 `event:read` 的全租户账户。device-management、event-sources、event-management、event-processing 和 dashboard-management 功能区必须可用。

演示在浏览器标签页中运行，最长 20 分钟。重新加载后，如果还有剩余时间，请选择**继续**。选择**移除演示数据**会停止演示并移除演示资源。已存储的读数遵循常规保留策略。

## 搜索和窄屏显示 {#search-and-narrow-screens}

点击页眉的搜索按钮，或按 Ctrl+K 或 ⌘K。按名称或 ID 搜索页面或资源。用方向键选择结果，再按回车键打开。搜索遵循你的访问权限，每类资源最多返回四条结果。搜索面板也提供主题切换，以及你具备相应写入权限时可用的创建快捷操作。

在手机上，通过列表的筛选按钮查看生效的筛选条件，通过仪表板的操作菜单使用仪表板操作。宽表格可在页面内滚动。

## 侧边栏 {#the-sidebar}

左侧的侧边栏是你在控制台中导航的方式。它按固定顺序列出租户的各个功能区。

<GuideShot id="console-sidebar" alt="控制台侧边栏。DeviceChain 徽标和 Management Console 字样下方列出 Home 和 Favourites，以及七个可折叠的分区：Monitor、Devices、Operate、Connect、Organization、Access 和 Settings。Monitor、Devices 和 Operate 已展开。每个分区标题都带有箭头，表示可展开和收起。底部是当前登录用户的姓名和邮箱。" />

**Home**（主页）是单个页面，**Favourites**（收藏夹）会打开你自己的列表。其余每个条目都是一个**可折叠分区**，把相关页面归为一组。选择分区标题即可展开或收起，选择其中的页面即可进入该页面。

| 条目 | 内容 |
| --- | --- |
| **Home** | 主页。 |
| **Favourites**（收藏夹，预览版） | 你收藏的页面、设备和仪表板；参见[收藏夹](#favourites)。 |
| **Monitor**（监控） | 列出所有等待您批准的事项的 **Approvals**（审批，预览版）、团队创建的 **Dashboards**（仪表板）、通过电子邮件发送仪表板的 **Board reports**（仪表板报告，预览版）、规则已触发的 **Alarms**（告警）、用于搜索已存储事件的 **Event history**（事件历史）、记录被拒事件的 **Ingest failures**（摄取失败）、设置告警路由和静默时段的 **Notification policies**（通知策略），以及设置投递目的地的 **Notification channels**（通知渠道）。 |
| **Devices** | **Devices**、**Device types**（设备类型）、**Device profiles**（设备配置文件，包含该配置文件的规则、指标和命令）和 **Device groups**（设备分组）。 |
| **Operate**（运维） | 对多台设备进行操作：**Bulk changes**（批量变更）、**Command batches**（命令批次）、**Updates**（更新，其中的 **Artifacts**（制品）、**Rollouts**（发布）和 **Signers**（签名者）用于空中升级）、用于中断性命令的 **Maintenance windows**（维护窗口），以及 **Alarm maintenance**（告警维护，即告警不通知任何人的时段）。 |
| **Connect**（连接） | 设备和其他系统接入租户的方式：**Provisioning profiles**（预配置文件）、**Trust anchors**（信任锚）、**Integrations**（集成）和 **Connectors**（连接器，通向其他系统的出站连接）。 |
| **Organization**（组织） | **Assets**（资产）、**Customers**（客户）和 **Areas**（区域，含 **Geofences** 地理围栏）；**Facets**（分面），即用于描述和筛选实体的键；以及 **Browse**（浏览），按分面查找实体的查询构建器。 |
| **Access**（访问） | **Members**（成员）、**Service accounts**（服务账号）、**Roles**（角色）、**Sign-in security**（登录安全）和 **Audit**（审计，租户内“谁修改了什么”的记录）。 |
| **Settings**（设置） | **Branding**（品牌）、**Map**（地图）和 **Language**（语言）。 |

当你在整个租户范围内有权批准某些事项时，会显示 **Approvals**（审批，预览版）；参见[审批](approvals.md)。审查代理提议还要求运维人员已启用代理操作。

你只会看到角色允许访问的条目。例如，如果你的角色无权读取告警，侧边栏中就没有 **Alarms**。只有当你的安装环境运行了更新服务时，才会出现 **Updates**。**Access** 和 **Settings** 两个分区主要面向租户管理员；其中每个条目是否出现取决于你自己的权限。

如果你的访问权限仅限于租户的部分客户，侧边栏只有 **Home**、**Favourites**、**Dashboards**、**Alarms**、**Event history**、**Devices** 和 **Alarm maintenance**。参见[客户用户能看到什么](/user-guide/members-roles-and-customer-users#what-a-customer-user-sees)。

你的姓名和邮箱地址位于侧边栏底部，选择它们会打开用户菜单，参见[登录](/user-guide/signing-in#the-user-menu)。

若想给页面腾出更多空间，可以使用页眉左侧的按钮，把侧边栏折叠成仅含图标的窄条。再次使用该按钮即可展开。

### 收藏夹（预览版） {#favourites}

选择页面、设备或仪表板标题旁的星标即可收藏。已收藏时星标为实心；再次选择即可取消收藏。收藏的是页面本身，不包含你当时使用的筛选条件或打开的标签页。从侧边栏进入的页面，以及你能打开的任何设备或仪表板，都可以收藏。

**Home** 下方的 **Favourites** 列出你收藏的内容，最新的在最前面。选择某个条目即可前往，选择旁边的叉号即可移除。最多可收藏 10 项；要再添加，请先移除一项。

此列表只属于你，并且属于你当前登录的租户，在任何浏览器中都相同。设备和仪表板显示其当前名称。如果它已被删除，或不再在你的访问权限范围内，该条目会显示 **Unavailable**（不可用），只能移除；恢复访问权限后，它会重新出现。

<GuideShot id="favourites-list" alt="主页，侧边栏旁打开了 Favourites 列表。其中有仪表板 Lobby climate、带 ID 的设备 Lobby thermostat 和 Alarms 页面，每一项都有类型图标和用于移除的叉号。" />

## 页眉与租户标识 {#the-page-header-and-the-tenant-chip}

每个页面都有一个页眉栏。左侧显示你所在的位置：分区、列表，以及详情页上当前打开的记录。选择列表名称即可回到该列表。

最右侧的租户标识显示当前租户的名称。租户没有名称时会显示 ID。在较大的屏幕上，你可以点击名称下方的 ID 来复制它。

<GuideShot id="console-tenant-chip" alt="租户标识：一张小卡片，包含建筑图标、租户名称“Acme Properties”，下方是等宽字体显示的 ID “sim-acme”和复制图标。" />

如果租户上传了徽标，标识中会用徽标取代建筑图标。如果你的访问权限仅限于部分客户或设备组，标识还会显示这些客户或设备组以及你的各个角色，例如 **Acme · viewer**。你在控制台中看到和修改的一切都属于这个租户。若要切换到其他租户，请退出登录，再次登录时选择该租户。

## 功能区不可用时 {#when-an-area-is-unavailable}

DeviceChain 由多个服务组成，安装者决定运行哪些服务。其中一些是可选的，例如 AI 服务或出站连接器服务。如果某个页面需要你的安装环境未运行的服务，该页面会显示 **Not deployed**（未部署），而不是通常的内容。

<GuideShot id="console-area-unavailable" alt="管理控制台的 AI providers 页面，显示标题为“Not deployed”的空状态。文字说明该实例部署时未包含 ai-inference 服务，因此该功能不可用，会话本身没有问题，并说明由管理员选择实例运行哪些服务。" />

提示信息会指出缺少的服务。这并不表示你的会话或账户有问题。如果需要该功能，请根据提示中的服务名称联系管理员。

截图展示的是实例管理页面，租户页面的表现相同。例如，出站连接器服务未运行时，**Connectors** 会显示这条提示。

## 相关内容 {#related}

- [架构](/concepts/architecture)：构成 DeviceChain 的各项服务
- [多租户](/concepts/multi-tenancy)
- [登录](/user-guide/signing-in)

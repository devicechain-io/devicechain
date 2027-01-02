---
title: 你的第一条告警
---

# 从零到你的第一条告警 {#first-alarm-quickstart}

从一台空机器开始，最终得到一台设备：它的读数显示在仪表板上，并触发一条告警。操作主要在 Web 控制台中完成，另外需要在终端里运行几条命令。无需硬件：一条 `curl` 命令充当设备。

[你的第一台设备](./first-device.md)用 API 走完同样的流程。如果你想把步骤写成脚本，请阅读那一页。

## 你需要什么 {#what-you-need}

- `dcctl`。请参阅[获取 dcctl](./first-device.md#get-dcctl)。
- `PATH` 中的 `docker`、`kubectl`、[`kind`](https://kind.sigs.k8s.io/) 和 1.10 或更高版本的 [OpenTofu](https://opentofu.org/)。
- 分配给 Docker 8 GiB 内存和 40 GiB 可用磁盘，并且 80、443、1883、1884、1885 端口空闲。其余要求见[前提条件](./first-device.md#prerequisites)，其中包括 Linux 上需要的一项设置。
- 用来运行命令的 bash shell。在 Windows 上请使用 Git Bash 或 WSL。

## 1. 安装 DeviceChain {#1-install}

准备一个本地集群，然后在上面创建一个实例：

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

`--compact` 让实例小到能在笔记本电脑上运行。

第一条命令会打开[安装终端界面](../deployment/install-terminal-ui.md)。用 `Tab` 在按钮之间移动，用 `Enter` 选择。在每个页面选择 **Continue**，然后选择 **Approve and install**，再按 `y`。当它提示安装成功后，按 `Enter` 退出。

第二条命令以文本形式打印进度。它会两次要求你输入一个口令，用来保护实例的根密钥。请妥善保存。结束时它会打印控制台地址 `http://localhost/`、超级用户 `superuser@devicechain.local`，以及只在此处显示一次的密码。

如果你希望创建实例时也有引导，可以用 `dcctl setup local --compact` 代替这两条命令。在它的实例页面上，把 **Name** 设为 `devicechain`，把 **Host** 设为 `localhost`。

**如果某条命令提前停止**，请运行 `dcctl preflight local`。它会指出缺少什么或哪个端口被占用。要再次查看密码：

```bash
kubectl -n dci-devicechain get secret dci-devicechain-superuser -o jsonpath='{.data.password}' | base64 -d
```

## 2. 创建租户和你自己的登录账号 {#2-create-a-tenant}

每台设备都属于某个租户。超级用户管理实例本身，没有自己的设备，因此你需要创建一个租户，以及一个在其中工作的用户。

1. 打开 `http://localhost/`。输入 `superuser@devicechain.local`，点击**继续**，输入密码，点击**登录**。你会看到**管理员控制台**。
2. 打开**租户 → 列表**，点击**新建租户**。填写**名称**（例如 `My site`），选择 **Silver** 层级，点击**创建租户**。
3. 打开**身份 → 列表**，点击**新建身份**。填写你自己的**电子邮件**和**密码**，**系统角色**留空，点击**创建身份**。
4. 在该身份页面的**成员资格**下，把**添加到租户**设为你的租户，把**角色**设为 **Tenant Administrator**，点击**添加成员资格**。
5. 打开侧边栏底部的账户菜单，点击**退出登录**，再用新的邮件和密码登录。

现在你看到的是租户的**首页**，上面有**开始使用**清单。

**如果又进入了管理员控制台**，说明你用超级用户登录了。**如果页面提示该账号还没有任何租户的访问权限**，说明第 4 步没有完成：请用超级用户登录并添加成员资格。

:::tip 先看它跑起来
当租户中还没有设备时，首页提供一个[实时演示](../user-guide/console-at-a-glance.md#live-demo)，包含十二个模拟传感器和一条告警。看够了就点击**移除演示数据**并确认，然后回到这里继续。
:::

## 3. 设置解决方案 {#3-set-up-a-solution}

**设置解决方案**会一次创建设备配置、设备类型、告警和仪表板。它是预览功能。

1. 在侧边栏中打开**设备**，然后打开**设置解决方案**。
2. 选择**冷库**卡片。表单会预先填好两项读数 `temperature` 和 `battery`，以及两条告警。
3. 在第一条告警**温度过高**中，把**持续时间**（秒）设为 `0`。模板默认等待十分钟才触发告警；设为 `0` 则立即触发，适合第一次尝试。
4. 记下 **ID**。仪表板的地址要用到它。
5. 点击**测试并查看**。页面会列出将要创建的内容，以及每条告警在测试中的表现。
6. 点击**批准并创建**。

你会看到**冷库 已作为草稿就绪**，以及启用它的三个步骤。

**如果看到请先修正以下问题**，请修改它指出的字段。**如果 ID 已被使用**，换一个。请参阅[设置解决方案](../user-guide/setting-up-a-solution.md)。

## 4. 发布设备配置 {#4-publish-the-profile}

告警规则只有在其设备配置发布之后才会运行。

1. 点击**发布设备配置，使告警开始生效**。
2. 打开**版本**标签页，点击**发布**。在**发布配置文件**面板中再次点击**发布**。

你会看到**已发布版本 1**，标签页中显示**当前版本：1**。

## 5. 添加设备 {#5-add-a-device}

1. 打开**设备 → 设备**，点击**新建设备**。
2. 把**设备类型**设为**冷库**，**名称**设为 `Fridge 1`。记下自动填好的 **ID**，然后创建设备。
3. 打开该设备，进入**连接设置**标签页，展开**凭据**部分。保持类型为**访问令牌**，点击**生成**，再点击**添加凭据**。
4. 复制令牌。控制台只显示这一次。

**如果令牌丢失**，在同一位置设置一个新的即可。

## 6. 发送一条读数 {#6-send-a-reading}

通过 HTTP 接收设备数据的端口没有对集群外发布。请做端口转发，并让它在单独的终端中保持运行：

```bash
kubectl -n dci-devicechain port-forward svc/event-sources 8081:8081
```

在设备的**连接设置**标签页中展开**发送数据**部分，选择 **HTTP**，复制命令。然后：

- 把 `<ingest-host>` 换成 `localhost`；
- 把 `<instance-id>` 换成 `devicechain`；
- 把 `<access-token>` 换成第 5 步的令牌；
- 把 `temperature` 的值改为 `4`，`battery` 的值改为 `90`。

结果类似下面这样，其中是你的租户 ID 和设备 ID：

```bash
curl -i -X POST 'http://localhost:8081/devicechain/<tenant-id>/events' \
  -H 'Content-Type: application/json' \
  -d '{"device":"<device-id>","eventType":"Measurement","credentialType":"ACCESS_TOKEN","credentialId":"<access-token>","payload":{"entries":[{"measurements":{"battery":"90","temperature":"4"}}]}}'
```

在另一个终端中运行它。你会看到 `202 Accepted`。重新加载设备页面。设备状态为**在线**，**概览**标签页在**当前读数**下显示这两个值，**读数和事件**标签页列出一条测量记录。

| 你看到的情况 | 处理办法 |
| --- | --- |
| `curl: (7)`：无法连接 8081 端口 | 启动上面的端口转发。 |
| `404` | 地址中的实例 ID 不对。应为 `devicechain`。 |
| `401` | 令牌、租户 ID 或设备 ID 不对。重新复制命令，必要时设置新的令牌。 |
| `202` 但没有读数 | 打开**监控 → 数据接收失败**。被拒绝的读数（例如不是数字的值）可能要过几分钟才会出现在那里。另请参阅[为什么看不到我的设备数据](../guides/why-isnt-my-data-showing-up.md)。 |

## 7. 在仪表板上查看读数 {#7-see-the-dashboard}

用你记下的 ID 打开仪表板并选中设备：

```text
http://localhost/dashboards/<dashboard-id>?bind.device=<device-id>
```

仪表板上会显示带有你所发数值的**温度**和**电量**卡片、一张图表和一张告警表。它是草稿，你作为作者可以打开。要分享给其他人，请打开**历史记录**，点击**发布版本**。

**如果卡片是空的**，请检查地址中是否带有你设备的 ID，然后重新发送读数。

## 8. 触发告警 {#8-raise-the-alarm}

把 `temperature` 改为 `12`，再次运行第 6 步的命令。

现在仪表板的告警表中会显示严重级别的**温度过高**，**监控 → 告警**中也会列出它。再发送一次 `4`，告警会自动清除。

**如果没有出现告警**，请确认你发布了设备配置（第 4 步），并把告警的持续时间设为 `0`（第 3 步）。设备配置的**规则健康状况**标签页会显示规则是否在运行评估。发布之前到达的读数不会被重新检查。

## 下一步 {#where-to-go-next}

- [通知策略](../user-guide/notification-policies.md)：告警触发时通知某个人。
- [功能导览](./feature-tour.md)：向设备发送命令，并给客户用户一个只属于他们的视图。
- [连接设备](../guides/connecting-a-device.md)：通过 MQTT 接入真实硬件。
- [运行成本](../deployment/running-costs.md)：真实部署背后需要的机器和磁盘。

## 清理 {#clean-up}

```bash
dcctl destroy local devicechain
kind delete cluster --name devicechain
```

第一条命令会要求你用 `y` 确认，然后删除实例及其全部数据；第二条删除本地集群。在用同一名称再次 bootstrap 之前，请先移走 `destroy` 指出的根密钥托管文件。

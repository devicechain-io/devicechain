---
title: 运行成本
---

# 运行成本 {#running-costs}

DeviceChain 以 Apache 2.0 许可发布，因此没有许可费。你要支付的是它运行所在的机器、磁盘和服务。本页给出一套安装所申请的 CPU、内存和磁盘，以及哪些因素会让它们增长。本页不给出价格，因为价格取决于你的云服务商和区域。

## 算出你自己的数字 {#your-own-figure}

把下面的规格乘以你的云服务商价格：

```text
monthly cost = (nodes × price per node-hour × hours in a month)
             + (GiB of volumes × price per GiB-month)
             + load balancer, network traffic, cluster fee and object storage
             + any paid service you connect, such as an AI model provider
```

CPU 和内存请求量决定你需要多少节点。节点还要运行 Kubernetes 本身，因此请在下面的合计之上留出余量。

## 在单台机器上试用 {#trial}

[紧凑](./bootstrap.md#--compact)本地安装是最小的形态。以下数字适用于 `default` 配置档且不启用 `--ha`。

| 项目 | 数值 |
| --- | --- |
| 分配给 Docker 的内存 | 8 GiB 或更多 |
| CPU | 至少 2 个 |
| 可用磁盘 | 40 GiB，用于镜像和卷 |
| 下文所列部件请求的 CPU | 约 0.7 |
| 下文所列部件请求的内存 | 约 1.5 GiB |

请求量（request）是调度器预留的资源，不是进程实际使用的资源。紧凑模式把平台各服务和消息代理的请求量都降到每个 25m CPU 和 64Mi 内存，限制值保持不变。它不安装监控，也不做数据库备份。

在一个运行中的 2.2.0 版本本地紧凑实例上，`kubectl describe node` 显示的正是这些请求量。整个节点（包括 Kubernetes 本身）请求约 1.6 个 CPU 和 1.75 GiB。

## 标准实例 {#standard}

这是一个使用 `default` 配置档、不带 `--compact` 和 `--ha` 的实例。`dcctl` 为它要求约 6.4 个 CPU，内存低于 8 GiB 时发出警告。

| 部件 | CPU 请求 | 内存请求 |
| --- | --- | --- |
| 十个平台服务和控制台 | 4.2 | 1.3 GiB |
| 消息代理 | 0.5 | 768 MiB |
| 事件存储数据库及其备份边车 | 0.15 | 384 MiB |
| **每个实例** | **4.9** | **2.4 GiB** |
| 关系数据库及其备份边车 | 0.15 | 384 MiB |
| 数据库 Operator | 0.1 | 128 MiB |
| 备份对象存储 | 0.05 | 512 MiB |
| Ingress 控制器 | 0.05 | 64 MiB |
| DeviceChain Operator | 0.02 | 64 MiB |
| 监控：Prometheus、Grafana 和 Alertmanager | 0.35 | 1,000 MiB |
| **集群共享部分** | **0.7** | **2.1 GiB** |
| **含一个实例的合计** | **5.6** | **4.5 GiB** |

合计中不包括证书管理、数据库备份插件、其他监控组件以及 Kubernetes 本身，这些部分的请求量不由 DeviceChain 设定。在本地集群上，监控栈请求的资源更少。

### 这些合计是怎么算出来的 {#derivation}

这些数字是 Chart 和 OpenTofu 配置中的请求量相加所得。

- 每个平台服务请求 100m CPU 和 128Mi 内存，但以下服务的 CPU 请求不同：`device-management` 450m，`event-management` 900m，`device-state` 950m，`event-sources` 1，`event-processing` 400m。控制台请求 25m 和 32Mi。请参阅[服务规格](./bootstrap.md#service-sizing)。
- 消息代理请求 500m 和 768Mi。每个数据库实例请求 100m 和 256Mi，其备份边车请求 50m 和 128Mi。
- 共享部分的请求量：数据库 Operator 100m 和 128Mi，对象存储 50m 和 512Mi，Ingress 50m 和 64Mi，DeviceChain Operator 20m 和 64Mi，Prometheus 250m 和 750Mi，Grafana 50m 和 150Mi，Alertmanager 50m 和 100Mi。

限制值高于请求量。平台服务和控制台合计可使用 3.3 GiB 内存才会触及限制，消息代理最多 4 GiB。

## 磁盘 {#disk}

非本地集群上，一个实例申请的卷：

| 形态 | 集群 | 每个实例 | 含一个实例的合计 |
| --- | --- | --- | --- |
| 紧凑、无 TLS（无备份） | 2 GiB | 7 GiB | 9 GiB |
| 标准 | 188 GiB | 48 GiB | 236 GiB |
| `--ha` | 204 GiB | 144 GiB | 348 GiB |

标准形态集群的 188 GiB 中，160 GiB 是备份存储。如果用 `--backup-credentials-file` 把备份发到你自己的对象存储，就不会申请它；改为支付那部分对象存储的费用。在本地 kind 集群上，卷使用本机磁盘，不受这些大小的限制。本地实例还会申请一个 5 GiB 的卷用于上传的文件，因此紧凑实例一共申请 14 GiB。

## 高可用 {#high-availability}

`--ha` 至少需要三个节点。它运行三个代理服务器、每个数据库三个实例、两个 `event-management` Pod，以及两个副本的 Ingress 和数据库 Operator。按上面同样的算法，一个实例请求约 8.2 个 CPU 和 7.8 GiB 内存，申请 348 GiB 磁盘。

## 什么让它增长 {#what-grows}

### 每秒消息数 {#message-rate}

事件越多需要的 CPU 越多，主要用于接收、解析和存储事件的服务，以及消息代理。以下是在 Google Kubernetes Engine 上公布的测量结果。每项都只是某一套配置的测量值，不是保证。

| 每秒事件数 | 机器 | 说明 |
| --- | --- | --- |
| 约 6,000 | 服务用 3 × `t2d-standard-4`，数据库用 3 × `n2d-standard-4`（24 vCPU） | `--ha`，HTTP 与 MQTT 混合流量加检测规则，v1.0.0 候选版本 |
| 12,000 | 服务用 2 × `t2d-standard-8`，数据库用 2 × `n2d-standard-8`，消息代理用 1 × `t2d-standard-8`（40 vCPU） | [`perf-12k`](./sizing.md#perf-12k)，不启用 `--ha`，开启事件信封 |
| 16,000 | 同样的机器 | 能维持，但确认时间高于目标值。[`perf-16k`](./sizing.md#perf-16k) 设置尚未按所写内容运行过 |

每次运行的条件请参阅[实测吞吐量](./bootstrap.md#measured-throughput)和[选择规格](./sizing.md)。

### 保留期 {#retention}

事件存储随你保留的事件增长。按压缩前每条存储事件（含其测量行）756 字节来规划。默认 `lifecycle.retentionDays` 为 `0`，即永久保留数据。

| 每秒事件数 | 每天 | 每 30 天 |
| --- | --- | --- |
| 1 | 65 MB | 2.0 GB |
| 10 | 650 MB | 20 GB |
| 100 | 6.5 GB | 196 GB |
| 1,000 | 65 GB | 1.96 TB |
| 10,000 | 653 GB | 19.6 TB |

每秒事件数等于设备数量除以它们发消息的间隔秒数。数据在七天后压缩，压缩幅度取决于你的数据，因此之后的天数占用更少。默认的 32 GiB 卷在留出四分之一空闲的情况下，以每秒 100 条事件大约能容纳四天，也就是在任何数据被压缩之前就会填满。请[规划卷大小](./tuning-an-instance.md#event-store-sizing)或设置保留期。

备份存储同样会增长。在一次发布基准测试中，事件存储的日志归档约为每条存储事件 0.47 KB；关系数据库部分未测量。每增加一个持续接入数据的实例，备份存储大约要增加 160 GiB。请参阅[备份存储大小](./bootstrap.md#backup-store-size)。

### 设备数量 {#devices}

`device-management` 把全部设备缓存在内存中。其默认限制 768Mi 可容纳约 20,000 台设备。对于 60,000 台使用访问令牌的设备，[内存指引](./bootstrap.md#service-sizing)将限制设为 1.7Gi。

### 可选部件 {#optional-parts}

- `full` 配置档增加 AI 推理、出站连接器、MCP、Sparkplug B 接入、LwM2M 接入和 `automation`。每个请求 100m CPU 和 128Mi 内存，合计约 0.6 个 CPU 和 768 MiB。紧凑集群拒绝 `full` 配置档。
- `telemetry` 和 `ingest-only` 配置档运行的服务更少。
- `--no-monitoring` 去掉监控栈及其 20 GiB 的 Prometheus 卷。
- AI 起草会调用你注册的模型提供商，由该提供商向你收费。

## 尚不清楚的部分 {#not-known}

- 空闲的安装实际使用多少 CPU 和内存。表格给出的是请求量。
- `perf` 规格配合 `--ha` 的成本，尚未测量。
- Google Kubernetes Engine 以外云平台的规格。
- 你的数据能压缩多少。

---
section: whats-new
---

## en

- **Lease handovers are visible.** The work that runs on one pod at a time (each DETECT group, the Sparkplug and LwM2M adapters, each external MQTT source) now reports who holds its lease and how it changed hands: `lease_held`, `lease_acquisitions_total` by clean or unclean handover, `lease_standby_refusals_total`, `lease_acquire_errors_total`, `lease_renew_failures_total`, `lease_ownership_lost_total` and `lease_releases_total`, each under every service that takes a lease. A new *Partition leases and handovers* row on the messaging dashboard keeps standby pods waiting their turn apart from real failures. See [Partition leases and handovers](./observability.md#lease-handovers).

## es

- **Los traspasos de leases son visibles.** El trabajo que corre en un solo pod a la vez (cada grupo de DETECT, los adaptadores de Sparkplug y LwM2M, cada fuente MQTT externa) ahora informa quién tiene su lease y cómo cambió de manos: `lease_held`, `lease_acquisitions_total` por traspaso limpio o no limpio, `lease_standby_refusals_total`, `lease_acquire_errors_total`, `lease_renew_failures_total`, `lease_ownership_lost_total` y `lease_releases_total`, cada una bajo cada servicio que toma un lease. Una nueva fila *Partition leases and handovers* en el tablero de mensajería separa los pods en espera de su turno de los fallos reales. Consulta [Leases de partición y traspasos](./observability.md#lease-handovers).

## zh-CN

- **租约交接现在可见。** 任一时刻只在一个 Pod 上运行的工作（每个 DETECT 分组、Sparkplug 和 LwM2M 适配器、每个外部 MQTT 来源）现在会报告谁持有其租约以及租约如何易手：`lease_held`、按干净或不干净交接区分的 `lease_acquisitions_total`、`lease_standby_refusals_total`、`lease_acquire_errors_total`、`lease_renew_failures_total`、`lease_ownership_lost_total` 和 `lease_releases_total`，均位于每个使用租约的服务之下。消息仪表板新增 *Partition leases and handovers* 一行，把等待轮换的备用 Pod 与真正的故障区分开。参见[分区租约与交接](./observability.md#lease-handovers)。

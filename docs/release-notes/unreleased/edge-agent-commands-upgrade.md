---
section: before-upgrade
order: 7
---

## en

- **Commands through an edge agent: finish the upgrade first.** Wait until every `command-delivery` pod runs v2.1 before you rely on commands through a gateway: while a v2.0 pod still runs, it can take a command for a device behind the gateway, and that command then does not reach the device and ends as `TIMEOUT` with the outcome `UNKNOWN`.

## es

- **Comandos a través de un agente de borde: termina antes la actualización.** Espera a que todos los pods de `command-delivery` ejecuten v2.1 antes de depender de los comandos a través de una pasarela: mientras siga en marcha un pod v2.0, puede tomar un comando para un dispositivo tras la pasarela, y ese comando no llega al dispositivo y termina como `TIMEOUT` con el resultado `UNKNOWN`.

## zh-CN

- **经由边缘代理的命令：请先完成升级。** 请等到所有 `command-delivery` Pod 都运行 v2.1 之后，再依赖经由网关的命令：只要还有 v2.0 的 Pod 在运行，它就可能取走发往网关后设备的命令，该命令不会到达设备，并以 `TIMEOUT` 结束，结果为 `UNKNOWN`。

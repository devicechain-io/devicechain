---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device-state now defaults to four projection writers per replica, down from ten.** At sustained high event rates, more writers contended for the same rows and throughput collapsed. Instances that explicitly set `projection.writers` keep their configured value. On large instances, measure throughput and latency under sustained load before raising the setting above four.

## es

- **El valor por defecto de `device-state` baja de diez a cuatro escritores de proyección por réplica.** Con tasas de eventos altas y sostenidas, más escritores competían por las mismas filas y el rendimiento se desplomó. Las instancias que configuran explícitamente `projection.writers` conservan ese valor. En instancias grandes, mide el rendimiento y la latencia con carga sostenida antes de subir el ajuste por encima de cuatro.

## zh-CN

- **`device-state` 每个副本的默认投影写入器数量从 10 个降为 4 个。** 在持续高事件速率下，更多写入器会争用相同的数据行，导致吞吐量骤降。显式设置 `projection.writers` 的实例会保留其配置值。大型实例在将该设置提高到 4 以上之前，应先测量持续负载下的吞吐量和延迟。

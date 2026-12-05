---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bursty MQTT load tests.** The simulator reports complete and broken bursts and applies `--min-offered-ratio` to the share of complete bursts as well as to overall load. It rejects invalid burst settings before provisioning devices. The optional projection ratio is unavailable when any device-state scrape target lacks two samples of either counter in the measurement window.

## es

- **Pruebas de carga MQTT en ráfagas.** El simulador informa cuántas ráfagas se completaron y cuántas quedaron incompletas, y aplica `--min-offered-ratio` tanto a la proporción de ráfagas completas como a la carga total. Rechaza los parámetros de ráfaga no válidos antes de aprovisionar dispositivos. La relación de proyección opcional no se muestra si algún destino de recopilación de device-state tiene menos de dos muestras de cualquiera de los dos contadores en el intervalo de medición.

## zh-CN

- **MQTT 突发负载测试。** 模拟器报告完整和未完成的突发批次数，并将 `--min-offered-ratio` 同时用于完整批次占比和总体负载。在预配设备之前，模拟器会拒绝无效的突发设置。如果任何 device-state 抓取目标在测量窗口内的任一计数器不足两个样本，则不提供可选的投影比率。

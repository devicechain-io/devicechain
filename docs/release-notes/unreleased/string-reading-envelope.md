---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Text reading throughput envelope.** The published throughput figures assume text (`STRING`) reading values up to 1 KiB (1,024 bytes). Longer text values within the unchanged per-value cap are still accepted and stored. Sustained traffic with larger text values lowers the throughput a deployment sustains; size for that workload or keep long text out of high-rate readings.

## es

- **Rango de rendimiento para lecturas de texto.** Las cifras de rendimiento publicadas suponen valores de texto (`STRING`) de hasta 1 KiB (1024 bytes) por lectura. Los textos más largos dentro del límite por valor, que no cambia, siguen aceptándose y almacenándose. El tráfico sostenido con textos más grandes reduce el rendimiento que puede sostener una implementación; dimensiona para esa carga o evita los textos largos en las lecturas de alta frecuencia.

## zh-CN

- **文本读数的吞吐量适用范围。** 公布的吞吐量数据以每个文本（`STRING`）读数值不超过 1 KiB（1,024 字节）为前提。现有单值上限保持不变，平台仍接受并存储该上限内的更长文本。持续发送较大的文本值会降低部署可持续达到的吞吐量；请按此类工作负载规划容量，或避免在高频读数中使用长文本。

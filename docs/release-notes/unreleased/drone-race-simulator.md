---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
order: 626
---

## en

- **Drone race simulator.** The `drone-race` simulator manifest runs a seeded eight-drone race with 3D telemetry and reference gate and lap times. For a `drone-race` handshake, run `dc-simulator --handshake <file> --race-output <new-directory>`. The output directory must be new. It receives `telemetry.ndjson` and `truth.json`. Board recordings preserve elevation when available.

## es

- **Simulador de carreras de drones.** El manifiesto `drone-race` del simulador ejecuta una carrera reproducible de ocho drones con telemetría 3D y tiempos de referencia por puerta y por vuelta. Para un archivo de handshake de `drone-race`, ejecuta `dc-simulator --handshake <file> --race-output <new-directory>`. El directorio de salida debe ser nuevo. Allí se guardan `telemetry.ndjson` y `truth.json`. Las grabaciones del panel conservan la elevación cuando está disponible.

## zh-CN

- **无人机竞速模拟器。** 模拟器的 `drone-race` 清单使用随机种子运行一场可重现的八机竞速，提供三维遥测、赛门参考用时和圈速。使用 `drone-race` 握手文件时，请运行 `dc-simulator --handshake <file> --race-output <new-directory>`。输出目录必须尚不存在，用于保存 `telemetry.ndjson` 和 `truth.json`。仪表板录制会在有海拔数据时将其保留。

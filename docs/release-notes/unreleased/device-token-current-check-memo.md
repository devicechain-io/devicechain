---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Event resolution throughput restored after token quarantine.** In v1.12, device-management checked on every inbound event that the device still held its token, with one database read per event. At 20,000 events per second this check used about half of device-management's CPU and doubled the relational database's load, which capped sustained throughput at about 14,000 events per second on the reference perf shape. Device-management now keeps that answer for each device for at most five seconds and drops it as soon as the device is deleted, on every replica. A deleted device's token is still refused before it can be reused.

## es

- **Se recupera el rendimiento de la resolución de eventos tras la cuarentena de tokens.** En la versión 1.12, device-management comprobaba en cada evento entrante que el dispositivo seguía teniendo su token, con una lectura de la base de datos por evento. A 20 000 eventos por segundo, esta comprobación consumía aproximadamente la mitad de la CPU de device-management y duplicaba la carga de la base de datos relacional, lo que limitaba el rendimiento sostenido a unos 14 000 eventos por segundo en la configuración de rendimiento de referencia. Ahora device-management conserva esa respuesta para cada dispositivo durante cinco segundos como máximo y la descarta en cuanto se elimina el dispositivo, en todas las réplicas. El token de un dispositivo eliminado se sigue rechazando antes de que pueda reutilizarse.

## zh-CN

- **令牌隔离引入后的事件解析吞吐量已恢复。** 在 v1.12 中，device-management 会对每个入站事件检查设备是否仍持有其令牌，每个事件需要读取一次数据库。在每秒 20,000 个事件的负载下，该检查约占 device-management 一半的 CPU，并使关系数据库负载翻倍，导致参考性能配置下的持续吞吐量被限制在每秒约 14,000 个事件。现在 device-management 会为每个设备保留该检查结果最多五秒，并在设备被删除后立即在所有副本上丢弃该结果。已删除设备的令牌在可被重用之前仍会被拒绝。

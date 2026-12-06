---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Less database work for the per-event token check.** In v1.12, device-management checked on every inbound event that the device still held its token, with its own database read per event. At 20,000 events per second this check used about half of device-management's CPU and doubled the relational database's load, which capped sustained throughput at about 14,000 events per second on the reference perf shape. Every event is still checked, against a read that starts after the event arrived, but the checks that are waiting at the same moment now share one read, so under load device-management issues a fraction of the statements. A deleted device's events are refused exactly as before; nothing is cached.

## es

- **Menos trabajo de base de datos en la comprobación de token por evento.** En la versión 1.12, device-management comprobaba en cada evento entrante que el dispositivo seguía teniendo su token, con una lectura propia de la base de datos por evento. A 20 000 eventos por segundo, esta comprobación consumía aproximadamente la mitad de la CPU de device-management y duplicaba la carga de la base de datos relacional, lo que limitaba el rendimiento sostenido a unos 14 000 eventos por segundo en la configuración de rendimiento de referencia. Cada evento se sigue comprobando, contra una lectura que empieza después de que el evento llegara, pero las comprobaciones que esperan al mismo tiempo comparten ahora una sola lectura, de modo que bajo carga device-management emite una fracción de las sentencias. Los eventos de un dispositivo eliminado se rechazan exactamente igual que antes; no se almacena nada en caché.

## zh-CN

- **每个事件的令牌检查减少了数据库开销。** 在 v1.12 中，device-management 会对每个入站事件检查设备是否仍持有其令牌，每个事件单独读取一次数据库。在每秒 20,000 个事件的负载下，该检查约占 device-management 一半的 CPU，并使关系数据库负载翻倍，导致参考性能配置下的持续吞吐量被限制在每秒约 14,000 个事件。现在每个事件仍会被检查，且所依据的读取在事件到达之后才开始，但同一时刻等待的检查会共享一次读取，因此在负载下 device-management 发出的语句数量大幅减少。已删除设备的事件仍会像以前一样被拒绝；不缓存任何结果。

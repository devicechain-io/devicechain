---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Quieter receipt-failure logs and shared event-access refills.** When a batch of usage receipts cannot be written, AI inference and outbound connectors still count every lost receipt in their loss metric, but log the warning at most once a minute per service process instead of once per failed batch. Separately, device-management now shares one database load among concurrent event-access cache refills for the same key and graph version, which reduces database load during refill bursts.

## es

- **Registros más silenciosos de fallos de comprobantes y recargas compartidas del acceso a eventos.** Cuando no se puede guardar un lote de comprobantes de uso, la inferencia de IA y los conectores de salida siguen contando cada comprobante perdido en su métrica de pérdidas, pero registran el aviso como máximo una vez por minuto por proceso de cada servicio, en lugar de una vez por lote fallido. Además, la gestión de dispositivos comparte ahora una única carga de base de datos entre las recargas simultáneas de la caché de acceso a eventos para la misma clave y versión del grafo, lo que reduce la carga de la base de datos en ráfagas de recarga.

## zh-CN

- **更安静的回执失败日志与共享的事件访问缓存重新加载。** 当一批用量回执无法写入时，AI 推理和出站连接器仍会在丢失指标中统计每一条丢失的回执，但每个服务进程最多每分钟记录一次警告，而不是每个失败批次记录一次。另外，设备管理现在会让针对同一键和图版本的并发事件访问缓存重新加载共享一次数据库加载，从而降低重新加载高峰期间的数据库负载。

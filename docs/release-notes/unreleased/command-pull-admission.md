---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command polling.** Control admission stays in `SHADOW` in v1.17. Keep using the usual polling and acknowledgement process. The new behavior for admission checks is inactive in this release. It limits each poll to the backlog present when the scan starts and returns commands already claimed even if a later claim fails or is deferred.

## es

- **Consulta de comandos.** El control de admisión sigue en modo `SHADOW` en v1.17. Sigue usando el proceso habitual de consulta y confirmación. El nuevo comportamiento de las comprobaciones de admisión está inactivo en esta versión. Limita cada consulta a los comandos pendientes al iniciar la búsqueda y devuelve los ya reservados aunque una reserva posterior falle o se aplace.

## zh-CN

- **轮询命令。** v1.17 的准入控制仍处于 `SHADOW` 模式。请继续按原有流程轮询和确认命令。本版本尚未启用新的准入检查行为。该行为会将每次轮询的扫描范围限定为扫描开始时已排队的命令，即使后续命令领取失败或被推迟，也会返回已成功领取的命令。

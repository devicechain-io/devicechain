---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Control journal capacity.** Only new journal rows consume additional capacity. Rows that repeat an existing receipt key consume no extra capacity. The journal can make one final write attempt in a short grace window after the capacity-lock retry deadline.

## es

- **Capacidad del diario de control.** Solo las filas nuevas del diario consumen capacidad adicional. Las filas que repiten una clave de comprobante existente no ocupan capacidad adicional. El diario puede hacer un último intento de escritura durante un breve período de gracia tras vencer el plazo de reintento del bloqueo de capacidad.

## zh-CN

- **控制日志容量。** 只有新增的日志行才会占用额外容量。回执键重复的行不会额外占用容量。容量锁的重试期限结束后，日志可能在短暂的宽限期内再尝试写入一次。

---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Concurrent connector deletion.** If two requests delete the same connector, the second can finish without further changes. If another connector has taken the token, the second request reports a conflict.

## es

- **Eliminación simultánea de un conector.** Si dos solicitudes eliminan el mismo conector, la segunda puede completarse sin hacer más cambios. Si otro conector ya utiliza el mismo token, la segunda solicitud devuelve un conflicto.

## zh-CN

- **并发删除连接器。** 如果两个请求同时删除同一连接器，后一个请求可以直接完成，无需再次删除。如果该令牌已被其他连接器占用，后一个请求会报告冲突。

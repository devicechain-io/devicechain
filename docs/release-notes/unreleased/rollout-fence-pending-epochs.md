---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- `dcctl rollout-fence status` shows the pending epoch and target while a protocol floor is being raised. The hidden Preview raise command resumes the same epoch on retry and returns exit code 6 if the database write guards have not acknowledged it.

## es

- `dcctl rollout-fence status` muestra la época pendiente y el nivel objetivo mientras se eleva el nivel mínimo del protocolo. El comando oculto de elevación, en vista previa, reanuda la misma época al reintentarlo y devuelve el código de salida 6 si las protecciones de escritura de la base de datos aún no la han confirmado.

## zh-CN

- 提升协议最低版本时，`dcctl rollout-fence status` 会显示待处理的纪元和目标版本。重试隐藏的预览版提升命令会继续处理同一纪元。如果数据库写入保护尚未确认该纪元，命令会返回退出码 6。

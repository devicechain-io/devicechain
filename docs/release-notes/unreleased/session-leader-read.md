---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **A sign-out takes effect at once on replicated messaging.** When the messaging layer runs with more than one replica, a sign-out now takes effect on the very next token refresh, tenant selection or session check, without waiting for every replica to apply it. Before, one of those checks could still be answered by a replica that had not yet applied the sign-out, so a credential of the ended sign-in could be accepted for a short time. Sign-in checks are now read from the replica that leads the sign-in store. Each check makes one small read on that replica; nothing needs to be configured.

## es

- **Un cierre de sesión surte efecto de inmediato con mensajería replicada.** Cuando la capa de mensajería se ejecuta con más de una réplica, un cierre de sesión surte efecto en la siguiente renovación de token, selección de inquilino o comprobación de sesión, sin esperar a que todas las réplicas lo apliquen. Antes, una de esas comprobaciones podía responderla una réplica que aún no había aplicado el cierre de sesión, de modo que una credencial de la sesión terminada podía aceptarse durante un breve periodo. Las comprobaciones de sesión se leen ahora de la réplica que lidera el almacén de sesiones. Cada comprobación hace una pequeña lectura en esa réplica; no hay nada que configurar.

## zh-CN

- **在复制的消息层上，退出登录立即生效。** 当消息层以多个副本运行时，退出登录现在会在下一次令牌刷新、租户选择或会话检查时立即生效，无需等待所有副本应用该操作。此前，这些检查中的某一次可能由尚未应用退出登录的副本作答，因此已结束会话的凭据可能在短时间内仍被接受。现在，会话检查从主导会话存储的副本读取。每次检查在该副本上进行一次小读取；无需任何配置。

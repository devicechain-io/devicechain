---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MFA changes and invitation redemption.** Before starting MFA enrollment, replacing recovery codes, or disabling MFA, user-management rechecks the identity and refuses the change if the account has been disabled or the session invalidated. Invitation redemptions, system-role grants, and membership additions by an operator now check the current identity under the same lock before writing. If a concurrent redemption sets the account's password first, an operator's role grant or membership addition is refused.

## es

- **Cambios de MFA y aceptación de invitaciones.** Antes de iniciar la configuración de MFA, sustituir los códigos de recuperación o desactivar MFA, user-management vuelve a comprobar la identidad y rechaza el cambio si la cuenta se ha deshabilitado o la sesión ha dejado de ser válida. La aceptación de invitaciones, la asignación de roles de sistema y la incorporación de miembros por parte de un operador comprueban el estado actual de la identidad bajo el mismo bloqueo antes de guardar los cambios. Si al aceptar una invitación en paralelo se establece primero la contraseña de la cuenta, se rechaza la asignación del rol o la incorporación del miembro.

## zh-CN

- **MFA 变更与接受邀请。** 在开始注册 MFA、更换恢复代码或停用 MFA 之前，user-management 会重新检查身份状态。如果账户已停用或会话已失效，就会拒绝变更。接受邀请或由运维人员授予系统角色、添加租户成员时，系统现在会在同一把锁的保护下检查当前身份状态，再写入变更。如果并发的邀请接受操作先设置了账户密码，运维人员授予系统角色或添加成员的操作就会被拒绝。

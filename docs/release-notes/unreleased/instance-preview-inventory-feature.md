---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Instance API Preview.** Both Instance API versions accept optional versioned backup and escrow policy references under `spec.recovery`. The provider Preview can show inventory and review an observe-only adoption plan. Each inventory item reports whether its readiness observation matches the current declaration and how old the observation is. The preview exposes no executable actions. Adoption plans resolve an Instance recorded at this release or at v1.14.0. A provider request must carry an identity token that names its sign-in (the `sid` claim) as well as the identity's incarnation; a token without a sign-in ID is refused with HTTP 401, and so is a custom verifier's actor that omits it. Every identity token user-management issues carries one, so no token it issued is newly refused. A provider grant names the identity's current incarnation as well as its sign-in name, so it stops applying to tokens issued after the identity is deleted and re-created, disabled, signed out everywhere, or has its password or second factor set or reset. A token issued before the change keeps working until it expires. Grant it again after any of these.

## es

- **Vista previa de la API Instance.** Ambas versiones de la API Instance admiten referencias opcionales y versionadas a políticas de copia de seguridad y custodia en `spec.recovery`. La vista previa del proveedor permite consultar el inventario y revisar un plan de adopción en modo de solo observación. Cada elemento indica si su observación de disponibilidad corresponde a la declaración actual y cuándo se obtuvo. La vista previa no ofrece acciones ejecutables. Los planes de adopción resuelven las instancias registradas en esta versión o en v1.14.0. Una solicitud al proveedor debe llevar un token de identidad que nombre su inicio de sesión (la reclamación `sid`) además de la encarnación de la identidad; un token sin identificador de inicio de sesión se rechaza con HTTP 401, igual que el actor de un verificador personalizado que lo omita. Todo token de identidad que emite user-management lo lleva, así que ningún token emitido por él se rechaza de nuevo. Un permiso del proveedor indica la encarnación actual de la identidad además de su nombre de inicio de sesión, por lo que deja de aplicarse a los tokens emitidos después de que la identidad se elimine y se vuelva a crear, se deshabilite, se cierren todas sus sesiones o se establezca o restablezca su contraseña o su segundo factor. Un token emitido antes del cambio sigue funcionando hasta que caduca. Vuelve a concederlo después de cualquiera de estos casos.

## zh-CN

- **Instance API 预览。** 两个 Instance API 版本都支持在 `spec.recovery` 中填写可选的带版本备份策略和密钥托管策略引用。提供方 API 预览支持查看实例清单和审核仅观察模式的纳管计划。清单中的每个实例都会显示就绪状态观测是否对应当前声明，以及该观测的时间。预览版不提供可执行操作。纳管计划可解析记录为本版本或 v1.14.0 的实例。提供方请求携带的身份令牌除身份的当前化身外，还必须指明其登录会话（`sid` 声明）；缺少登录会话 ID 的令牌会被以 HTTP 401 拒绝，自定义验证器给出的、缺少该 ID 的执行者同样会被拒绝。user-management 签发的每个身份令牌都带有该声明，因此其已签发的令牌不会因此被新拒绝。提供方授权除登录名外还绑定身份的当前化身，因此当身份被删除后重新创建、被禁用、被全部登出，或其密码或第二因素被设置或重置后，该授权对此后签发的令牌不再生效。变更前签发的令牌在过期前仍然有效。出现上述任一情况后，请重新授权。


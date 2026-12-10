---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Executor (Preview): a Bootstrap request states what it would install.** An `InstanceOperation` for a Bootstrap now carries a closed `spec.bootstrap` block: a profile, a size and optional extra functional areas, and nothing else. Once the release check passes, the executor refuses a Bootstrap with no block or with a choice it does not know as `BootstrapInputInvalid`, records the digest of the accepted choices in the new `status.inputDigest`, and refuses a request whose optional `spec.bootstrapDigest` is the digest of other choices as `BootstrapDigestMismatch`. The block needs executor protocol 2 and cannot be changed once the request is created. The executor still executes no operations in this Preview.

## es

- **Ejecutor (Preview): una solicitud Bootstrap declara lo que instalaría.** Una `InstanceOperation` de Bootstrap ahora lleva un bloque cerrado `spec.bootstrap`: un perfil, un tamaño y áreas funcionales adicionales opcionales, y nada más. Superada la comprobación de la versión, el ejecutor rechaza como `BootstrapInputInvalid` un Bootstrap sin bloque o con una opción que no conoce, registra el digest de las opciones aceptadas en el nuevo `status.inputDigest` y rechaza como `BootstrapDigestMismatch` una solicitud cuyo `spec.bootstrapDigest` opcional es el digest de otras opciones. El bloque requiere el protocolo de ejecutor 2 y no se puede cambiar una vez creada la solicitud. El ejecutor sigue sin ejecutar ninguna operación en esta Preview.

## zh-CN

- **执行器（Preview）：Bootstrap 请求会声明它将安装的内容。** Bootstrap 的 `InstanceOperation` 现在带有一个封闭的 `spec.bootstrap` 块：一个 profile、一个 size 以及可选的额外功能区域，除此之外别无其他。在版本检查通过之后，对于没有该块或包含执行器不认识的选项的 Bootstrap，执行器会以 `BootstrapInputInvalid` 拒绝；它会把所接受选项的摘要记录在新的 `status.inputDigest` 中；若请求可选的 `spec.bootstrapDigest` 对应的是其他选项，执行器会以 `BootstrapDigestMismatch` 拒绝。该块要求执行器协议 2，请求创建后不可更改。在本 Preview 中，执行器仍不执行任何操作。

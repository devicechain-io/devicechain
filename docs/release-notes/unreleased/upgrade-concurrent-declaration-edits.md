---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Concurrent edits to an Instance can require a fresh upgrade plan.** If the declaration's image registry, tag, profile, or extra functional areas change while `dcctl upgrade`, `dcctl enable-area`, or `dcctl disable-area` is preparing its update, the command stops before applying the plan. Review the concurrent edit and rerun the command so it checks and applies the updated declaration.

## es

- **Las ediciones simultáneas de un recurso Instance pueden requerir un nuevo plan de actualización.** Si el registro o la etiqueta de la imagen, el perfil o las áreas funcionales adicionales de la declaración cambian mientras `dcctl upgrade`, `dcctl enable-area` o `dcctl disable-area` prepara la actualización, el comando se detiene antes de aplicar el plan. Revise la edición y vuelva a ejecutar el comando para que compruebe y aplique la declaración actualizada.

## zh-CN

- **并发编辑 Instance 资源可能需要重新制定升级计划。** 如果 `dcctl upgrade`、`dcctl enable-area` 或 `dcctl disable-area` 正在准备更新，而声明中的镜像仓库、标签、配置档或额外功能区域发生变化，命令会在应用计划前停止。请核对并发修改，然后重新运行命令，以检查并应用更新后的声明。

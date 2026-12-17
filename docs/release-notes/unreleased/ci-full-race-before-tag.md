---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- Release candidates and final releases require a successful full Go race check on the tagged commit. Maintainers can use the nightly run or run `gh workflow run ci.yml --ref <branch>` before tagging.

## es

- Tanto las versiones candidatas como las finales requieren que la comprobación completa de condiciones de carrera de Go se complete con éxito en el commit etiquetado. Antes de crear la etiqueta, los responsables pueden usar la ejecución nocturna o ejecutar `gh workflow run ci.yml --ref <branch>`.

## zh-CN

- 发布候选版本和正式版本前，打标签的提交都必须通过完整的 Go 数据竞争检测。维护者可以使用该提交的夜间检测结果，也可以在打标签前运行 `gh workflow run ci.yml --ref <branch>`。

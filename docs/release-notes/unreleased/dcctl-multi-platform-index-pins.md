---
section: before-upgrade
---

## en

- **Multi-platform release images.** For releases with a schema 2 manifest, `dcctl` pins its published images to their multi-platform index digests. The v1.18 bridge check requires those index pins in area workloads and verifies each running image against the child for its node's platform.

## es

- **Imágenes de versión multiplataforma.** En versiones con un manifiesto de esquema 2, `dcctl` fija sus imágenes publicadas mediante los resúmenes de sus índices multiplataforma. La comprobación de transición de v1.18 exige esos índices en las cargas de trabajo de cada área y comprueba que cada imagen en ejecución coincida con la imagen secundaria para la plataforma de su nodo.

## zh-CN

- **多平台发行镜像。** 对于使用格式版本 2 的清单的发行版，`dcctl` 使用多平台索引摘要固定已发布的镜像。v1.18 桥接检查要求各功能区工作负载固定这些索引摘要，并验证每个运行中的镜像是否与其节点平台对应的子镜像（子清单）一致。

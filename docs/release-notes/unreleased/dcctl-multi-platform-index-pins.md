---
section: before-upgrade
---

## en

- **Multi-platform release images.** For releases with a schema 2 manifest, `dcctl` pins published images to their multi-platform index digests. The v1.18 bridge check requires those pins and accepts either the index digest or the child digest for the node's platform. If a flagless upgrade would replace pins with tags, it stops. Use the matching `dcctl` to stay on the current release or pass `--version` to select the intended upgrade.

## es

- **Imágenes de versión multiplataforma.** En versiones con un manifiesto de esquema 2, `dcctl` fija las imágenes publicadas mediante los resúmenes de sus índices multiplataforma. La comprobación de transición de v1.18 exige esa fijación y acepta el resumen del índice o el de la imagen secundaria para la plataforma del nodo. Si una actualización sin opciones sustituiría los resúmenes por etiquetas, se detiene. Use el `dcctl` de la versión actual para mantenerla o indique la versión de destino con `--version`.

## zh-CN

- **多平台发行镜像。** 对于使用格式版本 2 清单的发行版，`dcctl` 使用多平台索引摘要固定已发布的镜像。v1.18 桥接检查要求固定这些索引摘要，并接受运行时报告的索引摘要或与节点平台对应的子清单摘要。如果不带参数的升级会将固定的摘要替换为标签，升级将停止。要保持当前版本，请使用对应版本的 `dcctl`。要升级，请用 `--version` 指定目标版本。

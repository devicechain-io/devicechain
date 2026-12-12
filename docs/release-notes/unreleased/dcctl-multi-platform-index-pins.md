---
section: before-upgrade
---

## en

- **Multi-platform release images.** For releases with a schema 2 manifest, `dcctl` pins published images to their multi-platform index digests. The v1.18 bridge check requires those pins and accepts either the index digest or the child digest for the node's platform. A flagless upgrade keeps the pins of the release the instance is declared at, even when a newer `dcctl` runs it, so an instance can be repaired on its pinned release after the shared operator has moved on. An upgrade stops instead of replacing pins with tags: when the instance's release pins another release (an upgrade that did not finish, including one left as a failed Helm revision), or when its broker is pinned and the instance's release is missing. Use the matching `dcctl` or pass `--version` to select the intended upgrade.

## es

- **Imágenes de versión multiplataforma.** En versiones con un manifiesto de esquema 2, `dcctl` fija las imágenes publicadas mediante los resúmenes de sus índices multiplataforma. La comprobación de transición de v1.18 exige esa fijación y acepta el resumen del índice o el de la imagen secundaria para la plataforma del nodo. Una actualización sin opciones conserva la fijación de la versión declarada de la instancia, aunque la ejecute un `dcctl` más reciente, de modo que una instancia puede repararse en su versión fijada después de que el operador compartido haya avanzado. La actualización se detiene en lugar de sustituir los resúmenes por etiquetas cuando la versión de Helm de la instancia fija imágenes de otra versión (una actualización que no terminó, incluida una que quedó como revisión fallida de Helm) o cuando el broker está fijado y falta la versión de Helm de la instancia. Use el `dcctl` correspondiente o indique la versión de destino con `--version`.

## zh-CN

- **多平台发行镜像。** 对于使用格式版本 2 清单的发行版，`dcctl` 使用多平台索引摘要固定已发布的镜像。v1.18 桥接检查要求固定这些索引摘要，并接受运行时报告的索引摘要或与节点平台对应的子清单摘要。不带参数的升级会保留实例所声明版本的固定摘要，即使由更新的 `dcctl` 执行也是如此，因此在共享的 Operator 已升级后，仍可在实例的固定版本上修复该实例。在以下情况下，升级将停止，而不会用标签替换固定的摘要：实例的 Helm 发布固定的是另一个版本的镜像（例如未完成的升级，包括留下失败 Helm 修订版本的升级），或者消息代理已固定而实例的 Helm 发布缺失。请使用对应版本的 `dcctl`，或用 `--version` 指定目标版本。

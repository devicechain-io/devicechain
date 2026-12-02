---
section: whats-new
---

## en

- **Change intents from dcctl (Preview).** `dcctl intent create -f FILE`, `edit TOKEN -f FILE`, `publish TOKEN`, `rollback TOKEN --version N`, `suspend TOKEN [--note]`, `resume TOKEN` and `retire TOKEN` change tenant intents with `intent:write`; `publish` and `rollback` also need `device:read`. The intent file (`apiVersion: automation.devicechain.io/v1alpha1`, `kind: Intent`) is read strictly: an unknown key or another kind is rejected before anything is sent. `edit` names the draft digest it read, so a draft changed in between is refused `CONFLICT`, which is printed and never retried. Every server refusal code is printed unchanged. Intents are managed through GraphQL and `dcctl`, command line only.

## es

- **Cambiar intenciones desde dcctl (Preview).** `dcctl intent create -f FILE`, `edit TOKEN -f FILE`, `publish TOKEN`, `rollback TOKEN --version N`, `suspend TOKEN [--note]`, `resume TOKEN` y `retire TOKEN` cambian las intenciones del tenant con `intent:write`; `publish` y `rollback` requieren además `device:read`. El archivo de intención (`apiVersion: automation.devicechain.io/v1alpha1`, `kind: Intent`) se lee de forma estricta: una clave desconocida u otro tipo se rechazan antes de enviar nada. `edit` indica el resumen del borrador que leyó, de modo que un borrador modificado entretanto se rechaza con `CONFLICT`, que se imprime y nunca se reintenta. Todos los códigos de rechazo del servidor se imprimen sin cambios. Las intenciones se gestionan mediante GraphQL y `dcctl`, solo por línea de comandos.

## zh-CN

- **通过 dcctl 更改意图（Preview）。** `dcctl intent create -f FILE`、`edit TOKEN -f FILE`、`publish TOKEN`、`rollback TOKEN --version N`、`suspend TOKEN [--note]`、`resume TOKEN` 和 `retire TOKEN` 使用 `intent:write` 更改租户意图；`publish` 和 `rollback` 还需要 `device:read`。意图文件（`apiVersion: automation.devicechain.io/v1alpha1`、`kind: Intent`）按严格模式读取：未知键或其他类型会在发送任何内容之前被拒绝。`edit` 会提交所读到的草稿摘要，因此期间被修改的草稿会以 `CONFLICT` 被拒绝；该结果会被打印且绝不重试。服务器的所有拒绝代码均原样打印。意图通过 GraphQL 和 `dcctl` 管理，仅限命令行。

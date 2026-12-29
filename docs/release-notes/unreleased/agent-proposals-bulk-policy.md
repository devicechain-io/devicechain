---
section: before-upgrade
order: 5
---

## en

- **Agent policies that name bulk changes or intents.** An agent policy that uses `tools.bulkChanges` or `tools.intents` is stored in the new format `v1alpha2`. Publish one only after the upgrade has finished: a v2.0 pod does not know the format and turns agent actions off in that tenant until it is replaced. Existing policies keep their format and allow neither kind.

## es

- **Políticas de agentes que nombran cambios masivos o intenciones.** Una política de agentes que usa `tools.bulkChanges` o `tools.intents` se guarda en el formato nuevo `v1alpha2`. Publícala solo cuando la actualización haya terminado: un pod de la v2.0 no conoce el formato y desactiva las acciones de agentes en ese inquilino hasta que se reemplaza. Las políticas existentes conservan su formato y no permiten ninguno de los dos tipos.

## zh-CN

- **列出批量变更或意图的代理策略。** 使用 `tools.bulkChanges` 或 `tools.intents` 的代理策略以新格式 `v1alpha2` 存储。请在升级完成后再发布这样的策略：v2.0 的 pod 不认识该格式，在被替换之前会关闭该租户的代理操作。现有策略保持原有格式，两种类型都不允许。

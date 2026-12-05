---
section: whats-new
---

## en

- **Intent plans and intent skills for assistants (Preview).** The MCP server adds `list_intent_plans`, which reads an intent's recorded shadow evaluations a page at a time, under the caller's own token with the same `intents` scope and `intent:read` permission as the other intent tools. Counts come from the desired configuration record, and a count that was not read is returned as null, never zero. Two new skills use the intent tools: `intent-shadow-review` explains what a published intent would change and what blocked it, and `draft-intent-spec` writes an intent file for a person to preview, create and publish with `dcctl intent`. Neither can change an intent.

## es

- **Planes de intenciones y skills de intenciones para asistentes (vista previa).** El servidor MCP añade `list_intent_plans`, que lee por páginas las evaluaciones en sombra registradas de una intención, con el token del propio usuario y con el mismo ámbito `intents` y el mismo permiso `intent:read` que las demás herramientas de intenciones. Los recuentos proceden del registro de configuración deseada, y un recuento que no se leyó se devuelve como nulo, nunca como cero. Dos skills nuevas usan las herramientas de intenciones: `intent-shadow-review` explica qué cambiaría una intención publicada y qué la bloqueó, y `draft-intent-spec` escribe un archivo de intención para que una persona lo previsualice, lo cree y lo publique con `dcctl intent`. Ninguna de las dos puede cambiar una intención.

## zh-CN

- **面向助手的意图计划和意图技能（预览）。** MCP 服务器新增 `list_intent_plans`，按页读取一个意图已记录的影子评估，使用调用者自己的令牌，所需的 `intents` 范围和 `intent:read` 权限与其他意图工具相同。计数来自期望配置记录，未读取的计数返回为 null，而不是零。两个新技能使用意图工具：`intent-shadow-review` 说明一个已发布的意图会更改什么以及是什么阻止了它，`draft-intent-spec` 写出一个意图文件，由人用 `dcctl intent` 预览、创建和发布。二者都不能更改意图。

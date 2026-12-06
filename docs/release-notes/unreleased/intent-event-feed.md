---
section: whats-new
---

## en

[intent-event-feed-license]: # (SPDX-License-Identifier: Apache-2.0)

- **Intent event feed (Preview).** Pull lifecycle, evaluation status, and owner-standing changes through GraphQL or the MCP `list_intent_events` tool. Use `dcctl intent status --watch` to follow an intent. The feed offers up to seven days of replay and a 24-hour resume lease.
- `dcctl` provisions the cursor key and replaces it after a relational database restore. Start a new feed read after a restore. To use the feed with a direct Helm installation, supply a Secret named `dci-<instance>-automation-intent-events` in the instance namespace with a randomly generated 32-byte key encoded as hex in `intent-event-keys`. Keep the Secret across upgrades.

## es

- `dcctl` aprovisiona la clave de los cursores y la reemplaza al restaurar la base de datos relacional. Inicia una nueva lectura del feed después de restaurarla. Para usar el feed en una instalación directa de Helm, crea un Secret llamado `dci-<instancia>-automation-intent-events` en el espacio de nombres de la instancia. Guarda una clave aleatoria de 32 bytes en formato hexadecimal en `intent-event-keys` y conserva el Secret durante las actualizaciones.

- **Feed de eventos de intención (Vista previa).** Consulta cambios en el ciclo de vida, el estado de evaluación y la habilitación del propietario mediante GraphQL o la herramienta MCP `list_intent_events`. Usa `dcctl intent status --watch` para seguir una intención. El feed ofrece hasta siete días de historial y permite reanudar durante 24 horas.

## zh-CN

- `dcctl` 会预配游标密钥，并在还原关系数据库后更换密钥。还原后请重新开始读取事件源。若通过 Helm 直接安装，请在实例命名空间中创建名为 `dci-<实例>-automation-intent-events` 的 Secret，将随机生成的 32 字节密钥以十六进制格式存入 `intent-event-keys`，并在升级时保留此 Secret。

- **意图事件源（预览）。** 通过 GraphQL 或 MCP 工具 `list_intent_events` 拉取生命周期、评估状态和所有者资格的变化。使用 `dcctl intent status --watch` 跟踪意图。事件源支持最多七天的历史重放，并可在 24 小时内恢复读取。

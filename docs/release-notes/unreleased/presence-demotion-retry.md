---
section: whats-new
order: 714
---

## en

- **Presence demotion reports partial progress.** If a publish fails, GraphQL reports how many events the broker acknowledged on that page and the last acknowledged cursor. `dcctl` prints that progress and says it is safe to rerun the command. Separate sessionless assertions now have distinct deduplication IDs.

## es

- **La devolución de la presencia a inferida informa del progreso parcial.** Si falla una publicación, GraphQL indica cuántos eventos confirmó el bróker en esa página y el último cursor confirmado. `dcctl` muestra el progreso e indica que se puede volver a ejecutar el comando de forma segura. Cada declaración de presencia sin sesión tiene su propio identificador de deduplicación.

## zh-CN

- **将设备在线状态恢复为推断模式时会报告部分进度。** 发布失败时，GraphQL 会返回消息代理在该页确认的事件数和最后确认的游标。`dcctl` 会显示进度并提示可以安全地重新运行命令。不同的无会话在线状态声明现在使用不同的去重 ID。

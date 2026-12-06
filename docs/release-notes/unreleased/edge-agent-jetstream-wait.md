---
section: whats-new
---

## en

- **The edge agent waits up to 30 seconds for its embedded broker at start.** The agent's first stream creation on the embedded broker syncs to disk, and on a slow or busy disk, such as a slow SD card, it could outlast the previous 5-second limit and make the agent exit at boot with `bootstrap capture stream: context deadline exceeded`, then restart in a loop. The embedded broker's JetStream calls now allow 30 seconds. No configuration change is needed. A device whose disk is slower than that still fails to start, with the same error.

## es

- **El agente de borde espera hasta 30 segundos a su broker embebido al arrancar.** La primera creación de stream en el broker embebido sincroniza a disco y, en un disco lento u ocupado, como una tarjeta SD lenta, podía superar el límite anterior de 5 segundos y hacer que el agente terminara al arrancar con `bootstrap capture stream: context deadline exceeded` y se reiniciara en bucle. Las llamadas JetStream del broker embebido ahora admiten 30 segundos. No se necesita ningún cambio de configuración. Un dispositivo con un disco aún más lento sigue sin arrancar, con el mismo error.

## zh-CN

- **边缘代理启动时最多等待其内嵌代理 30 秒。** 代理在内嵌代理上首次创建流时会同步写盘，在较慢或繁忙的磁盘（例如较慢的 SD 卡）上，耗时可能超过此前 5 秒的限制，导致代理在启动时以 `bootstrap capture stream: context deadline exceeded` 退出并反复重启。内嵌代理的 JetStream 调用现在允许 30 秒。无需更改任何配置。磁盘比这更慢的设备仍会以相同的错误无法启动。

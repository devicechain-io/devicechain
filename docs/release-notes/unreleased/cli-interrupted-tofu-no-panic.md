---
section: whats-new
---

## en

- **Interrupting an install no longer crashes dcctl.** If a `dcctl install`, `bootstrap`, `upgrade` or `destroy` was interrupted at the moment an OpenTofu command was starting, dcctl could stop with an internal error instead of reporting the stop. It now reports the step as cancelled, marks the infrastructure as possibly changed, and tells you to re-run the same command.

## es

- **Interrumpir una instalación ya no hace que dcctl falle.** Si se interrumpía `dcctl install`, `bootstrap`, `upgrade` o `destroy` justo cuando un comando de OpenTofu estaba empezando, dcctl podía detenerse con un error interno en lugar de informar de la detención. Ahora informa del paso como cancelado, marca la infraestructura como posiblemente modificada e indica que vuelvas a ejecutar el mismo comando.

## zh-CN

- **中断安装不再导致 dcctl 崩溃。** 如果在 OpenTofu 命令刚开始时中断 `dcctl install`、`bootstrap`、`upgrade` 或 `destroy`，dcctl 可能会因内部错误而退出，而不是报告已停止。现在它会将该步骤报告为已取消，将基础设施标记为可能已更改，并提示重新运行同一命令。

---
section: whats-new
---

## en

- **An interrupted `dcctl upgrade` keeps the settings you gave it.** `dcctl upgrade` now records the version, your `--values` overlay, `--dev-allow-egress` and `--ingress-controller` on the instance in one write. Before, a run stopped between those writes could leave the new version recorded without the new settings, and a repeat without flags then deployed the old ones.

## es

- **Un `dcctl upgrade` interrumpido conserva los ajustes que le diste.** `dcctl upgrade` ahora registra en la instancia, en una sola escritura, la versión, tu superposición de `--values`, `--dev-allow-egress` y `--ingress-controller`. Antes, una ejecución detenida entre esas escrituras podía dejar registrada la versión nueva sin los ajustes nuevos, y una repetición sin opciones desplegaba entonces los anteriores.

## zh-CN

- **中断的 `dcctl upgrade` 会保留你指定的设置。** `dcctl upgrade` 现在通过一次写入，在实例上同时记录版本、`--values` 覆盖值、`--dev-allow-egress` 和 `--ingress-controller`。以前，如果运行在这些写入之间中断，可能只记录了新版本而没有记录新设置，此后不带选项重新运行时会部署旧设置。

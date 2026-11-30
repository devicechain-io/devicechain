---
section: whats-new
---

## en

- **The terminal UI confirms each approval with `y`.** In `dcctl install --ui=tui`, `dcctl bootstrap --ui=tui` and `dcctl setup local`, **Approve and install** and **Approve and create the instance** now ask once more before anything runs: only `y` answers yes, once the question has been on screen for a moment, and `n`, Esc or Enter return to the review. `y` is not an action on any earlier screen, so a key pressed while the terminal was still showing an earlier screen, such as an extra Enter on a slow or stalled terminal, can no longer approve an install. No flag or command changed; `--yes` runs remain unattended.

## es

- **La interfaz de terminal confirma cada aprobación con `y`.** En `dcctl install --ui=tui`, `dcctl bootstrap --ui=tui` y `dcctl setup local`, **Approve and install** y **Approve and create the instance** ahora preguntan una vez más antes de ejecutar nada: solo `y` responde que sí, cuando la pregunta lleva un momento en pantalla, y `n`, Esc o Enter vuelven a la revisión. `y` no es una acción en ninguna pantalla anterior, así que una tecla pulsada mientras el terminal aún mostraba una pantalla anterior, como un Enter de más en un terminal lento o detenido, ya no puede aprobar una instalación. No cambió ninguna opción ni ningún comando; las ejecuciones con `--yes` siguen siendo desatendidas.

## zh-CN

- **终端界面现在用 `y` 确认每一次批准。** 在 `dcctl install --ui=tui`、`dcctl bootstrap --ui=tui` 和 `dcctl setup local` 中，**Approve and install** 和 **Approve and create the instance** 现在会在运行任何内容之前再询问一次：只有 `y` 表示同意，而且要在该问题显示片刻之后才有效；`n`、Esc 或 Enter 会返回审核页面。`y` 在之前的任何屏幕上都不是操作键，因此在终端仍显示之前屏幕时按下的键（例如在缓慢或卡住的终端上多按的一次 Enter）不再能批准安装。没有任何标志或命令发生变化；使用 `--yes` 的运行仍然无需人工值守。

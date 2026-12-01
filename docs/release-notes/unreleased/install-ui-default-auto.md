---
section: before-upgrade
---

## en

- **`dcctl install` and `dcctl bootstrap` open the terminal UI on an interactive terminal.** `--ui` now defaults to `auto` instead of `plain`: when stdin, stdout and stderr are all an interactive terminal and the run has no `--yes`, `--dev` or `--dry-run`, the command shows its full-screen terminal UI, which asks you to approve the plan on screen, where it used to print text and prompt. Unattended runs are unchanged, byte for byte: redirected or piped streams (including a `y` piped to stdin), CI (the `CI` variable set), `TERM` empty or `dumb`, a legacy Windows console, `--yes`, `--dev`, `--dry-run` and `--output json` all print, prompt and exit as before. If a script runs either command on a terminal of its own and answers the text prompts (with `expect`, for example), add `--ui=plain` to it, before or after the upgrade: `--ui=plain` is the previous behaviour on any terminal, it is accepted by v1.10 as well, and it is permanent. The same applies if you use a screen reader. See [Install terminal UI](./install-terminal-ui.md#when-used).

## es

- **`dcctl install` y `dcctl bootstrap` abren la interfaz de terminal en un terminal interactivo.** `--ui` ahora tiene `auto` como valor predeterminado en lugar de `plain`: cuando stdin, stdout y stderr son todos un terminal interactivo y la ejecución no lleva `--yes`, `--dev` ni `--dry-run`, el comando muestra su interfaz de terminal a pantalla completa, que te pide aprobar el plan en pantalla, donde antes imprimía texto y preguntaba. Las ejecuciones desatendidas no cambian, byte por byte: los flujos redirigidos o por tubería (incluida una `y` enviada por tubería a stdin), CI (la variable `CI` definida), `TERM` vacía o `dumb`, una consola antigua de Windows, `--yes`, `--dev`, `--dry-run` y `--output json` imprimen, preguntan y salen como antes. Si un script ejecuta cualquiera de los dos comandos en un terminal propio y responde a las preguntas de texto (con `expect`, por ejemplo), añádele `--ui=plain`, antes o después de la actualización: `--ui=plain` es el comportamiento anterior en cualquier terminal, v1.10 también lo acepta y es permanente. Lo mismo vale si usas un lector de pantalla. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md#when-used).

## zh-CN

- **`dcctl install` 和 `dcctl bootstrap` 在交互式终端上会打开终端界面。** `--ui` 的默认值现在是 `auto`，不再是 `plain`：当 stdin、stdout 和 stderr 都是交互式终端，并且运行时没有 `--yes`、`--dev` 或 `--dry-run` 时，命令会显示全屏终端界面，并请你在屏幕上批准计划，而以前它输出文本并给出提示。无人值守的运行逐字节保持不变：流被重定向或通过管道（包括通过管道向 stdin 发送的 `y`）、CI（设置了 `CI` 变量）、`TERM` 为空或为 `dumb`、旧版 Windows 控制台、`--yes`、`--dev`、`--dry-run` 和 `--output json`，其输出、提示和退出方式都与以前相同。如果脚本在自己的终端上运行这两个命令之一并回答文本提示（例如使用 `expect`），请在升级之前或之后为它加上 `--ui=plain`：`--ui=plain` 在任何终端上都是以前的行为，v1.10 同样接受它，而且它会一直保留。使用屏幕阅读器时也是如此。参见[安装终端界面](./install-terminal-ui.md#when-used)。

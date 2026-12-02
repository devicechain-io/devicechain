---
section: whats-new
---

## en

- **`dcctl install` and `dcctl bootstrap` suggest the terminal UI.** `--ui` still defaults to `plain`, so every run prints, prompts and exits exactly as before. When you run either command at an interactive terminal without `--ui`, it now prints one hint line to stderr suggesting `--ui=auto` for the full-screen terminal UI. The hint is never printed when `--ui` is given (with any value), with `--yes`, `--dev`, `--dry-run` or `--output json`, when stdin, stdout or stderr is redirected, under CI, or with `TERM` empty or `dumb`, so scripted output is unchanged. Pass `--ui=plain` to keep the text output and silence the hint. See [Install terminal UI](./install-terminal-ui.md).

## es

- **`dcctl install` y `dcctl bootstrap` sugieren la interfaz de terminal.** `--ui` sigue teniendo `plain` como valor predeterminado, así que cada ejecución imprime, pregunta y sale exactamente igual que antes. Cuando ejecutas cualquiera de los dos comandos en un terminal interactivo sin `--ui`, ahora imprime una línea de sugerencia en stderr que propone `--ui=auto` para la interfaz de terminal a pantalla completa. La sugerencia nunca se imprime cuando se da `--ui` (con cualquier valor), con `--yes`, `--dev`, `--dry-run` o `--output json`, cuando stdin, stdout o stderr están redirigidos, bajo CI, o con `TERM` vacía o `dumb`, de modo que la salida de los scripts no cambia. Pasa `--ui=plain` para conservar la salida de texto y silenciar la sugerencia. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md).

## zh-CN

- **`dcctl install` 和 `dcctl bootstrap` 会建议使用终端界面。** `--ui` 的默认值仍然是 `plain`，因此每次运行的输出、提示和退出方式都与以前完全相同。在交互式终端上不带 `--ui` 运行这两个命令之一时，现在会向 stderr 输出一行提示，建议使用 `--ui=auto` 打开全屏终端界面。提示在以下情况下绝不会输出：给出了 `--ui`（任何值）、使用 `--yes`、`--dev`、`--dry-run` 或 `--output json`、stdin、stdout 或 stderr 被重定向、处于 CI 中，或 `TERM` 为空或为 `dumb`，因此脚本的输出不会改变。传入 `--ui=plain` 可保留文本输出并关闭该提示。参见[安装终端界面](./install-terminal-ui.md)。

---
section: whats-new
---

## en

- **`dcctl bootstrap --ui=tui` shows URL flags with their credentials masked.** The review screen's equivalent command, and the command printed when the terminal UI exits, show `--registry`, `--restore-tsdb-from` and `--object-store-s3-endpoint` with any user name, password, query or fragment in the URL masked, the way `dcctl install` already shows its URL flags. A URL with no credential in it is shown exactly as given, and the bootstrap itself still runs with the value you typed.

## es

- **`dcctl bootstrap --ui=tui` muestra los indicadores con URL con sus credenciales enmascaradas.** El comando equivalente de la pantalla de revisión, y el comando que se imprime al salir de la interfaz de terminal, muestran `--registry`, `--restore-tsdb-from` y `--object-store-s3-endpoint` con cualquier nombre de usuario, contraseña, consulta o fragmento de la URL enmascarado, igual que `dcctl install` ya muestra sus indicadores con URL. Una URL sin credenciales se muestra tal como se indicó, y el propio bootstrap se sigue ejecutando con el valor que escribió.

## zh-CN

- **`dcctl bootstrap --ui=tui` 显示 URL 类参数时会遮盖其中的凭据。** 审阅界面中的等效命令，以及退出终端界面时打印的命令，在显示 `--registry`、`--restore-tsdb-from` 和 `--object-store-s3-endpoint` 时，会遮盖 URL 中的用户名、密码、查询参数或片段，与 `dcctl install` 显示其 URL 类参数的方式一致。不含凭据的 URL 按原样显示，而 bootstrap 本身仍使用您输入的原始值运行。

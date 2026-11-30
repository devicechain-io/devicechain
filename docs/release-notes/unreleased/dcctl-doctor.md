---
section: whats-new
---

## en

- **`dcctl doctor` (Preview) checks the automation area's boundary on an instance.** `dcctl doctor --instance ID` reads the cluster and reports, check by check, whether the area signs in to the database as a login of its own (`db-secret`), whether its migration Job completed (`migration`), whether its serving pods are Ready and take that login (`serving-pods`), whether they mount the area's reduced configuration document and never the instance document (`config-wiring`), whether that document passes the area's allow-list and matches the pod template's digest (`config-document`), and whether the broker refuses a client that presents no credential (`broker-anonymous`). It opens no database connection and presents no credential.
  - Each check is `pass`, `fail` or `unknown`. `privileges` and `runtime-load` are always `unknown`: a Ready pod proves only that the grant checks passed when it started, and what the pods loaded cannot be shown from the cluster. A successful migration Job is removed once it completes, so a missing Job is reported as `not-retained` and is never a failure.
  - The exit status is 0 when every check passes, 1 when any fails and 2 when none fails and some are `unknown`. A healthy instance therefore exits 2 for now, and the unknowns are listed. An instance that does not declare the area prints one line and exits 0. `--json` prints the report as the only thing on stdout.
  - `--expect-fail CHECK` is the negative control: it exits 0 only when the run exits 1, that check is the one that failed and every other check holds its healthy status. For example, `dcctl doctor --instance default --expect-fail broker-anonymous` after opening the broker to anonymous clients. An exit of 2 never satisfies it.

## es

- **`dcctl doctor` (vista previa) comprueba el límite del área de automatización en una instancia.** `dcctl doctor --instance ID` lee el clúster e informa, comprobación por comprobación, de si el área entra en la base de datos con un login propio (`db-secret`), si su Job de migración se completó (`migration`), si sus pods de servicio están Ready y usan ese login (`serving-pods`), si montan el documento de configuración reducido del área y nunca el de la instancia (`config-wiring`), si ese documento pasa la lista de claves permitidas del área y coincide con el resumen de la plantilla del pod (`config-document`), y si el broker rechaza a un cliente que no presenta ninguna credencial (`broker-anonymous`). No abre ninguna conexión con la base de datos ni presenta credenciales.
  - Cada comprobación es `pass`, `fail` o `unknown`. `privileges` y `runtime-load` son siempre `unknown`: un pod Ready solo demuestra que las comprobaciones de permisos pasaron cuando arrancó, y lo que cargaron los pods no puede mostrarse desde el clúster. Un Job de migración correcto se elimina al completarse, así que la ausencia del Job se informa como `not-retained` y nunca es un fallo.
  - El código de salida es 0 cuando todas las comprobaciones pasan, 1 cuando alguna falla y 2 cuando ninguna falla y alguna es `unknown`. Una instancia sana sale por tanto con 2 por ahora, y se enumeran las incógnitas. Una instancia que no declara el área imprime una línea y sale con 0. `--json` imprime el informe como lo único en stdout.
  - `--expect-fail CHECK` es el control negativo: sale con 0 solo cuando la ejecución sale con 1, esa comprobación es la que falló y todas las demás conservan su estado sano. Por ejemplo, `dcctl doctor --instance default --expect-fail broker-anonymous` tras abrir el broker a clientes anónimos. Un código de salida 2 nunca lo satisface.

## zh-CN

- **`dcctl doctor`（预览）检查实例上自动化区域的边界。** `dcctl doctor --instance ID` 读取集群，并逐项报告：该区域是否以自己专属的登录名登录数据库（`db-secret`）、其迁移 Job 是否已完成（`migration`）、其服务 Pod 是否 Ready 并使用该登录名（`serving-pods`）、它们是否挂载该区域精简后的配置文档而不是实例文档（`config-wiring`）、该文档是否通过该区域的允许列表并与 Pod 模板的摘要一致（`config-document`），以及消息代理是否拒绝不提供任何凭据的客户端（`broker-anonymous`）。它不会打开数据库连接，也不会出示任何凭据。
  - 每项检查的结果为 `pass`、`fail` 或 `unknown`。`privileges` 和 `runtime-load` 始终为 `unknown`：Ready 的 Pod 只能证明授权检查在其启动时通过，而 Pod 实际加载了什么无法从集群中看出。成功的迁移 Job 在完成后会被删除，因此找不到该 Job 时报告为 `not-retained`，绝不算作失败。
  - 所有检查都通过时退出状态为 0，任一检查失败时为 1，没有失败但有 `unknown` 时为 2。因此目前健康的实例会以 2 退出，并列出这些未知项。未声明该区域的实例只输出一行并以 0 退出。`--json` 将报告作为 stdout 上唯一的输出。
  - `--expect-fail CHECK` 是反向对照：只有当运行以 1 退出、该检查就是失败的那一项、且其他所有检查都保持健康状态时，才以 0 退出。例如，在向匿名客户端开放消息代理之后运行 `dcctl doctor --instance default --expect-fail broker-anonymous`。退出状态 2 永远不能满足它。

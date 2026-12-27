---
section: whats-new
---

## en

- **A published dashboard by email, on a schedule (Preview).** `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery` and `testBoardReport` in the notification API manage reports that are sent at most once a day through one of the tenant's SMTP channels. The mail shows the lowest, average and highest value of each series and the change against the period before. A report is read with the rights its owner has when it is sent, and goes only to people who are then members who can see the whole tenant. `testBoardReport` sends it to its owner at once. A mail server that refuses is tried again for about an hour, and a report that is more than 12 hours late is not sent. `boardReportRuns` shows for 90 days who got each report and why somebody did not. Saving a report is refused with `BOARD_REPORTS_DISABLED` until the operator allows board reports for the tenant. Nothing changes for existing notification channels and policies.

## es

- **Un panel publicado por correo electrónico, según una programación (vista previa).** `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery` y `testBoardReport`, en la API de notificaciones, gestionan informes que se envían como máximo una vez al día por uno de los canales SMTP del inquilino. El correo muestra el valor mínimo, medio y máximo de cada serie y el cambio respecto al periodo anterior. Un informe se lee con los permisos que su propietario tiene en el momento del envío, y solo llega a quienes en ese momento son miembros que pueden ver todo el inquilino. `testBoardReport` lo envía al momento a su propietario. Si el servidor de correo lo rechaza, se vuelve a intentar durante aproximadamente una hora; un informe con más de 12 horas de retraso no se envía. `boardReportRuns` muestra durante 90 días quién recibió cada informe y por qué alguien no lo recibió. Guardar un informe se rechaza con `BOARD_REPORTS_DISABLED` hasta que el operador permita los informes de paneles para el inquilino. Nada cambia en los canales y las políticas de notificación existentes.

## zh-CN

- **按计划通过电子邮件发送已发布的仪表板（预览）。** 通知 API 中的 `saveBoardReport`、`boardReport`、`boardReports`、`pauseBoardReport`、`deleteBoardReport`、`setBoardReportDelivery` 和 `testBoardReport` 用于管理报告；报告通过租户的某个 SMTP 渠道发送，每天最多一次。邮件显示每个序列的最低值、平均值和最高值，以及与上一周期相比的变化。报告按其所有者在发送时拥有的权限读取，并且只发送给当时可以查看整个租户的成员。`testBoardReport` 会立即把报告发送给其所有者。如果邮件服务器拒收，系统会在大约一小时内重试；延迟超过 12 小时的报告不会发送。`boardReportRuns` 在 90 天内显示每份报告的收件情况，以及未收到的原因。在运营方为租户允许仪表板报告之前，保存报告会被拒绝并返回 `BOARD_REPORTS_DISABLED`。现有的通知渠道和策略没有任何变化。

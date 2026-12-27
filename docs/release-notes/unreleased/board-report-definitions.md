---
section: whats-new
---

## en

- **Board report definitions in the notification API (Preview).** `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery` and `testBoardReport` keep the schedule and recipients of a published dashboard that is to be sent by email. `testBoardReport` sends the figures of a report to its owner at once: lowest, average and highest value of each series, and the change against the period before. No report is sent on its schedule yet, and saving one is refused with `BOARD_REPORTS_DISABLED` until board reports can be enabled for a tenant. Nothing changes for existing notification channels and policies.

## es

- **Definiciones de informes de paneles en la API de notificaciones (vista previa).** `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery` y `testBoardReport` guardan la programación y los destinatarios de un panel publicado que se va a enviar por correo electrónico. `testBoardReport` envía al momento las cifras de un informe a su propietario: el valor mínimo, medio y máximo de cada serie y el cambio respecto al periodo anterior. Todavía no se envía ningún informe según su programación, y guardar uno se rechaza con `BOARD_REPORTS_DISABLED` hasta que los informes de paneles se puedan habilitar para un inquilino. Nada cambia en los canales y las políticas de notificación existentes.

## zh-CN

- **通知 API 中的仪表板报告定义（预览）。** `saveBoardReport`、`boardReport`、`boardReports`、`pauseBoardReport`、`deleteBoardReport`、`setBoardReportDelivery` 和 `testBoardReport` 保存将通过电子邮件发送的已发布仪表板的发送计划和收件人。`testBoardReport` 会立即把报告的数据发送给其所有者：每个序列的最低值、平均值和最高值，以及与上一周期相比的变化。目前还不会按计划发送任何报告；在可以为租户启用仪表板报告之前，保存报告会被拒绝并返回 `BOARD_REPORTS_DISABLED`。现有的通知渠道和策略没有任何变化。

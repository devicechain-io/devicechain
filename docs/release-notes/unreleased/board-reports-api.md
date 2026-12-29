---
section: whats-new
order: 21
---

## en

- **Board reports through the API (Preview).** The notification API has `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery`, `testBoardReport` and `boardReportRuns`. Saving is refused with `BOARD_REPORTS_DISABLED` until the operator allows the tenant. When the mail server refuses a report, it is tried again for about an hour; a report more than 12 hours late is not sent. The PDF draws Latin, Greek, Cyrillic and Chinese text; a report with other characters, such as Arabic or Korean, is sent without it and says so. The upgrade creates one new Secret, `dci-<instance>-mint-board-report`, which only notification-management and user-management read.

## es

- **Informes de paneles mediante la API (vista previa).** La API de notificaciones ofrece `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery`, `testBoardReport` y `boardReportRuns`. Guardar se rechaza con `BOARD_REPORTS_DISABLED` hasta que el operador permita el inquilino. Si el servidor de correo rechaza un informe, se vuelve a intentar durante aproximadamente una hora; un informe con más de 12 horas de retraso no se envía. El PDF dibuja texto latino, griego, cirílico y chino; un informe con otros caracteres, como los árabes o los coreanos, se envía sin él y lo indica. La actualización crea un Secret nuevo, `dci-<instance>-mint-board-report`, que solo leen notification-management y user-management.

## zh-CN

- **通过 API 使用仪表板报告（预览）。** 通知 API 提供 `saveBoardReport`、`boardReport`、`boardReports`、`pauseBoardReport`、`deleteBoardReport`、`setBoardReportDelivery`、`testBoardReport` 和 `boardReportRuns`。在运维人员允许该租户之前，保存会被拒绝并返回 `BOARD_REPORTS_DISABLED`。如果邮件服务器拒收报告，系统会在大约一小时内重试；延迟超过 12 小时的报告不会发送。PDF 可以绘制拉丁文、希腊文、西里尔文和中文；如果报告包含其他字符（例如阿拉伯文或韩文），则不附带 PDF 发送，并在邮件中说明。升级会创建一个新的 Secret `dci-<instance>-mint-board-report`，只有 notification-management 和 user-management 会读取它。

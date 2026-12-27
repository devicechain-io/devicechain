---
section: whats-new
---

## en

- **Board reports can be allowed per tenant (Preview).** Set `functionalAreas.notification-management.boardReports.tenants` in your values file and run `dcctl upgrade`. The default is an empty list, which leaves them off. Reports of these tenants can be saved, paused and deleted through the notification API; they are not sent on their schedule yet. The upgrade also creates one new Secret, `dci-<instance>-mint-board-report`, which only notification-management and user-management read.

## es

- **Los informes de paneles se pueden permitir por inquilino (vista previa).** Indique los inquilinos en `functionalAreas.notification-management.boardReports.tenants` en su archivo de valores y ejecute `dcctl upgrade`. El valor predeterminado es una lista vacía, que los deja desactivados. Los informes de esos inquilinos se pueden guardar, pausar y eliminar mediante la API de notificaciones; todavía no se envían según su programación. La actualización también crea un Secret nuevo, `dci-<instance>-mint-board-report`, que solo leen notification-management y user-management.

## zh-CN

- **可以按租户允许仪表板报告（预览）。** 在 values 文件中设置 `functionalAreas.notification-management.boardReports.tenants`，然后运行 `dcctl upgrade`。默认是空列表，即保持关闭。这些租户的报告可以通过通知 API 保存、暂停和删除；目前还不会按计划发送。升级还会创建一个新的 Secret `dci-<instance>-mint-board-report`，只有 notification-management 和 user-management 会读取它。

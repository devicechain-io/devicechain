---
section: whats-new
order: 20
---

## en

- **A dashboard by email, on a schedule (Preview, off by default).** **Monitor → Board reports** sends a published dashboard to members of the tenant, at most once a day, through one of its SMTP channels. The mail shows the lowest, average and highest value of each series and the change against the period before, with a PDF of the charts attached. The page also sends you a test, pauses a report, shows for 90 days who got each one and why somebody did not, and lets every recipient stop a report for themselves. A report is read with the rights its owner has when it is sent, and goes only to people who can then see the whole tenant. To switch it on, the operator lists the tenant in `functionalAreas.notification-management.boardReports.tenants` in the values file and runs `dcctl upgrade`. Give the people who set up reports the new permission `report:write`; only roles with `*` have it already. See [Board reports](../user-guide/board-reports.md).

## es

- **Un panel por correo electrónico, según una programación (vista previa, desactivado de forma predeterminada).** **Supervisión → Informes de paneles** envía un panel publicado a miembros del inquilino, como máximo una vez al día, por uno de sus canales SMTP. El correo muestra el valor mínimo, medio y máximo de cada serie y el cambio respecto al periodo anterior, y lleva adjunto un PDF con los gráficos. La página también te envía una prueba, pausa un informe, muestra durante 90 días quién recibió cada uno y por qué alguien no, y permite que cada destinatario detenga un informe para sí mismo. Un informe se lee con los permisos que su propietario tiene en el momento del envío, y solo llega a quienes en ese momento pueden ver todo el inquilino. Para activarlo, el operador añade el inquilino a `functionalAreas.notification-management.boardReports.tenants` en el archivo de valores y ejecuta `dcctl upgrade`. Da el nuevo permiso `report:write` a quienes configuren informes; solo los roles con `*` ya lo tienen. Consulta [Informes de paneles](../user-guide/board-reports.md).

## zh-CN

- **按计划通过电子邮件发送仪表板（预览，默认关闭）。** **监控 → 仪表板报告**通过租户的某个 SMTP 渠道把已发布的仪表板发送给租户成员，每天最多一次。邮件显示每个序列的最低值、平均值和最高值，以及与上一周期相比的变化，并附带含图表的 PDF。该页面还可以向你发送测试邮件、暂停报告、在 90 天内显示每份报告的收件情况以及未收到的原因，并允许每位收件人自行停止接收。报告按其所有者在发送时拥有的权限读取，并且只发送给当时可以查看整个租户的人员。若要启用，运维人员需在 values 文件的 `functionalAreas.notification-management.boardReports.tenants` 中列出该租户，然后运行 `dcctl upgrade`。请向设置报告的人员授予新权限 `report:write`；只有拥有 `*` 的角色已经具备它。请参阅[仪表板报告](../user-guide/board-reports.md)。

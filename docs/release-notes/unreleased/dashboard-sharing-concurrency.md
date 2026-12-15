---
section: before-upgrade
---

## en

- **Dashboard sharing.** If public links are enabled, set `infrastructure.deviceManagement.hostname` to a DNS name or bare IP address. An invalid host now prevents dashboard-management from starting. Concurrent revocations count and audit each link once. Saving or rolling back a draft now returns a not-found error if another dashboard has taken its token.

## es

- **Uso compartido de paneles.** Si ha habilitado los enlaces públicos, configure `infrastructure.deviceManagement.hostname` con un nombre DNS o una dirección IP sin corchetes ni puerto. Un valor no válido impide que se inicie dashboard-management. Las revocaciones simultáneas cuentan y registran cada enlace una sola vez. Al guardar o restaurar un borrador, se indica que no se encontró el panel si otro panel ha reutilizado su token.

## zh-CN

- **仪表板共享。** 如果已启用公开链接，请将 `infrastructure.deviceManagement.hostname` 设为 DNS 名称或不带方括号和端口的 IP 地址。主机名无效时，dashboard-management 将无法启动。并发撤销链接时，每个链接只计数一次并生成一条撤销审计记录。保存或回滚草稿时，如果其他仪表板已复用原令牌，系统会返回找不到仪表板的错误。

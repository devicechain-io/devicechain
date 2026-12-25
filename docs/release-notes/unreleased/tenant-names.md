---
section: whats-new
order: 230
---

## en

- **Tenants are shown by name.** The sign-in picker, the tenant switcher, the admin console, the dashboard viewer and the OAuth consent page show the tenant's name with its ID, so you can tell tenants with the same name apart. A tenant without a name appears by its ID. Clients can request `tenantName` in the membership list and still select a tenant by ID.
- **`dcctl` accepts a tenant's name wherever it takes `--tenant`.** An exact ID wins. If two tenants share a name, dcctl lists their IDs. A command that changes something without a terminal needs the ID.

## es

- **Los inquilinos se muestran por su nombre.** El selector de inicio de sesión, el menú para cambiar de inquilino, la consola de administración, el visor de paneles y la página de consentimiento de OAuth muestran el nombre del inquilino junto con su ID, para que puedas distinguir los que tienen el mismo nombre. Un inquilino sin nombre aparece por su ID. Los clientes pueden solicitar `tenantName` en la lista de membresías y seguir seleccionando el inquilino por su ID.
- **`dcctl` acepta el nombre de un inquilino donde admite `--tenant`.** Un ID exacto tiene prioridad. Si dos inquilinos comparten el nombre, dcctl muestra sus ID. Un comando que cambia algo sin terminal necesita el ID.

## zh-CN

- **按名称显示租户。** 登录时的租户选择器、租户切换器、管理控制台、仪表板查看器和 OAuth 同意页面会同时显示租户名称和 ID，便于区分同名租户。未命名的租户显示其 ID。客户端可以在成员关系列表中请求 `tenantName`，并继续使用 ID 选择租户。
- **`dcctl` 的 `--tenant` 接受租户名称。** 精确匹配的 ID 优先。如果两个租户同名，dcctl 会列出它们的 ID。在没有终端时，更改内容的命令需要提供 ID。

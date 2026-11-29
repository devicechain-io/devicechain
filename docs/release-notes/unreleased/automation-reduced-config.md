---
section: before-upgrade
---

## en

- **The automation area mounts a reduced copy of the instance configuration, which holds no shared credential.** Every other area keeps mounting `dci-<id>-config`. Automation mounts `dci-<id>-config-automation` at the same path instead: the instance document cut down to the endpoints and settings the area needs, with no service-authentication secret, secret-store root key, database password or broker login. `dcctl` writes it, and a second Secret, `dci-<id>-config-automation-migrate`, for the area's schema migrations; the automation pods never mount that one. No other area's pods change.
  - **An area that holds no broker login needs a broker that authenticates.** `dcctl` refuses to deploy automation onto an instance whose broker runs without authentication, and the chart refuses the same with inline configuration. The OpenTofu `instance` root has a new variable, `area_bound_areas_enabled`, with a precondition that requires `nats_enable_auth` when it names an area. `dcctl` passes it; a root applied by hand applies the check only when you set it.
  - **An install that manages its own configuration Secret** (`instance.existingSecret`) and enables automation must also create `dci-<id>-config-automation` (the reduced document under the key `instance`) and set `instance.areaConfigChecksums.automation` to its SHA-256, or the render fails and names the value.
  - With `networkPolicy.enabled`, automation gets an egress policy of its own: cluster DNS, user-management, device-management and the relational store, and nothing else (no broker). The policy no longer requires outbound-connectors to be enabled; it requires outbound-connectors or automation.
  - For automation, the chart refuses a `functionalAreas.automation.extraEnv` entry with a `valueFrom`, and refuses `automation` in `blobStorage.mountAreas`, so neither can bring a shared credential back into its pod.

## es

- **El área de automatización monta una copia reducida de la configuración de la instancia, sin ninguna credencial compartida.** Las demás áreas siguen montando `dci-<id>-config`. Automatización monta en su lugar `dci-<id>-config-automation` en la misma ruta: el documento de la instancia reducido a los puntos de conexión y ajustes que el área necesita, sin el secreto de autenticación de servicios, la clave raíz del almacén de secretos, contraseñas de base de datos ni credenciales del broker. `dcctl` lo escribe, junto con un segundo Secret, `dci-<id>-config-automation-migrate`, para las migraciones de esquema del área; los pods de automatización nunca montan ese. Los pods de las demás áreas no cambian.
  - **Un área sin credencial de broker necesita un broker que autentique.** `dcctl` se niega a desplegar automatización en una instancia cuyo broker funciona sin autenticación, y el chart rechaza lo mismo con configuración en línea. La raíz `instance` de OpenTofu tiene una nueva variable, `area_bound_areas_enabled`, con una precondición que exige `nats_enable_auth` cuando nombra un área. `dcctl` la pasa; una raíz aplicada a mano solo aplica la comprobación si usted la define.
  - **Una instalación que gestiona su propio Secret de configuración** (`instance.existingSecret`) y habilita automatización también debe crear `dci-<id>-config-automation` (el documento reducido bajo la clave `instance`) y definir `instance.areaConfigChecksums.automation` con su SHA-256; de lo contrario el renderizado falla y nombra el valor.
  - Con `networkPolicy.enabled`, automatización obtiene su propia política de salida: el DNS del clúster, user-management, device-management y el almacén relacional, y nada más (ningún broker). La política ya no exige que outbound-connectors esté habilitado; exige outbound-connectors o automatización.
  - Para automatización, el chart rechaza una entrada de `functionalAreas.automation.extraEnv` con `valueFrom` y rechaza `automation` en `blobStorage.mountAreas`, de modo que ninguna de las dos pueda devolver una credencial compartida a su pod.

## zh-CN

- **自动化区域挂载实例配置的精简副本，其中不含任何共享凭据。** 其他所有区域仍然挂载 `dci-<id>-config`。自动化区域改为在同一路径挂载 `dci-<id>-config-automation`：即将实例文档精简为该区域所需的端点和设置，不含服务认证密钥、密钥存储根密钥、数据库密码或消息代理登录凭据。`dcctl` 会写入它，并为该区域的模式迁移写入第二个 Secret `dci-<id>-config-automation-migrate`；自动化 Pod 从不挂载后者。其他区域的 Pod 不受影响。
  - **不持有消息代理登录凭据的区域需要一个会进行身份验证的消息代理。** 如果实例的消息代理未启用身份验证，`dcctl` 会拒绝部署自动化区域；使用内联配置时，chart 也会拒绝。OpenTofu 的 `instance` 根模块新增变量 `area_bound_areas_enabled`，其前置条件要求在该变量列出区域时 `nats_enable_auth` 为 true。`dcctl` 会传入该变量；手动应用的根模块只有在您设置该变量时才会执行此检查。
  - **自行管理配置 Secret 的安装**（`instance.existingSecret`）如果启用自动化区域，还必须创建 `dci-<id>-config-automation`（精简文档位于键 `instance` 下），并将 `instance.areaConfigChecksums.automation` 设置为其 SHA-256；否则渲染会失败并指出该值。
  - 启用 `networkPolicy.enabled` 时，自动化区域会获得自己的出站策略：集群 DNS、user-management、device-management 和关系存储，除此之外没有其他目标（不含消息代理）。该策略不再要求启用 outbound-connectors，而是要求启用 outbound-connectors 或自动化区域之一。
  - 对于自动化区域，chart 会拒绝带有 `valueFrom` 的 `functionalAreas.automation.extraEnv` 条目，并拒绝在 `blobStorage.mountAreas` 中包含 `automation`，因此两者都无法将共享凭据带回其 Pod。

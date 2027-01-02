// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"
)

// Match complete help passages so an edit to their English source requires review.
// Commands, examples, and flag definitions come from the same Cobra rendering.
var referenceTranslations = []struct {
	english, spanish, chinese string
}{
	{importShort, "Vista previa. Evalúa una exportación de la plataforma de origen", "预览。评估源平台的导出内容"},
	{entitiesShort, "Vista previa. Informa de las pérdidas de migración sin conexión", "预览。离线报告迁移损失"},
	{entitiesHelp, `Revisa sin conexión una copia local protegida de un solo inquilino. Evita cambios
durante la revisión. Se requiere --preview. Puedes trabajar sin iniciar sesión.
La carpeta y el historial de Git pueden contener credenciales. Protege ambos y
elimínalos tras la revisión.

Proporciona un manifiesto JSON por la entrada estándar con identificadores estables
del origen y del inquilino, las opciones activadas (attributes, relations, credentials,
calculatedFields), los recuentos previstos por clase en mayúsculas y la asignación de
identificadores de perfiles a tipos de dispositivo. Usa [] si no hay opciones y {}
si la asignación está vacía. Ejemplo para un activo:
  {"source":"demo","tenant":"one","options":[],"expected":{"ASSET":1},"mapping":{}}

El informe cuenta las copias de cada relación en ambos extremos. Los bloqueos y los
errores de entrada devuelven un código distinto de cero. La evaluación predeterminada se realiza sin conexión.

Con --check, indica --server host[:puerto], --tenant ID y --email. Suministra la
contraseña mediante DCCTL_IMPORT_PASSWORD. Necesitas device:read y device:write
para todo el inquilino. Usa un destino HTTPS de confianza. La simulación envía
nombres e identificadores propuestos. Revisa el manifiesto y las pérdidas y
repite con --approve RESUMEN y --journal ARCHIVO en un directorio privado fuera
de la exportación. Con --check y --journal puedes verificar una aprobación.
Para crear modelos, añade "metrics" al manifiesto revisado. Para cada ID de perfil
de origen, indica una lista vacía o entradas con key, dataType y, opcionalmente,
unit. Usa DOUBLE, INT, BOOLEAN o STRING. Revisa nombres, descripciones, claves y
unidades por si contienen información privada. Mantén el acceso exclusivo al
inquilino de pruebas durante la creación y la recuperación. Repite --check con
--journal y --create-model para crear y publicar una sola vez y simular todas las
filas pendientes. Conserva el diario para reanudar el proceso. Tras verificar el
modelo y las simulaciones, sustituye --create-model por --create-devices.
Mantén el acceso exclusivo al recuperar respuestas perdidas con el mismo diario.
Emite credenciales nuevas para cada dispositivo. Restaura las etiquetas y los
enlaces con las puertas de enlace por separado.
Tras verificar todos los dispositivos, sustituye --create-devices por
--set-attributes y conserva --check y el --journal aprobado. Revisa en privado
todos los atributos SERVER y SHARED antes de aprobarlos. Los dispositivos
pueden leer los valores SHARED. Mantén el acceso exclusivo hasta terminar la
recuperación. Solo se añaden claves ausentes. Un conflicto detiene el proceso.
Se omiten las entradas del sistema, las confidenciales y las mal formadas.

Para incluir clientes y activos, asigna en mapping cada ID de cliente a un
token de tipo de cliente y cada ID de perfil de activo a un token de tipo de
activo distinto. Revisa en privado los nombres y títulos. Tras verificar los
dispositivos, usa --create-entities con --check y el --journal aprobado.
Reserva tokens de tipo nuevos. Mantén el acceso exclusivo y conserva el diario
para la recuperación. Revisa por separado la propiedad, los contactos y el acceso.
Tras crear los registros, usa --create-relations con --check y el mismo
--journal bajo acceso exclusivo. En el manifiesto, plainRelations permite
asignar un tipo revisado a un token de tipo existente sin seguimiento.
Revisa las concesiones por ID. Para cambiar el acceso, sustituye --create-relations
por --assign-ownership RESUMEN con el resumen de propiedad independiente.
Restaura los usuarios y enlaces de puerta de enlace por separado.`, `离线检查单个租户的受保护版本库导出目录。检查期间请保持目录内容不变。
必须指定 --preview。无需登录。目录和 Git 历史记录可能含有凭据。
请妥善保管两者，检查后将其删除。

从标准输入提供 JSON 清单。填写稳定的源实例和租户标识、已启用的选项
（attributes、relations、credentials、calculatedFields）、各类实体的预期数量
（类别用大写字母）以及设备配置文件 ID 到设备类型的映射。
没有启用选项时使用 []，映射为空时使用 {}。以下示例包含一项资产：
  {"source":"demo","tenant":"one","options":[],"expected":{"ASSET":1},"mapping":{}}

报告会统计关系两端的副本。遇到阻塞项或输入错误时，退出码为非零。
默认在离线状态下评估。

使用 --check 时，请指定 --server 主机[:端口]、--tenant 租户 ID 和 --email，
并通过 DCCTL_IMPORT_PASSWORD 提供密码。需要整个租户的 device:read 和
device:write 权限。请选择可信的 HTTPS 端点。试运行会发送设备名称和拟用的标识。
核查清单和损失后，添加 --approve 摘要和 --journal 文件再次执行。
请将文件保存在导出目录之外的私有目录中。使用 --check 和 --journal 可验证审批。
若要创建模型，请在审核清单中添加以源设备配置 ID 为键的 "metrics"。
每个值为空列表或包含 key、dataType 和可选 unit 的条目列表。类型可选 DOUBLE、
INT、BOOLEAN 或 STRING。检查名称、描述、键和单位是否含有私密信息。
创建和恢复期间请独占测试租户。再次运行 --check 并带上 --journal 和
--create-model，即可创建模型、发布一次并试运行所有待处理行。
请保留日志以便恢复。验证模型和所有试运行结果后，将 --create-model
替换为 --create-devices。若响应丢失，请保持独占访问并使用同一日志恢复。
请为每台设备签发新凭据，另行恢复标签和网关关联。
验证所有设备后，将 --create-devices 替换为 --set-attributes，保留 --check 和
已批准的 --journal。批准前请私下检查所有 SERVER 和 SHARED 设备属性。
设备可以读取 SHARED 值。恢复完成前请保持独占访问。仅写入缺少的键，
遇到冲突即停止。系统属性、敏感属性和格式错误的条目会被跳过。

如需导入客户和资产，请在 mapping 中将每个客户 ID 映射到客户类型令牌，
将每个资产配置 ID 映射到不同的资产类型令牌。请私下审核名称和标题。
验证所有设备后，使用 --check、已批准的 --journal 和 --create-entities。
请预留新的类型令牌，保持独占访问并保留日志以便恢复。
请单独审核归属、联系人和访问权限。
创建记录后，保持独占访问，使用 --check、同一 --journal 和 --create-relations。
可在清单的 plainRelations 中将已审核的源类型映射到现有的非跟踪类型令牌。
请按 ID 检查授权。要更改访问权限，请将 --create-relations 替换为
--assign-ownership 摘要，并使用单独的归属审批摘要。请另行恢复用户和网关关联。`},
	{"Apply access grants with the separate ownership digest", "Aplica las concesiones con el resumen de propiedad independiente", "使用单独的归属摘要授予访问权限"},
	{"Restore asset parents and approved untracked links", "Restaura la jerarquía de activos y los enlaces sin seguimiento aprobados", "恢复资产层级和已批准的非跟踪关联"},
	{"Create approved types, customers and assets with exclusive tenant access", "Crea tipos, clientes y activos aprobados con acceso exclusivo al inquilino", "独占租户时创建已批准的类型、客户和资产"},
	{"Enable the assessment (Preview)", "Activa la evaluación (vista previa)", "启用评估（预览）"},
	{"Set missing attributes on verified devices", "Añade atributos ausentes a dispositivos verificados", "为已验证的设备添加缺失属性"},
	{"Create devices with exclusive tenant access", "Crea dispositivos con acceso exclusivo al inquilino", "独占租户时创建设备"},
	{"Create the approved model with exclusive tenant access", "Crea el modelo aprobado con acceso exclusivo al inquilino", "独占租户时创建已批准的模型"},
	{"Write the loss report as JSON", "Genera el informe de pérdidas en JSON", "以 JSON 格式输出损失报告"},
	{mqttWebSocketUsage, "ofrece MQTT por WebSocket en wss://HOST/mqtt (vista previa). Requiere una puerta de enlace HTTPS y un nombre DNS completo. Desactivado de forma predeterminada. Omite la opción para conservar la elección guardada o usa =false para desactivarla. Los cambios requieren actualizar la infraestructura", "通过 wss://HOST/mqtt 提供 MQTT over WebSocket（预览版）。需要 HTTPS 网关和完整的 DNS 名称。默认关闭。省略此选项可保留已记录的设置，使用 =false 可关闭。更改此设置需要更新基础设施"},
	{rotateShort, "Vista previa. Rota una credencial del proveedor con el acceso suspendido", "预览。暂停登录并轮换提供方凭据"},
	{rotateHelp, `Usa la versión instalada de dcctl y el plan y el depósito de claves originales.
Elige trust, identity-db, fleet-db, adoption o signing con --credential.
Proporciona todos los archivos actuales de CA y de valores fijados (*pins*), incluidos
los del punto de conexión OIDC externo y la URL de retorno. Sustituye solo el material
que vas a rotar.
Para una contraseña de ejecución o el JSON de adopción usa --candidate-file o
--candidate-secret. signing genera una clave sellada sin conexión.
Se cierran ambas rutas y se detienen ambas cargas de trabajo. Con --compromised se
sustituye la configuración de confianza de firma, se cierran todas las sesiones y
se invalidan los permisos integrados. Revísalos antes de restituirlos. Para
reintentar, usa la misma solicitud y los mismos datos de entrada. Si Kubernetes creó una ruta o
un Secret preparado y dcctl no recibió la respuesta, puede ser necesaria una
limpieza manual antes de reintentar. Si es una ruta, bloquea el tráfico
externamente. Verifica el UID y la propiedad del objeto en la auditoría de la
API antes de eliminarlo.
Mientras ninguna credencial haya cambiado, --abort con la misma solicitud, plan
y depósito, todos los archivos actuales de CA y de valores fijados (*pins*) y sin candidato
elimina los Secrets preparados cuya creación se confirmó y reabre el acceso
con las credenciales actuales.
La solicitud queda usada. Una rotación comprometida no se puede abortar.
Si hay dudas sobre el origen de un Secret que se retirará en una rotación
nueva, consulta la auditoría de la API y abre la solicitud con
--confirm-origin NOMBRE=dcctl o NOMBRE=foreign. Ambas opciones conservan el
Secret anterior. Omite --confirm-origin al reanudar o usar --abort.`, `使用与已安装版本一致的 dcctl、原计划和原托管文件。
通过 --credential 选择 trust、identity-db、fleet-db、adoption 或 signing。
提供所有当前 CA 和端点固定文件，仅替换要轮换的内容。
用 --candidate-file 或 --candidate-secret 指定运行时密码或接管密钥 JSON。
signing 在离线状态下生成新的密封密钥。
两条路由和两个工作负载都会停止。使用 --compromised 替换签名信任、
结束所有会话并使内置账号的授权失效。恢复授权前请先复核。
重试时使用同一请求和相同输入。若 Kubernetes 已创建路由或暂存 Secret，而 dcctl 未收到
创建响应，重试前可能需要手动清理。如果涉及路由，请先从外部阻断流量。移除对象前，
请通过 API 审计日志核实其 UID 和归属。
在任何凭据切换之前，可使用 --abort，并提供同一请求、计划、托管文件以及当前的
CA 和端点固定文件，不提供候选值。它会删除已确认创建的暂存 Secret，并用当前凭据重新开放登录。
该请求仍视为已使用。泄露后的轮换无法中止。
如果无法确认新一轮轮换将退役的 Secret 的来源，请查看 API 审计日志，并在发起请求时使用
--confirm-origin 名称=dcctl 或 名称=foreign。两种回答都会保留旧 Secret。
恢复已开启的请求或使用 --abort 时，请省略 --confirm-origin。`},
	{"Preview. Credential to rotate (trust, identity-db, fleet-db, adoption, signing)", "Vista previa. Credencial que se va a rotar (trust, identity-db, fleet-db, adoption, signing)", "预览。要轮换的凭据（trust、identity-db、fleet-db、adoption、signing）"},
	{"Preview. Private file with the new password or adoption JSON", "Vista previa. Archivo privado con la nueva contraseña o el JSON de adopción", "预览。包含新密码或接管密钥 JSON 的私有文件"},
	{"Preview. Immutable Secret with exactly three keys: plan (plan digest), request (request ID) and candidate (new password or adoption JSON)", "Vista previa. Secret inmutable con exactamente tres claves: plan (resumen criptográfico del plan), request (ID de la solicitud) y candidate (nueva contraseña o JSON de adopción)", "预览。不可变 Secret 必须正好包含三个键：plan（计划摘要）、request（请求 ID）和 candidate（新密码或接管密钥 JSON）"},
	{"Preview. Undo an unfinished rotation that has not switched a credential", "Vista previa. Deshace una rotación sin terminar que no ha cambiado ninguna credencial", "预览。撤销尚未切换任何凭据的未完成轮换"},
	{"Preview. NAME=dcctl or NAME=foreign: the audit-log creator of a Secret this new rotation retires whose creation dcctl cannot prove", "Vista previa. NOMBRE=dcctl o NOMBRE=foreign: el creador, según el registro de auditoría, de un Secret que esta rotación nueva retira y cuya creación dcctl no puede demostrar", "预览。名称=dcctl 或 名称=foreign：本次新轮换将退役、但 dcctl 无法证明由其创建的 Secret 在审计日志中的创建者"},
	{"Preview. Replace signing trust and invalidate all sessions and built-in grants", "Vista previa. Sustituye la clave de firma e invalida todas las sesiones y los permisos de cuentas integradas", "预览。替换签名信任并使所有会话和内置账号授权失效"},
	{english: providerUpgradeShort,
		spanish: "Vista previa. Actualizar una consola de proveedor administrada con dcctl",
		chinese: "预览版。升级由 dcctl 管理的提供方控制台"},
	{english: providerUpgradeHelp,
		spanish: `Usa el dcctl de la versión de destino y el plan, el archivo de custodia y los archivos de confianza originales.
Elige un identificador de solicitud nuevo. Tras una interrupción, repite el comando con el mismo identificador y los mismos datos.
Solo se admite la misma versión o una actualización validada entre las dos versiones. El inicio de sesión se suspende
mientras dcctl cierra ambas rutas, migra primero identidad y después Fleet con sus respectivos propietarios,
comprueba los permisos y verifica cada punto de acceso privado. El observador sigue activo.
Las instancias administradas no cambian. El código 0 indica que la operación terminó tras verificar HTTPS en el Gateway.
Si recibes el código 1, comprueba el registro de la operación y las rutas.
Para instalaciones de v1.18 con Helm, sigue usando helm upgrade con el archivo de valores del proveedor.`,
		chinese: `请使用目标版本的 dcctl 以及原有的计划、托管文件和信任文件。
选择新的请求 ID。操作中断后，请使用相同的 ID 和输入重试。
仅允许协调同一版本或在已验证的版本组合之间向前升级。登录会暂停。
dcctl 关闭两条路由后，分别以数据库所有者的身份先迁移身份库，再迁移 Fleet 库，
检查权限并验证每个私有端点。观察器继续运行，受管实例保持不变。
退出码 0 表示已通过网关 HTTPS 验证并完成操作。退出码 1 表示需要检查操作记录和路由状态。
对于通过 Helm 安装的 v1.18 提供方，请继续使用 helm upgrade 并传入提供方的值文件。`},
	{
		english: `Match HTTP status or GraphQL error codes in scripts. dcctl replaces server-supplied
error text with fixed descriptions. GraphQL refusals with an unknown or missing code
use a generic description.`,
		spanish: "En tus scripts, comprueba el estado HTTP o los códigos de error de GraphQL. " +
			"`dcctl` sustituye el texto de error del servidor por descripciones fijas. " +
			"Si GraphQL rechaza una solicitud con un código desconocido o sin código, usa una descripción genérica.",
		chinese: "请在脚本中匹配 HTTP 状态码或 GraphQL 错误码。`dcctl` 会用固定描述替换服务器提供的错误文本。" +
			"GraphQL 拒绝请求时，如果错误码未知或缺失，则使用通用描述。",
	},
	{
		english: `For a new instance, use 'dcctl install' and 'dcctl bootstrap' or their terminal UI.
Install guide: https://docs.devicechain.io/deployment/bootstrap

If you already installed the instance directly with Helm, follow the upgrade
procedure for existing Helm installations:
https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade`,
		spanish: "Para una instancia nueva, usa `dcctl install` y `dcctl bootstrap` o su interfaz de terminal.\n" +
			"Guía de instalación: https://docs.devicechain.io/deployment/bootstrap\n" +
			"\n" +
			"Si ya instalaste la instancia directamente con Helm, sigue el procedimiento de actualización para instalaciones existentes de Helm:\n" +
			"https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade",
		chinese: "创建新实例时，请使用 `dcctl install` 和 `dcctl bootstrap`，或使用这两条命令的终端界面。\n" +
			"安装指南：https://docs.devicechain.io/deployment/bootstrap\n" +
			"\n" +
			"如果实例已直接使用 Helm 安装，请按照现有 Helm 安装的升级流程操作：\n" +
			"https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade",
	},
	{
		english: `Successful tenant deletion starts a background purge of the tenant's data, including devices,
dashboards and telemetry. Use a fresh simulator name for a replacement. The deleted
simulator's tenant token is permanently retired.`,
		spanish: "Cuando se elimina el tenant del simulador, empieza la purga de sus datos en segundo plano, " +
			"incluidos los dispositivos, los paneles y la telemetría. Usa un nombre nuevo para el simulador de reemplazo. " +
			"El token del tenant eliminado queda retirado de forma permanente.",
		chinese: "成功删除模拟器的租户后，系统会在后台清除该租户的数据，包括设备、仪表板和遥测数据。" +
			"请为替代模拟器使用新名称。已删除模拟器的租户令牌永久停用。",
	},
	{
		english: `Even with MQTT 5 Preview off, dcctl upgrade checks broker configuration, Secrets,
Helm history and workloads for Preview state. If a required read fails, the upgrade
stops before making changes. Restore access to the resource named in the error and retry.`,
		spanish: "Aunque MQTT 5 Preview esté desactivado, `dcctl upgrade` comprueba la configuración del broker, los Secrets, " +
			"el historial de Helm y las cargas de trabajo para determinar el estado de Preview. " +
			"Si falla una lectura necesaria, la actualización se detiene antes de aplicar cambios. " +
			"Restablece el acceso al recurso indicado en el error y vuelve a intentarlo.",
		chinese: "即使 MQTT 5 Preview 已关闭，`dcctl upgrade` 也会检查代理配置、Secret、Helm 历史记录和工作负载，以确认 Preview 状态。" +
			"如果任何必要的读取失败，升级会在做出更改前停止。请恢复对错误中指出的资源的访问权限，然后重试。",
	},
	{
		english: "Create a device bulk change.",
		spanish: "Crea un cambio masivo en dispositivos.",
		chinese: "创建设备批量变更。",
	},
	{
		english: "Plan a device bulk change.",
		spanish: "Planifica un cambio masivo en dispositivos.",
		chinese: "规划设备批量变更。",
	},
	{
		english: "Create a device bulk change",
		spanish: "Crea un cambio masivo en dispositivos",
		chinese: "创建设备批量变更",
	},
	{
		english: "Plan a device bulk change",
		spanish: "Planifica un cambio masivo en dispositivos",
		chinese: "规划设备批量变更",
	},
	{
		english: "Use --kind config.set and --key with either --value and --type or --unset. For --kind facets.set, supply a declared device facet key, its type and a nonblank value.",
		spanish: "Para `--kind config.set`, indica `--key` junto con `--value` y `--type`, o con `--unset`. " +
			"Para `--kind facets.set`, indica la clave de una faceta declarada del dispositivo, su tipo y un valor que no esté vacío ni contenga solo espacios.",
		chinese: "使用 `--kind config.set` 时，请提供 `--key`，并提供 `--value` 和 `--type`，或改用 `--unset`。" +
			"使用 `--kind facets.set` 时，请提供已声明的设备分面键、类型和非空且不全为空白字符的值。",
	},
	{
		english: "Declared SHARED key (required)",
		spanish: "Clave SHARED declarada (obligatoria).",
		chinese: "已声明的 SHARED 键（必填）。",
	},
	{
		english: "Change kind: config.set, or facets.set (Preview) (required)",
		spanish: "Tipo de cambio: config.set, o facets.set (vista previa) (obligatorio).",
		chinese: "变更类型：config.set，或 facets.set（预览）（必填）。",
	},
	{
		english: "Rewrite every Instance into v1 storage and retire v1beta1 from the CRD's stored versions",
		spanish: "Reescribe todas las instancias con almacenamiento v1 y retira v1beta1 de las versiones almacenadas del CRD",
		chinese: "将所有 Instance 重写为 v1 存储，并从 CRD 的存储版本中移除 v1beta1",
	},
	{
		english: `Start or resume the cluster-wide Instance storage rewrite.

Run dcctl instances rewrite-storage --kube-context <context> after dcctl install switches
an existing CRD to v1 storage. The command uses the verified control-plane snapshot
receipt, holds the cluster lock, rewrites Instances through the v1 endpoint, checks a
fresh inventory, and removes v1beta1 from status.storedVersions. Rerun it to resume an
interrupted rewrite. If the command reports [v1] without valid rewrite proof, follow its
instruction to restore v1beta1 to the CRD's status.storedVersions, then rerun it.

A v2 upgrade requires proof of v1-only storage. For a CRD created with v1 storage, the
checkpoint written by dcctl install already provides that proof.`,
		spanish: "Inicia o reanuda la reescritura del almacenamiento de instancias en todo el clúster.\n\n" +
			"Ejecuta `dcctl instances rewrite-storage --kube-context <context>` después de que `dcctl install` cambie a `v1` el almacenamiento de un CRD existente. " +
			"El comando usa el recibo verificado de la instantánea del plano de control, mantiene el bloqueo del clúster, reescribe las instancias mediante el endpoint `v1`, " +
			"comprueba un inventario actualizado y elimina `v1beta1` de `status.storedVersions`. Vuelve a ejecutarlo para reanudar una reescritura interrumpida. " +
			"Si el comando indica `[v1]` sin una prueba válida de reescritura, sigue sus instrucciones para restaurar `v1beta1` en `status.storedVersions` de la CRD y vuelve a ejecutarlo.\n\n" +
			"Para actualizar a v2, se exige una prueba de que solo se usa el almacenamiento `v1`. Si el CRD se creó con almacenamiento `v1`, " +
			"el punto de control que registra `dcctl install` ya aporta esa prueba.",
		chinese: "启动或继续整个集群的 Instance 存储重写。\n\n" +
			"当 `dcctl install` 将现有 CRD 的存储版本切换为 `v1` 后，运行 `dcctl instances rewrite-storage --kube-context <context>`。" +
			"该命令使用经过验证的控制平面快照回执，持有集群锁，通过 `v1` 端点重写 Instance，重新列出并核查对象，" +
			"然后从 `status.storedVersions` 中移除 `v1beta1`。如果重写中断，请重新运行该命令。" +
			"如果命令报告 `[v1]` 但缺少有效的重写证明，请按提示将 `v1beta1` 恢复到 CRD 的 `status.storedVersions`，然后重试。\n\n" +
			"升级到 v2 需要证明仅使用 `v1` 存储。如果 CRD 从创建起就使用 `v1` 存储，`dcctl install` 写入的检查点即可提供该证明。",
	},
	{
		english: "Kubeconfig context of the cluster to rewrite (required)",
		spanish: "Contexto de kubeconfig del clúster que se reescribirá (obligatorio)",
		chinese: "要重写的集群的 kubeconfig 上下文（必填）",
	},
	{
		english: "Export daily tenant event usage as CSV or JSON",
		spanish: "Exportar el uso diario de eventos por tenant en CSV o JSON",
		chinese: "以 CSV 或 JSON 格式导出租户的每日事件用量",
	},
	{
		english: "append registered devices and commands accepted",
		spanish: "añade los dispositivos registrados y los comandos aceptados",
		chinese: "追加已注册设备数和已接受命令数",
	},
	{
		english: "add ai, connectors, or both (Preview, comma-separated or repeated)",
		spanish: "añade ai, connectors o ambos (versión preliminar, separados por comas o repitiendo la opción)",
		chinese: "添加 ai、connectors 或两者（预览版，可用逗号分隔或重复指定）",
	},
	{
		english: `Export one row per tenant per UTC calendar day. Both dates are inclusive, with a maximum
range of 366 days. --from must be on or after 1970-01-01. The default roster includes every registered tenant, including disabled
tenants. Use --tenant to select one exact token. The tier is the tenant's current assignment
when the roster is read. A row with complete=true has all 24 hourly event rollups finalized. An
event stored after its hour was finalized is not counted, so complete=true is not a guarantee
that every stored event is included.

Use --include-admissions ai,connectors (Preview) to add daily counts and quality for both services.
Select ai for admitted inference calls or connectors for attempted connector dispatches.
Counts use the UTC receipt date and are always LOWER_BOUND, even at zero or when events
are complete. Each selected service must support usage:read and return every requested day.

Use --include-dimensions after upgrading all serving pods to append registeredDevices and
commandsAccepted after any admission columns. A blank CSV field or JSON null means the
source has no sealed figure for that day. The two dimensions have independent coverage,
and complete=true does not describe them.

An operator identity needs tenant:read on user-management and usage:read on event-management.
Each export is published only after all selected tenants and days have been verified.
If purge has started for any selected tenant before or during collection, the export fails.
An error exits with status 1 and preserves an existing output file.
Verification errors leave stdout empty. A write error can leave partial output on stdout.
Export billing history before tenant purge. Purge erases usage and removes the tenant from
the registry.`,
		spanish: "Exporta una fila por tenant y por día natural en UTC. El intervalo incluye ambas fechas y admite hasta 366 días. " +
			"`--from` debe ser igual o posterior a `1970-01-01`. La lista predeterminada incluye todos los tenants registrados, incluso los deshabilitados. " +
			"Usa `--tenant` para seleccionar un token exacto. El nivel es el que tiene asignado el tenant al leer la lista. " +
			"Una fila con `complete=true` tiene cerrados los 24 agregados horarios de eventos. Los eventos almacenados después de que se cierre su agregado horario quedan fuera del recuento. " +
			"Por eso, el resultado puede omitir esos eventos incluso si `complete=true`.\n\n" +
			"Usa `--include-admissions ai,connectors` (versión preliminar) para añadir los recuentos diarios y su calidad. Selecciona `ai` para las llamadas de inferencia admitidas o `connectors` para los intentos de envío de los conectores. Los recuentos se agrupan por fecha de registro en UTC y siempre indican un límite inferior (`LOWER_BOUND`), incluso si son cero o los eventos están completos. Cada servicio seleccionado requiere `usage:read` y debe devolver todos los días solicitados.\n\n" +
			"Usa `--include-dimensions` cuando todos los pods en servicio estén actualizados para añadir `registeredDevices` y `commandsAccepted` después de las columnas de admisiones, si las hay. " +
			"Un campo CSV vacío o un `null` en JSON indica que el origen no tiene una cifra sellada para ese día. " +
			"Cada dimensión tiene su propia cobertura, y `complete=true` no se refiere a ellas.\n\n" +
			"La identidad del operador necesita `tenant:read` en `user-management` y `usage:read` en `event-management`. " +
			"La exportación se publica tras verificar todos los tenants y días seleccionados. Si la purga de algún tenant seleccionado comienza antes o durante la recopilación, la exportación falla. " +
			"En caso de error, el comando termina con estado 1 y conserva cualquier archivo de salida existente. " +
			"Si falla la verificación, stdout queda vacío. Si falla la escritura en stdout, puedes recibir una exportación parcial. " +
			"Exporta el historial de facturación antes de purgar un tenant. La purga borra los datos de uso y elimina al tenant del registro.",
		chinese: "每个租户在每个 UTC 日历日导出一行。日期范围包含起止两天，最长为 366 天。`--from` 必须是 `1970-01-01` 或之后的日期。" +
			"默认名单包含所有已注册的租户，包括已停用的租户。使用 `--tenant` 精确选择一个租户令牌。租户级别以读取名单时的分配为准。" +
			"一行标记为 `complete=true`，表示 24 个小时事件汇总均已定稿。在所属小时汇总定稿后才存储的事件不会计入。" +
			"因此，即使 `complete=true`，结果仍可能遗漏这些事件。\n\n" +
			"使用 `--include-admissions ai,connectors`（预览版）可添加每日计数及其质量。选择 `ai` 统计已准入的推理调用，或选择 `connectors` 统计连接器尝试发送的次数。计数按回执写入时的 UTC 日期汇总，即使计数为零或事件汇总已完成，也始终表示下限（`LOWER_BOUND`）。每个所选服务都必须支持 `usage:read`，并返回所请求的每一天的数据。\n\n" +
			"所有提供服务的 Pod 均完成升级后，可使用 `--include-dimensions` 在准入计数列（如有）之后追加 `registeredDevices` 和 `commandsAccepted`。" +
			"CSV 字段为空或 JSON 值为 `null`，表示数据源没有该日已封存的数值。" +
			"两个维度的覆盖范围相互独立，`complete=true` 不涉及这两个维度。\n\n" +
			"运维身份需要 `user-management` 的 `tenant:read` 和 `event-management` 的 `usage:read` 权限。" +
			"验证所有选定的租户和日期后才会发布导出结果。如果任何选定租户在收集前或收集期间开始清除，导出将失败。" +
			"发生错误时，命令以状态码 1 退出，并保留已有的输出文件。验证失败时，stdout 无输出。写入 stdout 失败时，你可能只会收到部分导出数据。请在清除租户前导出计费历史。" +
			"清除会删除用量数据，并从注册表中移除该租户。",
	},
	{
		english: "Approve this dcctl's release for Upgrade and AreaChange (Preview)",
		spanish: "Aprueba la versión de este dcctl para Upgrade y AreaChange (vista previa)",
		chinese: "批准在 Upgrade 和 AreaChange 中使用此 dcctl 对应的发行版本（预览）",
	},
	{
		english: executorPreviewHelp,
		spanish: "Preview. El ejecutor acepta solicitudes solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y solo para las instancias y versiones que aprobaste.",
		chinese: "Preview。仅当运行器已连接（`dcctl executor run`）时，执行器才接受请求，且仅限您已批准的实例和发行版本。",
	},
	{
		english: "Execute the requests the executor accepts, on this machine (Preview)",
		spanish: "Ejecutar en esta máquina las solicitudes que acepta el ejecutor (Preview)",
		chinese: "在本机执行执行器接受的请求（Preview）",
	},
	{
		english: "Let the enrolled provider request changes to one instance (Preview)",
		spanish: "Permitir que el proveedor inscrito solicite cambios en una instancia (Preview)",
		chinese: "允许已登记的提供商请求更改一个实例（Preview）",
	},
	{
		english: "Withdraw the approval given with executor manage (Preview)",
		spanish: "Retirar la aprobación concedida con `executor manage` (Preview)",
		chinese: "撤回通过 `executor manage` 授予的批准（Preview）",
	},
	{
		english: "Approves the release this dcctl was built from, naming its chart and every image by the digest the release published. " +
			"The executor requires an approved release for Upgrade and AreaChange. In this Preview it cannot run Bootstrap, even with approval. To approve another release, run that release's dcctl. " +
			"An approval cannot be edited or removed; unenroll and enroll again to start over.",
		spanish: "Aprueba la versión con la que se compiló este `dcctl` e identifica su chart y cada imagen mediante el resumen criptográfico publicado con la versión. " +
			"El ejecutor exige una versión aprobada para `Upgrade` y `AreaChange`. En esta vista previa, no puede ejecutar `Bootstrap` aunque apruebes la versión. Para aprobar otra versión, ejecuta el `dcctl` de esa versión. " +
			"Las aprobaciones son permanentes dentro de la inscripción. Para empezar de nuevo, da de baja el ejecutor y vuelve a inscribirlo.",
		chinese: "批准用于构建此 `dcctl` 的发行版本，并使用该版本发布的摘要标识 chart 和每个镜像。" +
			"执行 `Upgrade` 和 `AreaChange` 需要你先批准发行版本。在此预览版中，即使你批准了发行版本，执行器也无法运行 `Bootstrap`。要批准其他发行版本，请运行该版本的 `dcctl`。" +
			"批准在本次登记期间不可编辑或删除。如需重新开始，请取消登记后再次登记。",
	},
	{
		english: `The manifest: line of a released build shows the release artifact-list digest and the
image count. An unstamped build reports none (not a release build).`,
		spanish: "En una compilación publicada, la línea `manifest:` muestra el resumen criptográfico de la lista de artefactos de la versión " +
			"y el número de imágenes. Una compilación sin los metadatos de publicación muestra `none (not a release build)`.",
		chinese: "正式发行的构建在 `manifest:` 行中显示发行制品列表的摘要和镜像数量。" +
			"未写入发行元数据的构建会显示 `none (not a release build)`。",
	},
	{"Preview. Check prerequisites and render each phase without changing anything", "Vista previa. Comprueba los requisitos previos y genera cada fase sin cambiar nada", "预览。检查前置条件并渲染每个阶段，不做任何更改"},
	{"Preview. Correct console trust for this request only while both databases are empty and pending", "Vista previa. Corrige la confianza de la consola para esta solicitud, solo mientras ambas bases de datos están vacías y pendientes", "预览。仅当两个数据库均为空且处于待处理状态时，为本次请求更正控制台信任配置"},
	{"Preview. Customer CA bundle for the issuer (PEM)", "Vista previa. Paquete de CA del cliente para el emisor (PEM)", "预览。客户提供的签发方 CA 证书包（PEM）"},
	{"Preview. Escrow passphrase file", "Vista previa. Archivo con la frase de contraseña de custodia", "预览。密钥托管口令文件"},
	{"Preview. Exact built-in incarnation from resolve", "Vista previa. Encarnación integrada exacta obtenida con resolve", "预览。resolve 返回的内置账号身份实例标识（需完全一致）"},
	{"Preview. Exact configured issuer", "Vista previa. Emisor configurado exacto", "预览。已配置的签发方（需完全一致）"},
	{"Preview. Exact principal or external subject", "Vista previa. Identidad principal o sujeto externo exacto", "预览。主体或外部 subject（需完全一致）"},
	{"Preview. Exact provider email", "Vista previa. Correo exacto del proveedor", "预览。提供商账号的电子邮件地址（需完全一致）"},
	{"Preview. File containing the session ID", "Vista previa. Archivo que contiene el ID de sesión", "预览。包含会话 ID 的文件"},
	{"Preview. File with the one-time enrollment password", "Vista previa. Archivo con la contraseña de registro de un solo uso", "预览。包含一次性注册密码的文件"},
	{"Preview. Fleet root-key escrow file", "Vista previa. Archivo de custodia de la clave raíz de Fleet", "预览。Fleet 根密钥托管文件"},
	{"Preview. New private file for recovery codes (0600)", "Vista previa. Archivo privado nuevo para los códigos de recuperación (0600)", "预览。用于保存恢复码的新私有文件（0600）"},
	{"Preview. New private file for the TOTP key (0600)", "Vista previa. Archivo privado nuevo para la clave TOTP (0600)", "预览。用于保存 TOTP 密钥的新私有文件（0600）"},
	{"Preview. Path to the built-in issuer CA bundle", "Vista previa. Ruta al paquete de CA del emisor integrado", "预览。内置签发方 CA 证书包的路径"},
	{"Preview. Path to the external OIDC endpoint and callback pins", "Vista previa. Ruta a los valores fijados (pins) del punto de conexión OIDC externo y de la URL de retorno", "预览。外部 OIDC 端点和回调地址固定值的路径"},
	{"Preview. Path to the external issuer CA bundle", "Vista previa. Ruta al paquete de CA del emisor externo", "预览。外部签发方 CA 证书包的路径"},
	{"Preview. Path to the independent console CA bundle", "Vista previa. Ruta al paquete de CA independiente de la consola", "预览。独立的控制台 CA 证书包的路径"},
	{"Preview. Path to the public provider JSON plan", "Vista previa. Ruta al plan JSON público del proveedor", "预览。公开的提供商 JSON 计划的路径"},
	{"Preview. Private temporary password file (0400 or 0600)", "Vista previa. Archivo privado con la contraseña temporal (0400 o 0600)", "预览。私有的临时密码文件（0400 或 0600）"},
	{"Preview. Unique operation ID, reused only for a retry", "Vista previa. ID único de la operación; solo se reutiliza para reintentar", "预览。唯一的操作 ID，仅在重试时复用"},
	{"Preview. inventory:read, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request or operations:approve", "Vista previa. inventory:read, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request u operations:approve", "预览。inventory:read、usage:read、adoption:plan、adoption:accept、management:authorize、operations:request 或 operations:approve"},
}

func translateReferenceBody(locale, body string) (string, error) {
	if locale == "" {
		return body, nil
	}
	for _, prose := range referenceTranslations {
		source := escapeMDX(prose.english)
		if !strings.Contains(body, source) {
			return "", fmt.Errorf("dcctl reference translation for %s has no matching English help: %q", locale, prose.english)
		}
		translated := prose.spanish
		if locale == "zh-CN" {
			translated = prose.chinese
		}
		body = strings.ReplaceAll(body, source, escapeMDX(translated))
	}
	return body, nil
}

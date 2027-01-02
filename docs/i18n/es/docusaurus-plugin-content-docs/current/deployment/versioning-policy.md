---
sidebar_position: 4.5
title: Política de versionado y actualización
---

# Política de versionado y actualización {#versioning-and-upgrade-policy}

A partir de la **v1.0.0**, las versiones de DeviceChain siguen el [versionado semántico](https://semver.org). Esta página
explica qué promete cada parte del número, qué interfaces cubre la promesa, cómo se pasa de una versión a la siguiente,
cuánto tiempo está obsoleta una funcionalidad antes de eliminarse y cómo se anuncia un cambio disruptivo.

Antes de la v1.0.0 nada de esto se aplica. Consulta [Estabilidad previa a 1.0](./releases-and-upgrades.md#pre-10-stability)
para saber qué puede cambiar una versión previa a 1.0.

## Qué significa un número de versión {#version-numbers}

Una versión es una única etiqueta, `vMAYOR.MENOR.PARCHE`. Las imágenes de los servicios, el chart de Helm, el operador y
`dcctl` se publican con ese mismo número, de modo que un despliegue es un único número coherente. Consulta
[Modelo de versionado](./releases-and-upgrades.md#modelo-de-versionado).

| Parte | Qué puede contener | Qué no contendrá |
| --- | --- | --- |
| **Parche** (`1.4.1`) | Correcciones de errores, correcciones de seguridad y mejoras de rendimiento. | Un cambio en una interfaz cubierta, ni una eliminación. |
| **Menor** (`1.5.0`) | Funcionalidades nuevas, campos y operaciones nuevos, ajustes opcionales nuevos, migraciones de base de datos nuevas y obsolescencias. | La eliminación de algo cubierto más abajo, ni un cambio en lo que significa una llamada existente. |
| **Mayor** (`2.0.0`) | Eliminaciones y cambios de significado, incluidas las cosas que una versión menor declaró obsoletas. | Entre versiones mayores no se promete nada más allá de lo que indiquen sus notas de versión y su sección de actualización. |

## Qué cubre la promesa {#compatibility-surfaces}

La promesa no tiene la misma fuerza para todas las partes de la plataforma. Algunas interfaces son aquello contra lo que
se escriben tus dispositivos, tu código y tus scripts, y solo cambian en una versión mayor. Otras son superficies de
ajuste y de operación, y pueden cambiar en una versión menor siempre que las notas de versión lo indiquen.

### Cubiertas: solo cambian de forma incompatible en una versión mayor {#covered-interfaces}

| Interfaz | Qué se cubre |
| --- | --- |
| **Protocolo de dispositivo** | Las cargas útiles MQTT y HTTP que un dispositivo envía y recibe, la disposición de temas y asuntos, y los tipos de credencial. Un dispositivo que funciona con `1.x` sigue funcionando con cualquier `1.y` posterior. |
| **API GraphQL** | Cada campo, argumento, tipo y operación de los esquemas publicados. Una versión menor añade al esquema; no elimina ni renombra nada, no cambia un tipo, no vuelve obligatorio un argumento opcional ni cambia lo que devuelve un campo existente. |
| **Paquetes npm** | Las exportaciones públicas de `@devicechain/client`, `@devicechain/dashboards`, `@devicechain/widgets`, `@devicechain/widget-sdk` y `@devicechain/brand`. El SDK de widgets tiene además su propio `sdkApiVersion`, que decide si un widget guardado se sigue mostrando; consulta [Versiones de widgets y compatibilidad](../guides/widget-versions-and-compatibility.md). |
| **SDK de C#** | La API pública del paquete NuGet `DeviceChain.Sdk`, sobre el que se construye el paquete de Unity. |
| **`dcctl`** | Sus comandos, subcomandos e indicadores. Una versión menor no elimina un indicador ni le cambia el significado. |
| **API Instance (desde v2.0)** | `core.devicechain.io/v1 Instance`: campos de spec y status, tipos y motivos de condiciones, y las anotaciones y el finalizador documentados. |

Dos reglas se aplican a lo que una versión menor puede añadir, así que escribe tus clientes para tolerarlo:

- **Campos y tipos nuevos** aparecen en las respuestas de GraphQL. Ignore los que no conozca.
- **Valores nuevos** pueden aparecer en una enumeración. Trata un valor desconocido como "algo que aún no gestiono",
  no como un error.

Las siguientes interfaces están **cubiertas desde v2.0**:

- **Verificación dentro de la sesión.** `stepUp(refreshToken, code)` y su resultado `AuthToken`. La persona debe usar su propia sesión con contraseña y un autenticador registrado.
- **Procedencia registrada de los comandos.** `Command.originClass`, `CommandBatch.originClass` y el significado de las clasificaciones de `OriginClass`. Los registros antiguos pueden devolver un valor nulo. `EMERGENCY` y `SAFETY` están reservados. La aplicación efectiva de la admisión de control sigue en vista previa.
- **Copias de streams y objetos.** `dcctl backup`, `dcctl backup inspect --verify` y `dcctl restore --plan`, sus opciones y el significado de sus resultados, y el formato legible del manifiesto de copia. La verificación comprueba los bytes enumerados. La planificación comprueba la identidad y el inventario sin hacer cambios. Estas operaciones no establecen un punto de recuperación coordinado.
- **Skills de MCP.** Los nombres de las skills, las URI de recursos `skill://` y los nombres de los prompts. El texto de una skill puede cambiar en cualquier versión.
- **Habilitación y descubrimiento del área de automatización.** La entrada opcional (`--enable-area automation` y `dcctl enable-area` para `automation`), y `automationInfo` con sus tipos específicos, incluidos los límites, `compilerBuild` y el significado de `activationServed`. Este campo informa de la disponibilidad en la versión en ejecución. La revisión para la promoción y la activación de intenciones siguen en vista previa.
- **Renovación X.509 en el mismo dispositivo.** `setProvisioningProfileRenewal`, `X509RenewalPolicyInput`, los campos `x509RenewalEnabled`, `x509RenewalGraceSeconds` y `x509RetireOnFirstUse`, y el comportamiento de renovación MQTT documentado. La renovación se habilita de forma opcional y requiere un ancla con OCSP desactivado. El periodo de gracia se aplica únicamente a la renovación.
- **Alemán en la consola.** La compatibilidad con el idioma alemán y la selección persistente `de`. El texto traducido puede cambiar en cualquier versión.
- **Capacidades de perfil.** `deviceCapabilityDiscovery`, `setDeviceProfileCapabilityBindings`, sus campos de enlace y tipos específicos, los roles `SETPOINT` y `MEASURE` y el identificador del paquete `DEVICECHAIN_LIGHTING`. Para escribir enlaces sigue siendo necesario habilitar la edición de capacidades.
- **Lecturas de intenciones en MCP.** `list_intents`, `get_intent`, `get_intent_versions` y `get_intent_shadow_report`, con sus argumentos, campos de resultado, paginación, filtro de ciclo de vida, envoltorio `untrusted` e intervalos de los informes. Se suman a las herramientas cubiertas `list_intent_events`, `get_intent_configuration_counts` y `list_intent_plans`. Siguen siendo necesarios el área de automatización, el alcance de OAuth y los permisos del inquilino correspondientes.

### No cubiertas: se describen en las notas de versión {#best-effort-interfaces}

Estas pueden cambiar en una versión menor. Cuando lo hacen, las notas de versión y la sección de esa versión en
[Versiones y actualizaciones](./releases-and-upgrades.md) lo indican y explican qué debe hacer:

- Los valores del chart de Helm y el documento de configuración de la instancia
- Los nombres de métricas y de alertas
- El catálogo de herramientas MCP (nombres, entradas y estructura de resultados), con las excepciones cubiertas que se indican arriba

### Vista previa: puede cambiar en una versión menor, durante un tiempo limitado {#preview-interfaces}

Una superficie nueva puede pasar su primera versión menor en un nivel de **vista previa** antes de quedar
cubierta por la promesa anterior. Una superficie en vista previa lo dice donde se lee sobre ella: en su
página de referencia o de guía y, para cada operación, campo, argumento, tipo y valor de enumeración
de GraphQL de esa superficie, en su descripción. Mientras una superficie
está en vista previa puede cambiar de forma incompatible en una versión menor; cuando lo hace, la sección
de esa versión en [Versiones y actualizaciones](./releases-and-upgrades.md) dice qué cambió y qué hacer.
Una superficie permanece en vista previa hasta cumplir su propia condición de promoción y entonces queda cubierta.
La condición **predeterminada** es dos versiones menores después de entrar en vista previa; una superficie
puede indicar otra condición abajo. Cada superficie enumerada indica qué condición se aplica. Un cambio incompatible en una superficie en vista previa
no queda exento de las comprobaciones de compatibilidad del proyecto: se declara allí como una ruptura
intencionada, igual que cualquier otra, de modo que ningún cambio en vista previa se publica sin que se
note. Un formato de archivo en vista previa lleva una versión, como `v1alpha1`, y una herramienta que no
conoce la versión rechaza el archivo en lugar de adivinar.

#### Compatibilidad de la API Instance {#instance-api-compatibility}

**La versión `v1` de Instance está cubierta desde v2.0.** Es la versión de almacenamiento.
La promesa existente sobre status continúa: todos sus campos son opcionales, los cambios solo añaden
elementos y los lectores tratan los tipos y motivos de condiciones desconocidos como Unknown.
La versión `v1beta1` de Instance está obsoleta desde v2.0 y sigue disponible durante toda la serie v2.x. Usa `core.devicechain.io/v1` en los manifiestos de Instance.
`spec.grafanaSSO`, `spec.compact` y el tipo `InstanceConfiguration` no se eliminan en v2.0.
Siguen disponibles mientras están obsoletos; su eliminación es un proyecto de v3 y debe respetar las
dos versiones menores de obsolescencia descritas en [Obsolescencia](#deprecation).
Desde v1.16, `dcctl install` almacena las nuevas escrituras de Instance como `v1`; las Instances existentes pasan al almacenamiento `v1` la próxima vez que se escriben, y ambas versiones siguen ofreciéndose.

#### Promoción de la API del ejecutor {#executor-api-promotion}

**`ExecutorEnrollment` e `InstanceOperation` siguen en `core.devicechain.io/v1beta1` y están cubiertos desde v2.1.**
Son una excepción explícita al límite de dos versiones menores en vista previa: quedan cubiertos
cuando se habilite la ejecución de acciones en una versión publicada, una vez que la
comprobaciones que rechazan las acciones inseguras sobre instancias se hayan publicado y existan privilegios explícitos del proveedor.
Sus interfaces ofrecidas quedan cubiertas desde esa versión; cualquier promoción posterior de la
versión de la API debe conservar los objetos persistidos existentes. La promoción de Instance v1
por sí sola no promueve los tipos del ejecutor. Las actualizaciones y los cambios de áreas
se pueden ejecutar desde v2.1 (consulta [Ejecutar las solicitudes aprobadas](./kubernetes-operator.md#executor-runner)).
Los comandos y la consola del proveedor que los usan están en vista previa desde v2.1.

Las pruebas de reglas y el producto como código están **cubiertos desde v1.10** y dejan de estar en vista previa desde esa versión.
Las pruebas de reglas incluyen la operación `evaluateRules`
de la API de event-processing, los formatos de archivo de escenario y de prueba, y el comando `dcctl test`
que los lee (consulta [Probar tus reglas](../guides/testing-your-rules.md)).
El producto como código incluye `dcctl product export`, `plan` y `apply`, y su formato de paquete
(consulta [Producto como código](../guides/product-as-code.md)); ambas superficies entraron en vista previa en v1.3.

Otras superficies en vista previa incluyen las acciones de agentes: los alcances OAuth `act:*` y sus permisos de propuesta derivados;
las operaciones de la política de agentes (`agentPolicy`, `agentPolicyVersions`, `saveAgentPolicyDraft`,
`publishAgentPolicy`, `rollbackAgentPolicy`, `setAgentActuation`) y su documento (formato `v1alpha1`);
las consultas `agentActuationDecision` y `agentExecutionDecision`; los controles del operador por
inquilino (`tenantAgentActuation`, `setTenantAgentActuationSuspended`); la creación de cuentas de
servicio de agentes (`ServiceAccountCreateRequest.agent`) y los permisos de sus tokens descritos en
`ServiceAccount.roles`; y las operaciones de propuestas de agentes (`proposeAlarmAction`,
`approveAgentProposal`, `rejectAgentProposal`, `agentProposals`, `agentProposal`) y `proposeCommand`,
`approveAgentProposal`, `rejectAgentProposal`, `agentProposals` y `agentProposal` de command-delivery
(consulta [Acciones de agentes](../concepts/mcp.md#agent-actions)); promoción: **en una versión menor posterior, después de que las aprobaciones pasen a un modelo común de aprobación**.
Cuando están habilitadas, MCP ofrece las herramientas de propuesta en vista previa `propose_alarm_action`
`propose_command` (que llama a `proposeCommand`), `propose_bulk_change` (que llama a `proposeBulkChange`) y `propose_intent` (que llama a `proposeIntent`), además de `get_proposal` y `list_my_proposals` para leer propuestas.
Se promoverán **en una versión menor posterior, después de que las aprobaciones pasen a un modelo común de aprobación**.
Las personas aprueban en la consola; MCP no ofrece herramientas de aprobación, rechazo ni ejecución.
Las herramientas MCP de lectura ordinarias siguen en el catálogo no cubierto anterior.

En **v2.1** las [vistas](../concepts/mcp.md#views) de MCP se incorporan al nivel de vista previa: el recurso
`ui://devicechain/telemetry-chart`, su enlace desde `aggregate_measurements` y los campos de resultado
`window`, `units` y `unitsUnavailable` de esa herramienta; y la herramienta `get_device_status` con su
recurso `ui://devicechain/device-status`; y `ui://devicechain/proposal-review` con los campos de resultado
`submit` y `reviewUrl` de las herramientas de propuesta, y su argumento `expectedDigest` con los campos de entrada GraphQL
del mismo nombre en `AgentAlarmProposalInput`, `AgentCommandProposalInput`, `AgentBulkChangeProposalInput` y `AgentIntentProposalInput`. Promoción: la regla predeterminada de dos versiones menores.

En **v2.1** los favoritos se incorporan al nivel de vista previa: la consulta `myFavourites` y la mutación `setFavourite` de
user-management, con `Favourite`, `FavouriteTarget` y `FavouriteKind`; `ids` en `DashboardSearchCriteria` e `id` en
`PublishedDashboard`, de dashboard-management; y la lista [Favoritos](../user-guide/console-at-a-glance.md#favourites) de la consola. Promoción: la regla predeterminada de dos versiones menores.

La revisión de automatizaciones: `automationReviewPolicy`, `automationReviewBreakGlass`,
`automationReview`, `automationReviews`, `setAutomationReviewPolicy`,
`approveAutomationReviewPolicyChange`, `cancelAutomationReviewPolicyChange`, `runAutomationReview`,
`approveAutomationReview` y `rejectAutomationReview` de device-management, y `compareRuleVersions`
de event-processing (solo para la identidad de servicio; consulta [Revisión de cambios de automatización](../concepts/automation-change-review.md));
promoción: **en una versión menor posterior, después de que las aprobaciones pasen a un modelo común de aprobación**.

**Reconocimiento delegado de alarmas (vista previa).** Las consultas `delegatedAlarmAckProposalAuthority` y
`delegatedAlarmAckReviewAuthority` de user-management devuelven null a menos que estén habilitadas.
En device-management, quien propone usa `previewDelegatedAlarmAck` y `submitDelegatedAlarmAck`, y
consulta sus comprobantes con `delegatedAlarmAckReceipt` o `delegatedAlarmAckReceipts`. Quien revisa
usa `delegatedAlarmAckForReview`, `approveDelegatedAlarmAck` y `rejectDelegatedAlarmAck`.
Todo el flujo se promoverá **en una versión menor posterior, después de que las aprobaciones pasen a un modelo común de aprobación**.

**Responsables de alarmas (vista previa).** Las consultas de user-management `alarmOwnerSession`, `alarmOwnerCandidates`, `alarmOwnerMembers` y `alarmOwnerTarget` están desactivadas de forma predeterminada. Su contrato puede cambiar en una versión menor. La misma vista previa incluye el campo `assignment`, el filtro `owner`, `alarmAssignmentHistory` y `setAlarmOwner` en device-management.

**Planos de edificios (vista previa).** En device-management: las consultas `buildings`, `buildingsByToken`, `publishedBuilding`,
`buildingView`, `buildingReportedPositions`, `buildingVersions`, `buildingVersion` y `buildingDraft`; las mutaciones `createBuilding`, `saveBuildingDraft`, `refreshBuildingFrame`,
`publishBuilding`, `rollbackBuilding`, `deleteBuilding`, `placeDevice` y `unplaceDevice`; el documento del plano que transportan
(`schemaVersion` de 1 a 3); las direcciones que guardan y leen las imágenes de planta; y las páginas
[Edificios](../user-guide/buildings.md) de la consola. Promoción: la regla predeterminada de dos versiones menores.

La vista previa de geocercas de sala incluye `roomFences` en `publishedBuilding`, `roomOwner` en `GeoFence`, `roomRules` en `buildingDraft`, `bindRoomFence`, `retireRoomFence`, `previewBuildingPublication` y el argumento opcional `roomConfirmations` de `publishBuilding`.

El widget de edificio para paneles también está en vista previa: el ID de widget `building` con sus opciones; en
`@devicechain/dashboards`, los tipos `BuildingRead`, `BuildingRoomView` y `BuildingView`, y el método `readBuilding` de
`WidgetDataSource` y `DashboardHub`; y el control de ajustes `building-token`. Promoción: la regla predeterminada de dos
versiones menores.

Dos puntos de entrada de npm están en vista previa: `@devicechain/widgets/scada`, que convierte una lectura en el estado de un
símbolo de proceso, y `@devicechain/widget-sdk/thresholds`, que encuentra la banda de severidad de un valor sin React.
Promoción: la regla predeterminada de dos versiones menores. Los demás
[puntos de entrada](../reference/npm-packages.md) de ambos paquetes siguen cubiertos.

Las superficies GraphQL en vista previa incluyen sus tipos de entrada y resultado exclusivos, campos,
argumentos y valores de enumeración, con la misma condición de promoción que sus operaciones.
El campo `ServiceAccount.agent` no está en vista previa: está cubierto desde la versión que lo añade.
Los roles de las cuentas de servicio ordinarias siguen cubiertos.

La preparación de cambios masivos entró en vista previa en **v1.9**, cuando comenzó su plazo.
En **v1.10**, la superficie de dispositivos se llama cambios masivos: la consulta
`bulkChangeReadiness`, los tipos `BulkChangeReadiness` y `BulkChangeEnforcement`, incluidos
sus campos y valores de enumeración, y `dcctl bulk-change readiness`. Los nombres obsoletos
`fleetOperationReadiness`, `FleetOperationReadiness`, `FleetOperationEnforcement` y
`dcctl fleet-op readiness` siguen funcionando por compatibilidad, incluidos los clientes v1.9.
El cambio de nombre no reinicia el plazo de vista previa.
La cobertura se aplica desde **v1.11** según la regla predeterminada de dos versiones menores. Requieren `fleet:operate`; se rechazan
los miembros con ámbito limitado.

En **v1.10** las operaciones originales de cambios masivos entraron en vista previa: las consultas `bulkChange`,
`bulkChanges`, `bulkChangeLines`, `planBulkChange`, `previewBulkChangeResume` y
`previewBulkChangeReversal`, las mutaciones `createBulkChange`, `startBulkChange`,
`pauseBulkChange`, `resumeBulkChange`, `abortBulkChange`, `reverseBulkChange` y
`resolveAmbiguousBulkChangeLines`, con sus tipos, entradas, valores de enumeración y códigos de
error dedicados, y los comandos originales de `dcctl bulk-change`, salvo `readiness`, `state` y `evidence`.
La cobertura se aplica desde **v1.12** según la regla predeterminada de dos versiones menores.
Planificar, crear, iniciar, reanudar,
revertir y resolver requieren `device:write` y `fleet:operate`; pausar y abortar requieren
`device:write`; las lecturas requieren `device:read`. Se rechazan las identidades de agente y de
servicio y los miembros con ámbito limitado. Algunos tipos de [cambios masivos](../guides/bulk-changes.md) requieren permisos adicionales y algunas acciones requieren una verificación reciente del segundo factor.

En **v1.11** las consultas de observación de intenciones de device-management entran en el nivel de
vista previa: `configurationKeyStateDigest`, `configurationKeyState`, `groupTargetsIntersect`, `previewIntentBulkChange`, `bulkChangeGranteeStanding` y `intentBulkChangeReadiness`, con sus tipos de entrada y de resultado dedicados y sus códigos de rechazo. Son
para uso interno del servicio de automatización de la plataforma: cada una responde solo a un token
de servicio cuyo sujeto es ese servicio, y se rechazan las personas, los miembros con ámbito limitado
y los agentes. La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores.

En **v1.11** la consulta `previewIntent` del área de automatización entra en el nivel de vista
previa, con sus tipos `IntentPreview` e `IntentPreviewDeclaration` y sus códigos de elegibilidad.
Requiere `intent:write` y `device:read` a la vez; se rechazan las identidades de agente y de
servicio y los miembros con ámbito limitado. La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores.

En **v1.12** el campo `Intent.status` del área de automatización y sus consultas `intentPlans` e `intentShadowReport` entran en el nivel de vista previa, con sus tipos propios (`IntentStatus`, `IntentPlan`, `IntentState`, `IntentHealth`, `IntentPlanSearchCriteria`, `IntentPlanSearchResults`, `IntentShadowReport`, `IntentShadowStatusTime`, `IntentShadowCodeCount`), los códigos de estado que ofrecen y los códigos de rechazo `INVALID_WINDOW` y `WINDOW_TOO_LARGE`. Requieren `intent:read`; se rechaza a los tokens de servicio y a los miembros con alcance. La cobertura se aplica desde **v1.14** según la regla predeterminada de dos versiones menores.

En **v1.13** entran tres superficies de intenciones más en el nivel de vista previa. El feed de eventos de intención: la consulta `intentEvents` del área de automatización con sus tipos y cursores propios, la herramienta MCP `list_intent_events` y `dcctl intent status TOKEN --watch` con su indicador `--after`; requiere `intent:read`, y se rechaza a los miembros con alcance limitado y a los tokens de servicio. Los recuentos de configuración de intenciones: la consulta `intentConfigurationCounts` con sus tipos propios, `dcctl intent counts` con sus indicadores y su salida, y la herramienta MCP `get_intent_configuration_counts`; requieren `intent:read` y `device:read` en todo el tenant. La herramienta MCP `list_intent_plans`. La cobertura se aplica desde **v1.15** según la regla predeterminada de dos versiones menores.

En **v1.13** entra en el nivel de vista previa el lado de lectura del cerco de despliegue: `dcctl rollout-fence status` con sus indicadores (`--instance`, `--kube-context`, `--output`), su salida JSON con códigos de motivo estables y sus códigos de salida (0, 1 y 2). El cerco está inactivo: ninguna función lee todavía un piso de protocolo, y el comando que sube un piso está oculto y no está cubierto. La cobertura se aplica desde **v1.15** según la regla predeterminada de dos versiones menores.

En **v1.11** `dcctl doctor` entra en el nivel de vista previa: el comando, sus opciones (`--instance`,
`--kube-context`, `--json`, `--expect-fail`, `--timeout`), los identificadores de comprobación que
imprime (`db-secret`, `migration`, `privileges`, `serving-pods`, `config-wiring`, `config-document`,
`runtime-load`, `broker-anonymous`), sus estados y sus códigos de salida (0, 1 y 2). No añade ninguna
interfaz servida de la plataforma: lee el clúster. La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores.

En **v1.11** las instantáneas de destino de flota entraron en vista previa: las consultas
`fleetTargetSnapshot` y `fleetTargetSnapshotMembers` y la mutación `createFleetTargetSnapshot`, con
sus tipos, su entrada y sus códigos de error dedicados (consulta
[Instantáneas de destino de flota](../reference/graphql-api.md#fleet-target-snapshots)).
La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores.
Las tres requieren `device:read`;
un miembro con ámbito limitado queda restringido a un grupo que su acceso nombra, y las identidades
de agente y de servicio no pueden crear una instantánea.

En **v1.12** los resúmenes de estado de flota entraron en vista previa: la consulta
`fleetStateSummary` con sus tipos, su entrada y su enumeración dedicados, y el comando
`dcctl bulk-change state` con sus opciones y su salida (consulta
[Resúmenes de estado de flota](../reference/graphql-api.md#fleet-state-summaries)).
La cobertura se aplica desde **v1.14** según la regla predeterminada de dos versiones menores.
La consulta requiere
`device:read`; a un miembro con ámbito limitado solo se le cuentan los dispositivos que puede leer.

En **v1.10** `dcctl setup local` entra en el nivel de vista previa: los comandos `dcctl setup` y
`dcctl setup local`, sus opciones (`--kube-context`, `--cluster`, `--compact`, `--ha`,
`--expose-lan`, `--no-splash`), sus pantallas y sus códigos de salida (consulta
[la configuración guiada](./install-terminal-ui.md#setup-local)). La cobertura se aplica desde **v1.12** según la regla predeterminada de dos versiones menores. `dcctl install` y `dcctl bootstrap`, que ejecuta, siguen
cubiertos y no cambian.

Los comandos `dcctl intent list`, `dcctl intent get` y `dcctl intent versions` se incorporan al nivel de vista previa con sus opciones y salida. Requieren `intent:read`; se rechazan los miembros con ámbito limitado y los tokens de servicio. También se incorporan los comandos que cambian una intención, `dcctl intent create`, `edit`, `publish`, `rollback`, `suspend`, `resume` y `retire`, y `dcctl intent preview`, con sus opciones, su salida y el formato del archivo de intención (`apiVersion: automation.devicechain.io/v1alpha1`, `kind: Intent`). Estos comandos requieren `intent:write`, aunque para `suspend` puedes usar `alarm:write` en su lugar. `preview`, `publish` y `rollback` también requieren `device:read`. Para `edit` y para `publish` sin `--draft-digest` también necesitas `intent:read`. Se rechazan los miembros con ámbito limitado, los agentes y los tokens de servicio. La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores. Consulta [cómo consultar intenciones](../guides/intents.md).

En **v1.11** las retenciones de control se incorporan al nivel de vista previa: las consultas `controlClaim` y `controlClaims` de device-management y sus mutaciones `placeControlHold`, `renewControlHold` y `releaseControlHold`, con sus tipos, entradas y valores de enumeración dedicados, y la autoridad `control:hold` que todas ellas requieren. La consulta de solo lectura `controlAdmission`, que requiere `device:read` en su lugar, se incorpora con ellas: responde qué diría la admisión de control sobre un efecto, solo como evidencia. Si `enforced` es false, la retención solo registra la actividad y no bloquea nada. Si es true, bloquea las escrituras de configuración compartida y los comandos que abarca, salvo cuando una persona actúa directamente. Solo una persona que ha iniciado sesión directamente coloca, renueva o libera una; un miembro con ámbito limitado actúa sobre las retenciones dentro de su ámbito. La cobertura se aplica desde **v1.13** según la regla predeterminada de dos versiones menores. Consulta [retenciones de control](../guides/control-holds.md).

En **v1.14** la evidencia firmada de cambios masivos entró en vista previa: la consulta
`bulkChangeEvidenceExport` de device-management con su tipo y códigos dedicados, la ruta de descarga
y el formato del archivo de evidencia, `initializeBulkChangeEvidenceIssuer` y
`bulkChangeEvidenceTrust` de la API de administración, y `dcctl bulk-change evidence` con sus
subcomandos, opciones y salida.
La cobertura se aplica desde **v1.16** según la regla predeterminada de dos versiones menores. Consulta [evidencia firmada](../guides/bulk-changes.md#signed-evidence).

Los enlaces públicos de paneles están cubiertos desde la **v1.16**, dos versiones menores después de
su incorporación en la **v1.14**. La cobertura incluye la consulta
`dashboardShareLinks` de dashboard-management y sus mutaciones `createDashboardShareLink`,
`revokeDashboardShareLink` y `revokeDashboardShareLinks` con sus tipos dedicados, la página del
visor público `/dash/share.html` y las operaciones `sharedDashboard`, `sharedLatest` y
`sharedHistory` del endpoint público. Consulta
[enlaces públicos de paneles](../user-guide/dashboards.md#public-dashboard-share-links).

En **v1.16** el descubrimiento de capacidades de cambios masivos por instantánea entró en vista previa:
la consulta `bulkChangeSnapshotCapabilities` de device-management con su tipo
`BulkChangeSnapshotCapabilities`. Informa de la versión del contrato de revisión, el protocolo del
controlador, los tipos admitidos y los límites por separado de si el inicio por instantánea está
activado. Requiere `fleet:operate`; los miembros con ámbito se rechazan.
El descubrimiento siguió en vista previa en v1.17 y está cubierto a partir de **v1.18** según la regla predeterminada de dos versiones menores.

Las siguientes ampliaciones de los [cambios masivos](../guides/bulk-changes.md) están en vista previa
y todavía no tienen fecha de promoción.
Las operaciones y opciones existentes conservan sus garantías originales.

| Ampliación | Entrada en vista previa |
| --- | --- |
| `facets.set` con listas explícitas de dispositivos, incluido el uso con `dcctl bulk-change` | v1.16 |
| `devices.setEnabled` y `groups.membership` con listas explícitas de dispositivos, incluidas sus entradas `devicesSetEnabled` y `groupsMembership` | v1.17 |
| Ejecución opcional de `config.set` sobre una instantánea con `snapshotToken`, `snapshotKeys` y `snapshotWaves` en `createBulkChange` | v1.17 |
| Límites de instantáneas por nivel en `tenantGovernance` (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` y `fleetAttemptsPerSecond`) | v1.17 |

Estas ampliaciones son una excepción a la regla predeterminada de dos versiones menores. La cobertura comienza cuando una nota de la versión anuncia su promoción.

En **v1.17**, dos consultas de administración entran en vista previa. `tenantInferenceUsage` de
ai-inference informa de las solicitudes de inferencia admitidas y `tenantConnectorUsage` de
outbound-connectors, de los intentos de envío. Ambas requieren `usage:read`. La cobertura se aplica desde **v2.0**, la primera versión después de las dos versiones menores predeterminadas.

En **v1.17** el gestor de flota entra en vista previa: el tipo `FleetManager`
(`core.devicechain.io/v1alpha1`), el chart `devicechain-fleet` y sus valores, y los comandos
`dcctl fleet-manager install` y `dcctl fleet-manager uninstall` con sus opciones y su salida.
En esta versión el gestor de flota es solo de observación. La cobertura se aplica desde **v2.0**, la primera versión después de las dos versiones menores predeterminadas. Consulta [Gestor de flota](./fleet-manager.md).

**Siguen en vista previa en v2.0.** Las cuatro superficies de aprobación anteriores (acciones de agentes con las herramientas de propuesta de MCP, revisión de automatización y confirmación delegada de alarmas) y la ejecución opcional de `config.set` contra una instantánea tienen como objetivo una versión menor posterior: las aprobaciones cuando usen el modelo común y la ejecución sobre instantáneas cuando supere su calificación. Hasta entonces ninguna está cubierta. Los demás tipos de cambios masivos y límites de nivel de la tabla anterior, el proveedor de flota, la activación de intenciones, las retenciones de control pendientes y su aplicación, y las escrituras del cerco de despliegue siguen en vista previa y se revisan para su promoción en v2.2. `dcctl usage export --include-admissions` también sigue en vista previa.

En **v3.0** la colocación de inquilinos entra en vista previa: las rutas `/placements` del proveedor de flota, con sus campos de solicitud y respuesta y sus códigos de rechazo, el permiso de proyecto `placements:write` y las páginas de inquilinos de la consola del proveedor. Forma parte del proveedor de flota, no se promueve antes que el propio proveedor y todavía no tiene fecha de promoción. Consulta [Inquilinos en varios clústeres](./many-clusters.md).

## Rutas de actualización admitidas {#upgrade-paths}

- **Dentro de una versión menor** (`1.4.0` a `1.4.3`) y **a la siguiente versión menor** (`1.4.x` a `1.5.0`) son las rutas admitidas.
  Se ejecutan con `dcctl install` y después `dcctl upgrade`, como se describe en
  [Actualizaciones progresivas](./releases-and-upgrades.md#rolling-upgrades).
- **Saltarse una versión menor** no es una ruta probada. Para ir de `1.4.x` a `1.7.0`, actualiza primero a través de `1.5.x`
  y `1.6.x`. La sección de actualización de una versión indica cuándo exige antes una versión concreta, como hace hoy la sección
  del [formato de eventos en el cable](./releases-and-upgrades.md#event-wire-format).
  `dcctl upgrade` lo exige: rechaza un salto de más de una versión menor por encima de la versión
  que ejecutan las cargas de trabajo de la instancia (leída de las imágenes en ejecución, no de la
  versión declarada) y, al cruzar una versión mayor, solo permite su primera versión menor (`x.0`).
  La opción `--allow-skipped-minor` anula el rechazo; esa ruta no tiene soporte ni está probada, y
  la opción nunca desactiva una protección que aplique la base de datos.
- **Las migraciones de base de datos siempre actualizan.** A partir de la v1.0.0 nunca se recrea una instancia para adoptar una
  versión nueva. Un cambio de esquema es una migración que se añade a la cadena del área, nunca una edición de una anterior, y
  toda migración puede volver a ejecutarse tras un fallo. Antes de la v1.0.0, a algunas versiones no se podía actualizar en
  absoluto; eso termina con la v1.0.0.
- **Las actualizaciones se comprueban con datos reales.** La actualización de cada versión se ejerce sembrando una instancia en una versión
  anterior, actualizándola y leyendo de vuelta todas las filas. El flujo de publicación ejecuta esta comprobación desde la versión
  estable anterior. Si falla, la versión se detiene: no se publican para ella la versión de GitHub, los binarios de `dcctl` ni los
  paquetes de los SDK. Sus imágenes de contenedor y su chart pueden estar ya en el registro, pero no son una versión.
- **No hay descenso de versión.** Una versión nueva puede migrar la base de datos de formas que una versión anterior no puede leer.
  dcctl lo impone: `dcctl upgrade`, y una nueva ejecución de `dcctl bootstrap` sobre una instancia existente,
  rechazan una versión anterior a la declarada en la instancia,
  y `dcctl install` rechaza ejecutarse con un dcctl anterior al que instaló el clúster por última vez.
  Una etiqueta de versión es esa versión en cualquier registro, así que esto también se aplica a una instancia que descarga de un espejo.
  Ninguna de las dos comprobaciones tiene una opción para omitirla. Un dcctl anterior a esta política
  no incluye estas comprobaciones, así que usa el dcctl de la versión actual.
  Si una actualización sale mal, avance a una versión corregida o restaure desde una copia de seguridad con el procedimiento de
  [recuperación ante desastres](./disaster-recovery.md). No uses `helm rollback` para volver atrás.
  Si una actualización de Helm se atasca en cualquier versión, sigue el [procedimiento de recuperación de una release pendiente](./releases-and-upgrades.md#v1170-before-upgrade).

Lee la sección de actualización de la versión a la que vas a pasar antes de ejecutar la actualización. Indica qué comprueba la
actualización, qué rechaza y qué debe hacer antes.

## Obsolescencia {#deprecation}

Antes de que algo cubierto arriba se elimine en una versión mayor, una versión menor lo declara obsoleto.

- **Una obsolescencia dura al menos dos versiones menores** antes de la eliminación, y la eliminación solo ocurre en una versión mayor.
  Algo declarado obsoleto en la `1.5.0` no se elimina antes de la `2.0.0`, ni antes de que se haya publicado la `1.7.0`.
- **Un campo o argumento de GraphQL obsoleto** se marca con la directiva `@deprecated` y un motivo que nombra su
  sustituto. El motivo es visible en el esquema, en la introspección y en la
  [referencia de la API GraphQL](../reference/graphql-api.md).
- **Un indicador, exportación de paquete o ajuste obsoleto** se documenta como obsoleto, con su sustituto,
  en las notas de la versión que lo declara obsoleto.
- **Lo obsoleto sigue funcionando** exactamente igual durante toda la ventana.

Un problema de seguridad es la única excepción. Una corrección que no puede hacerse de forma compatible se publica en cuanto
está lista, en las primeras líneas de las notas de versión, con los pasos para pasar al sustituto.

## Ventana de soporte {#support-window}

| Versión | Qué recibe |
| --- | --- |
| La **última versión menor** | Correcciones de errores y correcciones de seguridad de cualquier gravedad |
| La **versión menor anterior** | Correcciones de seguridad de gravedad alta o crítica, durante 90 días después de publicarse la siguiente versión menor |
| Cualquier versión más antigua | Nada. Actualiza a una versión admitida |

Las correcciones se publican como versiones de parche de cada versión menor admitida. Manténgase a una versión menor de la
última; actualizar a la siguiente versión menor es la ruta admitida, de modo que mantenerse al día nunca supone más de un paso
cada vez. La misma ventana figura en la [política de seguridad](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md),
junto con cómo informar de una vulnerabilidad y en qué plazo se busca publicar una corrección.

## Cómo se anuncian los cambios disruptivos {#announcing-breaking-changes}

- **Notas de versión.** Cada versión tiene destacados escritos a mano al principio de sus notas en la página de versiones de
  GitHub. Una obsolescencia, un paso obligatorio antes de actualizar o una actualización rechazada se indican ahí primero,
  antes de la lista de cambios.
- **La sección de actualización.** Cada versión tiene una sección en [Versiones y actualizaciones](./releases-and-upgrades.md)
  con el procedimiento, las comprobaciones que realiza y lo que debe cambiar.
- **El esquema.** Un campo de GraphQL obsoleto se marca en el esquema publicado, de modo que una herramienta que lee el esquema
  lo ve antes de que una persona lea las notas.
- **Candidatas a versión.** Una candidata (`vX.Y.Z-rc.N`) es una compilación en la que puede probar una actualización antes de la versión estable.
  Nunca mueve la etiqueta de imagen `:latest`.

Como las notas son el lugar donde se anuncia un cambio, léalas en cada versión que instales, incluidos los parches.

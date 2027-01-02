---
sidebar_position: 10.5
title: Ajustar una instancia
---

# Ajustar una instancia {#tuning-an-instance}

:::note Las cifras de dimensionamiento suponen la confirmación a prueba de fallos desactivada
Las cifras de [Rendimiento medido](./bootstrap.md#measured-throughput) se tomaron con la [confirmación MQTT a prueba de fallos](./observability.md#mqtt-fail-closed) desactivada, el valor por defecto. Sin ella, una sobrecarga MQTT sostenida que supere el margen del flujo de captura descarta los eventos confirmados más antiguos (una [carencia aceptada](../concepts/security-model.md#accepted-gaps)). Si eso te importa, actívala con `--mqtt-fail-closed` y dimensiona por debajo de su techo más bajo.
:::

Ajustas una instancia (número de réplicas, CPU y memoria, la configuración propia de un área) con
un archivo de valores. Se lo pasas a `dcctl bootstrap` o a `dcctl upgrade` con `--values`, y
`dcctl` **lo registra en la instancia**, de modo que cada `dcctl upgrade` posterior lo aplica de
nuevo sin que se lo pidas. Sin ese registro, una actualización reconstruye los ajustes de la
instancia a partir de su declaración y tu ajuste se revierte.

```yaml title="tuning.yaml"
functionalAreas:
  device-management:
    replicas: 3
    resources:
      limits:
        cpu: "3"
  event-sources:
    config:
      capture:
        publishWindow: 512
```

```bash
# En el bootstrap
dcctl bootstrap local my-instance --values tuning.yaml

# En una instancia en marcha
dcctl upgrade local my-instance --values tuning.yaml

# Cada actualización posterior lo sigue aplicando; no hay nada que repetir
dcctl upgrade local my-instance --version <new-version>
```

## Ingest metering {#ingest-metering}

Para reducir el descarte de tráfico de un inquilino que cumple sus límites tras una breve pausa
de la plataforma, activa la medición con crédito por retraso. El valor predeterminado sigue siendo
`legacy`. `lagCredit` aún no se ha probado a escala de producción. Añade este ajuste a tu archivo de ajustes.

```yaml title="tuning.yaml"
eventSources:
  ingestMetering: lagCredit
```

Aplícalo con `dcctl upgrade <provider> <instance> --values tuning.yaml`. Actívalo después de
actualizar event-sources a v1.4. Las versiones anteriores rechazan este modo.
El chart establece `EVENT_SOURCES_INGEST_METERING` en los pods de event-sources. No es
una clave bajo `instance.config` ni `functionalAreas.event-sources.config`. Los modos desconocidos
se rechazan. Para volver a la medición anterior, cambia el valor a `legacy` y aplica otra vez la
superposición. Las actualizaciones posteriores de dcctl conservan la superposición registrada.

El control mide el retraso del lector por separado para los flujos de captura y almacenamiento
del broker de la plataforma. El tráfico reciente de gateways, MQTT externo y la presencia del
broker comparten una asignación según el reloj del pod; HTTP y las integraciones entrantes
conservan sus limitadores separados. Siguen aplicándose los techos de mensajes y lecturas
decodificadas, el descarte por contención y los [límites por réplica](../concepts/governance.md#per-replica).
Esto no cambia las garantías de confirmación MQTT: un mensaje descartado tras confirmarse se pierde.

El crédito cubre como máximo el tiempo que permite la ráfaga del inquilino (`burst / rate`), con
un máximo de cinco segundos. No cubre una interrupción arbitrariamente larga ni permite una tasa
sostenida por encima del techo. La corrección del reloj del broker tiene un máximo de dos segundos.
Un pod que arranca durante una pausa, antes de conocer el desfase del reloj del broker, aún puede
conceder menos crédito del debido si el reloj del broker está adelantado; mantén sincronizados
los relojes de los nodos. Vigila el retraso del lector, el desfase al añadir y las causas de descarte
en [Monitorización de la ingesta](./observability.md#external-mqtt-owner), y usa los procedimientos
[IngestShedBeyondLagCredit](./alert-runbook.md#ingestshedbeyondlagcredit) e
[IngestAppendSkewLarge](./alert-runbook.md#ingestappendskewlarge).

## Cómo se combina la superposición con lo que fija dcctl {#precedence}

Tres capas, cada una sobre la anterior:

1. Los valores por defecto del chart.
2. Los valores que `dcctl` calcula a partir de la declaración de la instancia: imágenes,
   credenciales, endpoints, el perfil y las áreas, y el dimensionamiento que implica un
   preajuste como `--compact` o `--ha`.
3. Tu superposición.

Los mapas se fusionan clave por clave, así que solo indicas las claves que quieres cambiar. Una
lista o un valor simple sustituye lo que había debajo. Repite `--values` para apilar varios
archivos; los últimos prevalecen.

La superposición se aplica a los mismos valores a partir de los cuales el chart renderiza la
configuración de la instancia, de modo que un ajuste como `shutdownDrainSeconds` llega al
documento de configuración además de a los pods.

## Qué puedes ajustar {#tunable}

La tabla recoge los ajustes más habituales de la superposición. `dcctl` admite algunos más, por ejemplo `claimReadinessCensus.enabled`, `buildingsPreview.enabled` y `usageReports`. Rechaza cualquier ajuste que no admita.

| Valores | Qué controlan |
| --- | --- |
| `replicas`, `rollingUpdate`, `terminationGracePeriodSeconds`, `nodeLossTolerationSeconds`, `shutdownDrainSeconds`, `podDisruptionBudget`, `startupProbe`, `livenessProbe` | Escala y despliegue de todas las áreas |
| `resources`, `useMeasuredRequests`, `goMemLimitPercent`, `gogc`, `goMemLimit` | CPU y memoria, y el comportamiento de memoria de Go, de todas las áreas |
| `functionalAreas.<area>.replicas`, `.strategy`, `.resources`, `.measuredRequests`, `.goMemLimitPercent`, `.memoryLimitFloor`, `.memoryLimitFloorWithEnvelopes`, `.gogc`, `.goMemLimit`, `.avoidEventStorePrimary`, `.eventPathSpread` | Lo mismo, para un área |
| `functionalAreas.<area>.config` | La configuración propia de esa área. Una clave desconocida detiene el servicio al arrancar |
| `functionalAreas.user-management.serviceTokenCeilingMode` | `enforce` (por defecto) u `observe`: si user-management solo registra una solicitud de token de servicio con secreto compartido que pide más de lo que su llamante puede tener, o la rechaza (la emisión ligada a un área siempre la rechaza) (véase [Endurecimiento para producción](./production-hardening.md#service-token-ceiling)). Solo user-management |
| `functionalAreas.user-management.unscopedClientCredentials` | Ajuste de transición para los pods de user-management de v1.18. Usa `enforce` para rechazar las solicitudes que indican un recurso sin ámbito durante la actualización. Los pods de v2.0 siempre las rechazan con `invalid_scope`. Los pods anteriores ignoran este ajuste. El chart acepta `observe` y `enforce` solo en esta ruta de user-management. |
| `functionalAreas.device-management.evidenceSpoolMiB` | Tamaño, en MiB, del volumen temporal en el que se prepara la descarga firmada de la evidencia de un cambio masivo (de 288 a 65536, 320 por defecto). Solo device-management |
| `functionalAreas.event-management.parquetExport.enabled` | [Exportación a Parquet](./parquet-export.md) (vista previa). Viene desactivada. Actívala en una actualización aparte cuando todos los pods de event-management la admitan. |
| `functionalAreas.event-management.parquetExport.hosts` | Nombres exactos de los hosts HTTPS, con puerto opcional. Indica al menos uno al activar la exportación. Omite el protocolo, las rutas y los comodines. Por defecto, `[]`. |
| `functionalAreas.dashboard-management.shareLinks.tenants` | Los tokens de los tenants que pueden usar enlaces públicos de paneles, como lista. Vacía (por defecto), quedan desactivados. Actívalos solo cuando la actualización a la versión que los trae haya terminado en todos los pods. Solo dashboard-management |
| `functionalAreas.dashboard-management.shareLinks.epoch` | La época de la clave de los enlaces públicos, de 1 a 16 caracteres de `0-9` y `a-z` entre comillas. Vacía (por defecto) equivale a `"1"`. Un valor nuevo invalida todos los enlaces emitidos antes; es el paso que hay que dar [después de restaurar una copia de seguridad](../user-guide/dashboards.md#public-dashboard-share-links). Solo dashboard-management |
| `functionalAreas.<area>.profiler.enabled`, `.blockRate`, `.mutexFraction` | El listener de profiling de diagnóstico, desactivado por defecto (véase [Observabilidad](./observability.md)). Su `address` no es ajustable |
| `frontend.replicas`, `frontend.resources` | Los pods de la consola |
| `metrics.alerts`, `metrics.grafanaDashboards` | Reglas de alerta y paneles |
| `ingress.gateway.className`, `ingress.gateway.annotations`, `networkPolicy.additionalAllowedCidrs`, `serviceAccount.annotations` | Cómo se publica el ingress y quién puede llegar a los pods |
| `mqttExposure.loadBalancer` | Los ajustes de nube del balanceador de carga de MQTT, como un balanceador interno y los rangos de origen permitidos |
| `instance.config.infrastructure.nats.streamDesignRate`, `.streamRunwayMinutes`, `.streamMaxBytes`, `.streamMaxBytesCold`, `.streamMaxMsgs` | El margen de interrupción para el que se dimensionan los streams de eventos y sus techos de bytes y mensajes. La reserva se comprueba con el volumen del broker antes de escribir nada |
| `instance.config.infrastructure.nats.mqttDeviceUplinks` | Uplinks MQTT de payload sin procesar, opcionales. La elección registrada con `--mqtt-device-uplinks` prevalece; se rechaza una nueva superposición que entre en conflicto. Cambia la elección registrada con el flag |
| `instance.config.infrastructure.tracing` | Trazas distribuidas (OpenTelemetry), desactivadas por defecto; consulta [Observabilidad](./observability.md). Actívalas en una actualización independiente tras completar el despliegue de la versión: los pods de una versión anterior rechazan esta clave |
| `zones3dPreview.enabled` | Si se pueden guardar zonas de prisma y de corredor (vista previa), desactivado por defecto; consulta [Geocercas](../concepts/geofencing.md). Actívalo en una actualización independiente cuando todos los pods ejecuten una versión que lo incluya |
| `areas3dPreview.enabled` | Si se pueden guardar geocercas con un rango de altura y cajas en un marco local, y reglas de paso por una puerta (vista previa), desactivado por defecto; consulta [Geocercas](../concepts/geofencing.md#height-range). Actívalo en una actualización independiente cuando todos los pods ejecuten la v2.1 o posterior |
| `buildingsPreview.enabled` | Si se sirven los modelos de edificios: los planos de planta, los dispositivos colocados en ellos y sus imágenes de planta (vista previa), desactivado por defecto. Da a device-management permiso para listar los pods del espacio de nombres de la instancia. device-management pasa a usar además el almacén de objetos de la instancia, así que un almacén en un volumen ReadWriteOnce necesita todos sus pods en un solo nodo. Actívalo en una actualización independiente cuando todos los pods ejecuten una versión que lo incluya |
| `buildingsPreview.v2Writes` | Si se pueden guardar y publicar planos de edificios con varias plantas (vista previa), desactivado por defecto. Necesita `buildingsPreview.enabled: true`; sin él, la actualización se rechaza. Actívalo en una actualización posterior e independiente; consulta [Activar los edificios](../user-guide/buildings.md#enable) |
| `buildingsPreview.v3Writes` | Si se pueden guardar y publicar planos de edificios con equipos (vista previa), desactivado por defecto. Necesita `buildingsPreview.v2Writes: true`; sin él, la actualización se rechaza. Actívalo en una actualización posterior e independiente; consulta [Equipos](../user-guide/buildings.md#equipment) |
| `buildingsPreview.roomFences` | Si las reglas de alarma pueden usar las salas de un plano de edificio (vista previa), desactivado por defecto. Necesita `buildingsPreview.v3Writes: true` y `zones3dPreview.enabled: true`; sin ellos, la actualización se rechaza. Actívalo en una actualización posterior e independiente, cuando todos los pods ejecuten una versión que lo incluya; consulta [Alarmas para una sala](../user-guide/buildings.md#room-alarms) |
| `intentExecutionPreview.enabled` | Si las intenciones aprobadas pueden cambiar dispositivos (vista previa), desactivado por defecto; el administrador del tenant también debe permitirlo, consulta [Permitir que una intención aprobada actúe](../guides/intents.md#acting-intents). Actívalo en una actualización independiente cuando todos los pods de device-management y automation ejecuten la v2.1 o posterior |
| `fleetMembershipPreview.enabled` | Si se pueden ejecutar los [cambios masivos](../guides/bulk-changes.md) `groups.membership` (vista previa), desactivado por defecto. Actívalo en una actualización independiente cuando todos los pods de device-management ejecuten la v2.0 o posterior |
| `delegatedAlarmAckPreview.enabled` | Si los miembros de un cliente pueden proponer [reconocimientos de alarmas](../reference/graphql-api.md) para que los apruebe una segunda persona (vista previa), desactivado por defecto. Actívalo en una actualización independiente cuando todos los pods de user-management y device-management ejecuten la v2.0 o posterior |
| `outcomeIntentsPreview.enabled` | Las intenciones de resultado (vista previa) están desactivadas por defecto. Actívalas solo cuando todos los pods de automation y device-management ejecuten la v2.2 o posterior y estén activadas las intenciones que actúan. Necesitan el [área de automatización](./automation-area.md#enable), y cada tenant debe además [permitir la revisión](../guides/intents.md#intent-promotion-review). Después de desactivarlas, los permisos abiertos terminan en unos cinco minutos. Mantenlas desactivadas al menos ese tiempo antes de volver a activarlas. De lo contrario, una intención ya iniciada puede continuar sin una nueva revisión ni un nuevo inicio. Los cambios ya enviados aún pueden aplicarse. |
| `instance.config.infrastructure.messaging.envelopes.resolved`, `.inbound`, `.inboundLingerMillis` | Si los eventos se escriben como envelopes, desactivado por defecto |
| `instance.config.infrastructure.tokenAudience.enforcement`, `.unscopedClientCredentials`, `.externalResources` | Las audiencias siempre se aplican. Deja enforcement sin definir o usa `enforce`; `v1.4` rechaza `observe`. Si defines `unscopedClientCredentials` aquí, usa `observe`. `externalResources` enumera los servidores de recursos externos a la plataforma. El chart deriva `areaBaseUrl` y `mcpResources`. |
| `instance.config.infrastructure.mcp.commandProposals` | FIJO, desactivado por defecto. Activa las propuestas de comandos de agentes (Preview). Actívelo en una actualización independiente una vez completado el despliegue de la versión: los pods de una versión anterior rechazan esta clave. Mientras esté desactivado, command-delivery rechaza las propuestas de comandos y las aprobaciones; el rechazo, la lectura, la caducidad y la ruta de desactivación de agentes siguen funcionando, y MCP ofrece `propose_command` solo mientras esté activado. |
| `automationPackagesPreview.enabled` | Si se pueden exportar las reglas de alarma de un perfil publicado como archivo y aplicar ese archivo a otro perfil (vista previa), desactivado por defecto. Actívalo cuando todos los pods ejecuten una versión que lo incluya |
| `consoleAssistantPreview.enabled` | Si los inquilinos pueden activar el asistente de la consola, que solo lee (vista previa), desactivado por defecto. Un administrador del inquilino lo activa para su inquilino. Actívalo en una actualización independiente cuando todos los pods de ai-inference y user-management ejecuten la v2.3 o posterior |
| `consoleAssistantProposalsPreview.enabled` | Si un miembro puede proponer reconocer una alarma desde una respuesta del asistente, para que otra persona lo apruebe (vista previa), desactivado por defecto. Mantenlo desactivado hasta que todos los pods de user-management y device-management ejecuten una versión que lo incluya y actívalo después en una actualización independiente. Mientras está desactivado, el asistente sigue respondiendo preguntas |
| `gatewayConfigPreview.enabled` | Si device-management entrega la configuración de un dispositivo a través de la pasarela a la que está asignado (vista previa), desactivado por defecto. Mantenlo desactivado hasta que todos los pods y todos los agentes de borde que participen ejecuten una versión que lo incluya. Actívalo en una actualización independiente y, después, define `childConfiguration` en los agentes de borde. Activado, añade el flujo `gateway-desired`, que reserva 128 MiB de almacenamiento de JetStream en cada servidor del broker que tenga una réplica (16 MiB con `--compact`): la fila de 10 000 eventos por segundo de la [tabla de dimensionamiento](./observability.md) necesita entonces 23Gi. Si lo desactivas de nuevo, el flujo y su reserva permanecen |
| `liveAveragesPreview.enabled` | Si se puede publicar un perfil cuya métrica calculada promedia sobre una ventana de tiempo (vista previa), desactivado por defecto. Actívalo en una actualización propia, cuando todos los pods ejecuten v2.2 o posterior: `dcctl upgrade` lo rechaza mientras quede un pod anterior, o si en el volumen del broker de mensajería no cabe el flujo que añade (hasta 1 GiB). Al desactivarlo se rechaza la próxima publicación; los promedios ya publicados siguen funcionando, y el flujo y su reserva permanecen |
| `eventSources.ingestMetering` | Medición de ingesta con crédito por retraso opcional; consulta [Ingest metering](#ingest-metering). Predeterminado: `legacy` |
| `eventSources.deviceHttps` | La dirección HTTPS para [dispositivos con certificado de cliente](../guides/device-x509.md#https) (vista previa): el Secret TLS que la abre, y las anotaciones y los rangos de origen permitidos de su balanceador. Desactivada por defecto |
| `brokerAdmin.allowCeilingShrink` | Permite que una actualización baje un techo de stream por debajo de lo que contiene. Fíjalo para esa actualización y quítalo después |

`functionalAreas.event-management.replicas` no es ajustable aunque el resto de esa área sí lo
sea: lo fija `--ha`, y la reserva de conexiones del almacén de eventos se dimensiona según ese
número.

También se rechazan algunos valores dentro de un subárbol ajustable, porque son interruptores de
seguridad o cableado y no capacidad:

- En la `config` de un área: `deviceAuthMode` (device-management), el bloque `auth`
  (user-management), `resourceUrl` e `issuerUrl` (mcp), `updates.allowUnverifiedArtifacts` y
  `updates.downloadBaseURL` (update-management), `eventSources` (event-sources), `sources`
  (sparkplug-ingest), la `tsdbConfiguration` de cualquier área y `rdbConfiguration.sqlDebug`. Las
  claves se comparan sin distinguir mayúsculas de minúsculas, igual que las leen los servicios.
- `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` e `ingress.legacy` ya no existen:
  el chart no genera objetos Ingress. Un valor para ellos se rechaza en una ejecución, y se omite con un aviso
  cuando la instancia lo había registrado antes.

`serviceAccount.annotations` se acepta porque es donde se vincula una identidad de nube (workload
identity, o un rol IAM para cuentas de servicio) para el almacén de objetos s3. Todos los pods de
servicio de la instancia comparten esa cuenta de servicio, así que todos tienen el rol que se
vincule ahí: no le concedas más de lo que necesita el bucket.

Se rechaza todo lo que `dcctl` posee: imágenes y versiones, credenciales y la clave raíz del
almacén de secretos, endpoints del broker y de las bases de datos, el host y el TLS del ingress,
el perfil y el conjunto de áreas (lo cambia `dcctl enable-area`), los ajustes del almacén de
objetos, los contextos de seguridad, y los ajustes de LwM2M que
`dcctl` traslada por sí mismo de una versión a la siguiente. La lista es una lista de permitidos a
propósito: un valor que el chart incorpore en una versión posterior sigue rechazado hasta que se
añada aquí, en lugar de volverse ajustable por accidente.

Un rechazo nombra cada clave infractora y el archivo del que viene, antes de cambiar nada:

```text
--values tuning.yaml sets values dcctl does not let an overlay set, so nothing has been changed:
  image.tag: this is not an operator-tunable value: dcctl or the chart owns it (images, credentials, endpoints, exposure, the area set, security contexts)
```

La superposición también se valida contra el esquema de valores del chart y se renderiza junto
con los demás valores de la instancia antes de aplicar nada. Un valor de tipo incorrecto, una
petición por encima de su límite o una combinación que el chart rechaza detiene la ejecución sin
cambiar nada.

## Dimensionar el almacén de eventos {#event-store-sizing}

El almacén de eventos crece con el tráfico; dimensiona su volumen según estas cantidades.

- **Bytes por evento almacenado.** Usa **756 bytes por evento almacenado** como cifra canónica:
  las tablas `events` y `measurements` juntas, índices incluidos, antes de comprimir, medido
  en Google Kubernetes Engine (GKE). Cubre un evento con su fila de medición. La ronda 31 de GKE
  midió 756 B y la ronda 32, 755 B; usa 756 B para planificar. No incluye el registro de escritura
  anticipada (WAL), que necesita espacio adicional en el mismo volumen.
  El almacén comprime sin pérdida los fragmentos anteriores a `lifecycle.compressAfterDays`
  (7 por defecto) en la configuración de `event-management`. Dimensiona la ventana reciente sin
  compresión y mide la razón de compresión antes de contar con ahorros en los datos antiguos.
- **Filas de medición adicionales.** Cada [métrica calculada](../user-guide/calculated-metrics.md)
  que se aplica a un perfil añade una fila de medición por lectura, no otro evento completo.
  Mide los bytes incrementales por fila de medición para tus datos y añade ese coste por separado;
  la cifra de 756 B no determina ese incremento. El techo del nivel `calculatedMetricsPerProfile`
  es 8 por defecto y como máximo 32 (0 las desactiva); el coste real depende de las fórmulas usadas.
- **Retención.** `lifecycle.retentionDays` es 0 por defecto y conserva los datos para siempre.
  Fija una ventana de retención para un funcionamiento indefinido y cuenta por separado el
  historial comprimido y la ventana sin comprimir dentro de ese período.
  Los agregados de mediciones por minuto que sustentan los gráficos caducan también, un
  intervalo de chunk después (redondeado hacia arriba a días completos).

Los datos base sin comprimir necesitan eventos por segundo × 756 B × 86 400 segundos × días.
A 10 000 eventos/s: 10 000 × 756 × 86 400 = 653 184 000 000 B, unos **653 GB/día**;
siete días son 4 572 288 000 000 B, unos **4,57 TB** (unidades decimales).
Añade las filas de medición adicionales de las métricas calculadas y el historial comprimido.
Deja libre una cuarta parte del volumen para el WAL, el mantenimiento y el crecimiento; aumenta
ese margen si la asignación de WAL configurada requiere más espacio.

Las lecturas de listas de eventos se detienen a los 60 segundos (15 segundos para un usuario con ámbito limitado que especifica un ancla); en historiales grandes, acota el intervalo de tiempo o filtra por dispositivo para evitar que el recuento exacto de cada página agote ese plazo.

Tres alertas vigilan el volumen, en el orden en que conviene enterarse: `DatabaseVolumeFillsWithinDay`
(va camino de llenarse en 24 horas), `DatabaseVolumeFillingFast` (en una hora) y
`DatabaseVolumeCritical` (95 % lleno). Si la base de datos deja de aceptar escrituras de todos
modos, salta `EventStoreRefusingWrites` y `event-management` retiene los eventos que no pudo
almacenar en lugar de descartarlos (ve [Cuando el almacén de eventos no puede aceptar
escrituras](./observability.md#event-store-down)).

### Puntos de control, tamaño de fragmento y compresión con tasas altas {#event-store-checkpoints}

Tres ajustes deciden cómo se comporta el almacén de eventos cuando la tasa supera unos pocos miles
de lecturas por segundo.

- **Puntos de control.** El primer cambio en cada página tras un punto de control escribe la página
  completa de 8 KB en el registro de escritura anticipada, de modo que unos puntos de control
  demasiado frecuentes multiplican el registro. El almacén de eventos registra imágenes de página
  comprimidas (`wal_compression = lz4`) y fija `checkpoint_timeout` en 15 minutos y `max_wal_size`
  en una quinta parte del volumen (6,4 GiB en los 32Gi predeterminados), de modo que un almacén que
  recibe unos pocos miles de lecturas por segundo hace los puntos de control por reloj y no cada
  vez que se llena el registro. Ambos se aplican por recarga, sin reinicio. El coste es la
  recuperación tras una caída: después de una parada no limpia, la base de datos reproduce el
  registro escrito desde su último punto de control, hasta unos 30 minutos, porque un punto de control se reparte durante la mayor parte de su intervalo. Al dimensionar el almacén
  para una tasa mayor, sube `timescale_max_wal_size_mib` y baja `timescale_checkpoint_timeout`
  juntos: para que los puntos de control sigan el reloj, `max_wal_size` debe ser al menos el triple
  del registro escrito por intervalo de punto de control. El registro vive en el volumen de datos,
  así que esa cifra tiene que caber en él.
  **Regla de dimensionamiento.** Postgres solicita un punto de control, antes de que venza el
  temporizador, cuando el registro escrito desde el anterior alcanza aproximadamente
  `max_wal_size` / (1 + `checkpoint_completion_target`), es decir, `max_wal_size` dividido entre
  1,9. Para que los puntos de control del almacén de eventos sigan el reloj, fija `max_wal_size` en
  al menos 1,9 × `checkpoint_timeout` (900 segundos por defecto) × la tasa de registro en bytes por
  segundo. Mide la tasa en tu propio almacén (`wal_bytes` de `pg_stat_wal`, en una ventana);
  depende del ancho de fila y de los índices. Ejemplo de una prueba de rendimiento en GKE: con un límite
  de 13 GiB, el almacén de eventos hizo puntos de control por reloj a 8.000 eventos MQTT por segundo
  (9,4 MB/s de registro), pero a 12.000 por segundo (15,3 MB/s) solicitó un punto de control en lugar
  de esperar al temporizador, porque 15 MB/s escriben unos 7 GB en menos de ocho minutos. MB/s aquí
  significa 10^6 bytes por segundo. A 15,3 MB/s la regla da 1,9 × 900 × 15,3 MB/s = 26,2 GB, es decir,
  24,4 GiB, así que fija unos 25 GiB a 12.000 por segundo. Escalando la tasa medida a 20.000 por
  segundo (unos 25,5 MB/s) salen unos 40,6 GiB, así que unos 41 GiB; esta segunda cifra es una
  extrapolación, no una medición. Redondea hacia arriba en ambos casos y mide tu propia tasa. El
  registro vive en el volumen de datos, así que dimensiona el volumen para ese límite además de para los datos. El triple indicado
  arriba es el margen que conviene mantener sobre este mínimo.
  Estos ajustes afinan solo el almacén de eventos. La base de datos relacional conserva sus valores
  predeterminados (`max_wal_size` de 1 GB y `checkpoint_timeout` de cinco minutos); en la misma
  prueba solicitó de 3 a 6 puntos de control en cada ventana de 7,5 minutos con 4,5 a 7 MB/s de
  registro, algo esperable en ella y no una señal de que el almacén de eventos esté mal ajustado.
  Una actualización lo aplica también a un almacén existente, con el tamaño actual de su volumen.
  Si ese volumen ya está casi lleno, ejecuta `dcctl upgrade local my-instance --event-store-max-wal-mib 1024` para conservar el
  1 GiB anterior (sustituye `local` y `my-instance` por tu proveedor y el nombre de tu instancia; con OpenTofu, fija `timescale_max_wal_size_mib` en 1024).
- **Intervalo de fragmento.** `lifecycle.chunkIntervalHours` es 24 por defecto y solo afecta a los
  fragmentos creados después de cambiarlo. Los índices de un fragmento deben caber en memoria
  mientras se escribe en él, y los de los fragmentos activos en aproximadamente una cuarta parte
  de la RAM de la base de datos. A 1.000 lecturas por segundo un fragmento diario ocupa decenas de
  gigabytes y el valor predeterminado es correcto. A 10.000 o más, usa de 1 a 6 horas.
- **Compresión tras N días.** `lifecycle.compressAfterDays` es 7 por defecto, lo que deja una
  semana de datos sin comprimir. A 10.000 lecturas por segundo son varios terabytes de datos
  calientes. Si no consulta datos en bruto de más de uno o dos días, fíjalo en 1 y dimensiona el
  volumen en consecuencia.

### Ampliar el volumen en línea {#event-store-expand}

En una StorageClass que permita ampliar volúmenes, sube el tamaño en el Cluster del almacén de
eventos. El operador de la base de datos redimensiona la reclamación de cada instancia en su sitio,
sin reiniciar:

```bash
kubectl -n <instance namespace> patch cluster dc-tsdb --type merge \
  -p '{"spec":{"storage":{"size":"48Gi"}}}'
kubectl -n <instance namespace> get pvc -w
```

Si el pod de la base de datos ya estaba en bucle de reinicios
por el disco lleno, elimina ese pod cuando su reclamación haya crecido para que reinicie sobre el
sistema de archivos mayor. Entonces se almacenan los eventos retenidos y la acumulación detrás de
ellos, y las alertas se resuelven al subir la fracción libre. Fija también `timescale_storage` al nuevo tamaño en la configuración OpenTofu de la instalación. El Cluster se aplica desde ese valor: la fusión de tres vías de Helm conserva un tamaño modificado a mano solo mientras el valor configurado no cambie, un valor configurado menor hace que el operador de la base de datos rechace la reducción y falle una aplicación directa (la propia `dcctl upgrade` conserva el tamaño actual del volumen y nunca lo reduce), y una reconstrucción de recuperación ante desastres vuelve al tamaño configurado. Una StorageClass sin expansión no permite
ampliar un volumen: las únicas salidas son acortar la retención (lo que libera espacio a medida que
se eliminan chunks) o restaurar en un clúster más grande.

### Cuando el cambio de tamaño no llega a los volúmenes {#event-store-expand-pvc}

El operador de la base de datos aplica un nuevo `spec.storage.size` a las reclamaciones solo mientras
reconcilia el Cluster, y un Cluster en mal estado puede no hacerlo. En el incidente de volumen lleno
que motiva estas notas, ambas réplicas en espera entraban en bucle de fallos con `No space left on
device`, y modificar el Cluster no cambió las reclamaciones en unos tres minutos; modificar las
reclamaciones directamente sí. Si `kubectl get pvc` sigue mostrando la capacidad anterior unos
minutos después de modificar el Cluster, amplía tú las reclamaciones. Lo mismo vale para la base de
datos relacional (Cluster `dc-rdb`, reclamaciones `dc-rdb-N`), que vigilan `DatabaseVolumeFillingUp`,
`DatabaseVolumeAlmostFull` y `DatabaseVolumeCritical` además del almacén de eventos.

1. Comprueba que la StorageClass permite la expansión. Sin ella el cambio se rechaza y las únicas
   salidas son acortar la retención (que libera espacio al descartarse fragmentos) o restaurar en un
   Cluster mayor:

   ```bash
   kubectl -n <espacio de nombres de la instancia> get pvc dc-tsdb-1 -o jsonpath='{.spec.storageClassName}{"\n"}'
   kubectl get storageclass <esa clase> -o jsonpath='{.allowVolumeExpansion}{"\n"}'   # debe imprimir true
   ```

2. Modifica todas las reclamaciones del Cluster al mismo tamaño (`dc-tsdb-1`, `dc-tsdb-2`,
   `dc-tsdb-3`). Una reclamación solo puede crecer:

   ```bash
   for pvc in dc-tsdb-1 dc-tsdb-2 dc-tsdb-3; do
     kubectl -n <espacio de nombres de la instancia> patch pvc "$pvc" --type merge \
       -p '{"spec":{"resources":{"requests":{"storage":"48Gi"}}}}'
   done
   ```

3. Mantén `spec.storage.size` del Cluster y el ajuste `timescale_storage` en el mismo tamaño, como
   se describió antes, para que el operador y la siguiente aplicación coincidan con lo que hizo.

Verifica antes de darlo por terminado:

- `kubectl -n <espacio de nombres de la instancia> get pvc` muestra la nueva capacidad en `CAPACITY`
  para todos los miembros. Una reclamación que queda con la condición `FileSystemResizePending`
  amplía su sistema de archivos al reiniciarse su pod: elimina el pod, un miembro cada vez, esperando
  a que vuelva a estar listo antes del siguiente, y el primario al final.
- `df -h` dentro del contenedor de la base de datos (`kubectl -n <espacio de nombres de la
  instancia> exec dc-tsdb-1 -c postgres -- df -h /var/lib/postgresql/data`) informa del sistema de
  archivos mayor.
- Las alertas se resuelven al subir la fracción libre: primero `DatabaseVolumeCritical` y
  `DatabaseVolumeAlmostFull`, luego `DatabaseVolumeFillingFast` y `DatabaseVolumeFillsWithinDay`.
  `CNPGClusterNotReady` y `EventStoreRefusingWrites` se resuelven cuando las réplicas en espera han
  reiniciado y `event-management` ha almacenado lo que retenía; `JetStreamDurableFallingBehind` se
  resuelve cuando se ha drenado el retraso en `resolved-events`. En el incidente, el retraso se drenó
  en unos 70 segundos una vez ampliado el volumen y cada evento quedó almacenado exactamente una vez.

## Réplicas y el presupuesto de conexiones de la base de datos {#connections}

El usuario de base de datos de cada instancia está limitado a las conexiones que sus servicios
pueden abrir: un pool completo por cada pod, duplicado para cubrir un despliegue. Una
superposición que sube las réplicas de un área que usa la base de datos relacional, o el pool de
esa área (`functionalAreas.<area>.config.rdbConfiguration.maxOpenConnections`), sube ese límite, y
`dcctl` pide a la base de datos compartida el límite mayor antes de cambiar nada. Si el
presupuesto de conexiones del clúster no puede darlo, la ejecución se detiene sin cambiar nada:
reduce la superposición, o sube el presupuesto volviendo a ejecutar el `dcctl install` con el que se instaló el clúster, añadiendo `--max-connections` con un valor mayor (por ejemplo `dcctl install local --max-connections 1000`, más `--kube-context`, `--ha` o `--compact` si se instaló con ellos). Quitar la
superposición devuelve las conexiones.

## Cambiar o quitar la superposición {#changing}

`--values` en `dcctl upgrade` **sustituye** la superposición registrada por completo; no se
fusiona con ella. Para añadir una clave, ponla en el archivo junto a las que ya estaban. Para
quitar la superposición y devolver la instancia a los valores que calcula `dcctl`:

```bash
dcctl upgrade local my-instance --reset-values
```

`--values` y `--reset-values` no se pueden combinar. `dcctl enable-area` y una actualización sin
ninguno de los dos indicadores conservan la superposición registrada tal como está.

## Ver antes qué cambiaría {#dry-run}

`--dry-run` imprime la diferencia entre la superposición registrada y la que dejaría la ejecución:

```text
  Overlay: changes to the recorded tuning:
    ~ functionalAreas.device-management.replicas: 3 -> 4
    + gogc: 400
    - functionalAreas.device-state.replicas: 2
[dry-run] would record the values overlay in the instance declaration
```

`+` es añadido, `-` eliminado y `~` modificado.

## Dónde se guarda la superposición {#where}

La superposición se guarda en la declaración de la instancia, dentro del clúster, como la
anotación `core.devicechain.io/values-overlay`. Cualquier máquina que llegue al clúster actualiza
con ella; no se guarda nada en un archivo de la máquina que hizo el bootstrap. Destruir la
instancia la elimina.

Quien pueda leer la declaración de la instancia puede leer la superposición. No puede fijar
credenciales, pero el `config` de un área es de formato libre, así que no pongas secretos en él.

## Cuando una actualización rechaza la superposición registrada {#stale}

Una versión nueva puede renombrar un valor o endurecer lo que acepta. Una actualización comprueba
la superposición registrada contra la versión a la que se mueve, antes de cambiar nada, y se
detiene nombrando la clave si ya no encaja. Corrígela con `--values <archivo-corregido>` o quítala
con `--reset-values`.

Si no se puede leer en absoluto la superposición registrada, una actualización sin ninguna de las dos
opciones se detiene en lugar de ejecutarse sin ella; `--values` o `--reset-values` la sustituye.

## Qué hace aplicarla {#rollout}

Una superposición se aplica a través de la misma release que cualquier otro ajuste, así que un
cambio que altera la configuración de un pod o el `config` de un área reinicia los pods de esa
área; los pods en ejecución no lo vuelven a leer. Los ajustes que mueven carga entre servicios,
como el número de réplicas en la ruta de eventos, conviene ensayarlos con `--dry-run` y aplicarlos
cuando la instancia está tranquila.

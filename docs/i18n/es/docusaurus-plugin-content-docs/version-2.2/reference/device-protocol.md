---
sidebar_position: 5
title: Referencia del protocolo de dispositivo
---

# Referencia del protocolo de dispositivo {#device-protocol-reference}

Esta página es la referencia de cada mensaje que un dispositivo intercambia con DeviceChain por MQTT y HTTP: el evento que envía el dispositivo, el comando que recibe y la respuesta que devuelve. Enumera cada campo, qué ocurre con un mensaje que la plataforma rechaza y dónde se puede ver ese rechazo. Para un recorrido guiado, empieza por [Conexión de un dispositivo](../guides/connecting-a-device.md).

Los dispositivos LwM2M y Sparkplug B no usan estos mensajes. Sus pasarelas de protocolo los traducen a la forma interna de la plataforma; consulta [LwM2M](../concepts/lwm2m.md) y [Sparkplug B](../concepts/sparkplug.md).

## Esquemas legibles por máquina {#schemas}

Cada mensaje de esta página se publica como un esquema JSON (draft 2020-12). Úsalos para validar lo que emite el firmware o para generar tipos:

| Esquema | Describe |
| --- | --- |
| [`device-event.schema.json`](pathname:///schema/device/device-event.schema.json) | El [sobre del evento](#device-event) que envía un dispositivo |
| [`measurement-payload.schema.json`](pathname:///schema/device/measurement-payload.schema.json) | El payload de un evento [`Measurement`](#measurement-payload) |
| [`location-payload.schema.json`](pathname:///schema/device/location-payload.schema.json) | El payload de un evento [`Location`](#location-payload) |
| [`alert-payload.schema.json`](pathname:///schema/device/alert-payload.schema.json) | El payload de un evento [`Alert`](#alert-payload) |
| [`new-relationship-payload.schema.json`](pathname:///schema/device/new-relationship-payload.schema.json) | El payload de un evento [`NewRelationship`](#new-relationship-payload) |
| [`command-delivery.schema.json`](pathname:///schema/device/command-delivery.schema.json) | El [comando](#command-delivery) que la plataforma entrega a un dispositivo |
| [`command-response.schema.json`](pathname:///schema/device/command-response.schema.json) | La [respuesta](#command-response) que devuelve un dispositivo |
| [`command-pull.schema.json`](pathname:///schema/device/command-pull.schema.json) | Los comandos que recibe un dispositivo de una [consulta HTTP](../concepts/commands.md#http-command-pull) |
| [`command-pull-response.schema.json`](pathname:///schema/device/command-pull-response.schema.json) | La respuesta que envía un dispositivo en el [canal de consulta HTTP](../concepts/commands.md#http-command-pull) |

La misma lista, con URL absolutas, está bajo `deviceProtocol` en [`/schema/index.json`](pathname:///schema/index.json). El esquema del sobre hace referencia a los esquemas de payload mediante URL relativas, así que un validador que lo cargue por URL los resuelve por sí solo.

Los esquemas se guardan en el repositorio junto al código que decodifica estos mensajes, y una prueba hace fallar la compilación de la plataforma si un campo se renombra, se añade o se elimina en un lado y no en el otro.

Lo que un esquema no puede decir:

- **Los miembros desconocidos se ignoran, no se rechazan.** Un campo opcional mal escrito (`altID` en lugar de `altId` funciona; `alt_id` no) se descarta sin aviso en vez de rechazarse. Un validador al que añadas localmente `additionalProperties: false` lo detecta en las pruebas.
- **"Obligatorio" describe lo que un dispositivo debe enviar, no todo lo que la plataforma rechaza en la entrada.** La mayoría de los campos obligatorios se hacen cumplir, como enumeran las [tablas de rechazos](#rejections). Estos no:
  - `device` puede faltar cuando una credencial autentica el evento; el evento se atribuye al dispositivo de la credencial.
  - Un evento `NewRelationship` sin `payload`, o sin `relationshipType`, `targetType` o `target`, se acepta (HTTP `202`): cada valor ausente se lee como un string vacío, y después el evento falla en la resolución y pasa a dead-letter con el motivo `ApiCallFailed`.
  - Si omites `success`, la plataforma lo interpreta como `false`. Si omites `commandToken`, la respuesta no corresponde a ningún comando. Consulta [Respuestas a comandos](#rejections-command-responses).

## Versionado {#versioning}

Los mensajes no llevan ningún campo de versión. El contrato es el que describen los esquemas publicados con la documentación de tu versión, y un esquema cambia en la misma versión que el código que decodifica su mensaje. Antes de v1.0.0, una versión puede cambiar el contrato, así que compara los esquemas entre la versión que ejecutas y aquella a la que vas a pasar.

## Topics y endpoints {#topics}

El broker de la plataforma es el servidor MQTT integrado en NATS. Un topic MQTT y el subject NATS que lee la plataforma son el mismo nombre, con `/` escrito como `.`:

| Mensaje | Dirección | Topic MQTT | Subject NATS |
| --- | --- | --- | --- |
| [Evento](#device-event) | dispositivo → plataforma | `{instanceId}/{tenant}/devices/{deviceToken}/events` | `{instanceId}.{tenant}.devices.{deviceToken}.events` |
| [Carga útil propia](#raw-payload) | dispositivo → plataforma | `{instanceId}/{tenant}/devices/{deviceToken}/uplink` | `{instanceId}.{tenant}.devices.{deviceToken}.uplink` |
| [Entrega de comando](#command-delivery) | plataforma → dispositivo | `{instanceId}/{tenant}/device-commands/{deviceToken}` | `{instanceId}.{tenant}.device-commands.{deviceToken}` |
| [Respuesta a comando](#command-response) | dispositivo → plataforma | `{instanceId}/{tenant}/command-responses/{deviceToken}` | `{instanceId}.{tenant}.command-responses.{deviceToken}` |
| Mensajes de [configuración](../guides/connecting-a-device.md#reserved-device-topics) y de [actualización](../guides/connecting-a-device.md#over-the-air-updates) | plataforma → dispositivo | `{instanceId}/{tenant}/device-desired/{deviceToken}` | `{instanceId}.{tenant}.device-desired.{deviceToken}` |
| Informes de configuración, actualización e [inventario de eSIM](#esim-inventory) | dispositivo → plataforma | `{instanceId}/{tenant}/device-reports/{deviceToken}` | `{instanceId}.{tenant}.device-reports.{deviceToken}` |

- Un dispositivo solo está autorizado a publicar y suscribirse en los topics que llevan **su propio** token. No puede leer los comandos de otro dispositivo ni publicar como otro dispositivo.
- **Los dispositivos se conectan por MQTT, no por NATS directo.** Una credencial de dispositivo autoriza solo una conexión MQTT: un cliente NATS simple que presente una se rechaza al conectar. La columna de subjects es lo que ve un operador en las herramientas de NATS, no una segunda vía de entrada. La configuración de la conexión (el client id, el usuario `{tenant}:{credentialId}`, TLS) está en [Ajustes de conexión](../guides/connecting-a-device.md#connection-settings).
- Publica los eventos con QoS 0, o con QoS 1 y un [`altId`](#device-event). Las publicaciones QoS 2 se rechazan por defecto y el broker cierra la conexión; consulta [Calidad de servicio](../guides/connecting-a-device.md#quality-of-service).

Un dispositivo que todavía no tiene credencial llega a la plataforma por HTTPS para [registrarse por sí mismo](#self-registration), en `POST /api/device-management/provisioning/{tenant}/register`. Es un endpoint distinto de la ingesta de eventos, servido por `device-management`.

Por **HTTP**, un dispositivo puede enviar eventos (y, donde el operador lo ha activado, una [carga útil propia](#raw-payload)). Haz `POST` del mismo [cuerpo de evento](#device-event) a `/{instanceId}/{tenant}/events` en el servicio `event-sources` (puerto 8081). Para recibir comandos, establece el `commandChannel` del tipo de dispositivo en `HTTP_PULL`; el dispositivo consulta entonces los comandos y envía confirmaciones y respuestas al mismo listener. Consulta [Consulta de comandos por HTTP](../concepts/commands.md#http-command-pull) para ver los endpoints y la autenticación. La configuración y las asignaciones de actualización gestionadas siguen usando los canales desired/reports de MQTT; la consulta de comandos por HTTP no las transporta.

### El espacio de nombres de pasarela {#gateway-namespace}

Una pasarela (el [agente de borde](../deployment/edge-services.md#gateway-identity) es una) es un dispositivo que publica por otros dispositivos. Lo hace en su propio espacio de nombres:

| Mensaje | Dirección | Topic MQTT |
| --- | --- | --- |
| [Evento](#device-event) de un dispositivo tras la pasarela | pasarela → plataforma | `{instanceId}/{tenant}/gateways/{gatewayToken}/devices/{deviceToken}/events` |
| [Comando](#command-delivery) para un dispositivo tras la pasarela | plataforma → pasarela | `{instanceId}/{tenant}/gateways/{gatewayToken}/devices/{deviceToken}/agent-commands` |
| [Respuesta al comando](#command-response) de ese dispositivo | pasarela → plataforma | `{instanceId}/{tenant}/gateways/{gatewayToken}/devices/{deviceToken}/responses` |
| [Configuración](../guides/connecting-a-device.md#reserved-device-topics) para ese dispositivo, en un sobre de pasarela (vista previa) | plataforma → pasarela | `{instanceId}/{tenant}/gateways/{gatewayToken}/devices/{deviceToken}/desired` |
| Informes de configuración de ese dispositivo, en un sobre de pasarela (vista previa) | pasarela → plataforma | `{instanceId}/{tenant}/gateways/{gatewayToken}/devices/{deviceToken}/reports` |
| Aviso de que se rechazó un evento | plataforma → pasarela | `{instanceId}/{tenant}/gateways/{gatewayToken}/notices` |
| Aceptación de eventos que la plataforma ya tiene | plataforma → pasarela | `{instanceId}/{tenant}/gateways/{gatewayToken}/accepts` |

- Un comando en el espacio de nombres de la pasarela es la [entrega de comando](#command-delivery) habitual con campos opcionales para la pasarela: `expiresAt`, cuándo termina el comando; `storeId`, el almacén de la pasarela al que pertenece el comando, y una pasarela con otro almacén no debe entregarlo; `deviceIncarnation`, una cadena decimal que crece cuando el token pasa a otro dispositivo; y `repeated`, `true` en un comando enviado de nuevo. Dos veces el mismo `dispatchNonce` es el mismo comando: la pasarela no debe entregarlo otra vez al dispositivo. Una pasarela recibe comandos solo después de que su informe `edge.status` haya indicado `commandsEnabled` y su `storeId`. (Vista previa)
- Una pasarela está autorizada a publicar solo bajo su token **propio**, con cualquier token hijo tras `devices/`, y a suscribirse solo a sus propios avisos y aceptaciones y a los topics `agent-commands` y `desired` bajo su propio token. No puede publicar en el espacio de nombres de otra pasarela ni de otro tenant, ni en el topic propio de un hijo. La concesión tiene el mismo tamaño sea cual sea el número de dispositivos que representa la pasarela, y la tiene cada dispositivo, así que asignar un primer dispositivo a una pasarela no requiere reconexión.
- La plataforma acepta un evento solo si el dispositivo nombrado en el topic existe, está **asignado a esa pasarela** y la pasarela está habilitada. En caso contrario rechaza el evento con el motivo `NotGatewayChild` ([más abajo](#rejections-after-acceptance)) y envía un aviso a la pasarela. El broker confirma la publicación en ambos casos, porque MQTT 3.1.1 no puede rechazar una.
- La identidad es el topic más la asignación. El cuerpo no lleva ninguna: se rechaza un evento de este espacio de nombres que lleve `credentialType`, `credentialId` o `credentialSecret`, y también un `device` del cuerpo que nombre a otro dispositivo. El evento se atribuye al hijo, y el evento resuelto lleva además el token de la pasarela.
- Un aviso es `{"altId", "device", "reason"}`. Además de `not_gateway_child`, el motivo `over_ceiling` significa que la plataforma recibió el evento y lo descartó porque el tenant superaba su límite de ingesta; el evento no se almacenó y se puede enviar de nuevo sin riesgo. Una aceptación es `{"altIds": [...]}`: las claves de idempotencia de los eventos que ya están almacenados de forma duradera en un stream de la plataforma, agrupadas. Ambos son de mejor esfuerzo y no llevan carga. Una pasarela que elimina un evento almacenado debe hacerlo con la aceptación, no con la confirmación del broker; la que nunca la recibe reenvía el evento con el mismo `altId`, y la plataforma lo almacena una sola vez.
- Un aviso es un objeto JSON, `{"altId": "...", "device": "...", "reason": "not_gateway_child"}`. No lleva carga y no se almacena, así que una pasarela que estaba desconectada cuando se envió no lo recibe. El registro de un rechazo es el flujo `failed-events`.
- La carga en `desired` y `reports` no es el mensaje propio del dispositivo, sino un sobre de pasarela: un objeto JSON con `v`, `sessionId`, `assignmentId`, `attemptId` y `message`, el mensaje del dispositivo en base64. El [agente de borde](../deployment/edge-services.md#gateway-identity) se encarga de él; los dispositivos que hay detrás usan los topics de dispositivo habituales.
- La concesión también cubre la suscripción a `commands` bajo el espacio de nombres, pero nada se envía allí.

## Inventario de eSIM {#esim-inventory}

Espere a que se actualicen todas las réplicas, vuelva a conectar el dispositivo y publique la instantánea directamente por MQTT. Un consumidor de la versión 1.18 confirma el mensaje sin registrar el inventario. Vuelva a enviar los informes enviados durante el despliegue.

El dispositivo publica en `{instanceId}/{tenant}/device-reports/{deviceToken}`. Puedes usar `replaceDevice` cuando la instancia y el tenant superen las comprobaciones de preparación. Tras una sustitución, los informes en el tema habitual se rechazan con el motivo `replaced_unit` hasta que ya no puede quedar abierta ninguna sesión de la unidad retirada.

- **Publicar en el tema con el ID de la sustitución.** Use el valor decimal de `replacement.id` de la sustitución ya completada y publique los informes de eSIM en `{instanceId}/{tenant}/device-reports/{deviceToken}~{replacementId}`, por ejemplo `dc/acme/device-reports/modem~42`. El broker solo autoriza ese tema para las sesiones de esa unidad, así que su primer informe se registra de inmediato, sea cual sea la hora de los relojes. Conserve el ID de la última sustitución al rotar las credenciales. Los informes de configuración y de actualización también se aceptan en este tema.
- **O mantener el tema habitual, que vuelve a contar 13 horas después de la sustitución.** Un informe publicado después se registra si el broker puede demostrar cuándo se publicó. Una publicación con QoS 2 no puede demostrarlo, porque una sesión posterior con el mismo ID de cliente puede liberarla, así que los informes con QoS 2 en el tema habitual se rechazan siempre tras una sustitución: publique con QoS 0 o 1, o use el tema con el ID. Un firmware que solo informa cuando cambia su inventario puede haber enviado su único informe dentro de esas 13 horas: haga que vuelva a informar después, o use el tema con el ID.
- Si se vuelve a habilitar una credencial de la unidad retirada, sus sesiones conservan los temas habituales, pero nunca el que lleva el ID de la sustitución, y los informes en el tema habitual se rechazan mientras esté habilitada. Las 13 horas cuentan entonces desde que la última de esas credenciales se deshabilita, se elimina o se traslada a otro dispositivo. Una credencial trasladada a otro dispositivo y devuelta cuenta desde entonces como propia del dispositivo.
- Un operador autorizado puede registrar el inventario con `seedDeviceEsim`. El primer informe de la unidad nueva sustituye esos datos. La hora de registro en el broker ordena los informes posteriores.

```json
{
  "v": 1,
  "kind": "esim.inventory",
  "credentials": {
    "eid": "89049032123451234512345678901235",
    "iccid": "8947010000123456784",
    "activeProfile": "Metering",
    "connectivityProvider": "Example Mobile"
  }
}
```

Envíe un único objeto JSON de hasta 4096 bytes. Use las claves exactas del ejemplo, respetando las mayúsculas y minúsculas, sin duplicados ni campos adicionales. El objeto `credentials` solo contiene datos de inventario. Nunca incluya contraseñas, códigos de activación ni el token del dispositivo.

- Incluya al menos un identificador como cadena. El EID tiene 32 dígitos decimales, y los dos últimos son de control (el número completo deja resto 1 al dividirlo entre 97). El ICCID tiene de 18 a 20 dígitos decimales, incluido el dígito de control de Luhn. Puede completar un ICCID más corto a la derecha con `F` o `f` hasta llegar a 20 caracteres. La plataforma elimina el relleno.
- Las dos etiquetas son cadenas opcionales de 1 a 128 caracteres, sin espacios al principio ni al final, sin NUL y con menos de 18 caracteres numéricos de cualquier escritura (cuentan también los dígitos arábigo-índicos, no solo 0–9). Omita los campos desconocidos en vez de enviar cadenas vacías o `null`.
- El primer informe del dispositivo en el tema con el ID de sustitución reemplaza la instantánea que haya introducido el operador, incluso si el informe es anterior. Si se adelanta más de cinco minutos, la plataforma usa la hora de la base de datos. Para los demás informes, el orden lo determina la hora en que el broker registra el mensaje. Solo una instantánea estrictamente más reciente sustituye a la anterior y borra los campos omitidos; una con el mismo microsegundo que la almacenada pierde, de modo que se conserva la primera en llegar. Una instantánea con más de cinco minutos de adelanto respecto al reloj de la plataforma se rechaza y pasa a la cola de mensajes fallidos, así que mantén el broker y la plataforma en la misma fuente de hora. Se rechaza un identificador que ya pertenezca a otro dispositivo del tenant. Informar del inventario nunca cambia el perfil activo.

## Evento de dispositivo {#device-event}

Un objeto JSON por mensaje MQTT o petición HTTP. Un mensaje es un evento.

| Campo | Tipo | Obligatorio | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `device` | string | sí¹ | El token del dispositivo que envía el evento. En MQTT debe coincidir con el `{deviceToken}` del topic. Cuando una credencial autentica el evento, debe nombrar al dispositivo de esa credencial. | `"sensor-001"` |
| `eventType` | string | sí | `Measurement`, `Location`, `Alert` o `NewRelationship`, distinguiendo mayúsculas. Selecciona la forma del payload. | `"Measurement"` |
| `payload` | object | sí | El contenido del evento. Su forma depende de `eventType`; consulta [Payloads](#payloads). | `{"entries":[…]}` |
| `occurredTime` | string, RFC 3339 | no | Cuándo ocurrió el evento. Si se omite, el evento se fecha cuando la plataforma recibió el mensaje. | `"2026-08-09T12:00:00.125Z"` |
| `altId` | string | no | Clave de idempotencia elegida por el dispositivo. Se omite una nueva entrega que coincida en tenant, dispositivo identificado, `altId` y `occurredTime` del sobre, con el tiempo comparado con precisión de microsegundos. Consulta [duplicados](#altid). | `"sensor-001-4417"` |
| `relationship` | string | no | Se acepta, se transporta por la cadena de proceso y **no se usa**. La plataforma registra en el evento todas las relaciones con seguimiento del dispositivo, diga lo que diga este campo. No dependas de él. | — |
| `credentialType` | string | HTTP: ver abajo. MQTT: nunca | `ACCESS_TOKEN` o `MQTT_BASIC`. Junto con `credentialId`, autentica el evento. | `"ACCESS_TOKEN"` |
| `credentialId` | string | HTTP: ver abajo. MQTT: nunca | Para `ACCESS_TOKEN`, el propio token. Para `MQTT_BASIC`, el nombre de usuario, sin el prefijo `{tenant}:` que usa la conexión MQTT. | `"5f98…98b2"` |
| `credentialSecret` | string | HTTP, solo `MQTT_BASIC`. MQTT: nunca | La contraseña de `MQTT_BASIC`. | |

¹ Incluye `device` en los eventos MQTT directos y en el endpoint HTTPS con certificado de cliente. En el endpoint HTTP habitual puedes omitirlo si una credencial del cuerpo identifica al dispositivo.

**La credencial, por MQTT.** No la envíes. En el broker MQTT de la plataforma el dispositivo se autentica al conectarse y el topic nombra al dispositivo, así que `credentialType`, `credentialId` y `credentialSecret` deben estar ausentes: un evento que lleve cualquiera de ellos se rechaza (consulta la [tabla de rechazos](#rejections-at-the-door)). Considera expuesta la credencial de un dispositivo que lo haya hecho y rótala. Un broker que operas tú y conectas como fuente MQTT externa no autentica dispositivos para la plataforma, así que sus eventos siguen llevando la credencial, como por HTTP.

**La credencial, por HTTP.** En el endpoint HTTPS con certificado de cliente, envía `device` y omite los campos de credenciales del cuerpo. En el endpoint habitual, el modo de autenticación de dispositivos por defecto es `required`: un evento sin credencial se rechaza (consulta la [tabla de rechazos](#rejections)). Omite la credencial solo en una instancia configurada como `optional` o `disabled`. La plataforma solo lee la credencial cuando están presentes `credentialType` y un `credentialId` no vacío. Consulta [Credenciales de dispositivo](../guides/device-credentials.md).

**Marcas de tiempo.** Todo `occurredTime`, en el sobre o en una entrada, es RFC 3339. La plataforma rechaza uno que no lo sea, uno igual a `0001-01-01T00:00:00Z` (reservado para indicar "no se informó ninguna hora") y uno anterior en más de **366 días** al momento en que la plataforma recibió el mensaje. Una hora muy por delante del reloj de la plataforma se almacena en un tope en lugar de rechazarse; consulta [Relojes adelantados](../guides/connecting-a-device.md#clocks-that-run-ahead).

### `altId` y duplicados {#altid}

La entrega al menos una vez (MQTT QoS 1, un reintento HTTP tras un `503`) puede entregar un evento dos veces. Sin `altId`, se almacenan las dos copias. Con él, la segunda se omite:

- Deben coincidir el tenant, el dispositivo identificado, el `altId` y el `occurredTime` del sobre, con el tiempo comparado con precisión de microsegundos. Solo cuenta la hora del sobre.
- Envía un `occurredTime` en el sobre. Si lo omites, se asigna a cada copia la hora de llegada y pueden almacenarse ambas.
- Se omite un evento con la misma clave aunque su contenido sea distinto. Dos dispositivos pueden reutilizar el mismo `altId` a la misma hora.

### Payloads {#payloads}

Los payloads `Measurement`, `Location` y `Alert` envuelven su contenido en un array `entries`. Una entrada es una lectura en un instante, y cada entrada puede llevar su propio `occurredTime`; una entrada sin él toma el del sobre. Un payload sin entradas, o con su contenido colocado directamente bajo `payload`, se rechaza.

Un evento lleva **como máximo 256 lecturas**, en ambos transportes. Una lectura es una clave de medición, o una entrada de ubicación o de alerta. Un mensaje que supera el límite se rechaza entero, nunca se recorta.

#### Measurement {#measurement-payload}

| Campo | Tipo | Obligatorio | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `entries` | array | sí | Las muestras. Al menos una. | |
| `entries[].measurements` | objeto de string → **string** | sí | Nombre de métrica a valor. Cada valor es un **string** JSON: `"21.5"`, no `21.5`. Un número sin comillas hace fallar todo el mensaje. Al menos una métrica. | `{"temperature":"21.5"}` |
| `entries[].occurredTime` | string, RFC 3339 | no | El instante de esta muestra. | |

#### Location {#location-payload}

Cada campo de ubicación es un **string** JSON, incluidos los numéricos. Cada uno debe interpretarse como un número finito dentro de su rango, salvo `verticalAccuracy`, que se ignora si no lo es.

| Campo | Tipo | Obligatorio | Significado | Rango |
| --- | --- | --- | --- | --- |
| `entries` | array | sí | Las posiciones. Al menos una. | |
| `entries[].latitude` | string | sí | Grados decimales WGS84 | −90 a 90 |
| `entries[].longitude` | string | sí | Grados decimales WGS84 | −180 a 180 |
| `entries[].elevation` | string | no | Metros sobre el **elipsoide** WGS84, no sobre el nivel medio del mar | magnitud ≤ 99999999 |
| `entries[].accuracy` | string | no | Precisión horizontal, metros | 0 a 99999999 |
| `entries[].verticalAccuracy` | string | no | Margen de error de `elevation`, metros. Se guarda solo con la última posición conocida, no en el historial de ubicaciones | 0 a 99999999; cualquier otro valor cuenta como no enviado y la posición se conserva |
| `entries[].speed` | string | no | Metros por segundo | 0 a 99999999 |
| `entries[].heading` | string | no | Grados en sentido horario desde el norte verdadero | desde 0 hasta 360 sin incluirlo; 359.99995 o más se rechaza |
| `entries[].occurredTime` | string, RFC 3339 | no | El instante de esta posición | |

El nombre `local` está reservado en una entrada de ubicación para una posición en un [marco local](../concepts/geofencing.md#local-frames). Hoy se ignora, como cualquier miembro desconocido; no lo uses para tus propios datos.

#### Alert {#alert-payload}

| Campo | Tipo | Obligatorio | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `entries` | array | sí | Las alertas. Al menos una. | |
| `entries[].type` | string | sí | El clasificador por el que enrutan las políticas de notificación, las reglas y los filtros de la consola. Vacío se rechaza. | `"overheat"` |
| `entries[].level` | **integer** | no | Gravedad, un entero JSON sin comillas de 0 a 2147483647. Un nivel entre comillas hace fallar todo el mensaje. Si se omite, es 0. | `5` |
| `entries[].message` | string | no | Texto legible. | `"coolant over limit"` |
| `entries[].source` | string | no | Qué parte del dispositivo la generó. | `"ecu"` |
| `entries[].occurredTime` | string, RFC 3339 | no | El instante de esta alerta. | |

#### NewRelationship {#new-relationship-payload}

Cuando se crea la relación, su evento se conserva en el historial de eventos como un sobre con sus anclajes.

**Se rechaza marcar un tipo de relación como rastreado mientras existan relaciones de ese tipo creadas por dispositivos.** `updateEntityRelationshipType` rechaza marcar el tipo como rastreado mientras existan relaciones de ese tipo creadas por los propios dispositivos, porque pasarían a otorgar propiedad en ese momento; el rechazo las identifica. Elimínelas y después marque el tipo como rastreado.

Crea una relación desde el dispositivo emisor hacia otra entidad del mismo tenant. Este payload no tiene array `entries`, y sus tres claves se leen por su nombre exacto, así que las mayúsculas importan. Una clave ausente no se rechaza al decodificar el mensaje: se lee como un string vacío, y el evento falla después en la resolución, como en los casos siguientes.

Un dispositivo no puede crear relaciones de propiedad ni de contención: un `NewRelationship` que nombre un tipo con seguimiento (incluido `assigned` y cualquier tipo del tenant marcado con seguimiento) o el tipo integrado `contains` se rechaza y se registra en `failed-events` con motivo `Invalid` en su primera entrega, sin reintentos. Asigna los dispositivos con un código de reclamación o la mutación `createEntityRelationship`. Los tipos sin seguimiento, incluido `member`, funcionan como antes.

| Campo | Tipo | Obligatorio | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `relationshipType` | string | sí | El token del tipo de relación: uno definido en el tenant, o uno de los tipos reservados de la plataforma, que se crean en su primer uso. | `"member"` |
| `targetType` | string | sí | `device`, `asset`, `area`, `customer` o `group`. | `"group"` |
| `target` | string | sí | El token de la entidad de destino. | `"building-7-sensors"` |

Una relación que la plataforma no puede crear (un tipo de destino desconocido, un destino que no existe, un tipo de relación desconocido) no se crea. Como cualquier evento que no se puede resolver, se reintenta y después pasa a dead-letter.

## La carga útil propia de un dispositivo {#raw-payload}

Un dispositivo que no puede enviar el [JSON de evento](#device-event), porque publica una trama binaria compacta o un JSON con una forma propia, puede publicar esa carga útil tal cual y hacer que el [decodificador](../guides/payload-decoders.md) del perfil de su tipo de dispositivo la convierta en eventos. El decodificador es el que se redacta en la pestaña **Decodificador** de la consola; el mismo decodificador sirve a una [integración de entrada](../guides/inbound-integrations.md) y a la conexión propia de un dispositivo.

Publica los bytes, sin envoltorio, en el topic de carga útil propia del dispositivo:

| | |
| --- | --- |
| Topic MQTT | `{instanceId}/{tenant}/devices/{deviceToken}/uplink` |
| Subject NATS | `{instanceId}.{tenant}.devices.{deviceToken}.uplink` |
| Cuerpo | La carga útil del dispositivo, tal cual. Hasta 1 MiB; un decodificador que lee la trama admite como máximo 4 KiB de ella, y uno que lee JSON, como máximo 64 KiB. |
| QoS | 0 o 1, como en los [eventos](#topics). |

- **El topic es la activación.** Un mensaje en el topic `events` nunca lo lee un decodificador de perfil, y nada se elige por el aspecto de un cuerpo. Un dispositivo usa su decodificador publicando aquí.
- **El operador concede el topic.** Está desactivado salvo que se establezca `infrastructure.nats.mqttDeviceUplinks`. Mientras lo está, el broker rechaza una publicación en este topic, igual que en cualquier topic para el que el dispositivo no está autorizado. Con `dcctl`, pasa `--mqtt-device-uplinks` a `dcctl upgrade` (o a `dcctl bootstrap`); `--mqtt-device-uplinks=false` lo desactiva. La elección se registra en la instancia y las actualizaciones posteriores la conservan. La clave `instance.config.infrastructure.nats.mqttDeviceUplinks` de la superposición `--values` sigue funcionando; una elección registrada con la bandera tiene prioridad sobre la clave de la superposición; cámbiala con la bandera. Se rechaza un valor de superposición que entre en conflicto. Un dispositivo recibe la concesión la próxima vez que se conecta, así que activar el ajuste llega a una flota a medida que sus dispositivos se reconectan, y **desactivarlo** surte efecto del mismo modo: un dispositivo ya conectado conserva su concesión hasta que se reconecta o caduca el token de su sesión.
- **El topic es la identidad.** Como en los eventos, el dispositivo se autentica al conectarse y solo puede publicar en el topic que lleva **su propio** token, de modo que nunca se puede hacer decodificar una carga útil como la de otro dispositivo. No envíes ninguna credencial: la carga útil no es un envoltorio y no tiene dónde llevarla. El [modo de autenticación](../guides/device-credentials.md) de dispositivos se aplica igual que a los eventos.
- **Qué lee el decodificador.** Si el decodificador lee una trama, los bytes son su entrada. Si lee JSON y la carga útil empieza por `{`, además se analiza como objeto JSON (de hasta 32 niveles de profundidad) y el decodificador lee ese objeto; una carga útil que empieza como un objeto y no lo es se transporta como trama, y un decodificador que necesita el JSON registra entonces `missing_input`.
- **Límites.** Una carga útil cuenta contra los límites de ingesta del inquilino como un evento: una vez como mensaje y, después, por las lecturas que el decodificador puede producir, como lecturas (al menos las lecturas máximas del decodificador, más para un decodificador costoso, nunca más de 256).

MQTT no puede responder a un dispositivo, así que una carga útil que la plataforma no puede transportar se registra para un operador y el dispositivo no se entera:

| Condición | Resultado | Dónde lo ve un operador |
| --- | --- | --- |
| El tipo del dispositivo no tiene decodificador, o ningún dispositivo tiene este token | Se encamina a `failed-decode` con el motivo; nunca se lee como un evento | `total_msg_failed_decode`; `device_uplink_messages_total` por `result` (`no_decoder`, `unauthorized`) |
| La carga útil supera un límite que permite la entrada del decodificador | Se encamina a `failed-decode` | `total_msg_failed_decode`; `device_uplink_messages_total` con `result="too_large"` |
| El inquilino supera su límite de ingesta, por mensajes o por lecturas | Se confirma y luego se **descarta** | `total_msg_rate_limited`, `total_msg_reading_limited` |
| No se puede consultar a device-management, o la canalización aplica contrapresión | No se rechaza: espera en el stream de captura y se vuelve a ofrecer | `result="plan_unavailable"` o `"backpressure"` |
| El decodificador se ejecuta y falla (una salida rechazada, `missing_input`) | Se registra como `DECODE_FAILED` en `failed-events` hasta alcanzar el límite de registros del tipo de dispositivo. Mientras se supere ese límite, los fallos se cuentan como suprimidos. | la salud del decodificador en la consola |
| Decodificada | Se almacenan los eventos que produce el decodificador | `result="accepted"` |

:::caution Actívalo después de la actualización, no durante
Activa `mqttDeviceUplinks` solo cuando todas las réplicas de `event-sources` y de `device-management` ejecuten una versión que conozca el topic, en una actualización aparte, una vez instalada la versión. Con el ajuste desactivado el stream de captura es exactamente el que declaraban las versiones anteriores; la actualización que lo activa añade el topic al stream, y una réplica de `event-sources` anterior a esta versión que se reinicie después se detiene al arrancar con un error de desajuste del stream. Una que ya esté en ejecución leería un mensaje así y lo descartaría por ajeno, y una réplica de `device-management` anterior rechaza el uplink que produce la nueva, de modo que una carga útil publicada mientras conviven las dos podría perderse.
:::

**Por HTTP**, la misma capacidad es `POST /{instanceId}/{tenant}/devices/{deviceToken}/uplink` en el servicio `event-sources`. El dispositivo presenta su propia credencial en cabeceras (`Authorization: Bearer <token>`, o `X-DeviceChain-Credential-Type`, `-Id` y `-Secret`), porque un cuerpo binario no tiene dónde llevarla, y la ruta responde `401` sin ella. Existe solo cuando el operador establece `httpIngest.deviceUplinks` en `event-sources`; si no, responde `404`.

| HTTP | Respuesta |
| --- | --- |
| `429` | Las solicitudes desde esta dirección de origen superan el límite. `Retry-After` indica cuándo reintentar. |
| `503` | Mientras se intenta adivinar la credencial de este dispositivo, todas sus cargas útiles HTTP, incluidas las que presentan la credencial correcta, reciben `503` con `Retry-After` hasta que termina la pausa (como máximo 60 segundos cada vez). |

**Las contraseñas incorrectas de dispositivo cuentan una sola vez, lleguen por donde lleguen.** Una contraseña incorrecta presentada en la ruta HTTP de cargas útiles del dispositivo ahora cuenta para la misma pausa por credencial que una contraseña MQTT incorrecta, en todas las réplicas, por lo que ya no se pueden repartir los intentos entre ambas vías para duplicarlos. Mientras una credencial está en pausa, una carga útil HTTP que la usa recibe `503` con `Retry-After` y una conexión MQTT que la usa se rechaza, como antes.

## Entrega de comando {#command-delivery}

Lo que un dispositivo recibe en su topic `device-commands`, una vez por cada despacho de un comando. La entrega es **solo en vivo**: un dispositivo que no está conectado y suscrito cuando se publica el comando no lo recibe, y la plataforma no se entera en ningún caso. Consulta [Recepción de comandos](../guides/connecting-a-device.md#receiving-commands).

| Campo | Tipo | Siempre presente | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `token` | string | sí | El token **del comando**. Identifica el comando, no el dispositivo. Devuélvelo como `commandToken`. | `"6f1c0f8e-…"` |
| `deviceToken` | string | sí | El dispositivo al que va dirigido el comando: siempre el dispositivo en cuyo topic llegó. | `"sensor-001"` |
| `name` | string | sí | La clave del comando. Cuando el perfil del dispositivo declara un vocabulario de comandos, uno de sus comandos publicados. | `"reboot"` |
| `dispatchNonce` | string | sí | Nombra este despacho del comando. Es opaco: no lo interpretes. Repítelo en la respuesta. Si el mismo comando vuelve a llegar, responde con el nonce de la entrega más reciente. | `"0f6f4a2c-…"` |
| `payload` | cualquier valor JSON | no | Los parámetros del comando, tal como se emitieron. Ya validados contra el esquema de parámetros del comando cuando el perfil declara uno. Ausente cuando el comando se emitió sin parámetros. | `{"delaySeconds":5}` |

## Respuesta a comando {#command-response}

Lo que un dispositivo publica en su topic `command-responses` para cerrar un comando. La plataforma toma el dispositivo que responde del **topic**, nunca del cuerpo.

| Campo | Tipo | Obligatorio | Significado | Ejemplo |
| --- | --- | --- | --- | --- |
| `commandToken` | string | sí | El `token` de la entrega a la que se responde: el token del comando, no el del dispositivo. | `"6f1c0f8e-…"` |
| `dispatchNonce` | string | sí | El `dispatchNonce` de la entrega a la que se responde. | `"0f6f4a2c-…"` |
| `success` | boolean | sí | Con `true`, el resultado es `SUCCESSFUL`. Con `false` o si omites `success`, consulta `reach` más abajo para distinguir entre `FAILED` y `TIMEOUT`. | `true` |
| `payload` | cualquier valor JSON | no | Los datos de resultado del comando, almacenados con el comando y devueltos por la API. Un string se almacena como su texto; un objeto, array, número o booleano se almacena como ese valor JSON, tal cual se envió, de modo que un dispositivo puede devolver datos estructurados directamente. Si se omite o es `null`, el comando no tiene payload de respuesta. | `"rebooting in 5s"` o `{"level":3}` |
| `error` | string | no | Por qué falló el comando. Solo se almacena cuando `success` es `false`; se ignora cuando es `true`. | `"actuator jammed"` |
| `reach` | string | no | Para una pasarela o adaptador de protocolo que responde en nombre de un dispositivo; un dispositivo que informa su propio resultado lo omite. Solo se lee cuando `success` es `false`. `"UNANSWERED"`: el comando se puso en el canal y no volvió nada, así que se resuelve como `TIMEOUT`. `"UNSENT"`: el adaptador lo rechazó antes de que llegara al dispositivo, así que se resuelve como `FAILED` y se registra como nunca entregado. Omitido, un fallo es la respuesta del propio dispositivo. Un valor no reconocido se trata como `"UNANSWERED"`. | `"UNANSWERED"` |

```json
{"commandToken":"6f1c0f8e-6d1e-4a1a-9a3f-1f2b0d0a5c11","dispatchNonce":"0f6f4a2c-9b71-4d0e-8a5b-3c2d1e0f7a94","success":false,"error":"actuator jammed"}
```

## Autorregistro {#self-registration}

Un dispositivo que todavía no tiene credencial puede registrarse por sí mismo, por HTTPS, con una **clave y un secreto de aprovisionamiento** compartidos por toda la flota, tomados de un [perfil de aprovisionamiento](../guides/device-self-registration.md). El dispositivo inventa su propia credencial, la envía una sola vez y la plataforma responde con el token del dispositivo y su id de cliente MQTT. La plataforma conserva solo un resumen (digest) de la credencial, y ninguna respuesta contiene un secreto.

```text
POST /api/device-management/provisioning/{tenant}/register
```

- **Solo HTTPS.** La petición lleva el secreto de aprovisionamiento en el cuerpo. No existe el registro por MQTT con un secreto. Un dispositivo que tiene un certificado de cliente puede registrarse cuando se conecta por primera vez por MQTT, mediante un [perfil de certificado](../guides/device-x509.md#registration), que no tiene secreto de aprovisionamiento y no usa este endpoint.
- **Necesita el ingress de la API de la instancia**, que enruta `/api/<area>` a los servicios y elimina el prefijo. Con `ingress.enabled: false` la ruta no tiene ningún camino público. [`dcctl device register`](./dcctl.md#dcctl-device-register) usa el mismo host `--server` que los demás comandos.
- **No hay cabecera `Authorization`.** La clave y el secreto de aprovisionamiento del cuerpo son la autenticación.

### Petición {#self-registration-request}

`Content-Type: application/json`, de **8 KiB** como máximo. Un campo que el esquema no define se rechaza, de modo que un campo mal escrito falla en lugar de registrar el dispositivo sin él.

```json
{
  "provisionKey": "acme-sensors-2026",
  "provisionSecret": "<shown once when the profile was created or rotated>",
  "externalId": "SN-000123",
  "credentialSecret": "<the device's own credential, 22 to 256 base64url characters>",
  "name": "optional",
  "metadata": { "optional": "object" }
}
```

| Campo | Obligatorio | Reglas |
| --- | :---: | --- |
| `provisionKey`, `provisionSecret` | sí | De 1 a 256 bytes cada uno. El secreto es el que el servidor generó para el perfil. |
| `externalId` | sí | El número de serie u otro id del dispositivo, de 1 a 256 caracteres. Es como la plataforma encuentra el dispositivo. |
| `credentialSecret` | sí | El material de credencial propio del dispositivo, que pasa a ser su token de acceso. **base64url** (letras, dígitos, `-` y `_`, sin relleno), **de 22 a 256 caracteres**. Genera 32 bytes aleatorios y codifícalos (43 caracteres). |
| `name` | no | Como máximo 128 caracteres. Solo se usa cuando esta petición crea el dispositivo. |
| `metadata` | no | Un objeto JSON. Solo se usa cuando esta petición crea el dispositivo. |

**Genera la credencial en el dispositivo y guárdala antes de enviar la petición.** La plataforma no puede devolverla. Así, una petición cuya respuesta se perdió se puede repetir sin riesgo con el mismo material: se reconoce como una repetición y se responde `200`, en lugar de rechazarse como un segundo dispositivo.

### Respuesta {#self-registration-response}

`201` cuando la petición creó el dispositivo, `200` cuando adoptó uno existente o reconoció una repetición. El cuerpo es el mismo en los tres casos y no contiene nada secreto:

```json
{
  "outcome": "CREATED",
  "tenant": "acme",
  "deviceToken": "pv-SN-000123-06e08144e3e8",
  "externalId": "SN-000123",
  "credentialType": "ACCESS_TOKEN",
  "mqtt": { "clientId": "<instanceId>:acme:pv-SN-000123-06e08144e3e8" }
}
```

| `outcome` | Estado | Significado |
| --- | :---: | --- |
| `CREATED` | `201` | El dispositivo no existía. El perfil (estrategia `ALLOW_NEW`) lo creó, del tipo de dispositivo del perfil y reservado para el perfil, con la credencial. El token del dispositivo se deriva del id externo y empieza por `pv-`. |
| `ADOPTED` | `200` | El dispositivo ya existía, estaba reservado para este perfil y no tenía credencial. Se le dio esta. |
| `REPLAYED` | `200` | El dispositivo ya tiene la credencial de este perfil y la petición presentó el mismo material. No se escribió nada. |

Conéctate con el id de cliente de la respuesta y el nombre de usuario MQTT `{tenant}:{credentialSecret}` sin contraseña, como en [Ajustes de conexión](../guides/connecting-a-device.md#connection-settings). La respuesta no repite la credencial.

### Qué decide la respuesta {#self-registration-decision}

Todo rechazo se decide antes de escribir nada. Un dispositivo que la plataforma ya conoce se juzga con estos pasos, en orden, y el primero que coincide es la respuesta:

| Paso | Condición | Respuesta |
| :---: | --- | --- |
| 1 | El dispositivo está deshabilitado. | `403 DEVICE_DISABLED` |
| 2 | Su tipo de dispositivo no es el del perfil. | `409 DEVICE_TYPE_MISMATCH` |
| 3 | No está reservado para este perfil. | `409 DEVICE_NOT_EARMARKED` |
| 4 | La credencial de este perfil en él se deshabilitó o ha caducado. | `409 ALREADY_PROVISIONED`, con el mensaje «the device's credential was revoked; an operator must reset its provisioning» |
| 5 | Tiene la credencial vigente de este perfil y el material coincide. | `200 REPLAYED` |
| 6 | Tiene la credencial vigente de este perfil y el material difiere, o tiene cualquier otra credencial. | `409 ALREADY_PROVISIONED` |
| 7 | No tiene credencial y el perfil ya ha registrado tantos dispositivos como su `maxDevices`. | `422 LIMIT_EXCEEDED` |
| 8 | En cualquier otro caso. | `200 ADOPTED` |

Un dispositivo que la plataforma no conoce (ningún dispositivo activo tiene este `externalId`) se crea con la estrategia `ALLOW_NEW` (`422 LIMIT_EXCEEDED` en el tope) y se rechaza con `404 DEVICE_NOT_REGISTERED` con `CHECK_PRE_PROVISIONED`. Ninguna estrategia adopta nunca un dispositivo que no se reservó para el perfil: un dispositivo creado por un operador solo lo toma un perfil al que alguien lo apuntó, y eso es [reservar](../guides/device-self-registration.md#earmarking).

### Errores {#self-registration-errors}

Un error responde `{ "code": "...", "message": "..." }`. El conjunto de códigos es cerrado. Un `429`, y un `503` por falta de capacidad, llevan además `Retry-After`, en segundos. Un mensaje nunca contiene un secreto y nunca dice qué parte de la autenticación falló.

| Estado | `code` | Cuándo |
| :---: | --- | --- |
| `400` | `INVALID_VALUE` | El inquilino de la ruta no es un token válido; el cuerpo no es un único objeto JSON o lleva un campo no definido; un campo está fuera de rango (el mensaje nombra el campo, nunca su valor). |
| `401` | `PROVISIONING_FAILED` | La clave o el secreto de aprovisionamiento no son válidos. **Es una sola respuesta para todas las causas**: un inquilino desconocido, una clave desconocida, un secreto incorrecto, un perfil deshabilitado o caducado, un perfil cuyo secreto el servidor nunca generó (consulta [rótalo](../guides/device-self-registration.md#rotate-required)) y un inquilino que se está eliminando. |
| `403` | `DEVICE_DISABLED` | Paso 1 de arriba. |
| `404` | `DEVICE_NOT_REGISTERED` | Un dispositivo desconocido con `CHECK_PRE_PROVISIONED`. |
| `408` | `INVALID_VALUE` | El cuerpo no llegó dentro del plazo de lectura (10 segundos por defecto). Se cierra la conexión. |
| `409` | `DEVICE_NOT_EARMARKED`, `DEVICE_TYPE_MISMATCH`, `ALREADY_PROVISIONED` | Pasos 3, 2, y 4 o 6 de arriba. |
| `409` | `DEVICE_TOKEN_COLLISION` | El token de dispositivo derivado de este id externo lo tiene otro dispositivo. Debe resolverlo un operador. |
| `413` | `INVALID_VALUE` | El cuerpo supera los 8 KiB. |
| `422` | `LIMIT_EXCEEDED` | El perfil ha registrado tantos dispositivos como su `maxDevices`. |
| `429` | `RATE_LIMITED` | Se agotó un límite: la asignación de la dirección de origen o los registros por segundo del inquilino. `Retry-After` indica cuánto esperar. |
| `500` | `PROVISIONING_MISCONFIGURED` | El perfil no puede registrar nada: se eliminó su tipo de dispositivo, o su estrategia no es una que la plataforma conozca. Un operador debe corregir el perfil. |
| `500` | `PROVISIONING_UNAVAILABLE` | Un fallo interno. El registro no se completó; reintenta más tarde. |
| `501` | `CREDENTIAL_TYPE_UNSUPPORTED` | El perfil emite un tipo de credencial que esta versión no puede emitir. Terminal; nunca recurre a otro tipo. |
| `503` | `PROVISIONING_UNAVAILABLE` | La réplica está ocupada (con `Retry-After`), o la instancia no tiene claves con las que comprobar un secreto de aprovisionamiento (sin él). |

### Los límites {#self-registration-limits}

Los límites impiden que quien no se ha autenticado haga que el servicio gaste más de lo que vale la petición, y evitan que una tanda de fábrica ahogue al resto del inquilino. En el orden en que se aplican:

1. **Un plazo para el cuerpo.** El cuerpo debe llegar en 10 segundos (`provisioning.readDeadline`, como máximo 1 minuto). Una petición que aún envía su cuerpo no retiene nada salvo su propia conexión.
2. **Un tope de tamaño y el análisis.** 8 KiB, y el cuerpo se lee y se valida antes de que la petición cuente para nada de lo siguiente.
3. **Un límite de peticiones simultáneas**: 64 por réplica (`provisioning.maxInFlight`); después, `503` con `Retry-After`.
4. **Una asignación por origen**: una ráfaga de 60 peticiones y después una por segundo, por dirección de cliente y por réplica (`provisioning.sourceBurst`, `provisioning.sourceEvery`). Los clientes IPv6 se cuentan por /64. Nada exime a un origen que ya tuvo éxito antes. La dirección es la del cliente real solo cuando se indica a los servicios en qué proxies confiar: consulta [Direcciones de cliente y proxies de confianza](../deployment/bootstrap.md#trusted-proxies).
5. **Un techo por inquilino**, que se cobra solo una vez aceptados la clave y el secreto de aprovisionamiento: por defecto una ráfaga de 500 y 20 registros por segundo, resuelto mediante el [nivel y las anulaciones](../concepts/tenant-tiers.md) del inquilino como los demás techos de [gobernanza](../concepts/governance.md). Un ajuste ausente o inalcanzable significa el valor por defecto de la plataforma, nunca ilimitado.
6. **Un tope por perfil**: `maxDevices`, fijado por el operador. Sin él, el perfil no tiene tope.

No hay límite para adivinar el secreto de aprovisionamiento, porque no se puede adivinar: son 256 bits aleatorios, comparados en tiempo constante, y una clave desconocida cuesta el mismo trabajo que un secreto incorrecto. En su lugar, una avalancha sostenida de `401` activa una [alerta](../deployment/observability.md#self-registration-alerts).

### El contrato de reintentos {#self-registration-retry}

Guarda la credencial antes del primer envío y presenta **la misma credencial en cada reintento**.

| Respuesta | Qué hacer |
| --- | --- |
| `429`, o `503` con `Retry-After` | Espera `Retry-After` más un añadido aleatorio del 0 al 100 % de ese valor y reintenta. |
| Un error de red, un tiempo de espera agotado, `408`, `502`, `504`, `503` sin `Retry-After`, o `500` con `PROVISIONING_UNAVAILABLE` | Retrocede de forma exponencial de 1 segundo a 5 minutos, con jitter completo, y reintenta. |
| `400`, `413` | Detente. La petición es incorrecta; es un defecto del firmware. |
| `401`, `403`, `404`, `409`, `422`, `501`, `500` con `PROVISIONING_MISCONFIGURED` | Detente e informa. Reintentar no puede cambiar la respuesta; tiene que hacerlo un operador. |

El jitter importa: una flota que se enciende a la vez y reintenta al unísono vuelve a llegar a la vez. [`dcctl device register`](./dcctl.md#dcctl-device-register) implementa este contrato y es la referencia para quienes escriben firmware.

## Rechazos y errores {#rejections}

Lo que le ocurre a un mensaje que la plataforma no acepta depende de dónde se rechaza y del transporte. HTTP responde a la petición, así que el dispositivo se entera de un rechazo en la entrada. MQTT confirma una publicación (`PUBACK`) en cuanto el broker la ha capturado, **antes** de decodificarla, así que a un dispositivo MQTT nunca se le avisa: todo rechazo posterior al broker solo es visible para un operador. Con el ajuste por defecto, una publicación QoS 1 confirmada mientras el stream de captura cambia de líder también se puede perder, tanto mientras cambia de líder como, con carga sostenida, cuando la ingesta se queda atrás y el stream se llena; ve [Calidad de servicio](../guides/connecting-a-device.md#quality-of-service).

### En la entrada {#rejections-at-the-door}

Lo comprueba `event-sources` al recibir y decodificar el mensaje. En el endpoint HTTP habitual recibes
`401` si la comprobación confirma que el tenant no existe o rechaza la credencial. Si la comprobación
no está disponible o se limita su frecuencia, puedes recibir `202` y el evento aún puede fallar después.

| Condición | HTTP | MQTT | Dónde lo ve un operador |
| --- | --- | --- | --- |
| El id de instancia de la ruta o del topic no es el de esta instancia | `404` | El broker rechaza la publicación: el dispositivo no está autorizado en ese topic | — |
| El tenant de la ruta no es un token válido | `400` | El broker rechaza la publicación | — |
| El tenant de la ruta no existe | `401` si se confirma, la misma respuesta que ante una credencial incorrecta | El broker rechaza la conexión | `total_http_ingest_refused`, `reason="unknown_tenant"` |
| La credencial del cuerpo no se autentica: desconocida, caducada, secreto equivocado, de otro dispositivo, o ausente donde la instancia la exige | Si se confirma el rechazo, `401` con `{"error":"unauthorized"}` | Se juzga en el broker cuando el dispositivo se conecta | `total_http_ingest_refused`, `reason="bad_credential"` |
| El tenant supera su límite de ingesta, por mensajes o por lecturas | `429` con `Retry-After: 1` | Se confirma y después **se descarta** | `total_msg_rate_limited`, `total_msg_reading_limited` |
| El cuerpo no se puede leer o supera 1 MiB | `400` | — | — |
| El cuerpo no se decodifica: no es JSON, un `eventType` desconocido o exclusivo de la plataforma (`StateChange`, `CommandInvocation`, `CommandResponse`), un valor del tipo JSON equivocado, ninguna entrada, una entrada vacía, un campo de ubicación ausente o fuera de rango, una alerta sin `type` o con un `level` mayor que 2147483647 | `400` con texto plano si el JSON está mal formado. Si es válido, `400` con el motivo y un [JSON Pointer](https://www.rfc-editor.org/rfc/rfc6901) al valor del cuerpo | Se confirma y después se envía al stream `failed-decode` | `total_msg_failed_decode` |
| Una marca de tiempo que no es RFC 3339, es `0001-01-01T00:00:00Z` o tiene más de 366 días | `400`, nombrando el campo | Se envía a `failed-decode` | `total_msg_failed_decode`, `total_msg_invalid_event_time` |
| Más de 256 lecturas | `400`, indicando el número y el límite | Se envía a `failed-decode` | `total_msg_failed_decode`, `total_msg_too_many_readings` |
| El `device` del cuerpo no es el dispositivo del topic | — | Se envía a `failed-decode` | `total_msg_failed_decode` |
| El cuerpo lleva `credentialType`, `credentialId` o `credentialSecret`, en el broker MQTT de la plataforma | — | Se envía a `failed-decode` (con los datos confidenciales ocultos) | `total_msg_failed_decode`, `total_msg_credential_in_mqtt_body` |
| La plataforma está aplicando [contrapresión](../deployment/observability.md#ingest-backpressure) | `503` **con** `Retry-After`: no se almacenó, envíalo de nuevo | No se rechaza: espera en el stream de captura; los mensajes capturados más antiguos solo se descartan si ese stream se llena | |
| No se pudo construir el mensaje del evento: una credencial que presentó no se pudo sellar, o el evento no se pudo codificar | `500`: no se almacena, y reenviarlo falla igual | Descartado | `total_msg_build_dropped`, por `cause` |
| El evento no se pudo entregar a la cadena de proceso | `503` **sin** `Retry-After`: puede haberse almacenado, así que reenviarlo lo almacena dos veces salvo que lleve un [`altId`](#altid) | — | |
| Aceptado | `202`, con una cabecera de recibo `X-DC-Event-Id` | `PUBACK` (QoS 1) | |

Un `400` es definitivo: la misma petición recibe la misma respuesta. Un rechazo en la entrada rechaza el **mensaje entero**, incluidas todas las demás entradas que contenga.

### Después de la aceptación {#rejections-after-acceptance}

Un evento aceptado (`202`, o capturado por el broker) lo resuelve después `device-management`, que autentica el dispositivo y le asocia el evento. Estos rechazos son iguales en ambos transportes, y a ningún dispositivo se le avisa. Si la plataforma registra un rechazo en `failed-events`, busca uno de estos motivos.

| Motivo | Causa |
| --- | --- |
| `Unauthenticated` | Ninguna credencial mientras la autenticación de dispositivos es `required`; una credencial que no autentica; o un `device` en el cuerpo que no es el dispositivo de la credencial. |
| `DeviceNotFound` | No se usó ninguna credencial y el token `device` no está registrado en el tenant. |
| `Invalid` | El evento tiene más de 366 días, o no se pudo interpretar para su tipo; un NewRelationship que nombre un tipo de relación con seguimiento o de contención (se registra en su primera entrega, sin reintentos) |
| `ApiCallFailed` | Falló una consulta o escritura que la resolución necesitaba, incluido un [`NewRelationship`](#new-relationship-payload) que la plataforma no pudo crear. |
| `NotGatewayChild` | Una pasarela publicó por un dispositivo que no tiene asignado, que no existe, o la pasarela está deshabilitada. No se reintenta: se registra en la primera entrega. |

Si el fallo es temporal, la plataforma intenta hasta cinco entregas. Si registras el dispositivo
o restauras la base de datos a tiempo, el evento todavía puede guardarse. Los eventos demasiado
antiguos, los rechazos de pasarela y las relaciones de seguimiento o contención que crean los dispositivos
pasan directamente a `failed-events`. Lo mismo ocurre si el alias de integración no coincide, si el
evento pertenece a una generación anterior del dispositivo o si falla la decodificación. La plataforma
cuenta y descarta la telemetría de dispositivos deshabilitados y los fallos de decodificación que
superan el límite de registros. Ninguno de los dos deja un registro en `failed-events`.

### Respuestas a comandos {#rejections-command-responses}

En MQTT no recibes una respuesta de la aplicación. Con HTTP pull recibes `204` si se registra tu respuesta y un código de error si se rechaza. La tabla describe MQTT.

| Respuesta | Resultado |
| --- | --- |
| Corresponde a un comando del dispositivo, con el `dispatchNonce` de su despacho actual | Si tiene éxito, el resultado es `SUCCESSFUL`. Si falla, comprueba `reach`. Un valor desconocido o `"UNANSWERED"` da `TIMEOUT`. Los demás fallos dan `FAILED`. |
| Responde a un comando ya terminado | Se ignora; el comando conserva su resultado. |
| No es decodificable: no es JSON, o un campo tiene el tipo equivocado, como un `success` entre comillas | No se resuelve; se registra en el stream `dead-letters` con el motivo `unprocessable`, indicando el dispositivo que respondió. El comando sigue en `SENT` hasta que vence, salvo que el dispositivo vuelva a responder correctamente. |
| Sin `dispatchNonce` | No se cierra; se registra en el stream `dead-letters` con el motivo `unprocessable`. |
| Un `dispatchNonce` de un despacho que el comando ya dejó atrás | No se cierra; pasa a dead-letter con el motivo `unprocessable`. |
| Un `commandToken` que no corresponde a ningún comando (casi siempre el propio token del dispositivo enviado por error) | Tras cinco entregas, la respuesta pasa a `dead-letters`. El motivo es `exhausted` si `dispatchNonce` tiene entre 1 y 16 384 bytes. Si falta, está vacío o es demasiado largo, el motivo es `unprocessable`. |
| Un comando que pertenece a otro dispositivo | Se rechaza: se registra en el log y se cuenta, no se asocia al comando y no pasa a dead-letter. |

Si un comando MQTT sigue en `SENT` al caducar, pasa a `TIMEOUT`. Con HTTP pull, cuando confirmas la recepción de un comando `ONEWAY`, pasa a `SUCCESSFUL`. Consulta [Por qué el nonce es obligatorio](../guides/connecting-a-device.md#why-the-nonce-is-required).

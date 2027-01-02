---
title: Consultar y cambiar intenciones
---

import GuideShot from '@site/src/components/GuideShot';

# Consultar y cambiar intenciones

Consulta intenciones con `dcctl intent list`, `get TOKEN` y `versions TOKEN`, y cámbialas con `create`, `edit`, `publish`, `rollback`, `suspend`, `resume` y `retire`. Las intenciones de configuración se gestionan mediante GraphQL y `dcctl`, solo por línea de comandos (command line only). Las intenciones de resultado (vista previa) tienen su propia página en la consola, **Operar > Intenciones**. La prueba de una intención de resultado solo cuenta las lecturas que el dispositivo envía en su propio nombre, conectado a la plataforma con su propio inicio de sesión, certificado o credencial; no cuentan las lecturas que llegan a través de un gateway, una integración, Sparkplug o LwM2M, y tras reemplazar la unidad física de un dispositivo tampoco cuentan las que envía con un inicio de sesión MQTT normal. Estos comandos requieren que el área de automatización esté habilitada. Las intenciones observan e informan de lo que cambiarían. Una vista previa, desactivada de forma predeterminada, permite que un administrador del tenant autorice que [una intención aprobada actúe](#acting-intents). Una intención publicada se evalúa, y lo que cambiaría se ofrece como su [estado, planes e informe de sombra](#shadow-evaluation). Para operar el área en la que viven, consulta [Operar el área de automatización](../deployment/automation-area.md).

<GuideShot id="outcome-intent-trial" alt="La página de la intención de resultado ahu-201-supply-air, marcada como Prueba, no cambia nada. En qué punto está enumera lo que falta para poder pedir una revisión. Qué puede hacer indica el rango deseado de la temperatura del aire de suministro, el valor que cambiaría y sus límites. Prueba muestra cuántos minutos tienen lecturas utilizables, y qué decidió la plataforma y por qué." />

## Qué es una intención y qué no es {#what-an-intent-is}

Una intención declara un valor de configuración que deben mantener los dispositivos de un grupo dinámico publicado, por ejemplo `mode` = `eco` para el grupo `quay-lamps` en la versión 3. Se almacena con su especificación, sus versiones publicadas y un registro de quién la cambió.

Una intención:

- se comprueba al publicarla, frente al grupo de destino y frente a cualquier otra intención activa sobre la misma clave y clase;
- se evalúa en `SHADOW` tras publicarse: el área de automatización lee su destino y registra lo que la intención cambiaría, sin cambiarlo;
- no escribe en los dispositivos salvo que un administrador del tenant la inicie con la vista previa de [intenciones que actúan](#acting-intents); `automationInfo` informa `activationServed: true`, que indica que esta entrega puede hacerlo, no que alguna intención esté autorizada;
- la lee y la cambia una persona, nunca un agente ni un token de servicio.

Su destino es un recuento de dispositivos en el **registro deseado**: la configuración que DeviceChain conserva, no el estado que informa el dispositivo.

| Ciclo de vida | Significado | Cómo se entra |
| --- | --- | --- |
| `DRAFT` | En redacción; no observa nada. | `create`; `edit` cambia el borrador y mantiene el estado. |
| `SHADOW` | Publicada; se observa y se informa, sin actuar. | `publish`, `rollback` o `resume` desde `SUSPENDED`. |
| `SUSPENDED` | Detenida por una persona, con una nota opcional. | `suspend` desde `SHADOW`. |
| `RETIRED` | Terminada para siempre; su token nunca se reutiliza en el tenant. | `retire`. |
| `ACTIVE` | Reservado. | No se usa. Una intención que actúa sigue en `SHADOW`; consulta `intentExecution` para saber si actúa. |

`edit` se permite en `DRAFT`, `SHADOW` y `SUSPENDED`. `publish` funciona desde `DRAFT` y `SHADOW`, `rollback` solo desde `SHADOW`, y ambos se rechazan con `NOT_IN_STATE` desde `SUSPENDED`: reanuda primero. `retire` funciona desde cualquier estado que no sea ya `RETIRED`.

El camino habitual es `create`, `edit` hasta que el borrador es correcto, `publish`, después `suspend` y `resume` alrededor de las ventanas de mantenimiento, `rollback` para publicar de nuevo una versión anterior como la siguiente, y `retire` cuando ya no se quiere.

## Acceso {#access}

Inicia sesión como miembro del tenant con `intent:read` para consultar e `intent:write` para cambiar, mediante `--tenant`, `--email` y `--password`; añade `--otp` si se requiere un segundo factor. Se rechazan los miembros limitados a una parte del tenant y los tokens de servicio. Selecciona el host con `--server` y `--tls`, o usa `--instance` para su host y TLS declarados. Se conservan los mensajes y códigos de rechazo del servidor.

## Comandos de consulta {#read-commands}

`list` consulta todas las páginas, de más reciente a más antigua. Su opción `--lifecycle` admite `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` o `RETIRED`. `get` incluye la especificación del borrador y su resumen del servidor. `versions` consulta todas las páginas de versiones publicadas, de más reciente a más antigua, con especificación, resumen, compilador y autor de publicación. Usa `-o table` (predeterminado) o `-o json`.

Establece `PASSWORD` localmente antes de estos ejemplos:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

Los listados JSON contienen `results`, `totalRecords` y `countBasis`; `get` devuelve un objeto de intención. Un listado solo se imprime cuando todas las páginas se han consultado correctamente. `this instance does not serve intents` indica que muestras consecutivas no encontraron la ruta de automatización o un campo necesario; el mensaje distingue ambos casos. `still upgrading; retry` indica soporte mixto o desconocido: espera y reintenta. Se conserva la evidencia previa de soporte aunque después responda un pod antiguo. Estos casos nunca se convierten en un token ausente ni en cero resultados. Se conserva un rechazo real `NOT_FOUND`.


### Consultar evaluaciones en sombra {#read-shadow-evaluations}

Usa las mismas credenciales del inquilino que para los demás comandos de consulta. Los tres comandos admiten `-o table` (predeterminado) y `-o json`.

```bash
dcctl intent status harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent plans harbor-mode --page-number 2 --page-size 25 --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent shadow-report harbor-mode --from 2026-11-01T00:00:00Z --to 2026-11-02T00:00:00Z --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

- `status TOKEN` muestra el estado, el código y la marca de tiempo de la última evaluación junto con la época actual de la intención. Si falta el estado, la tabla muestra `no status` y el JSON devuelve `"status": null` junto con la época.
- `plans TOKEN` lee una página de planes registrados de todas las versiones publicadas, del más reciente al más antiguo. De forma predeterminada lee la página 1 con 100 planes por página. Usa `--page-number` y `--page-size` para navegar. La salida incluye los límites de la página y el total.
- `shadow-report TOKEN --from TIME [--to TIME]` resume la ventana medida. Usa marcas de tiempo RFC 3339. El inicio se incluye, el final se excluye y, si omites `--to`, se usa la hora actual del servidor. El informe muestra los planes registrados, los cambios masivos que habría creado la intención y cuántos dispositivos habrían incluido, las transiciones a `BLOCKED` por código, el tiempo en cada estado, los cambios en la situación del propietario y el tiempo transcurrido en `SHADOW`. Los recuentos proceden del registro deseado que DeviceChain conserva para cada dispositivo. Si recibes `INVALID_WINDOW`, comprueba el formato y el orden de las marcas de tiempo. Si recibes `WINDOW_TOO_LARGE`, solicita una ventana más corta.

## Comandos de cambio {#change-commands}

Cambiar una intención requiere `intent:write`. Se rechazan los miembros limitados a una parte del tenant, los agentes y los tokens de servicio. `publish` y `rollback` requieren además `device:read`, y `suspend` se permite con `alarm:write` en lugar de `intent:write`. Cada comando envía un único cambio e imprime la intención tal como la devolvió el servidor, con `-o table` (predeterminado) o `-o json`.

`create -f FILE` y `edit TOKEN -f FILE` leen un archivo de intención, en YAML o JSON:

```yaml
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps hold eco mode
spec:
  target:
    groupToken: quay-lamps
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
```

El archivo toma prestada la estructura de un manifiesto de Kubernetes, pero es un formato de dcctl, no un recurso de Kubernetes. dcctl envía la intención a la plataforma, que la almacena, así que el archivo no se aplica con `kubectl`. Las líneas `apiVersion` y `kind` identifican el formato del archivo, para poder distinguirlo de un formato posterior.

El archivo se lee de forma estricta. Una clave desconocida, una clave ausente, una clave duplicada, un segundo documento, otro `apiVersion` o `kind`, o una especificación que la plataforma rechaza se descartan antes de enviar nada. `create` crea una intención `DRAFT` de la que eres propietario. `edit` sustituye solo la especificación del borrador: lee la intención e indica el resumen del borrador que leyó, de modo que si el borrador cambió entretanto, el servidor responde `CONFLICT`. El comando lo imprime y no vuelve a intentarlo; consulta de nuevo la intención y decide. Se rechaza un archivo cuyo token, nombre o descripción difiera de los de la intención.

`publish TOKEN` publica el borrador como una versión nueva y pone la intención en `SHADOW`. Añade `--draft-digest` con el resumen que imprimen `get`, `create` o `edit` para publicar exactamente el borrador que leíste; sin esa opción, el comando lee la intención y publica el borrador que exista en ese momento. `rollback TOKEN --version N` vuelve a publicar una versión anterior, como la versión siguiente. `suspend TOKEN` detiene una intención `SHADOW` y registra una nota opcional con `--note`, `resume TOKEN` la devuelve a `SHADOW` y `retire TOKEN` la termina definitivamente: no existe el borrado, y un token retirado no se reutiliza nunca en el tenant.

```bash
dcctl intent create -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent edit harbor-mode -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent publish harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent rollback harbor-mode --version 1 --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent suspend harbor-mode --note "maintenance window" --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent resume harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent retire harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

Un rechazo se imprime con el código y el mensaje del servidor, sin cambios, y no se reintenta nada: por ejemplo `CONFLICT`, `INVALID_SPEC`, `NOT_IN_STATE`, `OVERLAPPING_INTENT`, `QUOTA_EXCEEDED` o `BOUNDARY_NOT_HELD`. `publish` y `rollback` se rechazan con `DEPENDENCY_UNAVAILABLE` siempre que la instancia no pueda comprobar el destino de la intención; en ese caso no se publica nada.

## Previsualizar un documento {#preview-a-document}

La consulta GraphQL `previewIntent` recibe un documento de intención y responde qué contiene su destino en este momento: cuántos dispositivos tiene, esos dispositivos según el tipo de valor que su perfil declara para la clave y cuántos tienen un valor. Los dispositivos cuyo perfil no declara la clave se cuentan en la fila cuyo `declaredValueType` es nulo. No almacena nada y requiere `intent:write` y `device:read` a la vez; se rechazan los agentes, los tokens de servicio y los miembros limitados a una parte del tenant.

Su `eligibility` es `ELIGIBLE` o el código de rechazo que daría la publicación sobre el destino, las declaraciones o un solapamiento con otra intención. Elegible no significa que el documento se vaya a publicar: la respuesta es una instantánea, y la publicación comprueba además la cuota de dispositivos observados del tenant, que una vista previa no lee, así que aún puede rechazarse. Cada pod de `automation` ejecuta una vista previa por tenant a la vez. Si otra vista previa del mismo tenant llega al mismo pod, recibirás `CONFLICT`. Vuelve a intentarlo cuando termine la primera. Cada recuento de la respuesta procede del registro deseado.

```bash
dcctl intent preview -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent preview -f harbor-mode.yaml --token harbor-mode -o json --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

`dcctl intent preview -f FILE` lee el archivo de intención como `create`, de forma estricta y antes de iniciar sesión, y envía solo su especificación. Añade `--token` cuando el archivo sea un borrador de una intención que ya existe, para que la versión publicada de esa misma intención no se cuente como solapamiento. La forma de tabla enumera los miembros por tipo de valor declarado, con una fila `not declared` para los miembros cuyo perfil no declara la clave. Cuando no se pudo observar el destino, cada recuento y las declaraciones se imprimen como `unknown`, nunca como 0, y `-o json` los imprime como `null`. El veredicto se imprime como elegibilidad para publicar, no como una promesa de que la publicación tendrá éxito. Un documento no elegible es una respuesta: se imprime con su código y el comando termina con normalidad.

## Estado, planes e informe de sombra {#shadow-evaluation}

Cada 15 segundos, cada pod de automatización evalúa las intenciones publicadas que toca evaluar, como máximo dos a la vez. Una evaluación solo lee de device-management: los miembros del destino y lo que tienen para la clave, si el propietario de la intención podría ejecutar el cambio masivo que crearía y si podría iniciarse un cambio masivo en el inquilino. Cuando lo que leyó difiere de la evaluación anterior, registra un **plan**: los dispositivos según el resultado y el tamaño del cambio masivo que crearía la intención. No se envía nada a ningún dispositivo ni se crea ningún cambio masivo. Una intención no se evalúa con más frecuencia que su `reconcile.minIntervalSeconds`, y se evalúa con menos cuando sus evaluaciones son lentas.

Consulta lo que registraron las evaluaciones mediante GraphQL o los [comandos de dcctl de arriba](#read-shadow-evaluations). Estas consultas requieren `intent:read`. Se rechaza a los miembros limitados a una parte del inquilino y a los tokens de servicio.

- `Intent.status` es lo que sería la intención si actuara: un estado (`SATISFIED`, `CONVERGING`, `PARTIAL` o `BLOCKED`), un código que indica el motivo cuando lo hay y el plan en el que se basa. Es nulo mientras la intención es un borrador, está suspendida o retirada, y desde cada publicación, reversión o reanudación hasta que se ha completado la primera evaluación posterior. Nulo nunca significa satisfecha.
- `intentPlans(token, criteria)` enumera los planes registrados de la intención, del más reciente al más antiguo, de todas sus versiones publicadas. Los planes con más de 90 días, o más allá de los 5000 más recientes, se eliminan, salvo aquel en el que se basa el estado.
- `intentShadowReport(token, from, to)` resume una ventana indicada con marcas de tiempo RFC 3339, con `from` incluido y `to` excluido (por defecto, ahora): los planes registrados, los cambios masivos que habría creado la intención y los dispositivos que habrían incluido, cada vez que su estado pasó a `BLOCKED` por código, el tiempo que mantuvo cada estado (los tiempos suman la ventana, y el tiempo sin estado tiene un estado nulo), cada cambio en la situación de su propietario y cuánto tiempo lleva en `SHADOW`. Solo lee lo registrado y no pregunta nada a device-management. El campo `journalRetainedFrom` indica desde cuándo se conserva el historial. Si el inicio solicitado es anterior, la ventana del informe empieza en ese momento. Los eventos de evaluación con más de 90 días pueden compactarse. Los totales de cambios masivos cuentan los planes elegibles con una vista previa no vacía, incluido un nuevo plan cuando cambia la elegibilidad aunque las observaciones sigan iguales.

```graphql
query Report($token: String!, $from: String!) {
  intent(token: $token) { lifecycle status { state code plan { memberCount driftedCount plannedLines } } }
  intentShadowReport(token: $token, from: $from) {
    journalRetainedFrom wouldBeBulkChanges wouldBeLines
    refusals { code count }
    statusTimes { state code seconds }
  }
}
```

## Qué significan los números {#what-the-numbers-mean}

El **registro deseado** es la configuración que DeviceChain mantiene para cada dispositivo. Un `driftedCount` igual a 0 significa que ese registro coincide con la intención. Los recuentos de dispositivos de `dcctl intent plans`, `dcctl intent shadow-report` y los campos de evaluación correspondientes de GraphQL se calculan a partir del registro deseado. Para comprobar si los dispositivos aplicaron la configuración, consulta el estado que han comunicado. Los totales de los listados cuentan registros, como intenciones, versiones o planes. Los números de versión y las épocas identifican revisiones. La salida JSON de `list` y `versions` indica `desired-record` en `countBasis`.

## Recuentos de configuración {#configuration-counts}

Usa `dcctl intent counts lamps` para consultar el grupo fijado al publicar la intención.
Añade `--profile dock-sensor` para contar solo los miembros que tengan ese perfil activo en
el momento de la observación. Usa `-o json` para obtener una salida estructurada. La consulta
GraphQL es `intentConfigurationCounts(token: String!, profileToken: String)`. La herramienta
MCP `get_intent_configuration_counts` acepta `token` y el argumento opcional `profileToken`
con el ámbito OAuth `intents`. Las tres interfaces requieren `intent:read` y `device:read`
para todo el tenant.

Las categorías del registro deseado describen las declaraciones y los valores deseados
almacenados. Las categorías de configuración reportada describen el último informe aceptado
y el documento de esa revisión. Confirmado significa que el dispositivo informó que aplicó
un documento con el estado de clave previsto. Rechazado significa que rechazó un documento
que contenía el valor previsto o, para `UNSET`, que omitía la clave. Pendiente incluye un
informe de solo recepción o un documento con otro estado de la clave. Sin informe incluye
dispositivos que solo se han sincronizado. Sin verificar significa que no se pudo comprobar
la evidencia. Cada conjunto de categorías suma el total de miembros. El recuento de
inactividad puede solaparse con cualquier categoría e indica que la última sincronización o
el último informe de configuración registrado tenía más de 72 horas al observarlo.

Una consulta explícita solicita una actualización asíncrona. El área inicia como máximo una
actualización por intención cada cinco minutos si se ha consultado en las últimas 24 horas.
`observedAt` indica cuándo se leyeron los datos. La instantánea caduca a los diez minutos.
Si no hay una observación disponible, la respuesta lleva `UNKNOWN` y un motivo. La última
instantánea válida del mismo ámbito puede aparecer con una etiqueta propia. Las intenciones
en borrador, suspendidas y retiradas devuelven `NOT_OBSERVING`. Los recuentos son de solo
lectura y no tienen un SLO de actualización.

El límite de observación es de 10 000 miembros para las intenciones normales y de hasta
100 000 para las intenciones publicadas de mayor tamaño compatibles. La observación tiene
un presupuesto de procesamiento de 20 segundos, lee hasta 4 KiB por documento y 128 MiB en
total, y devuelve hasta 128 cohortes de perfiles. La evidencia fuera de los límites de
documentos se cuenta como `unverified`. El total del grupo sigue disponible si el desglose
por perfiles supera su propio límite.

## Crear y publicar con GraphQL {#author-and-publish}

Las intenciones se escriben contra el endpoint GraphQL del área de automatización, `/api/automation/graphql`, como una persona con sesión iniciada: toda mutación se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`) y a un miembro limitado a una parte del tenant. Un agente solo puede [proponer una intención nueva](../concepts/mcp.md#proposing-an-intent) para que la aprueben personas. `createIntent` requiere `intent:write`; `publishIntent` y `rollbackIntent` requieren además `device:read`. La especificación es un único documento JSON pasado como cadena. Esta pide que los dispositivos de la versión 3 del grupo dinámico publicado `quay-lamps` mantengan el valor de configuración `dim` = `40`:

```json
{
  "target": { "groupToken": "quay-lamps", "groupVersion": 3 },
  "point": { "configKey": "dim" },
  "value": { "valueType": "LONG", "value": "40" },
  "class": "SCHEDULE",
  "ceiling": { "maxDevices": 2000 },
  "reconcile": {
    "minIntervalSeconds": 60,
    "maxLinesPerReconcile": 500,
    "maxActuationsPerDevicePerDay": 4
  }
}
```

```graphql
mutation Create($request: IntentCreateRequest!) {
  createIntent(request: $request) { token lifecycle draftDigest }
}

mutation Publish($token: String!, $digest: String!) {
  publishIntent(token: $token, draftDigest: $digest) { token lifecycle publishedVersion }
}
```

Pasa el documento como la cadena `request.spec`, junto con `token`, `name` y un `description` opcional. `createIntent` devuelve un `DRAFT`; su `draftDigest` es lo que debe indicar `publishIntent`, de modo que un borrador modificado desde tu lectura se rechaza con `CONFLICT` en lugar de publicarse sin que lo veas. Cambia un borrador con `replaceIntentDraft`, indicando en `expectedDraftDigest` el digest que leíste por última vez. El texto del valor es exacto: escríbelo como device-management almacena ese valor, porque se compara tal cual. `target.groupVersion` indica una versión publicada del grupo, y la pertenencia al grupo queda fijada en esa versión.

`ceiling.maxDevices` limita cuántos dispositivos puede tener el destino. Si un grupo observado supera el límite de la especificación, la publicación se rechaza con `CEILING_EXCEEDED`. Esta versión acepta límites de hasta **10 000** dispositivos. Un grupo con más de 10 000 miembros se rechaza con `TARGET_REJECTED` y `targetCode: TARGET_TOO_LARGE`. Para cubrir una flota mayor, publica varias intenciones sobre grupos de hasta 10 000 dispositivos cada uno.

`automationInfo.limits.maxDevicesPerIntent` indica el límite de admisión. La versión 1.12 lo mantiene en 10 000 dispositivos por intención durante y después del despliegue. Una versión posterior podrá elevar el límite una vez que todos los pods de automatización y gestión de dispositivos puedan leer intenciones de mayor alcance.

Publicar crea una versión nueva y pone la intención en `SHADOW`. Publicar de nuevo la misma especificación no cambia nada. `rollbackIntent` vuelve a publicar una versión anterior como la siguiente versión, solo desde `SHADOW`. `suspendIntent` (también permitido con `alarm:write`), `resumeIntent` y `retireIntent` mueven el ciclo de vida; el token de una intención retirada nunca se reutiliza. Lee el resultado con `dcctl intent get`, como se describe arriba.

## Solapamientos {#overlaps}

Dos intenciones activas no pueden mantener la misma clave de configuración con la misma clase para un dispositivo en común. `publishIntent` consulta a device-management y rechaza con `OVERLAPPING_INTENT` cuando otra intención activa con la misma clave y clase comparte un dispositivo con el destino; el rechazo nombra a la otra intención en su extensión `otherIntentToken`. Se resuelve acotando uno de los grupos, eligiendo otra clave o clase, o retirando la otra intención, y volviendo a publicar. `CANDIDATE_TARGET_REJECTED` significa que no se pudo decidir si ambas se solapan porque se rechazó un destino; primero debe cambiar la otra intención o su grupo, y reintentar no sirve.

## Solución de problemas {#troubleshooting}

| Rechazo | Significado y qué hacer |
| --- | --- |
| `INVALID_SPEC` | La especificación no se analiza o no valida: una clave desconocida o duplicada, un campo ausente, un número que no es entero o un valor por encima de un límite. Compárala con los límites que informa `automationInfo`. |
| `CONFLICT` | El borrador cambió desde tu lectura, otra publicación del tenant ocupa el turno, o el token ya se usó alguna vez. Vuelve a leer la intención y reintenta. |
| `NOT_IN_STATE` | La operación no está permitida desde el ciclo de vida de la intención, por ejemplo `rollbackIntent` sobre un `DRAFT`. |
| `TARGET_REJECTED`, `KEY_UNDECLARED`, `DECLARED_TYPE_MISMATCH`, `CEILING_EXCEEDED` | No se puede observar el destino: el grupo o la versión no es utilizable, el perfil de ningún miembro declara la clave, ninguno la declara con el tipo del valor previsto, o el grupo tiene más miembros que `ceiling.maxDevices`. |
| `QUOTA_EXCEEDED` | El tenant está en su límite de intenciones no retiradas, o de dispositivos que sus intenciones observan en conjunto; la extensión `quota` indica cuál. |
| `DEPENDENCY_UNAVAILABLE` | device-management no dio una respuesta utilizable, o venció el plazo de publicación. No se escribió nada. Durante una actualización, vuelve a publicar cuando termine. |
| `BOUNDARY_NOT_HELD` | El área no puede demostrar que el bróker de mensajes rechaza a un cliente anónimo. Toda mutación salvo `suspendIntent` y `retireIntent` se rechaza hasta que pueda. |
| `AGENT_NOT_PERMITTED` | Un agente o un token de servicio intentó cambiar una intención. Inicia sesión como persona. |
| `INVALID_WINDOW` | El `from` o el `to` de un informe de sombra no es una marca de tiempo RFC 3339, o la ventana no termina después de empezar. |
| `WINDOW_TOO_LARGE` | La ventana del informe contiene más de 20 000 cambios de estado y de ciclo de vida registrados de la intención. Pide una ventana más corta. |

`lifecycle` sigue en `SHADOW` para una intención que actúa. `intentExecution`, en device-management, indica si lo hace.


Consulta [Operar el área de automatización](../deployment/automation-area.md) para habilitar el área, su inicio de sesión de base de datos y su comprobación del broker, la alerta de cambios masivos y `dcctl disable-area`. Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-intent) y la [política de compatibilidad](../deployment/versioning-policy.md#compatibility-surfaces).

## Seguir eventos de una intención

Ejecuta `dcctl intent status TOKEN --watch` con las opciones de inicio de sesión de tu tenant para mostrar el ciclo de vida y el estado de evaluación actuales y consultar los eventos nuevos. Usa `-o json` para recibir registros `snapshot`, `event` y `checkpoint` en formato JSON Lines. Guarda el cursor tras procesar su registro y reanuda con `--watch --after CURSOR`. Usa el identificador de cada evento para eliminar duplicados. Los diagnósticos se escriben en stderr.

En GraphQL, consulta `intentEvents(token: "TOKEN", first: 25)` para recuperar hasta siete días del historial disponible, o añade `start: TAIL` para obtener el estado actual y un cursor al final del diario. Usa el `nextCursor` de cada página como `after` en la siguiente consulta, incluso si la página está vacía. Omite `start` al reanudar. Consulta las páginas pendientes mientras `hasMore` sea verdadero y espera antes de volver a consultar. Cada página puede contener de 1 a 100 eventos. La herramienta MCP `list_intent_events` consulta una página con un cursor opcional y usa el token de quien la invoca.

El feed muestra cambios en el ciclo de vida, el estado de evaluación y la habilitación del propietario. Requiere `intent:read` para todo el tenant. El cursor permite reanudar durante 24 horas. Si caduca o el diario deja de cubrirlo, el servidor devuelve `CURSOR_EXPIRED`. Inicia un seguimiento nuevo para obtener el estado actual o vuelve a consultar el historial disponible. Conserva el cursor con la intención y el tenant que lo emitieron.

`dcctl` aprovisiona la clave del cursor en el Secret de ejecución de automation y la reemplaza durante la recuperación de la base de datos relacional. Si gestionas ese Secret, guarda una clave aleatoria de 32 bytes codificada en hexadecimal bajo `intent-event-keys`. Para cambiar de clave sin interrumpir la reanudación, añade la nueva después de la actual, separadas por una coma. Cuando todas las réplicas puedan leer ambas, coloca primero la nueva. Conserva la anterior durante 24 horas después de su último uso. Si restauras la base de datos relacional por tu cuenta, reemplaza todas las claves por una nueva antes de aceptar tráfico. Los cursores previos requerirán un nuevo inicio.

## Revisar una intención publicada {#intent-promotion-review}

La revisión de promoción está en vista previa en el endpoint GraphQL de automatización. Está desactivada de forma predeterminada para cada inquilino. Usa una sesión personal con `intent:actuation-policy` en todo el inquilino para llamar a `setIntentActuationPolicy(enabled: true)`. Consulta la política con `intentActuationPolicy` y `intent:read`. Vuelve a habilitar la revisión después de reinstalar el área de automatización o rotar su credencial de emisión. La política solo habilita la revisión: una intención aprobada no cambia nada hasta que además se [inicia](#acting-intents).

1. Con `intent:read` y `device:read` en todo el inquilino, llama a `previewIntentActivation(token, version)` para la publicación vigente. Se necesita una observación reciente y completada y un diario que cubra 24 horas continuas en `SHADOW` con la misma versión y época.
2. Desde una sesión personal con `intent:write` y `device:read` en todo el inquilino, pasa el `digest` de la vista previa como `evidenceDigest` a `requestIntentActivation` con el mismo token y versión. Los revisores pueden leer la evidencia fijada con `previewIntentActivation` y `approvalDigest`.
3. Cada revisor llama a `approveIntentActivation` con el token, la versión, `approvalDigest` y la ronda vigente en `round`. Necesita `fleet:operate`, `intent:read`, `device:read` y `device:write` en todo el inquilino y una sesión personal con TOTP verificado durante la última hora. Los revisores deben ser personas distintas de los solicitantes, el propietario, quien publicó la versión, los autores del borrador y los demás revisores. Un conjunto de más de 100 dispositivos requiere dos revisores.

Cada ronda de revisión da 24 horas para votar. La aprobación dura siete días. Durante su último día, usa `requestIntentActivation` con `renew: true` y el mismo digest mientras el plan aprobado siga vigente. La renovación requiere votos nuevos y no puede prolongar la aprobación más allá de 90 días desde la solicitud original. Con una sesión personal con `intent:write` en todo el inquilino, usa `revokeIntentApproval(token, approvalDigest)` para revocar todas las rondas.

Espera a que automatización y user-management terminen de actualizarse antes de conceder el permiso de política o usar la revisión. Publica primero los borradores pendientes de v1.18. Si se desconocen los autores del borrador de una publicación, haz una nueva edición y vuelve a publicar antes de solicitar la revisión.

## Permitir que una intención aprobada actúe {#acting-intents}

Las intenciones que actúan están en vista previa y desactivadas de forma predeterminada. Una intención que actúa cambia su clave de configuración en los dispositivos que difieren de ella, mediante [cambios masivos](./bulk-changes.md) ordinarios, unos pocos dispositivos cada vez.

Solo puede actuar una intención cuya `class` sea `OPTIMIZATION` y que establezca un valor de configuración, no una que lo borre. La revisión también acepta otras intenciones, pero después `prepareIntentExecution` las rechaza. Comprueba la clase antes de publicar: para cambiarla tienes que editar el borrador y publicar una versión nueva, y las 24 horas en `SHADOW` vuelven a empezar.

**Límite: solo funciona en un tenant que no [aplica las retenciones de control y las reclamaciones](./enforcing-control-holds.md).** Mientras un tenant las aplica, su configuración deseada está cerrada a las intenciones. Iniciar una se rechaza con `DESIRED_CONFIGURATION_CLOSED`, una ya iniciada no crea más cambios masivos y las líneas pendientes de uno abierto se omiten con el mismo código.

### Activarlo {#acting-intents-on}

1. El operador establece `intentExecutionPreview.enabled` en `true` en el archivo de valores y lo aplica con `dcctl upgrade --values`. Hazlo solo cuando todos los pods de device-management y automation ejecuten v2.1. Conserva en ese archivo los ajustes que ya tengas.
2. Una persona con `intent:actuation-policy` en todo el tenant llama a `setIntentExecutionPolicy(enabled: true)` en el endpoint de device-management. `intentExecutionPolicy` lo consulta.
3. Haz que la versión publicada se [revise y apruebe](#intent-promotion-review).
4. Llama a `prepareIntentExecution(token, version, approvalDigest)` en el endpoint de automation. Vuelve a comprobar la aprobación y a los revisores y entrega los términos a device-management. Todavía no actúa nada.
5. Lee `intentExecution(intentToken)` en el endpoint de device-management: la especificación exacta, el número de dispositivos revisados y cuándo termina la aprobación.
6. Llama a `startIntentExecution(intentToken, termsDigest)` con el `termsDigest` que leíste. Requiere `intent:actuation-policy`, `device:write` y `fleet:operate`, tu propia sesión y un segundo factor verificado en los últimos cinco minutos. Los cambios masivos se ejecutan en tu nombre, así que la intención se detiene si pierdes esos permisos.

### Qué la limita {#acting-intents-limits}

- Un cambio masivo a la vez por intención, para 50 dispositivos como máximo y a un dispositivo por segundo. Entre ellos pasan al menos 15 minutos, o el `reconcile.minIntervalSeconds` de la especificación aprobada si es más largo.
- Ningún dispositivo se cambia más veces que el límite diario de la propia intención. Todas las intenciones de un tenant usan juntas como máximo la mitad de sus cambios masivos diarios.
- Se detiene sola cuando falla uno de cada diez dispositivos de un cambio masivo, o cuando uno de cada diez no informa en una hora. Uno solo basta en un cambio masivo de menos de 20 dispositivos.
- Solo se cambian los dispositivos revisados. Un dispositivo nuevo en el grupo, una nueva versión publicada, una aprobación revocada o caducada, un propietario que perdió el acceso, o un revisor que perdió un permiso necesario o cuya identidad se restableció o eliminó la detienen y requieren una nueva revisión.
- El área de automatización confirma la aprobación cada minuto, y el primer cambio espera la primera confirmación posterior al inicio. Sin confirmación, por ejemplo porque el área está desactivada o no responde, ningún dispositivo se cambia pasados cinco minutos (`confirmedUntil`). Continúa cuando vuelven las confirmaciones y la aprobación sigue vigente.
- Se omite un dispositivo con una retención o una reclamación, y también el que una persona configuró hace poco, el que salió del grupo o el que ya tiene el valor. Cada dispositivo se comprueba de nuevo justo antes de cambiarlo.

### Detenerla {#acting-intents-stop}

`stopIntentExecution(intentToken)` requiere `device:write`. Cuando responde, la intención no cambia ningún dispositivo más y su cambio masivo abierto se cancela. `setIntentExecutionPolicy(enabled: false)` hace lo mismo con todas las intenciones del tenant. Suspender o retirar la intención, publicar otra versión o revocar su aprobación la detiene de inmediato; si en ese momento no se puede contactar con device-management, se detiene en un máximo de cinco minutos. Cancelar a mano su cambio masivo abierto termina el permiso al mismo tiempo, y pausarlo lo termina en aproximadamente un minuto.

Desactivar la revisión con `setIntentActuationPolicy(enabled: false)` detiene todas las intenciones activas del tenant antes de responder. Si se rechaza con `WITHDRAWAL_UNCONFIRMED`, la revisión está desactivada, pero no se ha confirmado que todas las intenciones se hayan detenido. Repite la llamada hasta que se complete. Sin esa confirmación, cada una se detiene en un máximo de cinco minutos.

El cambio masivo de una intención no se puede iniciar ni reanudar a mano.

Una aprobación inicia una intención una sola vez. Una intención detenida necesita una nueva revisión, y volver a activar un interruptor no reinicia nada.

Detenerla conserva los valores ya enviados. Para restaurarlos, detén primero la intención y después [revierte el cambio masivo](./bulk-changes.md#reverse) que indica `lastBulkChange`.

### Por qué no ocurre nada {#acting-intents-waiting}

| `waitingCode` o `stopCode` | Significado |
| --- | --- |
| `WAVE_OPEN`, `WAVE_INTERVAL` | El último cambio masivo aún recoge respuestas, o aún no toca el siguiente: no han pasado 15 minutos, o el intervalo aprobado si es más largo. |
| `NOTHING_ELIGIBLE` | Ningún dispositivo necesita el cambio y puede recibirlo ahora. |
| `TENANT_WAVE_LIMIT` | Las intenciones del tenant usaron su mitad de los cambios masivos diarios. |
| `DESIRED_CONFIGURATION_CLOSED` | El tenant aplica las retenciones de control y las reclamaciones. |
| `AWAITING_CONFIRMATION` | Recién iniciada: la primera confirmación de la aprobación llegará en menos de un minuto. |
| `WAVE_FAILED` | No se pudo crear o iniciar un cambio masivo, por ejemplo porque el tenant tiene demasiados en curso. Se vuelve a intentar. |
| `UNREVIEWED_MEMBER`, `TARGET_TOO_LARGE` | Detenida: el grupo contiene un dispositivo que nadie revisó, o más dispositivos que el límite aprobado. |
| `AUTHORITY_REVOKED` | Detenida: la persona que inició la intención perdió un permiso necesario para iniciarla. |
| `PLAN_CHANGED` | Detenida antes de su primer cambio masivo: el plan revisado ya no es el más reciente. |
| `FAILURE_THRESHOLD`, `AMBIGUITY_THRESHOLD` | Detenida: fallaron demasiados dispositivos, o no respondieron. |
| `APPROVAL_WITHDRAWN`, `APPROVAL_EXPIRED`, `REVIEWER_LOST` | Detenida: la aprobación ya no cubre la intención, o un revisor ya no cumple los requisitos. |
| `INTENT_SUSPENDED`, `INTENT_RETIRED` | Detenida: una persona suspendió o retiró la intención. |
| `USER`, `WAVE_ABORTED` | Detenida por una persona: con `stopIntentExecution` o al pausar el cambio masivo, o al cancelar el cambio masivo. |
| `INTENT_EXECUTION_OFF`, `TENANT_EXECUTION_OFF` | La instancia o el tenant no permite intenciones que actúen. |

---
title: Cambios masivos en dispositivos
---

# Cambios masivos en dispositivos

Usa `dcctl bulk-change` para planificar, crear, iniciar, consultar, pausar, reanudar, abortar o revertir un cambio `config.set` en varios dispositivos, y para resolver las líneas que quedaron ambiguas. Establece o elimina una clave de configuración declarada con ámbito SHARED.

Los cambios masivos se sirven desde v1.10, en la API GraphQL de device-management (`createBulkChange`, `startBulkChange`, `bulkChange` y las demás aparecen en la [referencia del esquema GraphQL](/reference/graphql/)) y mediante estos comandos. Las operaciones originales de GraphQL de cambios masivos y los comandos originales de `dcctl bulk-change` están cubiertos por la [política de compatibilidad](../deployment/versioning-policy.md#covered-interfaces) desde v1.12. Al conectarte a un servidor anterior a v1.10, `dcctl` muestra **this instance does not serve bulk changes**. Durante una actualización gradual a v1.10, el esquema descubierto y el pod que responde pueden diferir, y solo los pods actualizados aplican líneas; **still upgrading; retry** indica que debes esperar y volver a intentarlo. Una API no disponible nunca se presenta como un token inexistente.

El descubrimiento de capacidades de instantáneas mediante `bulkChangeSnapshotCapabilities` está cubierto a partir de v1.18.

**Funciones en vista previa.** Ejecutar `config.set` sobre una instantánea sigue siendo una función en vista previa que requiere activación explícita. Los tipos `facets.set`, `devices.setEnabled`, `groups.membership` y `commands.send` también están en vista previa. Estas designaciones no modifican las garantías de compatibilidad de las operaciones y opciones existentes.

Un cambio solo se ejecuta cuando la instancia está activada para ello: `dcctl bulk-change readiness` incluye `config.set` entre los tipos ejecutables cuando la base de datos aplica el protocolo de escritura de atributos de dispositivo y tu tenant no tiene filas de atributos huérfanas. Iniciar y reanudar comprueban esos mismos dos hechos.

Después de un despliegue de device-management, incluido uno que establece `DC_FLEET_STRIPED_ACCOUNTING=true`, al crear un cambio masivo con instantáneas puedes recibir el código de GraphQL `BULK_CHANGES_NOT_ACTIVATED` con el mensaje `snapshot writers have not converged`. Cada réplica comprueba los pods aproximadamente cada 5 segundos y requiere 30 segundos ininterrumpidos de comprobaciones correctas. Cuando todos los pods de device-management ejecuten la misma compilación con la vista previa de instantáneas de 100 000 dispositivos habilitada, espera unos 35 segundos y vuelve a enviar la misma solicitud.

Para activar la vista previa de instantáneas, aplica `fleetSnapshotScalePreview.enabled: true` en los valores de la instancia con `dcctl upgrade --values`. Usa las mismas referencias y los mismos identificadores de imagen en ejecución en todos los escritores de device-management. La espera de convergencia también se aplica al reanudar un cambio basado en instantánea. Si una réplica antigua devuelve `OPERATION_NEWER_THAN_SERVER`, espera a que termine el despliegue antes de reintentar. El recuento de progreso `BulkChangeProgress.retrying` incluye los dispositivos que esperan otro intento.

## Acceso {#access}

Inicia sesión como miembro del tenant con `--tenant`, `--email` y `--password`; usa `--otp` cuando se solicite un segundo factor. Selecciona el host con `--server` y `--tls`, o usa `--instance` para leer el host y la configuración TLS declarados.

Planificar, crear, iniciar, reanudar, revertir y resolver requieren `device:write` y `fleet:operate`. Pausar y abortar requieren `device:write`; las consultas requieren `device:read`. Las identidades de agente o servicio y los miembros con ámbito restringido no pueden usar estas operaciones. El nombre obsoleto `dcctl fleet-op` conserva únicamente `readiness`.

## Iniciar un cambio en la consola {#console}

Inicia sesión con una cuenta personal que abarque todo el tenant. Abre **Dispositivos → Cambios masivos** con `device:read`. Para ejecutar un cambio, tu rol también necesita `device:write` y `fleet:operate`. Puedes concederlos mediante un rol personalizado. El comodín `*` incluye ambos.

1. Elige **Iniciar un cambio**. Busca dispositivos o pega hasta 10 000 tokens, uno por línea. Asigna un nombre al cambio e introduce una clave de configuración SHARED declarada. Elige el tipo y el valor o selecciona **Eliminar ajuste**.
2. Define la frecuencia de envío, los umbrales de pausa opcionales y el plazo de respuesta. Pulsa **Ver plan**. Comprueba los destinos, los totales admitidos y rechazados y los ejemplos de rechazos. Vuelve atrás para corregir la lista o los ajustes y revisar el plan de nuevo.
3. Pulsa **Crear cambio** para fijar los destinos en READY. Si pierdes la respuesta, reintenta desde la misma vista previa para reutilizar el token de solicitud. Si saliste de la página, consulta la lista antes de crear otro cambio.
4. Revisa el contrato sellado, su resumen criptográfico y las líneas de los dispositivos. Si el plan cambió, comprueba los nuevos resultados antes de aprobarlo. Marca la casilla de revisión y pulsa **Iniciar cambio**. La consola envía el resumen mostrado por el servidor. Crear el cambio lo deja en espera.

En la página de detalle, **Pausar** detiene los nuevos envíos de un cambio en ejecución. Revisa los límites, pulsa **Vista previa de reanudación** y después **Reanudar**. No puedes reanudar si amplías el contrato o aún se alcanza un umbral. Tras la confirmación, **Abortar** cancela definitivamente las líneas sin enviar de un cambio listo, en ejecución o pausado. Puedes pausar y abortar con `device:write` aunque pierdas `fleet:operate`.

Si el original ya se envió o se abortó, pulsa **Revertir cambio** y revisa las líneas afectadas. Los cambios posteriores se protegen por defecto. Sobrescribirlos requiere un segundo factor reciente. Si se solicita, verifica un código de la aplicación para reintentar una vez o cancela para detenerte. Si no tienes segundo factor, configura primero una aplicación de autenticación. **Crear reversión** genera un cambio independiente en READY. Revísalo e inícialo como antes. No puedes revertir una reversión.

El flujo de configuración anterior usa listas explícitas de dispositivos. Si falta la activación o una réplica no puede ejecutar el cambio durante una actualización, actualiza la vista y reintenta tras la activación o el despliegue. Los ejemplos de terminal que siguen corresponden a cambios de configuración.

## Desplegar firmware en una lista ordenada de dispositivos {#firmware}

1. En **Dispositivos → Cambios masivos**, elige **Iniciar un cambio → Actualizar firmware** cuando el tipo esté disponible. Usa una cuenta personal con acceso a todo el tenant y los permisos `device:read`, `device:write`, `fleet:operate`, `artifact:read` y `artifact:write`. Si tu perfil no incluye el área `update-management` (los perfiles `default` y `full` sí la incluyen), actívala con `--enable-area update-management`.
2. Introduce el token del artefacto disponible y los tokens de los dispositivos en el orden de despliegue. Define la tasa y el máximo simultáneo. Para exigir que el primer dispositivo se actualice antes de reservar los demás, activa la opción de prueba. El despliegue empieza por el dispositivo de prueba; no se garantiza el orden en que empiezan los demás.
3. Revisa la huella del artefacto, el firmante registrado y los destinos en la vista previa. Crea el cambio y revisa el contrato sellado. Si pierdes la respuesta de creación, repite la misma solicitud con el mismo token. Si cambió la huella o el firmante, revisa el nuevo contrato sellado antes de aprobarlo. Usa la huella del contrato sellado para iniciar.
4. Consulta las reservas y el resultado de cada intento. Pausar y abortar detienen las nuevas reservas. Si la reserva de una línea ya se confirmó, aún puede enviarse y recibir un resultado. Abortar cancela las líneas que seguían planificadas. Consulta el cambio si pierdes la respuesta de un control. Un intento con resultado desconocido conserva su plaza. Si un operador lo cancela, libera la plaza sin consumir el presupuesto de fallos. Si falla el primer dispositivo de prueba, el cambio se pausa e indica el motivo. Para actualizar los restantes, crea un cambio nuevo y aprueba su contrato.
5. Una línea pasa a `AMBIGUOUS` cuando se desconoce el resultado de la actualización, o cuando el servicio de actualizaciones no responde sobre ella durante 7 días. Después de comprobar el dispositivo, registra tu veredicto con [Resolver líneas ambiguas](#resolve). Si la línea del primer dispositivo (de prueba) es ambigua, el cambio se pausa. Resuelve esa línea (necesita además `artifact:write` y un segundo factor reciente) y después reanuda. Si la resuelves como confirmada, los demás dispositivos continúan. Si la resuelves como fallida, se rechaza la reanudación: crea un cambio nuevo. Si se sustituye un dispositivo, la consola indica que su línea se detuvo por ese motivo. El cambio no actualiza el dispositivo sustituto. Para dejar de esperar una actualización desconocida, llama además a `abandonUnknownUpdate` en update-management, con el `otaAssignmentToken` de la línea como `assignmentToken` y un `reason` (necesitas `artifact:write`). Comprueba la versión que ejecuta el dispositivo antes de darla por buena.

La API GraphQL de gestión de dispositivos ofrece el mismo flujo. Busca una entrada `ota.assign` disponible con el protocolo 4 en `bulkChangeReadiness.kindAvailability`. Usa la misma variable `request` para la vista previa y la creación. Por ejemplo:

```json
{"request":{"token":"meter-firmware-1","name":"Meter firmware","kind":"ota.assign","deviceTokens":["meter-001","meter-002"],"otaAssign":{"artifactToken":"meter-fw-2","maxInFlight":1,"canaryFirst":true},"safety":{"maxPostsPerSecond":1}}}
```

```graphql
query Preview($request: BulkChangeCreateRequest!) { planBulkChange(request: $request) { otaContract planDigest contractDigest admittedCount refusedCount } }
mutation Create($request: BulkChangeCreateRequest!) { createBulkChange(request: $request) { token contract planDigest contractDigest } }
mutation Start($token: String!, $digest: String!) { startBulkChange(token: $token, contractDigest: $digest) { dispatch } }
query Lines($token: String!) { bulkChangeLines(token: $token, criteria: {pageNumber: 1, pageSize: 20}) { results { ordinal posting code detail otaAssignmentToken otaAttemptToken } } }
```

Compara las dos huellas después de crear el cambio. Usa `bulkChange` para consultar el estado, `pauseBulkChange` o `abortBulkChange` para detener el envío y `previewBulkChangeResume` seguido de `resumeBulkChange` con la huella del contrato de la vista previa para reanudar. Las líneas OTA requieren `artifact:read`. La comprobación `bulkChangeEvidenceExport` y la descarga de evidencia firmada también requieren `artifact:read`, además de los permisos habituales de exportación.

## Enviar un comando a muchos dispositivos (vista previa) {#commands}

Un cambio masivo de tipo `commands.send` envía un comando, con los mismos parámetros, a un máximo de 10 000 dispositivos de una lista y registra el resultado de cada uno. **Un comando enviado no se puede revertir**, por lo que este tipo no admite reversión.

1. En **Dispositivos → Cambios masivos**, elige **Iniciar un cambio → Enviar un comando**. Usa una cuenta personal con acceso a todo el tenant y los permisos `device:read`, `device:write`, `fleet:operate`, `command:read` y `command:write`.
2. Introduce los dispositivos, elige el comando y completa sus parámetros. El formulario sigue el primer dispositivo de la lista. La vista previa comprueba todos los dispositivos: se rechaza, con el motivo, un dispositivo deshabilitado o cuyo perfil publicado no acepta el comando o sus parámetros.
3. Define la tasa, los umbrales de pausa y el plazo de respuesta. Ese plazo es también el tiempo que un comando espera a su dispositivo.
4. Crea el cambio, revisa el contrato sellado e inícialo.

El comando de cada dispositivo es un comando normal: las ventanas de mantenimiento, las [retenciones de control](./control-holds.md), la sustitución de dispositivos y los límites de comandos del tenant se aplican igual que al enviar un solo comando a ese dispositivo. Si alguno de ellos rechaza el comando, la línea muestra el mismo motivo. El comando aparece en el historial del dispositivo y la línea del cambio muestra su token.

| Línea | Significado |
| --- | --- |
| `CONFIRMED` | El dispositivo informó de que el comando se completó correctamente. |
| `FAILED` | El dispositivo rechazó el comando, o el comando terminó sin entregarse. |
| `AMBIGUOUS` | El resultado es desconocido. Es posible que el comando se haya ejecutado. |
| `REFUSED` | El comando nunca se envió a este dispositivo. El código indica el motivo. |

Una línea ambigua nunca se vuelve a enviar, ni siquiera al reanudar el cambio. Una respuesta solo cuenta hasta que el comando caduca: si llega después, se ignora, igual que con un comando individual. Comprueba el dispositivo y [registra tu veredicto](#resolve), que para este tipo necesita además `command:write`. Una línea también pasa a `AMBIGUOUS` si el servicio de comandos no responde sobre ella durante 7 días; si esa respuesta llega más tarde, la línea la adopta. Un comando que sigue esperando a su dispositivo no es ambiguo: su línea permanece abierta hasta que el propio comando caduque. Si eliminas un dispositivo cuyo comando puede haberse enviado ya, su línea queda en `AMBIGUOUS`, con el código `TARGET_ERASED`.

**Pausar** detiene los comandos nuevos. **Abortar** los detiene definitivamente. Un envío que ya está en curso al pausar o abortar todavía puede completarse durante unos 30 segundos. El cambio también se pausa, y no envía nada más, si la persona que lo aprobó pierde el permiso. Los comandos ya enviados no se pueden retirar y sus resultados siguen llegando. La exportación de evidencia firmada no está disponible para este tipo.

En la API GraphQL, busca una entrada `commands.send` disponible con el protocolo 5 en `bulkChangeReadiness.kindAvailability` y usa las mismas operaciones que en cualquier otro cambio. Lee `commandToken` en cada línea:

```json
{"request":{"token":"dim-lamps-1","name":"Dim lamps","kind":"commands.send","deviceTokens":["lamp-001","lamp-002"],"commandsSend":{"command":"dim","payload":"{\"level\":40}"},"safety":{"maxPostsPerSecond":10,"failureThreshold":5,"settleDeadlineSeconds":3600}}}
```

Para enviar un comando a un grupo, o sin la vista previa ni los umbrales de pausa de un cambio masivo, usa un [lote de comandos](./commanding-a-fleet.md).

## Planificar y crear {#plan-and-create}

Prepara un archivo UTF-8 con un token de dispositivo por línea no vacía, o repite `--device TOKEN`. Usa una sola fuente de destinos. Se admiten hasta 10.000 tokens y 1 MiB de datos de archivo.

```bash
cat > devices.txt <<'EOF'
meter-001
meter-002
EOF

dcctl bulk-change plan --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password>
dcctl bulk-change create --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password> -o json
```

El plan no escribe datos y muestra los recuentos admitidos y rechazados, los motivos de rechazo y los resúmenes criptográficos del servidor. Crear fija los destinos en READY y devuelve el contrato y su resumen. Los dispositivos inexistentes se convierten en líneas rechazadas.

Usa `--value V --type T` con STRING, LONG, DOUBLE, BOOLEAN o JSON, o `--unset` sin valor ni tipo. Un valor STRING vacío es válido. Los límites opcionales son `--max-posts-per-second` (10 por defecto, máximo 50), `--failure-threshold` y `--ambiguity-threshold` (recuentos positivos; sin límite si se omiten), y `--settle-deadline` (24h por defecto, entre 60s y 168h; duración o segundos enteros).

El token predeterminado es SHA-256 de `tenant || bytes exactos del archivo || kind || intención canónica`. Los valores repetidos de `--device` usan su matriz JSON ordenada en lugar de los bytes del archivo. Una solicitud idéntica devuelve el cambio original; otra solicitud con el mismo token produce un conflicto. Los finales de línea afectan al token. Usa `--token` para elegirlo y `--name` para un nombre visible; por defecto, el nombre es el token. Cambiar los límites con un token predeterminado puede producir un conflicto: elige otro token para una solicitud nueva.

## Revisar e iniciar {#review-and-start}

Revisa el contrato devuelto al crear y copia su `contractDigest` exacto en start. El cliente nunca calcula el resumen de aprobación.

```bash
dcctl bulk-change start <token> --contract-digest <reviewed-server-digest> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change status <token> --watch --tenant acme --email operator@example.com --password <password>
```

El estado siempre muestra por separado el despacho y las evidencias. Códigos de salida:

| Código | Significado |
| --- | --- |
| 0 | DISPATCHED y evidencias CLOSED |
| 1 | Sigue en curso sin watch, estado desconocido, interrupción o error |
| 3 | PAUSED |
| 4 | ABORTED, incluso si las evidencias siguen OPEN |

DISPATCHED con evidencias OPEN sigue esperando veredictos de los dispositivos. Watch consulta hasta que se cierren las evidencias, se pause o aborte el cambio, o lo interrumpas. Con `-o json`, cada muestra es un objeto JSON en una línea independiente.

## Consultar líneas {#inspect-lines}

La consola muestra el **Último error** de la operación y cuándo ocurrió, incluso después de que termine el envío. El contador **En reintento** indica por separado cuántas líneas esperan un reintento. Los campos de GraphQL correspondientes son `lastErrorCode`, `lastErrorAt` y `progress.retrying`.

Una línea que espera un reintento muestra **Error con reintento pendiente**. Una línea que se envió después de un error recuperable muestra **Error superado**. Las líneas rechazadas, omitidas, canceladas y otras líneas con un error recuperable registrado muestran **Último error recuperable**. La consola incluye la hora del error de cada línea cuando está disponible. Las versiones anteriores del servicio GraphQL y los reintentos registrados antes de que se guardara la hora por línea pueden proporcionar solo el código de error.

Una espera `RATE_LIMIT` aparece como **Control del ritmo**. Cuando la operación, el inquilino o la instancia alcanzan su límite de frecuencia de envío, el envío espera a que haya permisos disponibles.

El cliente lee todas las páginas por orden de ordinal de entrada. Los filtros se aplican en el servidor. JSON incluye aplicación, resolución, fundamento de las evidencias, revisiones, errores y borrado de identificadores; CSV entrecomilla comas, comillas y saltos de línea.

```bash
dcctl bulk-change lines <token> --posting POSTED --settlement AMBIGUOUS -o csv --tenant acme --email operator@example.com --password <password>
dcctl bulk-change lines <token> --devices-file devices.txt -o json --tenant acme --email operator@example.com --password <password>
```

La opción `--devices-file` une el archivo original por ordinal y añade `inputToken` como procedencia aportada por el usuario, separada del `targetToken` del servidor. Usa el archivo original en el mismo orden. Los duplicados se normalizan igual que al crear. Los identificadores borrados permanecen ocultos. Un resultado vacío puede indicar que las líneas caducaron pero la cabecera sigue existiendo; una cabecera inexistente es un error.

## Pausar, reanudar y abortar {#pause-resume-and-abort}

```bash
dcctl bulk-change pause <token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resume <token> --max-posts-per-second 2 --tenant acme --email operator@example.com --password <password>
dcctl bulk-change abort <token> --tenant acme --email operator@example.com --password <password>
```

Pausar detiene las nuevas aplicaciones hasta reanudar. Los límites omitidos al reanudar no cambian. Resume acepta la velocidad, los umbrales y `--contract-digest` opcional; sin este último, solicita una vista previa al servidor y usa su resumen. Esta versión rechaza ampliar el contrato o reanudar con umbrales aún superados.

Abortar cancela permanentemente las líneas pendientes. Las líneas ya aplicadas siguen recibiendo veredictos y las evidencias pueden permanecer OPEN. Un tiempo de espera agotado al obtener la exclusión de control es un error; consulta el estado antes de decidir qué hacer.

## Revertir un cambio masivo {#reverse}

Una reversión es un nuevo cambio masivo que restaura, línea por línea, el valor que cada dispositivo tenía antes del original. Solo se puede revertir un cambio masivo en DISPATCHED o ABORTED, y una reversión no puede revertirse a su vez.

```bash
dcctl bulk-change reverse <token> --token <reversal-token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change reverse <token> --token <reversal-token> --create -o json --tenant acme --email operator@example.com --password <password>
```

Sin `--create` no se escribe nada: el servidor indica cuántas líneas se revertirían, cuántas cambiaron después de aplicarse el original, cuántos dispositivos fueron borrados, cuántas líneas ya restauró otra reversión, cuántas nunca se aplicaron y los resúmenes. Con `--create` la reversión se crea en READY. Revisa su contrato e iníciala con su `contractDigest`, como cualquier cambio masivo. Repetir `--create` con el mismo `--token` y la misma solicitud devuelve la primera reversión.

`--token` es obligatorio y nombra la reversión; `--name` toma su valor por defecto. `--ordinals 1,4,9` revierte solo esas líneas del original; si se omite, se revierten todas las líneas aplicadas. Las opciones de velocidad, umbrales y `--settle-deadline` funcionan igual que al crear.

Una línea cuyo valor cambió después de aplicarse el original se rechaza con CHANGED_SINCE, de modo que un cambio posterior nunca se sobrescribe por accidente. Para aplicarla de todos modos, añade `--override-changed` (todas las líneas seleccionadas) o `--override-ordinals 4,9` (solo esas líneas). Crear una reversión con una anulación requiere un segundo factor verificado en los últimos cinco minutos; consulta [segundo factor](#second-factor).

## Resolver líneas ambiguas {#resolve}

Una línea pasa a AMBIGUOUS cuando ninguna evidencia del dispositivo la decidió antes de su plazo. Una persona puede registrar un veredicto sobre ella:

```bash
dcctl bulk-change resolve <token> --ordinals 3,7 --verdict confirmed --note "checked on site" --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resolve <token> --all-ambiguous --verdict failed --note "devices offline since the outage" --tenant acme --email operator@example.com --password <password>
```

Selecciona líneas con `--ordinals` o todas las líneas ambiguas con `--all-ambiguous`. `--verdict` es `confirmed` o `failed`, y `--note` (de 1 a 1000 caracteres) explica el motivo. Las líneas que no son ambiguas no cambian. Un veredicto es el juicio de una persona, no una evidencia del dispositivo: si un informe posterior lo contradice, la línea conserva el veredicto y se marca su indicador de evidencia, visible en `lines -o json`. Resolver siempre requiere un segundo factor reciente.

## Segundo factor {#second-factor}

Resolver, y crear una reversión con una anulación, requieren tu propio inicio de sesión con un segundo factor verificado en los últimos cinco minutos. Una cuenta sin segundo factor se rechaza; configura antes una aplicación de autenticación. Las identidades de agente o servicio siempre se rechazan.

dcctl inicia sesión al empezar el comando, por lo que un código pasado con `--otp` suele ser lo bastante reciente. Si el servidor aún pide uno más reciente (por ejemplo, porque el inicio de sesión usó un código de recuperación, que aquí no cuenta), el comando vuelve a iniciar sesión una vez y pide un nuevo código de autenticación en el terminal. Sin terminal, se detiene e indica `--otp`: vuelve a ejecutar el comando con un código nuevo. La solicitud solo se reenvía tras ese rechazo, que no escribe nada.

## Evidencia firmada {#signed-evidence}

La política de compatibilidad cubre la evidencia firmada desde v1.16.

La evidencia de un cambio masivo se puede exportar como un único archivo firmado: su contrato y aprobaciones, cada destino con su resultado de envío y de liquidación, y su diario, capturados de una vista coherente de lo que registró la instancia. Un auditor verifica el archivo sin conexión, sin acceso a la instancia. Un cambio `DISPATCHED` o `ABORTED` se puede exportar mientras se conserve su evidencia; una evidencia `OPEN` significa que algunos resultados aún pueden liquidarse, y una exportación posterior los recoge. El archivo contiene los valores de configuración aprobados y los nombres de las personas que propusieron y aprobaron el cambio, así que guárdelo como guardaría esos registros.

**El operador de la instancia configura el emisor una vez y entrega su confianza.** Inicie sesión con una identidad que tenga `settings:write` (inicialización) o `settings:read` (confianza); no se selecciona ningún tenant:

```bash
dcctl bulk-change evidence initialize --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
dcctl bulk-change evidence trust --out trust.json --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
```

Hasta que se ejecute `initialize`, toda exportación se rechaza con `EVIDENCE_UNAVAILABLE`. `trust` imprime el ID del emisor y escribe el documento de confianza público: las claves de evidencia de la instancia, con cuándo se activó, retiró o revocó cada una. Entregue el documento y el ID del emisor a los auditores por un canal propio, no a través de la instancia que están comprobando. Vuelva a obtenerlo y a entregarlo después de cualquier cambio de clave y después de una restauración: una clave revocada solo falla la verificación para un verificador cuyo documento de confianza indique que está revocada. Restaurar una copia de seguridad antigua puede devolver un registro de claves antiguo; compare el documento de confianza de la instancia restaurada con el último que entregó antes de reanudar las exportaciones. Las mismas operaciones están en la API de administración de device-management, `/api/device-management/admin/graphql`, que solo acepta tokens de identidad.

**Un miembro del tenant exporta.** Necesita `device:read` y `fleet:export-evidence`, una membresía en todo el tenant y HTTPS:

```bash
dcctl bulk-change evidence export CHANGE --out change.dcevidence --tenant TENANT --server dc.example.com --tls --email you@example.com --password "$DC_PASSWORD"
```

El archivo se escribe en `--out` solo cuando ha llegado completo y nombra su tenant y ese cambio; una descarga fallida o interrumpida deja `--out` como estaba. `EVIDENCE_BUSY` significa que la instancia ya está preparando otras exportaciones; vuelva a intentarlo en breve. **still upgrading; retry** significa que la solicitud llegó a una réplica que todavía no sirve evidencia.

La comprobación de la exportación y la descarga exigen que el inicio de sesión del que procede tu token siga abierto, y la descarga lo comprueba de nuevo antes de enviar el archivo. En cuanto cierras la sesión, o se terminan las sesiones de tu cuenta, se rechaza toda comprobación o descarga hecha con un token de ese inicio de sesión, aunque el token aún no haya caducado. Vuelve a iniciar sesión con una membresía y unos permisos que cumplan los requisitos.

**Un auditor verifica**, con el documento de confianza y el ID del emisor del operador y el tenant al que debe pertenecer el archivo:

```bash
dcctl bulk-change evidence verify change.dcevidence --trust trust.json --issuer ISSUER --tenant TENANT --change CHANGE
```

`verify` solo lee archivos locales. Termina con un estado distinto de cero ante cualquier fallo y, solo después de superar todas las comprobaciones, imprime el emisor, el tenant, el cambio, la hora de captura, el estado de la evidencia y el ID del documento de confianza usado. La firma atestigua lo que la instancia registró en el momento de la captura, según el reloj del emisor; no es una declaración de los dispositivos.

### Límites {#evidence-limits}

Cada exportación tiene límites. Un cambio cuya evidencia supera un límite se rechaza; nunca se genera un archivo parcial ni dividido.

| Límite | Valor |
| --- | --- |
| Tamaño del archivo, firma incluida | 128 MiB (134.217.728 bytes) |
| Un registro del archivo | 1 MiB |
| Destinos en una exportación | 10.000 |
| Eventos del diario en una exportación | 50.000 |
| Captura, preparación y firma, antes de enviar el primer byte | 30 segundos |
| Una descarga en el servidor, transferencia incluida | 120 segundos |
| Una descarga en `dcctl` | 180 segundos |
| Exportaciones en curso en una réplica de device-management | 2, como máximo 1 por tenant |
| Volumen de preparación por réplica (`evidenceSpoolMiB`) | 288 MiB como mínimo, 320 MiB por defecto |

La tabla recoge los rechazos de exportación más comunes. Estas respuestas no incluyen ningún archivo de evidencia.

| Estado | Código | Significado |
| --- | --- | --- |
| 404 | `EVIDENCE_NOT_FOUND` | Falta el token, el token no es válido o no hay ningún cambio correspondiente en tu tenant. |
| 409 | `EVIDENCE_NOT_READY` | El cambio sigue en curso o se abortó antes de que quedara registrado un plan. |
| 410 | `EVIDENCE_PURGED` | Terminó el período de retención o se purgó parte de la evidencia. Reintentar da la misma respuesta. |
| 413 | `EVIDENCE_TOO_LARGE` | La evidencia del cambio está completa, pero supera un límite de la tabla. Reintentar da la misma respuesta: el cambio no se puede exportar como un único archivo firmado. |
| 429 | `EVIDENCE_BUSY` | La réplica ya está preparando dos exportaciones, o una para su tenant. Vuelva a intentarlo después del intervalo de `Retry-After`. |
| 503 | `EVIDENCE_UNAVAILABLE` | No se pudo preparar la exportación. Comprueba que el emisor esté inicializado y el disco de preparación esté disponible. Una captura que supera los 30 segundos también devuelve este código y descarta el contenido preparado. |

## Dimensionamiento {#sizing}

Ejecutar cambios masivos añade carga de escritura a la base de datos relacional (Postgres). Medido con un tenant al límite de 50 envíos por segundo, el primario de Postgres vació su registro de escritura anticipada (WAL) aproximadamente un 40 % más a menudo y usó alrededor de 0,3 núcleos de CPU más. La carga de NATS JetStream no cambió.

Coloca Postgres y NATS JetStream en discos separados. En un disco compartido, los fsync adicionales se encolan con las escrituras propias de JetStream y pueden aumentar la latencia de las confirmaciones de mensajes.

Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-bulk-change) para ver todas las opciones.

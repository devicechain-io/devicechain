---
title: Actualizaciones over-the-air
---

# Actualizaciones over-the-air

El servicio **`update-management`** entrega imágenes de firmware, software y configuración
a los dispositivos. Mantiene un catálogo de **artefactos** por inquilino, te permite **asignar** un
artefacto a un dispositivo, envía al dispositivo lo que necesita para obtener la imagen y sigue cada
**intento de actualización** hasta que el dispositivo demuestra que ejecuta la nueva versión.

:::note Estado
**Disponible hoy:** el catálogo de artefactos con una subida en streaming verificada, la asignación
a un dispositivo cada vez, [despliegues](#rollouts) que asignan un artefacto a un grupo de dispositivos,
un número limitado de dispositivos a la vez, [por etapas](#stages) y dentro de una [ventana de mantenimiento](#rollout-windows) si quieres, con pausa, reanudación, aborto y límite de fallos, una descarga reanudable mediante una concesión de corta duración y el
seguimiento de cada intento con plazos. La consola tiene pantallas para los artefactos, los
firmantes y los despliegues, y una pestaña Actualizaciones en cada dispositivo para asignar una actualización y
seguirla; consulta [Actualizaciones](../user-guide/updates.md) en la guía de usuario. Un pequeño
dispositivo de referencia del repositorio sigue todo el lado del dispositivo del protocolo; consulta
[Construir un dispositivo actualizable](../guides/building-an-updatable-device.md).
La ruta de actualización se validó contra ese dispositivo de referencia, no contra hardware de producción;
consulta [Qué se ha validado](#validated).

**Límites:** las
actualizaciones gestionadas son **solo por MQTT**: solo un dispositivo conectado por MQTT puede recibir una,
porque las asignaciones viajan por su canal MQTT. Los dispositivos que solo usan HTTP no pueden. La plataforma
no actualiza en absoluto los dispositivos [LwM2M](./lwm2m.md); se actualizan con comandos ordinarios.
[Sparkplug](./sparkplug.md) no define ninguna actualización de firmware, así que un nodo de borde Sparkplug solo
puede recibir una actualización gestionada si además se conecta como dispositivo MQTT ordinario. Consulta
[Qué dispositivos se pueden actualizar](#transports).
:::

## Activarlo {#enabling}

`update-management` forma parte del perfil `default` (y por tanto de `full`); solo los perfiles
`telemetry` e `ingest-only` lo dejan fuera, y `enabledFunctionalAreas` puede nombrarlo allí. Depende de `device-management` y guarda el contenido de los artefactos
en el [almacén de objetos](./object-storage.md): sin almacén configurado, declarar un artefacto se
rechaza con `OBJECT_STORE_NOT_CONFIGURED`.

### Antes de la primera actualización {#first-update}

Cuatro cosas tienen que cumplirse antes de que un dispositivo pueda recibir una actualización. Las dos
primeras son de la instancia, la tercera es una decisión que tomas una sola vez y la cuarta es el dispositivo.

1. **La instancia tiene un almacén de objetos.** Un volumen de sistema de archivos que más de un servicio pueda
   montar, o S3. Consulta [Una instancia sin almacén de objetos](#no-object-store).
2. **Se puede dar a los dispositivos un enlace de descarga.** El chart deriva la base del enlace del host del
   ingress de la instancia, así que esto se cumple en cualquier instancia con ingress; consulta
   `downloadBaseUrl` más abajo. La consola muestra un aviso en las pantallas de Actualizaciones cuando no es así.
3. **Hay un firmante registrado y el artefacto está firmado por él.** Por defecto
   (`allowUnverifiedArtifacts: false`) un artefacto que nadie ha firmado no se puede asignar: la asignación se
   rechaza con `UNVERIFIED_ARTIFACT_REFUSED`. Registrar un firmante requiere la autoridad `artifact:trust` y una
   clave pública que generas tú; sigue [Firmar actualizaciones](../guides/signing-updates.md). Activar
   `allowUnverifiedArtifacts` elimina el requisito y está pensado solo para instancias de desarrollo.
4. **El dispositivo habla el protocolo por MQTT** y tiene la clave pública del firmante. Consulta
   [Qué dispositivos se pueden actualizar](#transports) y
   [Construir un dispositivo actualizable](../guides/building-an-updatable-device.md).

Dos ajustes son decisiones deliberadas, no valores por defecto que dejar tal cual. Ambos están bajo
`functionalAreas.update-management.config.updates` en los values del chart:

| Ajuste | Por defecto | Significado |
| --- | --- | --- |
| `allowUnverifiedArtifacts` | `false` | Con `false`, solo se puede asignar un artefacto firmado por un [firmante](#signers) activo. Ponlo a `true` en una instancia de desarrollo o de pruebas para asignar también artefactos sin firmar. El valor se muestra en la consulta `updateManagementInfo`, de modo que se puede ver que una instancia lo tiene activado. |
| `downloadBaseUrl` | derivada del host del ingress | La URL pública por la que los dispositivos llegan al servicio, sin query ni fragmento. Si no la defines, el chart la fija en `<origen público>/api/update-management`, donde el origen es el host del ingress con `https` si el TLS del ingress está activado y `http` si no. Una clave que definas prevalece, y ponerla como cadena vacía desactiva las descargas. Sin ingress no hay origen del que derivarla, así que no se fija nada: no se puede dar a ningún dispositivo una concesión de descarga, y la petición del dispositivo se rechaza y se cuenta. Defínela en los values del chart; la superposición de ajuste de una Instance la rechaza, porque sigue al host de la instancia. Una base `http` en un host que no es loopback arranca, pero el servicio registra una advertencia, y un dispositivo rechaza una descarga `http` salvo que se le indique lo contrario. |

Los demás ajustes acotan el servicio:

| Ajuste | Por defecto | Significado |
| --- | --- | --- |
| `maxArtifactBytes` | 512 MiB | El artefacto individual más grande. No puede superar `maxTenantArtifactBytes`. |
| `maxTenantArtifactBytes` | 2 GiB | Lo máximo que pueden ocupar en total los artefactos de un inquilino. |
| `maxConcurrentUploads` | 4 | Subidas que una réplica procesa a la vez. |
| `maxConcurrentDownloads` | 16 | Descargas que una réplica sirve a la vez entre todos los inquilinos. Consulta los límites de admisión abajo. |
| `capabilityTtlSeconds` | 900 | Cuánto dura una concesión de descarga. Quince minutos es también el máximo; un valor mayor se rechaza al arrancar. |
| `sweepIntervalSeconds` | 30 | Cada cuánto busca la plataforma intentos cuyo dispositivo ha callado. |
| `deadlines.*` | consulta [más abajo](#deadlines) | Cuánto espera la plataforma en cada fase de un intento. |

Cada réplica permite una descarga simultánea por (inquilino, dispositivo, asignación), incluso
si el dispositivo renueva su concesión de descarga. La cuota de un inquilino es
`max(1, floor(maxConcurrentDownloads / 2))` (ocho por defecto). Mientras otro inquilino ocupe
un cupo, un inquilino que alcance o supere su cuota no puede iniciar otro flujo; los flujos
existentes continúan. Si ningún otro inquilino ocupa un cupo, puede usar todos los cupos
disponibles. Estos límites se aplican de forma independiente en cada réplica.

Una descarga rechazada devuelve HTTP **503** con `Retry-After: 5`. Tras una conexión interrumpida,
una descarga reanudada puede recibir esta respuesta durante unos **30 segundos** mientras el
servidor detecta la desconexión y libera el flujo anterior. Los dispositivos deben tratar 503
como reintentable y respetar `Retry-After` antes de reintentar, también al reanudar una descarga.

Un valor negativo, una clave desconocida, o una `downloadBaseUrl` relativa, con credenciales o con
query se rechazan al arrancar.

### Una instancia sin almacén de objetos {#no-object-store}

El contenido de los artefactos necesita un almacén de objetos, y el almacén se fija al crear la instancia
(consulta [el almacén de objetos](../deployment/bootstrap.md#object-store)). Hay un caso que requiere
cuidado. El perfil `default` incluye `update-management`. Cuando una instancia ejecuta el perfil `default` y su
almacén es un volumen de sistema de archivos `ReadWriteOnce` en un clúster que `dcctl` no creó, ese volumen lo
puede montar un solo servicio y otro ya lo ocupa. Por eso `dcctl` arranca `update-management` con
`updates.objectStore` en `none` en lugar de rechazar. Esto se aplica a un bootstrap nuevo y a una instancia
existente que incorpora el servicio al actualizar. El otro valor es `instance`, el predeterminado. `dcctl` fija `none` solo en ese
caso: un área que nombraste tú, el perfil `full`, un volumen compartible, S3 y un clúster que creó `dcctl` no
cambian. La superposición de ajuste no puede definir la clave, y una instalación solo con el chart puede usar
cualquiera de los dos valores; cualquier otro valor hace fallar el renderizado.

En ese modo el servicio funciona, y lo que no necesita contenido sigue funcionando: los firmantes, por ejemplo.
Declarar un artefacto y subir su contenido se rechazan con `OBJECT_STORE_NOT_CONFIGURED`, en lugar de
escribirse en un volumen que el servicio no tiene. `dcctl` lo indica al aplicar el cambio,
`updateManagementInfo` informa `objectStoreConfigured` como `false` y la consola muestra un aviso en las
pantallas de Actualizaciones.

Una instancia creada sin almacén no puede obtener uno al actualizar. Para usar actualizaciones en ella,
vuelve a crearla con `--object-store s3`, o con un almacén de sistema de archivos y
`--object-store-access-mode ReadWriteMany` sobre una clase de almacenamiento que lo admita.

## Artefactos {#artifacts}

Un artefacto se declara primero, sin contenido: `createArtifact` recibe un token, un **tipo**
(`FIRMWARE`, `SOFTWARE` o `CONFIGURATION`), un nombre, una etiqueta de versión, el **componente** del
dispositivo que actualiza (por ejemplo `firmware` o `app/agent`), el tamaño exacto en bytes, el
digest SHA-256 y los perfiles de dispositivo con los que es **compatible** (al menos uno; cada uno
debe existir). Nombre, componente y versión juntos son únicos dentro del inquilino. El tamaño
declarado se comprueba contra ambos límites antes de guardar nada.

El artefacto empieza en `UPLOADING`. Su contenido se envía después con un `PUT` HTTP a
`/api/update-management/updates/artifacts/{token}/content`, autenticado con un token de acceso del
inquilino que tenga `artifact:write`; la [referencia de la API GraphQL](../reference/graphql-api.md#endpoints)
explica los ajustes de ingress que necesita esa ruta. La subida se procesa en streaming y se juzga
por lo que realmente llegó: un cuerpo más largo o más corto que el tamaño declarado, o cuyo hash no
coincide con el digest, se descarta y el artefacto sigue en `UPLOADING`. Solo un contenido que
coincide deja el artefacto **`AVAILABLE`**, y a partir de ahí es inmutable. `retireArtifact` lo
retira de nuevas asignaciones; su registro y su contenido se conservan.

## Asignar una actualización {#assigning}

`assignArtifact(deviceToken, artifactToken)` indica a un dispositivo que instale un artefacto
`AVAILABLE`. El perfil del dispositivo debe estar en la lista de compatibles del artefacto, y la
asignación se rechaza (`UNVERIFIED_ARTIFACT_REFUSED`) salvo que el artefacto esté [firmado](#signers) por un
firmante activo o `allowUnverifiedArtifacts` esté activado. Un
[dispositivo deshabilitado](../guides/device-credentials.md#disabling-a-device) se rechaza con
`DEVICE_DISABLED`. El servicio comprueba el estado actual del dispositivo antes de emitir un enlace
y en cada descarga, incluso con un enlace anterior. Mientras el dispositivo está deshabilitado, sus
informes de actualización se descartan y las descargas se rechazan. Los informes de actualización y la sincronización
pueden tardar hasta cinco segundos en reflejar un cambio de estado. Deshabilitar un dispositivo no
cancela una actualización en curso. Los [plazos](#deadlines) siguen corriendo y pueden pasarla a
`TIMED_OUT` o `UNKNOWN`. Si vuelves a habilitar el dispositivo antes de que venza el plazo de la fase,
puede reanudar su asignación actual y reutilizar un enlace que siga vigente.
Al volver a habilitarlo, la plataforma le ofrece de nuevo su asignación actual. Un dispositivo trabaja hacia
**un objetivo por componente**:
**un objetivo por componente**:

- asignar mientras la actualización anterior del componente sigue en curso se rechaza hasta que esa
  actualización se cancele;
- asignar de nuevo el mismo artefacto mientras esa actualización está en curso devuelve la asignación existente;
- asignar cuando la actualización anterior ya terminó la **sustituye**, y se conserva el historial.

**Una asignación lleva la firma con la que se hizo.** Cuando el artefacto está firmado, al asignarlo se
elige la firma más antigua cuyo firmante sigue activo y se **fija** a la asignación. El mensaje que recibe
el dispositivo lleva `trust: SIGNED` junto con esa firma (base64 estándar), el `keyId` del firmante y el
`algorithm` (`ECDSA_P256_SHA256` o `ED25519`), y el dispositivo los comprueba con las claves en las que
confía. `signedBy` en la asignación indica el firmante al que está fijada. Una asignación hecha sin ninguna
firma de un firmante activo (solo posible mientras `allowUnverifiedArtifacts` esté activado) no fija nada y
sigue siendo `UNVERIFIED` en el protocolo. La firma fijada no cambia: si el firmante se revoca después, una
actualización ya en curso conserva la firma con la que se asignó y cada reenvío de la asignación es idéntico,
mientras que una asignación *nueva* de ese artefacto se rechaza. Si la plataforma no puede leer la firma
fijada, no envía nada en lugar de enviar la asignación como `UNVERIFIED`.

De esto se derivan dos cosas para los operadores:

- **Un dispositivo debe tener la clave de todos los firmantes que podrían fijarse.** Gana la firma más
  antigua de un firmante activo, así que el firmante contra el que se le indica verificar depende de quién
  haya firmado el artefacto. Instala la clave de un firmante nuevo en tus dispositivos **antes** de revocar
  el anterior, y antes de que las firmas del anterior dejen de ser las más antiguas entre las activas.
- **Desactivar `allowUnverifiedArtifacts` impide que se envíen las asignaciones sin firmar**, también el
  reenvío cuando un dispositivo se sincroniza. El dispositivo conserva lo que ya tenía; asigna un artefacto
  firmado para hacerlo avanzar.

`cancelUpdate` cancela al instante una actualización en cola. Antes de que empiece la instalación
registra la petición, y la actualización pasa a `CANCELLED` cuando el dispositivo confirma que ha
abandonado el trabajo. Una vez que el dispositivo ha empezado a instalar, la cancelación se
rechaza: una instalación no se puede revocar.

Leer el catálogo, las asignaciones y los firmantes requiere `artifact:read`. Cambiar el catálogo, asignar y
adjuntar una firma requieren `artifact:write`. Registrar o revocar un firmante requiere `artifact:trust`, que
está separado a propósito: poder publicar un binario no incluye decidir qué firma lo hace de confianza.

## Desplegar en un grupo {#rollouts}

Un **despliegue** asigna un artefacto a los dispositivos de un [grupo de dispositivos](../user-guide/groups-facets-browse.md),
un número limitado a la vez, y se puede pausar, reanudar y abortar.

1. `createUpdateRollout(request)` lo declara como `DRAFT`: el artefacto (que debe estar `AVAILABLE` y
   poder asignarse, igual que con `assignArtifact`), el grupo, `maxInFlight` (de 1 a 1000) y un
   `failureThreshold` opcional. Todavía no se resuelve ni se envía nada.
2. `startUpdateRollout(token)` **fija los miembros del grupo** como dispositivos del despliegue y lo pasa
   a `RUNNING`. Un dispositivo que se una al grupo después no forma parte del despliegue, y uno que salga
   sigue siendo destino; inicia un despliegue nuevo para llegar a los recién llegados. Un grupo dinámico
   se resuelve desde su versión publicada, que el despliegue registra. Un grupo de más de 10.000
   dispositivos se rechaza (`ROLLOUT_TOO_LARGE`) en lugar de recortarse. El despliegue registra qué
   dispositivo es cada miembro, no solo su token: un dispositivo eliminado mientras espera se omite
   (`DEVICE_NOT_FOUND`), y un dispositivo creado más tarde con el mismo token es un dispositivo distinto,
   que se omite con `DEVICE_REPLACED` aunque esté en el grupo.
3. Después el servicio asigna el artefacto a los dispositivos en orden, sin dejar nunca que más de
   `maxInFlight` tengan una actualización sin terminar. Cada dispositivo pasa por las mismas reglas que
   `assignArtifact`: un dispositivo que no existe, está deshabilitado, tiene un perfil incompatible o
   está ocupado con otra actualización se **omite** con el código de ese rechazo (`DEVICE_NOT_FOUND`,
   `DEVICE_DISABLED`, `INCOMPATIBLE_PROFILE`, `UPDATE_IN_PROGRESS`) y no ocupa plaza. Un dispositivo que
   ya está trabajando en el mismo artefacto, o que ya se actualizó a él, se cuenta con la asignación que
   tiene en lugar de recibir la orden otra vez.
4. El despliegue queda `COMPLETED` cuando no hay ningún dispositivo esperando y ninguno tiene una
   actualización sin terminar.

El resultado de un dispositivo es siempre su propio intento de actualización: `SUCCEEDED` cuando llegó a
`UPDATED`, `FAILED` para `FAILED` o `TIMED_OUT`, y `UNKNOWN` mientras el resultado es desconocido. **Un
dispositivo `UNKNOWN` conserva su plaza** dentro de `maxInFlight` y cuenta como fallo, porque puede haber
instalado la actualización y no haber vuelto.

| Control | Qué hace | Qué no hace |
| --- | --- | --- |
| `pauseUpdateRollout` | Ningún dispositivo más recibe la orden de actualizar. | Los dispositivos que ya se están actualizando continúan. |
| `resumeUpdateRollout` | El envío continúa. | No pone a cero el recuento de fallos: tras una pausa por umbral se rechaza (`ROLLOUT_FAILURE_THRESHOLD_REACHED`) salvo que pases un `failureThreshold` más alto. |
| `abortUpdateRollout` | Los dispositivos que aún no recibieron la orden quedan `CANCELLED` y el despliegue termina para siempre. También se cancela una actualización que espera una [ventana](#rollout-windows) y a la que su dispositivo no ha respondido, salvo que otro despliegue en marcha o en pausa quiera la misma actualización. | Los dispositivos que ya se están actualizando terminan, y se siguen mostrando. Cancela cualquiera de ellos con `cancelUpdate`. |

Cuando el número de dispositivos fallidos y desconocidos alcanza `failureThreshold`, el despliegue se
pausa solo con el motivo `FAILURE_THRESHOLD`. También se pausa con `ARTIFACT_NOT_ASSIGNABLE` si el
artefacto se retira, o pierde la firma que exige esta instancia, mientras está en curso.

### Por etapas {#stages}

Un despliegue puede avanzar por **cohortes** en lugar de tratar el grupo como uno solo: primero unos pocos
dispositivos canario, después una parte cada vez mayor y al final todos. Se definen al crear el despliegue, en la
consola o como `cohorts` en `createUpdateRollout`. La consola llama **etapa** a una cohorte. Una cohorte es una de estas tres cosas:

- `deviceTokens`, una lista de dispositivos canario, cada uno miembro del grupo del despliegue.
- `groupToken`, otro grupo cuyos dispositivos son los canarios. Su versión publicada se lee una vez, al crear el
  despliegue, y todos sus dispositivos deben ser miembros del grupo del despliegue.
- `percentage`, una parte de todo el grupo que cuenta también las cohortes anteriores. `10` y después `50`
  actualiza la primera décima parte y luego las cuatro siguientes.

Las cohortes canario van primero, los porcentajes aumentan y la última cohorte es `100`. Un plan tiene como
máximo 20 cohortes.

La siguiente cohorte empieza cuando todos los dispositivos de la actual han terminado sin fallos (un
dispositivo omitido o cancelado no la retiene). Con `manualPromotion`, el despliegue se pausa entonces y espera a
que una persona llame a `promoteUpdateRollout`. Tras un dispositivo fallido o desconocido, los
demás dispositivos de la cohorte se siguen actualizando, salvo que los desconocidos ocupen todo `maxInFlight`. Después, el despliegue se detiene antes de la cohorte siguiente con el
motivo `COHORT_FAILED`; continuar de todos modos es una decisión explícita (`overrideFailure`). Para detenerlo tras el primer
dispositivo así, pon `failureThreshold` en `1`.

`failureRate` es una segunda parada automática. Pausa el despliegue cuando más del `percentage` por ciento de
los resultados de los últimos `windowSeconds` son fallos o desconocidos, siempre que haya al menos
`minimumSamples`. `resumeHaltedUpdateRollout` anula esa parada concreta.

`updateRollout(token)` y `updateRollouts(criteria)` devuelven cada despliegue con su `progress` (recuentos
de dispositivos pendientes, en curso, correctos, fallidos, desconocidos, cancelados y omitidos), y
`updateRolloutTargets(token, criteria)` pagina sus dispositivos con su resultado, filtrables por
resultado. Los despliegues necesitan las mismas autoridades que las asignaciones individuales:
`artifact:read` para leerlos y `artifact:write` para crearlos y controlarlos. Un miembro limitado a
algunos clientes no puede ver ni controlar despliegues, porque un despliegue abarca dispositivos fuera
del alcance de ese miembro. Cada inicio, pausa, reanudación y aborto queda en el
[registro de auditoría](../user-guide/audit.md) a nombre de quien lo hizo.

Los despliegues siguen en marcha tras un reinicio y con varias réplicas del servicio: cada réplica hace
avanzar los despliegues en curso cada pocos segundos, y un despliegue lo hace avanzar una sola réplica a
la vez, así que el límite se respeta haya las réplicas que haya.

### Una hora de inicio y una ventana de mantenimiento {#rollout-windows}

Un despliegue puede llevar una hora antes de la cual no ordena actualizar a ningún dispositivo (`startAt`), una ventana
de mantenimiento semanal (`window`), o ambas. Se definen al crear el despliegue, que se inicia como siempre: un despliegue iniciado espera solo, y
`waitingUntil` dice hasta cuándo. No cambian una vez creado el despliegue.

Una ventana es una lista de aperturas semanales (un día, una hora local de inicio y una duración en minutos), una zona
horaria IANA y, si quieres, `holidays`: fechas en las que no empieza ninguna apertura. Con `useDeviceTimezone`, las aperturas se leen en la zona
horaria de cada dispositivo. Es el atributo `timezone` del dispositivo (primero `SERVER`, después `SHARED`; no se usa un valor que el propio dispositivo informe); si no lo tiene, el
atributo `timezone` de un área a la que el dispositivo está asignado (la primera por token); y si no, la zona del despliegue. Un dispositivo cuyo
atributo no es un nombre de zona IANA se omite con `INVALID_TIMEZONE`.

La ventana cubre dos momentos: cuándo se ordena a un dispositivo actualizar y cuándo empieza a instalar.

| Cuando la ventana se cierra, el dispositivo | Qué ocurre |
| --- | --- |
| no ha recibido la orden de actualizar | La recibe cuando la ventana se vuelve a abrir. |
| la recibió pero no ha respondido | Se le ofrece de nuevo la actualización cuando la ventana se vuelve a abrir. |
| está descargando o verificando | Termina y después **espera: no empieza a instalar** hasta que la ventana se vuelve a abrir. |
| ha empezado a instalar o se está reiniciando | Termina. Una instalación nunca se interrumpe. |

Un dispositivo que espera conserva su plaza dentro del límite de dispositivos que se actualizan a la vez. El tiempo con la ventana cerrada no
cuenta para los [plazos](#deadlines) anteriores a la instalación.

Mientras el despliegue está en pausa, a un dispositivo que no ha respondido no se le ofrece la actualización. Abortar el despliegue cancela
la actualización de ese dispositivo, salvo que otro despliegue en marcha o en pausa quiera la misma actualización: entonces
todavía se le puede ofrecer. Uno que ya trabaja en ella continúa en su propia ventana, igual que sin ventana.

**El dispositivo es quien respeta la ventana, así que tiene que saber hacerlo.** La asignación lleva la hora de apertura y la de cierre, y el dispositivo
empieza a instalar solo entre ellas. Con la ventana abierta pregunta a la plataforma e instala solo con la respuesta a esa pregunta, de modo que una
actualización cancelada mientras el dispositivo estaba sin conexión no se instala; un dispositivo que sigue sin conexión sigue esperando. Consulta
[qué hace el dispositivo](../guides/connecting-a-device.md#update-window). El dispositivo necesita un reloj correcto.

- Un dispositivo que ignora los campos que no conoce instala en cuanto ha verificado la imagen. Para esos dispositivos, deja tiempo suficiente
  entre el último dispositivo que recibe la orden y el final de tu periodo real de mantenimiento.
- Un dispositivo que rechaza los campos que no conoce, como el dispositivo de referencia de v2.0, rechaza una asignación con ventana. No se
  instala nada y la actualización termina por tiempo agotado. Actualiza esos dispositivos una vez sin ventana.

La plataforma y el dispositivo comprueban de nuevo la hora justo antes de actuar. Un mensaje que ya está en camino cuando la ventana
se cierra todavía puede llegar un instante después.

## Cómo avanza un intento {#states}

Cada asignación lleva un **intento**, cuyo estado la plataforma deriva de lo que informa el
dispositivo:

| Estado | Significado |
| --- | --- |
| `QUEUED` | Creado; el dispositivo aún no ha informado. |
| `INITIATED` | El dispositivo confirmó la asignación. |
| `DOWNLOADING` | El dispositivo está descargando el artefacto, con los bytes y el total si los informa. |
| `DOWNLOADED` | El dispositivo tiene todos los bytes. |
| `VERIFIED` | El hash de los bytes que tiene el dispositivo coincide con el digest del artefacto. |
| `UPDATING` | El dispositivo está instalando. |
| `REBOOTING` | El dispositivo se está reiniciando en la nueva versión. |
| `UPDATED` | El dispositivo ejecuta la versión objetivo. |
| `FAILED` | El dispositivo informó de un fallo o, en una actualización `UNKNOWN`, su inventario mostró que había reiniciado con una versión distinta de la objetivo. |
| `TIMED_OUT` | Pasó un plazo antes de que se informara del inicio de la instalación. |
| `UNKNOWN` | Pasó un plazo durante la instalación o el reinicio. |
| `CANCELLED` | La actualización se canceló antes de empezar la instalación, o un operador abandonó una actualización `UNKNOWN`. |

Un dispositivo que rechaza una asignación por su firma informa `FAILED` con el código `UNKNOWN_SIGNER`, si no
confía en la clave del firmante o si exige una firma y la asignación es `UNVERIFIED`, o `SIGNATURE_INVALID`, si
la firma no se verifica. Comprueba una firma contra los bytes que tiene, así que informa de una firma incorrecta
o desconocida después de `DOWNLOADED`, cuando ya ha calculado su hash. Un dispositivo que exige imágenes
firmadas puede rechazar antes una asignación `UNVERIFIED`, justo después de `RECEIVED` y sin descargar nada, y el
dispositivo de referencia lo hace. Un dispositivo puede informar `FAILED` en cualquier etapa, así que ambas formas son válidas.

Los informes solo hacen avanzar un intento; un informe de una etapa anterior se ignora. **`UPDATED`
solo se alcanza con pruebas**: el dispositivo informa de que la versión objetivo está en ejecución
y, cuando el artefacto necesita un reinicio (todo artefacto `FIRMWARE` lo necesita; los `SOFTWARE` y `CONFIGURATION`, no), desde un arranque distinto de aquel en el que la
instaló. Una confirmación de recepción, o el propio "éxito" de un instalador, no es una prueba.

### Plazos {#deadlines}

Los plazos se miden desde el último informe que la plataforma aceptó, así que un dispositivo lento
que sigue informando no agota su plazo. Cada uno es una clave bajo `updates.deadlines`, en segundos:

| Clave | Cubre | Por defecto | Cuando vence |
| --- | --- | --- | --- |
| `acknowledgeSeconds` | `QUEUED`, `INITIATED` | 1 día | `TIMED_OUT` |
| `downloadSeconds` | `DOWNLOADING`, `DOWNLOADED` | 6 horas | `TIMED_OUT` |
| `verifySeconds` | `VERIFIED` | 30 minutos | `TIMED_OUT` |
| `installSeconds` | `UPDATING` | 1 hora | `UNKNOWN` |
| `confirmSeconds` | `REBOOTING` | 1 hora | `UNKNOWN` |

El silencio mientras se instala o se reinicia es **`UNKNOWN`**, nunca fallo ni éxito: el
dispositivo puede estar en cualquiera de las dos versiones. Un intento `UNKNOWN` solo sale de ese
estado con pruebas. El siguiente informe de inventario del dispositivo dice qué ejecuta, y el
intento pasa a `UPDATED`, o a `FAILED` si el dispositivo se ha reiniciado y no está en la versión
objetivo. Hasta entonces se rechaza una nueva asignación para ese componente. Si el dispositivo
nunca va a informar, `abandonUnknownUpdate(assignmentToken, reason)` cierra la actualización como
`CANCELLED`, guarda tu motivo, registra el cambio a tu nombre, avisa al dispositivo y libera el
componente. No averigua qué ejecuta el dispositivo, así que compruébalo antes de dar por buena
cualquiera de las dos versiones.

Una actualización con [ventana de mantenimiento](#rollout-windows) recibe de nuevo el plazo a partir de la siguiente apertura si
la ventana se cerró antes de que venciera, pero como máximo hasta que termine esa apertura.

## Firmantes {#signers}

El **estado de confianza** de un artefacto indica si alguien de tu confianza responde por él. Es `UNVERIFIED`
hasta que al menos un **firmante** que hayas registrado lo firma, y `SIGNED` después. Se calcula cada vez que
se lee, a partir de las firmas registradas y del estado de los firmantes que las hicieron, así que
`artifacts` se puede filtrar por `trustStatus`.

Un firmante es una clave pública. `registerArtifactSigner(name, publicKeyPem)` recibe un único bloque PEM SPKI
`PUBLIC KEY` con una clave ECDSA P-256 o Ed25519; otros tipos de clave y curvas se rechazan. Registra solo la
mitad pública: la plataforma nunca necesita una clave privada, y si recibe una la rechaza
(`SIGNER_KEY_REFUSED`) sin repetirla, escribirla en los logs ni guardarla. El `keyId` del firmante es el SHA-256
en hexadecimal minúscula de la codificación DER de la clave, y una clave solo puede registrarse una vez por
inquilino.

Firmas el **digest SHA-256** del artefacto, los 32 bytes en bruto y no el texto hexadecimal, con la clave privada
que conservas tú: ECDSA P-256 produce una firma ASN.1 DER del digest, y Ed25519 firma los 32 bytes del digest.
`addArtifactSignature(artifactToken, signerToken, signature)` recibe la firma en base64 estándar y la comprueba
contra el digest que la plataforma guardó al declarar el artefacto. Una firma que no se verifica se rechaza
(`SIGNATURE_INVALID`), de modo que no se puede adjuntar una firma hecha sobre otros bytes, y un firmante
revocado se rechaza (`SIGNER_REVOKED`). Volver a firmar con el mismo firmante no cambia nada. La firma cubre
solo el digest: no indica para qué versión, componente o perfiles compatibles es la imagen, así que la misma imagen declarada con otra
versión queda avalada por la misma firma. El dispositivo tiene que hacer cumplir por sí mismo la versión y el
componente; consulta [En el dispositivo](#device-side).

`revokeArtifactSigner(token)` es definitivo. Las firmas del firmante siguen registradas pero dejan de contar,
así que todo artefacto que solo él avalaba pasa a `UNVERIFIED` de inmediato y ya no se puede asignar (salvo que
`allowUnverifiedArtifacts` esté activado); no se reescribe ningún artefacto. El
`soleSignedArtifactCount` de un firmante te dice de antemano a cuántos artefactos afectaría. Una asignación ya
hecha no se retira.

## Qué significa "verificado" {#verified}

`VERIFIED`, y la comprobación de tamaño y digest en la subida, establecen la **integridad**: los
bytes son los que se declararon. No dicen nada de quién los produjo; eso lo añade una [firma](#signers).
Una asignación de un artefacto firmado comunica `SIGNED` al dispositivo y le entrega la firma, de modo que un
dispositivo que tenga la clave pública del firmante puede comprobar que la imagen es auténtica antes de
instalarla. Ambos algoritmos firman los 32 bytes sin procesar del digest SHA-256, no el archivo.

## Qué dispositivos se pueden actualizar {#transports}

Una actualización gestionada es una conversación por el canal MQTT del dispositivo: la plataforma publica la
asignación y el enlace de descarga en `device-desired`, y el dispositivo responde en `device-reports`. Solo la
descarga en sí es HTTP. Eso decide qué dispositivos puede actualizar la plataforma.

| Dispositivo | Actualización gestionada | Qué hacer en su lugar |
| --- | --- | --- |
| Se conecta por MQTT | Sí | Sigue [Conectar un dispositivo](../guides/connecting-a-device.md#over-the-air-updates). |
| Solo usa HTTP | No. Puede enviar eventos por HTTP, pero nada puede avisarle de que existe una asignación y no tiene canal por el que informar. | Conéctalo también por MQTT, o actualízalo por tus propios medios. |
| [LwM2M](./lwm2m.md) | No. La plataforma no llega a los dispositivos LwM2M. | Impulsa el objeto estándar Firmware Update con comandos ordinarios, como en [Actualización de firmware con el objeto 5](./lwm2m.md#firmware-update-object-5). Ese procedimiento es una vía admitida, pero no es un trabajo gestionado: sin artefacto, sin retransmisión de la firma y sin seguimiento del intento. |
| Nodo perimetral [Sparkplug](./sparkplug.md) | No. Sparkplug no define actualización de firmware, y DeviceChain no inventa una. | Un nodo que deba actualizarse a través de DeviceChain se conecta también a DeviceChain como un dispositivo MQTT ordinario y usa este canal. Consulta [actualizar un nodo perimetral](./sparkplug.md#updating-an-edge-node). |

## En el dispositivo {#device-side}

Un dispositivo se entera de una asignación en su topic `device-desired`, pide una concesión de
descarga, obtiene la imagen por HTTP con peticiones `Range` reanudables e informa de cada etapa en
`device-reports`. Los mensajes están en [Conectar un dispositivo](../guides/connecting-a-device.md#over-the-air-updates).

La plataforma comprueba los bytes contra el digest cuando llegan y entrega al dispositivo una firma de ese
digest, y es el dispositivo quien decide. Como la firma cubre solo el digest, una imagen más antigua
correctamente firmada, o una construida para otro componente, sigue siendo una imagen firmada válida. La
plataforma no vincula la versión ni el componente a la firma, así que el dispositivo debe rechazar una versión
que no sea más reciente que la que ejecuta, y una imagen para un componente que no es el suyo. También debe no
ejecutar nada de la imagen antes de comprobar el digest y la firma, conservar las claves de confianza en local en
lugar de tomar una de un mensaje, e informar `RUNNING` solo con pruebas de la versión que realmente se ejecuta.
[Construir un dispositivo actualizable](../guides/building-an-updatable-device.md) recorre una implementación de
referencia que hace todo esto y muestra el orden de las comprobaciones.

## Qué se ha validado {#validated}

La ruta de actualización se validó de extremo a extremo contra el **dispositivo de referencia**, el pequeño
programa descrito en [Construir un dispositivo actualizable](../guides/building-an-updatable-device.md). Se
ejecutó como un proceso independiente fuera del clúster, llegó a la instancia solo por su broker e ingress
públicos, verificó el firmante y el hash, descargó una imagen firmada mediante la concesión de descarga,
reemplazó su propio ejecutable, se reinició e informó de la versión que estaba ejecutando; la plataforma mostró
la asignación como `UPDATED`. Ese es todo el alcance de la afirmación: la plataforma no se ha validado en
hardware de producción ni contra ninguna otra implementación de dispositivo. Un dispositivo que construyas tú
debes probarlo tú, y las comprobaciones anteriores son las que conviene repetir en él.

Estos casos de fallo se ejercitaron contra el mismo dispositivo, cada uno con el estado que mostró la plataforma:

| Caso | Qué mostró la plataforma |
| --- | --- |
| Una firma que no se verifica | Se rechaza al adjuntarla (`SIGNATURE_INVALID`); el artefacto sigue `UNVERIFIED` y no se puede asignar. |
| Bytes que no coinciden con el resumen declarado | Se rechazan en la subida; el artefacto sigue `UPLOADING`. Un dispositivo que recibe una imagen dañada informa `FAILED` con `VERIFICATION_FAILED`. |
| Una firma de una clave en la que el dispositivo no confía | `FAILED` con `UNKNOWN_SIGNER`; el dispositivo sigue ejecutando su versión anterior. |
| Una descarga interrumpida a medias | El dispositivo la reanuda con una petición `Range` desde los bytes que conserva; la plataforma muestra `DOWNLOADING` todo el tiempo y luego `UPDATED`. |
| El dispositivo se desconecta durante la actualización y luego se reconecta | El intento sigue sin ser terminal (`DOWNLOADING`, o `QUEUED` si el dispositivo estaba desconectado al asignar) y se completa tras la reconexión. |
| Cancelación | Mientras el dispositivo no es alcanzable, la petición se registra (`cancelRequested`) y el intento sigue sin ser terminal hasta que el dispositivo la confirma; entonces `CANCELLED`. Una actualización en cola pasa a `CANCELLED` de inmediato. El dispositivo conserva su versión y no deja ningún archivo parcial. |
| Vence un plazo | El intento termina en `TIMED_OUT` (código de fallo `DEADLINE`). Un dispositivo que vuelve después no lo reabre. |
| Falla un dispositivo de un despliegue | Al alcanzar `failureThreshold`, el despliegue se pausa con el motivo `FAILURE_THRESHOLD` y los dispositivos aún no despachados quedan intactos. Reanudado con un umbral mayor, despacha el resto y se completa, informando aún del dispositivo fallido. |

## Seguimiento {#monitoring}

Las métricas del servicio, incluidos los veredictos de los informes, las concesiones de descarga y
los intentos que movieron los plazos, se enumeran en la
[referencia de métricas](../deployment/metrics-reference.md#update-management).

## Relacionado

- **[Construir un dispositivo actualizable](../guides/building-an-updatable-device.md)**: el lado del dispositivo, recorrido sobre un dispositivo de referencia.
- **[Firmar actualizaciones](../guides/signing-updates.md)**: crear claves y firmar artefactos.
- **[Almacenamiento de objetos](./object-storage.md)**: dónde se guarda el contenido de los artefactos.
- **[Configuración del dispositivo](../guides/connecting-a-device.md#reserved-device-topics)**: ajustes por dispositivo entregados por los mismos canales del dispositivo.
- **[API GraphQL](../reference/graphql-api.md#endpoints)**: los endpoints, incluidas las rutas de subida y descarga.

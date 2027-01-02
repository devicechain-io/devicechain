---
title: Comandos
---

# Comandos

Los comandos en DeviceChain son **bidireccionales y persistentes**. Un comando que emites se
valida contra el contrato de capacidades del dispositivo y se almacena. Se despacha solo cuando el
dispositivo puede recibirlo realmente, y se rastrea hasta que el dispositivo informa qué ocurrió o
hasta que vence el tiempo de vida (TTL) del comando. Aquí nada se envía y se olvida.

Para emitir uno, consulta [Enviar un comando](../guides/sending-commands.md).

## El contrato de capacidades {#commands-and-the-capability-contract}

Un perfil de dispositivo puede declarar los **comandos** que aceptan sus dispositivos. Cada uno
tiene un esquema de parámetros tipado: nombre, tipo de dato, obligatorio, mín/máx y enum. Esas
declaraciones hacen que el perfil sea un contrato y no una simple etiqueta.

Cuando se pone en cola un comando, se valida contra la versión **publicada** del perfil, no contra
el borrador. Hay tres resultados posibles:

| El perfil… | Resultado |
| --- | --- |
| no declara comandos | Se acepta cualquier cosa. Declarar un vocabulario es opcional, así que un perfil que no ha adoptado uno sigue funcionando exactamente como antes. |
| declara comandos, y la clave coincide con uno | El payload se valida contra el esquema de parámetros de ese comando. Se rechazan los parámetros desconocidos, los tipos incorrectos, los valores fuera de rango y los parámetros obligatorios que faltan. Un comando que no declara parámetros acepta cualquier payload JSON bien formado. |
| declara comandos, y la clave no coincide con ninguno | Se rechaza. No se puede enviar a un dispositivo un comando que su contrato de capacidades no incluye. |

Las claves de comando se comparan de forma **exacta**, incluidas mayúsculas y minúsculas. Una clave
con las mayúsculas mal puestas es una actuación mal referenciada, que es justo lo que esta
validación existe para evitar.

La validación lee el snapshot publicado a propósito. Una definición que has creado pero no
publicado no se ha comunicado a nada aguas abajo, así que aplicarla rechazaría comandos que el
dispositivo en realidad acepta. Publica el perfil para que un comando nuevo entre en vigor.

También puedes leer el vocabulario publicado. La plataforma lista los comandos que un dispositivo
acepta actualmente, resueltos a partir de la versión publicada de su perfil mediante la misma
búsqueda que usa la comprobación al poner en cola. El propio dispositivo no informa nada aquí. La
consola usa esa lista para ofrecer los comandos directamente: un selector de comandos declarados y
un formulario tipado construido a partir del esquema de parámetros del comando seleccionado, en
lugar de un cuadro de texto libre. Un perfil que no declara comandos sigue obteniendo el formulario
de texto libre, en coherencia con lo que la plataforma aceptará.
Cuando creas un lote, el formulario también muestra los comandos sin publicar como no disponibles.

## Ciclo de vida del comando {#command-lifecycle}

Un comando emitido se persiste y se rastrea a través de un conjunto de estados.

Estos estados significan que el comando aún no ha terminado:

- **`QUEUED`** — aceptado y validado, a la espera de su primera decisión de despacho. Normalmente
  es transitorio: un comando no se queda aquí. La excepción es un comando disruptivo que espera una
  [ventana de mantenimiento](#maintenance-windows): permanece en `QUEUED`, con `dispatchAfter`
  fijado en la próxima apertura, hasta que la ventana se abre.
- **`HELD`** — la plataforma retiene el comando deliberadamente porque sabe que el dispositivo está
  ausente. Aquí es donde se acumula el pendiente de una flota desconectada, y puede permanecer
  durante días. Un comando retenido cuenta como en tránsito: todavía puedes cancelarlo, y un TTL
  que vence sobre él registra `EXPIRED` y no `TIMEOUT`, porque el comando nunca llegó a salir.
  Vuelve a `QUEUED` cuando el dispositivo regresa. Un comando encolado para un dispositivo que
  luego se [deshabilita](../guides/device-credentials.md#disabling-a-device) también queda
  retenido, y sigue así hasta que se habilita el dispositivo, no hasta que se reconecta: consulta
  [Comandos retenidos para un dispositivo deshabilitado](../guides/sending-commands.md#held-while-disabled).
- **`SENT`** — la plataforma publicó el comando o lo entregó por consulta HTTP. El estado por sí solo
  no prueba que el dispositivo lo haya recibido. Un dispositivo que se cae entre la comprobación de
  presencia y la publicación acaba igualmente aquí. Un comando que se queda aquí varios minutos sin
  desenlace puede ser uno que ya nadie tiene en su poder; consulta
  [Cuando la plataforma pierde el rastro de un comando](#stranded-commands).
- **`PARKED`** — se publicó, el transporte no encontró ninguna conexión viva con el dispositivo, y
  la plataforma sigue teniéndolo en su poder. Es el estado de un dispositivo dormido, y el comando
  se entrega en el próximo despertar del dispositivo. Igual que `HELD`, cuenta como en tránsito:
  todavía puedes cancelarlo, y un TTL que vence sobre él registra `EXPIRED` y no `TIMEOUT`, porque
  el comando nunca llegó a un dispositivo. Consulta
  [Estar registrado no es lo mismo que ser alcanzable](#parked-commands). En
  [LwM2M](./lwm2m.md), un comando también puede quedar `PARKED` mientras su dispositivo está
  conectado: cuando la cola del dispositivo está llena, cuando acaba de reconectarse o cuando no se
  pudo confirmar un comando anterior. Un comando así puede entregarse momentos después, sin
  esperar a un despertar.

Estos estados suelen cerrar el comando. Si la plataforma rechaza un acuse repetido de un comando
`ONEWAY` tras cerrarse la ruta de consulta HTTP, cambia `SUCCESSFUL` a `FAILED` con resultado
`UNKNOWN`.

- **`SUCCESSFUL`** / **`FAILED`** — el dispositivo, el transporte o la plataforma determinó el resultado. Un acuse aceptado de un comando unidireccional por consulta HTTP cuenta como éxito. La plataforma registra `FAILED` en casos como estos:
  - el transporte del dispositivo no puede llevar comandos en absoluto;
  - un dispositivo sí respondió, pero la plataforma no pudo registrar la respuesta tras todos los
    intentos;
  - la plataforma no pudo publicar el comando a su dispositivo y dejó de reintentarlo;
  - el comando esperaba una ventana de mantenimiento y el perfil de su dispositivo ya no lo define;
  - el dispositivo no acusó recibo antes de vencer el último plazo de la consulta HTTP.

  En cada uno de estos casos, el campo `error` del comando indica cuál fue, así que nunca confundes
  un `FAILED` del lado de la plataforma con un fallo informado por el dispositivo.
- **`TIMEOUT`** — se despachó y el dispositivo nunca respondió. Un transporte que ejecuta el intercambio por sí mismo informa de un dispositivo que no responde de la misma forma, así que la «falta de respuesta» del adaptador [LwM2M](./lwm2m.md) también se resuelve como `TIMEOUT`, con su propia redacción en `error`, y no como `FAILED`.
- **`EXPIRED`** — su TTL transcurrió antes de que llegara a ningún dispositivo.
- **`CANCELLED`** — un operador o un inquilino lo anuló.

`EXPIRED` y `TIMEOUT` responden preguntas distintas, y confundirlos te hace buscar en el lugar
equivocado. `EXPIRED` significa que el comando nunca llegó a un dispositivo, así que una racha de
ellos indica que las entregas no están llegando. `TIMEOUT` significa que un comando sí salió y no
volvió nada, lo que apunta al dispositivo.

### Qué significa un comando terminado {#outcome}

Cada comando terminal lleva un `outcome` que te indica qué pudo determinar la plataforma.

- **`SUCCEEDED`** — la plataforma registró el éxito. Por ejemplo, el servidor de red puso en cola un enlace descendente LoRaWAN sin confirmar.
- **`NOT_DELIVERED`** — la plataforma considera que el comando no se entregó (`EXPIRED`, `CANCELLED` y los casos de `FAILED` en que el transporte no puede llevar comandos, la plataforma dejó de intentar publicarlo, el perfil del dispositivo ya no define un comando que esperaba una ventana, o un comando del [canal de consulta HTTP](#http-command-pull) se entregó tantas veces como permite y nunca se acusó). El dispositivo puede haber recibido el comando por consulta HTTP. **Espera a que la plataforma acepte el acuse antes de actuar.**
- **`REJECTED`** — el dispositivo recibió el comando e informó un fallo.
- **`UNKNOWN`** — el dispositivo puede haber actuado. Incluye `TIMEOUT` y los casos de `FAILED` por una respuesta perdida, el rechazo de un acuse repetido de un comando unidireccional o la sustitución de un dispositivo que pudo haber recibido el comando.

Lo registra la escritura que terminó el comando, no se deduce de `status` y `error`, y un comando activo no lo tiene. [El reintento de un lote](../guides/commanding-a-fleet.md#retry-the-devices-that-did-not-succeed) se selecciona con él.

### Comandos para un dispositivo ausente {#commands-to-a-device-that-is-away}

Sobre MQTT, un comando solo llega a un dispositivo que esté conectado y suscrito en ese preciso
instante. El broker no lo retiene para que el dispositivo lo recoja más tarde. Sin una
comprobación, un comando publicado hacia un dispositivo ausente se perdería, y la plataforma no
tendría forma de saberlo: registraría el comando como enviado, nada respondería y una semana
después figuraría como `TIMEOUT`. Es un registro permanente que culpa a un dispositivo al que nunca
se le entregó el comando.

Por eso la plataforma comprueba antes de publicar. Cuando un transporte informa de que un
dispositivo no está conectado, sus comandos pasan a `HELD` en lugar de publicarse. Vuelven a
`QUEUED` cuando el dispositivo regresa — normalmente uno o dos segundos después de que se
reconecte, porque lo comunica directamente el transporte que posee la conexión.

Una pasada periódica también vuelve a contrastar el conjunto retenido con lo que la plataforma cree
actualmente de cada dispositivo, de modo que el pendiente se libera igualmente si ese aviso se
pierde. Ambas vías dependen de que la plataforma se entere de que el dispositivo ha vuelto. Es el
cambio en el registro de presencia lo que libera la retención; el aviso solo hace que ocurra antes.

Se aplican cuatro límites:

- **La comprobación necesita un transporte que informe de las conexiones.** Para un dispositivo
  cuyo transporte solo lleva datos, «sin eventos recientes» no es prueba de que el dispositivo no
  pueda recibir. Un dispositivo que informa cada hora está en silencio 59 de cada 60 minutos y es
  alcanzable todo el tiempo. Esos comandos se despachan como antes.
- **Es una comprobación, no una cola.** Un dispositivo que se desconecta entre la comprobación y la
  publicación pierde el comando igualmente. Lo que elimina la comprobación es el caso que la
  plataforma sí podía prever. Un transporte que mantiene su propia cola para un dispositivo dormido
  se trata aparte; consulta [Estar registrado no es lo mismo que ser alcanzable](#parked-commands).
- **Los comandos a dispositivos Sparkplug solo se entregan si la fuente del dispositivo los habilita.** Los
  nodos Sparkplug viven en tu propia infraestructura MQTT, así que la plataforma envía por la sesión de su
  Host Application y solo cuando una fuente lo ha activado. Con él desactivado, que es lo habitual, el
  comando se registra como `FAILED` de inmediato. Con él activado, el comando se confirma porque el nodo
  informa del valor, no por una confirmación. Consulta [Comandos Sparkplug](./sparkplug.md#commands).
- **Una retención sobrevive al transporte que la causó.** Solo el transporte que informó de la
  ausencia del dispositivo puede informar de su regreso. Si ese transporte deja de ejecutarse, el
  pendiente espera hasta que caduque cada comando por su cuenta. [Devolver el dispositivo a
  presencia inferida](../deployment/edge-services.md#demoting-a-device) lo libera, porque la
  retención depende de que se haya informado de la ausencia del dispositivo, y de un dispositivo
  inferido no se informa.

Una racha de `TIMEOUT` contra dispositivos que sabes que son intermitentes sigue leyéndose mejor
como algo que habla de cuándo estuvieron conectados que de su firmware — pero ahora debería ser una
racha mucho más corta.

### Estar registrado no es lo mismo que ser alcanzable {#parked-commands}

La comprobación de presencia pregunta si un dispositivo está **registrado**. Para un dispositivo
que duerme por diseño, como un dispositivo [LwM2M](./lwm2m.md) en modo cola, esa es una pregunta
distinta de si se le puede alcanzar ahora mismo. El dispositivo está registrado, así que la
comprobación pasa y el comando se publica. El transporte no encuentra entonces ninguna conexión
viva, y el comando no llega a ninguna parte.

Es el mismo problema que el anterior, una capa más abajo, y solía terminar igual. El comando se
quedaba en `SENT`, que también significa «la plataforma se lo entregó al dispositivo», de modo que
un único estado cargaba con dos significados opuestos. Una semana después el registro figuraba
como `TIMEOUT`, culpando a un dispositivo al que nunca se le entregó el comando.

Un comando así ahora registra **`PARKED`**: publicado, sin nadie que lo reciba, y todavía en poder
de la plataforma para entregarlo en el próximo despertar del dispositivo. Como la plataforma sigue
teniéndolo:

- **Un TTL vencido registra `EXPIRED`, no `TIMEOUT`.** El comando nunca llegó a un dispositivo, así
  que el registro lo dice en lugar de culpar al dispositivo por no responder.
- **Puedes cancelarlo**, por sí solo o como parte de una escritura de flota, y cancelarlo evita que
  salga en el próximo despertar. Eso no garantiza que la operación nunca se ejecutara. Una
  devolución puede ser el reintento de una publicación que sí llegó al dispositivo antes de que su
  conexión se cortara, así que interpreta una cancelación como «ya no se volverá a entregar», no
  como «nunca se llevó a cabo». Anular una escritura de flota antes informaba de los comandos
  aparcados como ya enviados y, por tanto, irrecuperables, cuando la plataforma todavía los tenía
  en su poder.
- **Cuenta contra el techo de comandos no entregados del inquilino**, exactamente igual que
  `QUEUED` y `HELD`. Es trabajo que la plataforma sigue cargando.

`PARKED` no siempre significa que el dispositivo esté dormido. El adaptador LwM2M también devuelve
un comando mientras el dispositivo sigue conectado: cuando la cola de ese dispositivo está llena,
cuando el dispositivo acaba de reconectarse y tiene comandos en espera, o cuando un
comando anterior no se pudo confirmar con command-delivery. Esos comandos también registran
`PARKED`. El dispositivo conectado puede recibirlos de pocos en pocos sin esperar a que vuelva
a despertarse.

### Cuando la plataforma pierde el rastro de un comando {#stranded-commands}

La devolución solo funciona mientras algo siga teniendo el comando en su poder. Un comando también
puede llegar a `SENT` y luego no ser alcanzado por nada en absoluto:

- el pod que lo publicó muere antes de poder registrar el desenlace;
- un transporte se rinde tras agotar sus reintentos;
- una instancia funciona sin la pieza que realiza la devolución.

No hay nada mal en el dispositivo ni en el comando. El comando ya no tiene dueño, y `SENT` no tiene
ninguna salida que no lo necesite — salvo el TTL, que registra `TIMEOUT`.

Es la misma etiqueta errónea que `PARKED` existe para eliminar, llegando por otro camino, y la
plataforma la cierra de la misma manera. Una pasada en segundo plano busca comandos que lleven en
`SENT` sin desenlace más tiempo del que la plataforma podría haber seguido trabajando en ellos. Ese
umbral se deriva del propio presupuesto de reintentos de la capa de mensajería y del barrido de
entrega más lento que un operador puede configurar — unos diez minutos hoy, no una cifra elegida a
mano. Los comandos que la pasada puede rearmar con seguridad pasan a `PARKED`, y se entregan en el
próximo despertar del dispositivo como cualquier otro comando aparcado.

Dos límites son deliberados:

- **Solo se aplica a dispositivos LwM2M.** `PARKED` afirma que un comando no llegó a nada, y para
  un dispositivo sobre MQTT simple la plataforma no puede afirmarlo honestamente. Un comando MQTT se
  entrega en vivo a quien esté conectado en ese instante, así que un comando que parece no haber
  llegado a ninguna parte es indistinguible de uno que sí llegó y cuya respuesta se perdió. Para
  esos dispositivos, el comportamiento no cambia.
- **Rearmar acepta que un comando pueda ejecutarse dos veces cuando se perdió su respuesta.** Un
  comando sin desenlace registrado no es lo mismo que un comando que nunca se llevó a cabo: el
  dispositivo pudo actuar y perderse el informe. Rearmar sigue siendo la mejor respuesta, porque la
  alternativa es un `TIMEOUT` garantizado sobre un comando que la plataforma realmente nunca
  entregó, escrito contra un dispositivo que no hizo nada mal. Es la misma garantía de
  al-menos-una-vez que se aplica a una devolución: lee un comando rearmado como «se entregará», no
  como «no se había llevado a cabo».

Una *entrega* tardía es otra cosa, y no puede causar una segunda actuación. Tras una caída larga de
LwM2M, la entrega original de un comando rearmado todavía puede aparecer — reentregada después de
una conmutación por error, o recogida por primera vez cuando el adaptador vuelve a funcionar. Antes
de que un comando LwM2M llegue a un dispositivo, el adaptador confirma con la plataforma que la
entrega que tiene sigue siendo la actual del comando. Una entrega que la plataforma ya rearmó o
reenvió se descarta en lugar de llevarse a cabo. La confirmación mueve el `sentTime` del comando al
momento en que realmente se le envió al dispositivo.

### Cuánto pendiente puede retener un inquilino {#held-command-ceiling}

La cola de comandos pendientes se reduce en estos casos:

- un dispositivo vuelve o despierta;
- vence el TTL de un comando y este registra `EXPIRED`;
- alguien anula un comando y este registra `CANCELLED`;
- el perfil deja de definir un comando que esperaba una ventana de mantenimiento y este pasa a `FAILED`.

Para una flota que permanece apagada y a la que nadie toca, el pendiente se queda ahí hasta el
horizonte del TTL. Por eso está acotado por inquilino, y la cota es un número real en todos los
niveles: **ningún ajuste significa «ilimitado»**. Un pendiente sin cota sería un crecimiento del
almacenamiento durable que un inquilino puede provocar y un operador no puede ver.

El límite se resuelve por una cascada: la anulación propia del inquilino si la tiene, si no la de
su nivel, y si no el valor predeterminado de la plataforma, **10 000**. A un inquilino que ya está
en su límite se le rechaza el siguiente comando con el código `HELD_CEILING_EXCEEDED`.

:::note Acota el trabajo no entregado, no solo el retenido
La cuenta abarca todo comando en `QUEUED`, `HELD` o `PARKED`, no solo los retenidos por
dispositivos ausentes, así que un inquilino cuya flota está entera presente puede ser rechazado
igualmente, solo por volumen de emisión en vuelo.
Los comandos en cola se drenan en un ciclo, así que aportan aproximadamente un ciclo de ritmo de
emisión: poco, pero no cero, y un inquilino que emite cerca de su techo a alta frecuencia lo notará.
:::

#### Una parte del techo está reservada para la entrega {#delivery-machinery-reserve}

No todo el techo está a tu disposición. Una parte — el **20 % de forma predeterminada**, es decir,
2000 de los 10 000 de la plataforma — se guarda para la entrega de comandos de la propia
plataforma, y solo la plataforma dispone de ella. Todo lo que emite comandos en tu nombre queda
acotado por el resto: la consola, los SDK, `dcctl` y tus propias integraciones por igual.

La reserva existe por lo que puede provocar una escritura de flota. «Reinicia todas las bombas» es
una sola petición legítima capaz de llenar el techo entero de golpe. A partir de ese momento se
rechaza cada comando que tus reglas de automatización intentan enviar hasta que el pendiente se
drene, lo que para una flota desconectada puede significar días. La reserva mantiene en marcha tu
automatización basada en alarmas mientras una escritura de flota está en vuelo.

Se aplica igual tanto si envías un comando como diez mil. Un lote se admite hasta el mismo límite
que alcanzaría un bucle de comandos individuales, así que no hay forma de eludirla ni ventaja en
ninguna de las dos formas. Consulta [Un comando, muchos dispositivos](#command-batches).

Un rechazo nombra el límite que realmente se aplicó. Cuando es la reserva la que te ha acotado,
indica también cuánto se apartó, de modo que quien reciba un rechazo en 8000 frente a un techo
visible de 10 000 pueda distinguir ambas cifras. La reserva es un ajuste del operador, no del
inquilino; no se puede subir ni bajar por inquilino.

#### Reintentar un rechazo por techo {#retrying-a-ceiling-refusal}

`HELD_CEILING_EXCEEDED` es el **único rechazo temporal con código** que produce la ruta de puesta en cola.
Se resuelve solo conforme sale el trabajo pendiente. Una caída de una dependencia, en cambio, hace fallar
la puesta en cola con un error de GraphQL cuyo `extensions.code` es `UNAVAILABLE`; no se ha creado
ningún comando y puedes reintentar la petición sin cambios cuando vuelva la dependencia. Otros fallos
de dependencias siguen sin código. Cualquier otro rechazo con código describe una petición que estará
igual de mal en el siguiente intento y debes mostrarlo a una persona. Consulta
[Enviar un comando](../guides/sending-commands.md#when-an-enqueue-is-refused).

### Dispositivos que obtienen sus comandos por HTTP {#http-command-pull}

Un dispositivo que solo habla HTTP, como un sensor a batería que despierta, envía una lectura y vuelve a dormir, no mantiene ninguna conexión a la que la plataforma pueda publicar. Fija el `commandChannel` del tipo de dispositivo en `HTTP_PULL` y sus comandos esperan a que el dispositivo los pida. Un tipo de dispositivo sin valor, o con `PUBLISH` (el valor por defecto), no se ve afectado: sus comandos se entregan exactamente como antes.

El dispositivo usa tres solicitudes en el listener de ingesta HTTP, cada una con `Authorization: Bearer <el token de acceso del dispositivo>`. El dispositivo de la ruta debe ser aquel al que pertenece el token, y un token en la URL nunca se acepta.

| Solicitud | Significado | Respuestas |
| --- | --- | --- |
| `GET /{instanceId}/{tenant}/devices/{device}/commands?wait=25` | Reclama los comandos que esperan al dispositivo. `wait` son los segundos que se mantiene abierta la solicitud cuando no hay ninguno: de 0 a 30, 25 por defecto. | `200` con `{"commands": [...]}`, o `204` si no llegó ninguno. |
| `POST .../commands/{command}/ack` | El comando llegó al dispositivo. Envíala **antes** de actuar sobre el comando y actúa solo cuando se acepte. | `204`. |
| `POST .../commands/{command}/response` | Lo que hizo el dispositivo: `{"success": true, "payload": ..., "error": "..."}`. | `204`. |

El cuerpo del `200` y el de una respuesta se publican como [command-pull.schema.json](pathname:///schema/device/command-pull.schema.json) y [command-pull-response.schema.json](pathname:///schema/device/command-pull-response.schema.json). `401` significa que no se aceptó el token, `403` que pertenece a otro dispositivo o que el tipo del dispositivo no se ha acogido, `404` que el comando no es de este dispositivo, `409` que el comando no está esperando esa solicitud y `429` que el inquilino o el dispositivo ya tiene tantas solicitudes abiertas como se le permiten (reintenta tras el `Retry-After`, 5 segundos) o que la dirección de origen hace demasiadas solicitudes. `503` significa reintentar.

Un dispositivo puede mantener como máximo dos sondeos en espera en cada réplica: el suyo, más uno para una reconexión cuya conexión anterior el servidor aún no ha visto cerrarse. Un tercer sondeo en espera del mismo dispositivo se rechaza con `429` y `Retry-After: 5` aunque su inquilino tenga margen, así que mantén un solo sondeo abierto a la vez. Una solicitud con `wait=0` nunca se mantiene abierta, así que no cuenta ni para el límite del dispositivo ni para el del inquilino.

Solo una consulta puede reclamar cada intento. Si en 60 segundos la plataforma no recibe el acuse y quedan intentos, otra consulta puede devolver el mismo comando. Una solicitud abierta pregunta a la plataforma por los comandos del dispositivo cada un par de segundos, así que un comando emitido mientras el dispositivo consulta le llega en pocos segundos.

**Activarlo durante una actualización.** Actualiza primero device-management y establece `commandChannel` en `HTTP_PULL` solo cuando todas las réplicas de todos los servicios estén actualizadas. Una réplica de command-delivery anterior a este canal publica los comandos de un dispositivo que usa `HTTP_PULL` en un subject sin lectores y terminan por tiempo de espera. Si no se puede resolver el canal, los comandos afectados siguen `QUEUED`, sin publicarse ni pasar a `HELD`. Se reconsideran en la primera pasada de entrega tras la recuperación (30 segundos por defecto); las respuestas decididas de la caché o de lecturas parciales siguen siendo válidas. Los comandos que ya estaban `HELD` siguen retenidos mientras el canal sea desconocido.

Si no se puede resolver el canal de un comando, sigue `QUEUED` para la siguiente pasada; un comando que ya está `HELD` sigue retenido. El reconciliador continúa por páginas con liberaciones hasta la mitad de su intervalo y se detiene en la primera página sin liberaciones.

**Acuse de recibo.** Un comando cuyo acuse no llega en 60 segundos se entrega de nuevo en la siguiente consulta, con un `attempt` mayor, hasta agotar sus `maxAttempts` (3 salvo que el comando fije otro, hasta 10). Después falla con el resultado [`NOT_DELIVERED`](#outcome) y sin hora de entrega. Esto descansa en que el dispositivo acuse antes de actuar: un comando sin acuse es uno sobre el que no se ha visto actuar al dispositivo, así que enviarlo otra vez es seguro. Un dispositivo que actúa primero y acusa después puede recibir un comando dos veces y no debe apoyarse en el acuse para evitarlo.

**Actúa sobre un comando solo después de que su acuse se acepte con `204`.** Si se agota el tiempo de espera, o ante un `429` o un `5xx`, vuelve a enviar el acuse. Ante un `401`, renueva antes la credencial. Ante un `403`, un `404` o un `409`, detente y descarta el comando. Un `409` también puede responder a un acuse repetido que ya se había aceptado. Si ese comando era unidireccional, su resultado pasa a ser `FAILED` con el resultado [`UNKNOWN`](#outcome), porque la plataforma no puede saber si el dispositivo lo ejecutó.

**Comandos unidireccionales.** Un comando creado con `deliveryMode: ONEWAY` se completa con su acuse: pasa a `SUCCESSFUL` y el dispositivo no envía respuesta. `deliveryMode` y `maxAttempts` solo se aceptan para un dispositivo del canal `HTTP_PULL`; para cualquier otro, el comando se rechaza con `DELIVERY_OPTION_NOT_APPLICABLE`.

#### Evidencia de entrega {#delivery-evidence}

Un comando lleva `deliveredTime` y `deliveryEvidence` cuando la plataforma tiene evidencia de que el dispositivo lo recibió: `DEVICE_ACK` cuando el dispositivo lo acusó en el canal de consulta, o `DEVICE_RESPONSE` cuando el dispositivo lo respondió, por cualquier canal. Se conserva la primera evidencia. No existe un estado `DELIVERED`: el estado conserva su significado y la evidencia se registra a su lado. Un comando `SUCCESSFUL` de un canal sin acuse ni respuesta que contar no tiene hora de entrega, y un comando que falló como `NOT_DELIVERED` nunca la tiene.

### Quién informa del desenlace {#who-reports-the-outcome}

Normalmente, el dispositivo resuelve el comando: informa de `SUCCESSFUL` o de un `FAILED`
reportado por él. Un acuse completa un comando unidireccional por consulta HTTP. Otras excepciones
incluyen una escritura Sparkplug, cuyo éxito la plataforma infiere del
estado informado por el nodo, lo que puede significar que el valor ya estaba ahí (consulta
[Sparkplug B](./sparkplug.md)), y un canal en el que no hay una respuesta del dispositivo que esperar,
como un [downlink LoRaWAN no confirmado](../guides/inbound-integrations.md#lorawan-downlink).
Un downlink no confirmado se marca como `SUCCESSFUL` en cuanto el servidor de red lo pone en cola,
sin evidencia de que el dispositivo lo haya recibido. Un downlink confirmado se resuelve a partir
del acuse de recibo del dispositivo. Cualquier otro estado terminal lo escribe la plataforma por su
cuenta:

- `TIMEOUT`, `EXPIRED` o `CANCELLED`;
- `FAILED` porque el transporte no puede llevar el comando en absoluto;
- `FAILED` porque llegó la respuesta de un dispositivo y no se pudo registrar contra el comando;
- `FAILED` porque la plataforma no pudo publicar el comando y dejó de reintentarlo;
- `FAILED` porque el comando esperaba una ventana de mantenimiento y el perfil de su dispositivo
  ya no lo define.
- `FAILED` porque venció el último plazo de acuse de la consulta HTTP o la plataforma rechazó un acuse repetido de un comando unidireccional tras cerrarse la ruta.

Ni el segundo ni el tercero es `TIMEOUT`, por la misma razón en direcciones opuestas: en uno el
dispositivo sí respondió, y en el otro nunca se le envió nada. `TIMEOUT` te llevaría a inspeccionar
hardware que funciona en ambos casos.

- **Cuando la respuesta se perdió**, el campo `error` del comando lo indica, y el resultado que
  informó el dispositivo no se puede recuperar. Si importa, vuelve a preguntarle al dispositivo.
- **Cuando el comando no se pudo publicar**, nada llegó al dispositivo, y puedes volver a emitir el
  comando una vez corregida la causa.

Informar del resultado es la mitad del contrato que le corresponde al dispositivo; consulta
[Responder a un comando](../guides/connecting-a-device.md#responding-to-a-command). Si vence el TTL
de un comando en `SENT`, pasa a `TIMEOUT`. Un comando por consulta HTTP sin acuse puede fallar antes
con `NOT_DELIVERED` tras el último intento. Tras varios minutos sin resultado, LwM2M puede rearmarlo
para el próximo despertar del dispositivo, como se describe en
[Cuando la plataforma pierde el rastro de un comando](#stranded-commands).

Todo comando lleva un TTL: el que definas con `expiresAt`, o el predeterminado de la plataforma de
siete días. Define el tuyo si tus dispositivos no informan resultados y una semana es más de lo que
el comando sigue siendo útil.

La acción de enviar comando de una regla de detección fija el mismo límite con `expiresAfter` (una
duración como `15m`, de un minuto a siete días). El `expiresAt` del comando es el momento en que se
dispara la regla más esa duración, de modo que un comando enviado a un dispositivo desconectado pasa
a `EXPIRED` en minutos en lugar de esperar toda la semana.

Cancelar un comando registra `CANCELLED`. Hasta hace poco, la cancelación y la expiración del TTL
compartían el único valor `EXPIRED`, así que los comandos cancelados antes de ese cambio siguen
figurando como `EXPIRED`. Ambos aparecen en los datos históricos, y nada registró qué filas
`EXPIRED` provenían de una cancelación, así que no es posible distinguirlas a posteriori.

Cada dispositivo recibe comandos en un topic acotado exclusivamente a ese dispositivo, y está
autorizado solo para ese topic. Un dispositivo no puede observar comandos dirigidos a ningún otro
dispositivo de su inquilino.

### Orden de entrega {#delivery-order}

DeviceChain suele enviar los comandos de un dispositivo en el orden en que los aceptó. Pueden
salir en otro orden si un envío anterior falla y se reintenta, si se crean comandos al mismo
tiempo o si el dispositivo inicia una consulta HTTP antes de que termine la anterior. El orden
también puede cambiar si un comando queda retenido, espera a que abra una ventana de
mantenimiento o espera a que el dispositivo se despierte.

Un dispositivo que ejecuta varios manejadores a la vez también puede ejecutar los comandos fuera de
orden, aunque lleguen en orden: la opción `MaxConcurrentCommands` del SDK de .NET lo hace, salvo
dentro de un mismo carril (lane).

Si el orden importa, espera el resultado del primer comando antes de enviar el siguiente.

## Ventanas de mantenimiento {#maintenance-windows}

Algunos comandos interrumpen un dispositivo (un reinicio) o borran su estado. Una **ventana de
mantenimiento** es un calendario semanal recurrente que indica cuándo puede *iniciarse* uno de esos
comandos. Un comando que llega con la ventana cerrada se acepta y espera a la próxima apertura.

### Impacto y ventanas {#maintenance-window-model}

Cada definición de comando tiene un `impact`: `NORMAL` (el valor por defecto: una lectura o una
escritura inocua), `DISRUPTIVE` (interrumpe el dispositivo, como un reinicio) o `DESTRUCTIVE` (borra
estado). Solo los comandos `DISRUPTIVE` y `DESTRUCTIVE` se retienen para una ventana; los `NORMAL`
nunca. El impacto forma parte del vocabulario publicado del perfil, así que viaja con la versión
publicada, y una definición publicada antes de que existiera el campo se lee como `NORMAL`. El
comando `lwm2m.reboot` de [LwM2M](./lwm2m.md#named-operations-and-device-information) se crea como
`DISRUPTIVE`; las definiciones que ya declaraste no cambian.

Una **ventana de mantenimiento** es un recurso del inquilino: un token, un nombre, una zona horaria
IANA como `Europe/Berlin` (`Local` y los nombres desconocidos se rechazan) y de 1 a 56 franjas
semanales. Cada franja es un día (`MONDAY` a `SUNDAY`), un `start` como hora de reloj de 24 horas
`HH:MM` en esa zona y una `durationMinutes` de 1 a 10080. Una franja puede cruzar la medianoche y el
final de la semana.

```json
[
  { "day": "SATURDAY", "start": "22:00", "durationMinutes": 240 },
  { "day": "SUNDAY",   "start": "02:00", "durationMinutes": 120 }
]
```

Una ventana se asigna a un **tipo de dispositivo**, como máximo una por tipo. Ese es todo el alcance
de la v1: no hay ventana por grupo, por dispositivo ni predeterminada del inquilino, ni ventanas de
bloqueo o festivos, ni límite de concurrencia por ventana.

### La retención vive en el comando {#maintenance-window-hold}

Cuando un comando `DISRUPTIVE` o `DESTRUCTIVE` se encola para un dispositivo cuyo tipo tiene una
ventana, y la ventana está cerrada, el comando se acepta y **espera**. Permanece en `QUEUED`, con
`dispatchAfter` fijado en la próxima apertura y `maintenanceWindowToken` con el nombre de la
ventana. No se añadió ningún estado nuevo. Si la ventana está abierta, el comando se envía como
siempre, pero sigue ligado a esa apertura: si no se ha enviado cuando la ventana se cierra (porque
su dispositivo está desconectado, por ejemplo), espera a la siguiente apertura en lugar de salir
cuando vuelva el dispositivo. Esto vale igual para un comando individual, un lote y la acción de
enviar comando de una regla de detección.

La retención es un campo de la fila del comando, y quien la comprueba es la **reclamación** (claim):
un comando no puede reclamarse para entrega antes de su `dispatchAfter`, ni una vez cerrada la
apertura a la que está ligado. Es deliberado. Todas las
rutas de entrega terminan en una reclamación, así que la regla se escribe una vez y ninguna puede
saltársela: el barrido periódico de entrega, el vaciado al despertar de LwM2M (un dispositivo
dormido que despierta) y la confirmación en vivo la respetan. Una compuerta colocada delante de cada
ruta exigiría que todas las rutas, presentes y futuras, se acordaran de ella.

La ventana controla solo el **inicio**. Un comando ya reclamado dentro de la ventana termina cuando
termine. Un comando en espera cuenta para el [techo de comandos sin entregar](#held-command-ceiling)
del inquilino y puede cancelarse, también como lote completo, como cualquier comando en cola. El
registro de un lote informa `waiting`: cuántos miembros admitidos quedaron retenidos para una
ventana cuando se disparó. Es un hecho almacenado, y `null` en los lotes antiguos.

### Rechazado en lugar de condenado {#window-after-expiry}

Si la próxima apertura es *posterior* al `expiresAt` del comando (por defecto, siete días), el
encolado se rechaza con el código estable `WINDOW_AFTER_EXPIRY`, en lugar de aceptar un comando que
solo podría caducar. En un lote es un rechazo por dispositivo como cualquier otro: se rechaza todo el
lote salvo que se indique `allowPartial`.

### Por qué franjas semanales y una zona horaria, no cron {#maintenance-window-recurrence}

Los operadores describen el mantenimiento como «el sábado por la noche, cuatro horas», no como una
expresión. Las franjas semanales en una zona con nombre lo dicen directamente, se pueden validar por
completo al guardar y se pueden mostrar como un calendario. Cron admitiría calendarios (cada 7
minutos, el día 31 del mes) que no son ventanas de mantenimiento y son difíciles de explicar cuando
un comando sigue esperando.

El horario de verano sigue dos reglas. Una hora de inicio que no existe (el salto de primavera) se
abre en el momento en que el reloj salta. Una hora de inicio que ocurre dos veces (la repetición de
otoño) se abre en la primera ocurrencia. La duración es tiempo **transcurrido**, de modo que una
ventana de cuatro horas son cuatro horas reales en un día de cambio de horario.

### Editar y eliminar una ventana {#maintenance-window-editing}

Los comandos que ya esperan una ventana siguen su nuevo calendario en aproximadamente un minuto. Un
pase con bloqueo de líder en la entrega de comandos consulta periódicamente al propietario de la
ventana. Es un sondeo, no un evento, así que el límite es de unos 60 segundos, y converge incluso si
una notificación se hubiera perdido. El contador `devicechain_commanddelivery_command_delivery_window_restamps_total` cuenta los
comandos cuya retención se movió porque la ventana se editó o se eliminó, se cerró de nuevo antes
de que volviera el dispositivo, o porque su tipo de dispositivo pasó a otra ventana o se quedó sin
ventana.

- Eliminar una ventana se rechaza mientras algún tipo de dispositivo la use. Una ventana
  eliminada no permite despachar comandos: solo una respuesta positiva de que el tipo ya no tiene
  ventana los libera. Los dispositivos deshabilitados y los tipos sin resolver siguen retenidos,
  conservando el token de la ventana eliminada hasta que se resuelvan.
- Si un dispositivo está desconectado durante toda una apertura, su comando sin entregar ya no
  puede reclamarse en cuanto la ventana se cierra, y ese mismo pase lo mueve a la siguiente
  apertura. Si la entrega de comandos no puede contactar con el propietario de la ventana, los
  comandos en espera siguen esperando; ninguno se libera.
- Los comandos en espera siguen a su **tipo** de dispositivo, no a la ventana con la que se
  marcaron. Si un tipo pasa a otra ventana, el mismo pase mueve los comandos que ya esperan a la
  siguiente apertura de la nueva ventana. Si se le quita la ventana al tipo, se liberan y se
  despachan con normalidad. Los comandos de un dispositivo deshabilitado se quedan en la ventana
  con la que se marcaron hasta que el dispositivo se habilita; el pase siguiente los mueve entonces.
- Solo un cambio en la ventana libera un comando en espera; un cambio en el perfil no. Si el tipo
  de dispositivo pasa a una versión del perfil que marca el comando como `NORMAL`, los comandos que
  ya esperan siguen esperando a la ventana hasta que se abra, o hasta que los canceles. Los comandos
  encolados después del cambio siguen la nueva versión del perfil y no se retienen. Si la nueva
  versión del perfil ya no define el comando, los comandos en espera no se envían nunca: terminan en
  `FAILED` con resultado `NOT_DELIVERED`, y su `error` dice "Command no longer defined by this
  device's profile. It was waiting for a maintenance window and was never sent." El contador `devicechain_commanddelivery_command_delivery_window_commands_undefined_total` los cuenta.
- Liberar no es pausar. Los comandos liberados se envían en cuanto la entrega los alcanza, fuera de
  cualquier ventana, así que desvincular la ventana de un tipo con muchos comandos disruptivos en
  espera los envía todos en aproximadamente un minuto. Para detener los comandos en espera,
  cancélalos (o su lote) antes de desvincular la ventana, o pasa el tipo a otra ventana.
- Si un comando LwM2M se reclamó dentro de su ventana y la ventana se cierra antes de que pueda
  enviarse al dispositivo, no se envía. Vuelve a esperar (`PARKED`) a la siguiente apertura.

### Lo que no se controla {#maintenance-window-limits}

- Un `lwm2m.execute` sin procesar, o cualquier comando cuya clave no esté declarada `DISRUPTIVE` o
  `DESTRUCTIVE` en el vocabulario publicado, no se controla. Eso incluye un perfil que no declara
  vocabulario.
- Los despliegues de actualizaciones por aire tienen su propia ventana semanal de mantenimiento (vista previa). Define `window` en el despliegue para limitar cuándo se avisa a los dispositivos y cuándo pueden iniciar la instalación.
- Si la gestión de dispositivos no es alcanzable al encolar, el comando se **rechaza**: la compuerta
  falla cerrada y nunca envía un comando sin control. Si la entrega de comandos no tiene configurado
  un endpoint de gestión de dispositivos, la compuerta está desactivada y una advertencia al
  arrancar lo indica.

Para configurarla, consulta [Ventanas de mantenimiento](../guides/maintenance-windows.md).

## Un comando, muchos dispositivos {#command-batches}

Un **lote de comandos** difunde un solo comando a muchos dispositivos como una única operación
registrada. Nombras los dispositivos explícitamente o los resuelves a partir de un **grupo de
entidades**, y todos reciben la misma clave de comando y el mismo payload. Para emitir uno,
consulta [Comandar una flota](../guides/commanding-a-fleet.md).

Todo lo anterior sigue aplicándose por dispositivo. Cada comando se valida contra el contrato de
capacidades de ese dispositivo, se retiene si el dispositivo está ausente, se sigue por el mismo
ciclo de vida y queda acotado por el mismo TTL. Un lote no cambia nada de lo que le ocurre a un
comando; cambia lo que la plataforma *recuerda* sobre la operación en conjunto.

Ese registro es lo importante. Un dispositivo que la plataforma rechaza no recibe fila de comando
alguna — no existe un estado que signifique «se quiso pero no se creó». Sin un registro del lote,
un rechazo no dejaría rastro, y un operador que dispara una escritura de flota y vuelve por la
mañana no tendría nada que leer. El registro conserva a cuántos dispositivos resolvió el objetivo,
cuántos se pusieron realmente en cola, y cuáles fueron rechazados y por qué.

Tres cosas distinguen un lote de un bucle de comandos individuales, y ninguna es comodidad:

- **Un objetivo de grupo queda congelado en el momento del disparo.** El lote resuelve la membresía
  **publicada** del grupo, nunca un selector en borrador, y registra la versión del grupo contra la
  que resolvió. Editar el grupo después no puede cambiar lo que ya salió, y una auditoría todavía
  puede responder qué *significaba* el grupo cuando el lote se disparó.
- **Una difusión parcial es una decisión, no un valor por defecto.** En una flota real algunos
  dispositivos no pueden recibir el comando, y quien llama debe declarar si eso es aceptable. Si no
  lo es, el lote entero se rechaza y **no se crea nada**, ni siquiera el registro, porque no ocurrió
  nada. Si lo es, los dispositivos que pueden recibir el comando lo reciben y el resto quedan
  registrados como rechazos.
- **Se puede anular como una sola operación.** Deshacer un bucle implica cancelar cada comando por
  separado, y seguir conociendo todos los tokens con los que se emitieron.

Las cifras del registro — cuántos dispositivos se resolvieron, cuántos se admitieron — describen
**el momento en que se disparó el lote**, no el presente. Las filas de comando no son inmortales,
así que una cuenta en vivo podría quedar por debajo de la verdad del momento de creación sin ningún
rechazo que explique la diferencia. Responde las preguntas en presente («de los 5000 en cola,
¿cuántos han salido?») buscando los comandos que creó el lote, no releyendo el lote.

Los rechazos se almacenan de dos formas, porque una difusión grande necesita ambas:

- una lista individual, acotada para que una escritura de flota no pueda almacenar un blob sin
  límite;
- totales completos por código que nunca se truncan.

Los totales hacen que el registro se audite solo: los dispositivos resueltos siempre equivalen a
los admitidos más la suma de los recuentos de rechazo, incluso cuando la muestra nombrada se queda
corta.

### Cancelar un lote detiene lo que aún no ha salido {#cancelling-a-batch}

Al cancelar un lote, los comandos en `QUEUED`, `HELD` y `PARKED` pasan a `CANCELLED`. En ese
momento, la plataforma conserva los comandos en `SENT` para poder registrar las respuestas.

En el canal de consulta HTTP, una consulta posterior puede cancelar un comando del lote en `SENT` si
el dispositivo aún no ha acusado recibo. Espera a que la plataforma acepte el acuse antes de actuar.

Cuando cancelas un comando **individual**, `QUEUED`, `HELD` y `PARKED`
se cancelan, y un comando `SENT` se devuelve sin cambios en lugar de llevarse a `CANCELLED`.
Consulta [Cancela uno](../guides/sending-commands.md#cancel-one).

Los dispositivos LwM2M tienen una parada más. El adaptador LwM2M confirma cada comando con la
plataforma inmediatamente antes de llevarlo a cabo. Un comando de un lote que se publicó pero aún
no había llegado a su dispositivo cuando se canceló el lote se detiene ahí y registra `CANCELLED`.
El resultado de la cancelación del lote todavía lo cuenta como ya enviado, porque eso era en el
momento de la cancelación.

Cancelar un lote nunca se rechaza. Un freno que se negara a actuar porque parte de la flota ya se
movió dejaría comandada al resto de la flota, que es el peor desenlace posible. Así que siempre
actúa e informa de lo que alcanzó. El registro del lote queda sellado con cuándo se canceló y
cuántos comandos alcanzó esa llamada. El sello es de primero que llega: una segunda cancelación no
sobrescribe lo que registró la primera.

---
sidebar_position: 4
title: Versiones y actualizaciones
---

# Versiones y actualizaciones

Sigue la [guía de instalación](./bootstrap.md) para preparar el clúster con `dcctl install`
y crear una instancia con `dcctl bootstrap`. El [instalador de terminal](./install-terminal-ui.md)
te guía por los mismos pasos. Consulta [Actualizaciones progresivas](#rolling-upgrades)
para actualizar una instancia a una nueva versión.

:::warning Hay versiones a las que no se puede actualizar

- Una instancia creada por la **`v0.16.0` o cualquier versión anterior** no puede actualizarse a una posterior, porque no registró ninguna declaración de lo que es la instancia. Consulte [Actualizar desde una versión anterior](#pre-declaration-recreate).
- La **`v0.19.0`, para una instancia cuyo almacén de eventos guarda más de 4 000 000 de filas aún sin comprimir**, o una tabla de más de 500 fragmentos cuyos eventos más antiguos no se pueden eliminar: su primer arranque reconstruye las claves del almacén de eventos sobre esas filas y se niega por encima de esos límites. Si actualiza desde la `v0.17.x` o la `v0.18.x`, lea antes [sus notas](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/i18n/es/docusaurus-plugin-content-docs/current/deployment/releases-and-upgrades.md#v0190-upgrade).

Si está en cualquiera de ellos, lea la sección correspondiente antes de hacer nada más.
:::

:::caution Actualice pasando por la v0.23.0
Las versiones posteriores a `v0.23.0` escriben los eventos en una forma que `v0.22.0` y anteriores
no pueden leer. Si viene de `v0.22.0` o anterior, actualice primero cada instancia a `v0.23.0`, y
solo después a una versión posterior. Consulte
[El formato de los eventos en el bróker](#event-wire-format).
:::

## Líneas de versiones {#release-lines}

Cada versión menor inicia una línea de versiones, y sus versiones de parche pertenecen a esa línea. Las tres líneas más recientes tienen sus notas completas más abajo, de la más nueva a la más antigua. Las líneas anteriores tienen una entrada breve en [Versiones anteriores](#older-releases).

- **[v2.0](#v200-upgrade)**: [v2.0.0](#v200-upgrade)
- **[v1.18](#v1180-upgrade)**: [v1.18.0](#v1180-upgrade)
- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)

## Modelo de versionado

Cada versión es una única etiqueta git de versión semántica (`vX.Y.Z`). Ese único número cubre
**todo en conjunto**: cada imagen de servicio, el operador, el chart de Helm y la CLI
`dcctl` se publican todos con la misma versión. No hay desfase de versión por servicio
del que preocuparse: un despliegue es un único número coherente.

Dos comandos mueven todo ello, y cuál mueve qué se decide por el **tiempo de vida** de cada
cosa. El operador es un solo controlador por clúster, compartido por todas las instancias que
haya en él, así que `dcctl install` lo mueve junto con el resto de los requisitos previos del
clúster. El documento de configuración, la versión desplegada del chart y las imágenes de los
servicios pertenecen a una instancia, así que `dcctl upgrade` mueve esos, instancia por
instancia. Consulte [Actualizaciones progresivas](#rolling-upgrades) para el
procedimiento.

- Las **versiones estables** son `vX.Y.Z` (por ejemplo, `v1.2.0`). La etiqueta `:latest` sigue a la
  versión estable más reciente.
- Las **versiones preliminares** son `vX.Y.Z-rc.N` (por ejemplo, `v1.2.0-rc.1`). Estas nunca mueven `:latest`.

## Estabilidad previa a 1.0 {#pre-10-stability}

:::warning Esta sección describe las versiones anteriores a la v1.0.0

`v1.0.0` es la primera versión estable, y la [política de versiones y actualización](./versioning-policy.md) se aplica desde ella. Hasta la **v1.0.0**, cualquier versión —incluida una versión de parche— puede cambiar APIs, esquemas o
comportamiento sin una capa de compatibilidad. Esto es deliberado: mientras el modelo de datos aún se
está asentando, preferimos un cambio limpio antes que cargar con una capa de compatibilidad que
tendríamos que mantener para siempre.

**Cada cambio disruptivo se indica al principio de las notas de esa versión. Léalas antes de
actualizar.** Son la lista autorizada; el número de versión por sí solo no le indica si
una versión es segura para su despliegue.

:::

En concreto, antes de la v1.0.0 debe esperar que una versión pueda:

- **endurecer la validación**, de modo que una solicitud que antes tenía éxito ahora sea rechazada, por lo general
  porque se estaba aceptando silenciosamente o descartando silenciosamente
- **cambiar o eliminar un campo GraphQL**, en lugar de marcarlo obsoleto durante un ciclo
- **alterar el esquema de la base de datos** de formas que una reversión no deshará
- **reemplazar por completo la línea base de migraciones**, lo que elimina por entero la ruta de
  actualización en lugar de limitarse a hacerla unidireccional. Cuando eso ocurre, las notas de la versión lo
  indican al principio, y la única vía es recrear la instancia. La `v0.9.0` y la `v0.10.0` son versiones de este tipo
- **dejar de admitir la actualización desde una instancia más antigua** por un motivo que no
  tiene nada que ver con el esquema: la versión posterior a la `v0.16.0` lee un registro de lo
  que es una instancia que las versiones anteriores nunca escribieron, y se niega en lugar de
  inventárselo
- **negarse a una actualización in situ por encima de un límite de tamaño de los datos**: la
  `v0.19.0` rechaza un almacén de eventos con más de 4 000 000 de filas aún sin comprimir, o una
  tabla de más de 500 fragmentos, y lo indica al principio de sus notas

La propiedad de "actualizar in situ con una actualización progresiva" descrita arriba describe la *mecánica* de una
actualización progresiva. No es una promesa de que sus llamadas a la API existentes conserven el mismo significado
a través de un incremento de versión previo a 1.0.

A partir de la v1.0.0, esta sección se reemplaza por una promesa de compatibilidad de versionado
semántico: cambios disruptivos solo en una versión mayor. Consulte
[Política de versionado y actualización](./versioning-policy.md).

Debido a que las versiones son frecuentes antes de la disponibilidad general (GA), la versión **menor** marca un hito
(una funcionalidad o subsistema significativo que se lanza) y la versión de **parche** lleva el ritmo continuo
de correcciones y endurecimiento. Una versión de parche no es automáticamente una actualización de bajo riesgo
durante este período; nuevamente, las notas de la versión son las que se lo indican.

## Imágenes

Las imágenes se publican en el Registro de Contenedores de GitHub público bajo
`ghcr.io/devicechain-io`, por ejemplo, `ghcr.io/devicechain-io/device-management`. Son
multiarquitectura (`linux/amd64` y `linux/arm64`) y se construyen sobre una base distroless sin
privilegios de root, por lo que se ejecutan como un usuario sin privilegios, sin shell y con una superficie de ataque mínima.

Debido a que el registro es público, no se requieren credenciales para descargar las imágenes publicadas.

<a id="instalación-de-una-versión-específica"></a>

## Instalación de una versión específica {#installing-a-specific-version}

Descarga el binario de `dcctl` de la versión que quieras en la
[página de versiones](https://github.com/devicechain-io/devicechain/releases). Usa la misma
etiqueta en ambos comandos. Este ejemplo crea una instancia local.

```bash
dcctl install local --compact --version <version>
dcctl bootstrap local devicechain --host localhost --no-tls --version <version>
```

El chart que instala `dcctl` también se publica como artefacto OCI. La etiqueta del chart
omite la `v` inicial de la versión y de la etiqueta de la imagen.
[Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain) muestra las
versiones publicadas del chart, los valores predeterminados y las plantillas.

## Actualizar una instalación existente de Helm {#chart-only-upgrade}

Usa este procedimiento solo para una instancia que ya se instaló directamente con Helm, y solo
para pasar de una versión v1 a otra.
Para instancias nuevas, sigue la [guía de instalación con dcctl](./bootstrap.md).

`dcctl upgrade` requiere una declaración de instancia y una configuración escritas por
`dcctl`. Para una instalación existente de Helm, conserva su release y sus valores.

**Actualiza de v1.18 a v2.0 con `dcctl`.** Una instancia instalada directamente con Helm no tiene ninguna actualización in situ admitida a v2.0. No ejecutes `helm upgrade` a v2.0 sobre ella: no detiene antes los servicios de v1.18 ni crea los nuevos inicios de sesión de base de datos.

Antes de ejecutar `helm upgrade`, comprueba el presupuesto de conexiones de PostgreSQL
para el despliegue. A partir de v1.16, reserva una conexión adicional por pod de inferencia
de IA o de conectores de salida y por grupo de particiones de PostgreSQL para los comprobantes
de uso. Suma estas conexiones a la capacidad de los pools que atienden el tráfico de todos
los pods que puedan ejecutarse a la vez, incluidos los antiguos y los nuevos durante el
despliegue. Antes de iniciar la actualización, comprueba que tanto los límites de conexión
de los roles de inicio de sesión como `max_connections` del servidor admitan ese pico.

Si un release `full` existente carece de conexiones suficientes para `automation`,
vacía `profile` e incluye en los valores que conservas una lista explícita de
`enabledFunctionalAreas` que omita `automation`.

Usa el chart de la versión de destino. El ejemplo usa el release `dc` en el espacio de nombres `default`. Sustituye ambos por
el nombre y el espacio de nombres de tu release de Helm existente.

```bash
helm get values dc -n default -o yaml > dc-values.yaml

helm upgrade dc deploy/helm/devicechain \
  -n default \
  -f dc-values.yaml \
  --set image.tag=<new-version>

rm dc-values.yaml   # este archivo contiene los secretos de su instancia
```

:::warning Traslade los valores: `--set image.tag=…` por sí solo no funcionará
La regla de Helm es la trampa. Una actualización que **no** pasa ningún valor reutiliza los que
ya están en la versión desplegada. Pero en cuanto pasa *cualquier* valor —incluido el único
`--set` que cambia la versión, que es justamente el objetivo de una actualización— Helm parte
de los valores predeterminados del chart y todo lo que usted fijó al instalar desaparece. Eso
incluye la clave raíz de la instancia, sin la cual los secretos almacenados de una instancia en
funcionamiento no se pueden leer.

Cuando eso ocurre no se corrompe nada, porque el chart se niega a renderizar sin la clave raíz:

```
Error: UPGRADE FAILED: execution error at (devicechain/templates/instance-config.yaml:21:4): instance.config.infrastructure.secrets.rootKey is required: every instance seals its token-signing key under it, along with any integration credentials it stores, and user-management cannot start without it. Set it to a base64 256-bit key (openssl rand -base64 32); dcctl bootstrap mints one automatically.
```

`--reuse-values` también funciona, pero conserva en silencio entradas obsoletas cuando los
valores predeterminados del chart cambian entre versiones, así que es preferible volcar los
valores y pasarlos con `-f`, donde puede verlos.
:::

:::caution Si la configuración de instancia procede de un Secret que usted gestiona
Una instalación que monta su configuración de instancia desde un Secret que el chart no
escribe —fijado con `instance.existingSecret`, el patrón que producen External Secrets y
sealed-secrets— tiene ahora que cumplir cinco condiciones, y `helm upgrade` **hace fallar el
renderizado** en lugar de continuar cuando alguna no se cumple. Cuando eso ocurre, nada cambia
en la release; el rechazo es todo el efecto.

- **El Secret debe llamarse `dci-<instance.id>-config`**, en el namespace de la instancia.
  Cualquier otro nombre se rechaza, porque `dcctl` vuelve a leer la configuración exactamente
  por ese nombre para decidir si una instancia ya existe, y trata un Secret ausente como una
  instalación nueva: una nueva ejecución acuñaría una nueva clave raíz y nuevas credenciales de
  base de datos y de broker sobre una instancia en funcionamiento. Si su Secret está bajo otro
  nombre, créelo de nuevo bajo este (el `target.name` de External Secrets, el `metadata.name`
  de un sealed secret) antes de actualizar.
- **`instance.existingSecretChecksum` es obligatorio**: el sha256 del documento bajo la clave
  `instance-runtime` del Secret, como 64 caracteres hexadecimales en minúsculas. El chart no puede leer
  su Secret, así que esto es lo que reinicia los pods cuando la configuración cambia; sin él,
  una credencial rotada se aplicaría sin problemas, no reiniciaría nada e informaría éxito.
  Vuelva a calcularlo cada vez que el documento cambie:

  ```bash
  kubectl get secret dci-<instance.id>-config -n dci-<instance.id> \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.externalConfigPorts` es obligatorio mientras `networkPolicy.enabled` esté
  activado**, con las claves `nats` y `rdb` repitiendo los puertos del broker y de la base de
  datos que nombra su documento. De lo contrario el chart los tomaría de sus propios valores
  predeterminados, y un puerto que no coincida bloquea en silencio la salida de los propios
  servicios, lo que se presenta como una caída del broker o de la base de datos.
- **`metrics.natsBrokerHost` es obligatorio mientras `metrics.natsPodMonitor` esté activado**:
  el nombre de host del broker tal como lo nombra su documento (el nombre corto del Service
  para un broker en el namespace de esta instancia, `<service>.<namespace>` para uno en otro
  lugar). Decide qué namespace vigila el PodMonitor; un valor predeterminado que no coincida no
  monitoriza nada. O bien fije `metrics.natsPodMonitor=false`.
- **`instance.existingRootKeySecret` es obligatorio**: configúralo como `dci-<instance.id>-root-key`,
  un Secret en el namespace de la instancia cuya entrada `rootKey` contiene la clave original de
  la instancia (256 bits en base64). Conserva esa misma clave original también en la entrada
  `instance` del Secret `dci-<instance.id>-config`; el renderizado se rechaza si difieren o si
  falta alguna. No cambies nunca la clave en una actualización.

Cada error de `helm` nombra el valor que necesita y por qué. Las dos transformaciones que el
chart aplica normalmente al escribir el documento —el bloque `infrastructure.shutdown` y la
eliminación de `infrastructure.aiInference` cuando esa área no está desplegada— siguen
correspondiéndole a usted reproducirlas, como hasta ahora.
:::

<a id="zero-downtime-upgrades"></a>

:::caution Dos cosas más para una instalación solo con el chart
- **Con `instance.existingSecret`, crea tú mismo cualquier copia de `instance.configMountSecret`.** El chart no la prepara, y `dcctl upgrade` no se aplica a una instalación solo con el chart. Deja el valor vacío salvo que hayas creado una copia versionada llamada `dci-<instance.id>-config-mount-` seguida de 16 caracteres hexadecimales en minúscula.
- **Elimina `DC_POD_UID`, y `DC_REPLAY_WRITER_ROLLOUT` de event-management, de `extraEnv` antes de actualizar.** El chart establece ambas por sí mismo, y una versión que establezca cualquiera de ellas no se renderiza y nombra la entrada.
:::

## Actualizaciones progresivas {#rolling-upgrades}

Para actualizar se usan **dos comandos**. Ejecuta el primero para el clúster y el segundo para cada instancia.
Un área con varias réplicas puede seguir atendiendo solicitudes si sus pods se actualizan uno a uno.
El servicio de notificaciones detiene todos los pods antiguos antes de iniciar sus reemplazos.
Durante ese intervalo se interrumpen las entregas y la API de notificaciones, incluso con varias réplicas.

Más abajo se describen otras cinco excepciones: la transición a la
ingesta duradera, que sigue siendo una actualización corriente pero tiene un efecto secundario
visible; la **`v0.9.0`, la `v0.10.0` y cualquier instancia creada por la `v0.16.0` o una
versión anterior, a las que no se puede actualizar en absoluto**; y la **`v0.19.0` para una
instancia cuyo almacén de eventos guarda más de 4 000 000 de filas aún sin comprimir**, o una
tabla de más de 500 fragmentos cuyos eventos más antiguos no se pueden eliminar
([Comprueba el número de filas](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/i18n/es/docusaurus-plugin-content-docs/current/deployment/releases-and-upgrades.md#v0190-row-count)). Consulte las notas de la
versión a la que va a migrar antes de ejecutarlo:

```bash
dcctl install local --version <new-version>
dcctl upgrade local devicechain --version <new-version>
```

Ejecuta ambos con el `dcctl` de la versión a la que vas a pasar: un `dcctl` instala y actualiza solo a su propia versión, y `dcctl upgrade` se niega si la instalación del clúster la hizo uno más antiguo. Da a `dcctl install` los mismos ajustes con los que se instaló el clúster, como `--ha` o `--compact`. Se niega a cambiarlos mientras una instancia se ejecuta en el clúster; consulta [Volver a ejecutar install](./bootstrap.md#re-running-install).

En un clúster existente, `dcctl install` y un `dcctl upgrade` normal, que no sea un ensayo (`--dry-run`), comprueban el CRD de Instance activo y los permisos del instalador. Antes de que install cambie el almacenamiento de un CRD existente de `v1beta1` a `v1`, exige un recibo verificado de una instantánea del plano de control para el UID de ese CRD. Si el registro de imágenes, la versión de la imagen, el perfil o las áreas adicionales de la declaración cambian después de planificar, revisa el cambio y vuelve a ejecutar la actualización a partir de la declaración actual.

:::note Qué se ha medido
La actualización se ha ensayado a mano en un clúster local: una instancia instalada con `--ha` se
actualizó in situ con tráfico MQTT en marcha (cuatro dispositivos publicando con QoS 1, 20 mensajes por
segundo entre todos, con `infrastructure.nats.mqttFailClosed` desactivado, como lo está por defecto), su
broker se reinició dos veces y los dispositivos se reconectaron tras cada reinicio. En un ensayo, todos los
mensajes que el broker había confirmado seguían almacenados después (11 009 de 11 009). En otro se perdieron
11 de 11 262 mensajes confirmados, todos mientras se reiniciaba un servidor del broker y el stream de captura
MQTT cambiaba de líder. Con `mqttFailClosed` desactivado, espere una breve ventana de pérdida como esta en
cada reinicio del broker, con cualquier volumen de tráfico; vea
[MQTT: el bróker de la plataforma](../reference/transport-matrix.md#mqtt--the-platform-broker). Los
ensayos son manuales. La comprobación automática de actualización que condiciona cada versión se ejecuta
sin tráfico.

No se ha medido una actualización bajo carga sostenida de producción en un clúster de tamaño de producción,
así que DeviceChain no promete una actualización sin interrupción. Prevea una breve interrupción donde se
actualice un área con una sola réplica o el servicio de notificaciones, y en cada reinicio de un servidor del broker. Sin `--ha`, el único servidor del
broker se reinicia y el broker no está disponible mientras tanto. Un dispositivo que envía mientras está
desconectado debe reintentar.
:::

Una versión de DeviceChain es un único número que abarca las imágenes de los servicios, el
chart, el operador y `dcctl`. Los dos comandos se lo reparten según a qué pertenece cada cosa:

**`dcctl install` mueve el clúster.** El operador —su namespace, sus CRD, su RBAC y su
controlador— se aplica a partir de manifiestos incrustados en `dcctl`. No forma parte del
chart de Helm, así que nada dentro del chart puede alcanzarlo. Se aplica el flujo renderizado
completo y no solo la imagen del controlador, porque los CRD van en él: un esquema que se
quedara en la versión con la que se arrancó la instancia descartaría en silencio cualquier
campo que añadiera una versión posterior. Este comando mueve además el resto de los requisitos
previos compartidos del clúster; consulte
[Instalar el clúster](./bootstrap.md#install).

**`dcctl upgrade` mueve una instancia**, y no mueve nada de lo compartido:

1. **la infraestructura de la instancia**: su bróker de mensajería (NATS) y su almacén de
   eventos, aplicados desde la configuración de OpenTofu que trae esta versión, de modo que un
   cambio en cualquiera de los dos llega a las instancias existentes y no solo a las nuevas.
   Consulte [Qué aplica una actualización a la infraestructura](#upgrade-infrastructure);
2. **el documento de configuración** del que cada servicio lee sus credenciales y sus
   endpoints, recompuesto a partir del chart de esta versión y escrito por `dcctl`, que es su
   dueño;
3. **la versión desplegada de Helm** que ejecuta los servicios, que los hace avanzar a las
   imágenes nuevas y espera a que cada área termine.

**El orden importa, y la actualización lo comprueba.** El operador es lo que define la
declaración de la instancia, así que tiene que estar en la versión nueva antes de mover una
instancia a ella. `dcctl upgrade` lee el operador que lleva el clúster y **rechaza** una
instancia cuyo clúster no tenga operador alguno, o cuyo operador sea identificablemente el de
otra versión, nombrando el comando de instalación que hay que ejecutar primero. No aplica el
operador él mismo: en un clúster con varias instancias eso movería el controlador de todas
las demás como efecto secundario de actualizar una, en silencio.

Hay un caso que la comprobación del operador deja pasar con un aviso en lugar de rechazarlo. `dcctl install`
marca con una identidad las definiciones que aplica; un operador puesto en el clúster **a
mano** no la lleva, y `dcctl` no puede distinguir una instalación manual deliberada de una que
un `dcctl` más antiguo sobrescribió. En lugar de pasar por encima de una decisión que no puede
ver, esa comprobación imprime una nota con el comando de instalación y continúa. Si no
instalaste el operador a mano, toma esa nota como el rechazo que habría sido y ejecuta
`dcctl install` antes de seguir. La comprobación de instalación de más abajo es independiente
y sigue aplicándose: un clúster en el que `dcctl install` nunca terminó no tiene registro de
instalación, y su actualización se rechaza hasta que se ejecute `dcctl install`.

**La actualización también comprueba que la instalación se ejecutó, y solo avanza a la versión de su propio dcctl.** Las definiciones de un operador pueden seguir iguales entre versiones mientras su controlador cambia, así que la comprobación del operador por sí sola no detecta que se omitió `dcctl install`. Por eso `dcctl upgrade` lee además el registro de instalación del clúster, que nombra el `dcctl` que terminó por última vez `dcctl install`, y **se niega** cuando ese es anterior al `dcctl` que hace la actualización, cuando una instalación empezó y no terminó, o cuando el clúster no tiene un registro utilizable. El rechazo nombra el comando de instalación que hay que ejecutar antes y no cambia nada. Repetir la actualización con la versión que se instaló no se rechaza, ni tampoco un clúster instalado por un `dcctl` más nuevo. Un `dcctl` compilado desde el código fuente no se compara. Desde esta versión, un `dcctl upgrade` normal con una versión de parche más nueva de `dcctl` también necesita `dcctl install` antes.

Un `--version` explícito se rige por la misma regla, en ambos sentidos, en `dcctl upgrade` y en `dcctl install`. Se rechaza una versión **anterior** a la del `dcctl` que se ejecuta, porque su chart y su configuración de infraestructura son los de su propia versión y se planificarían alrededor de imágenes que nunca los han visto; para retroceder, cuando las notas de esa versión lo permitan, usa el `dcctl` de la versión anterior. También se rechaza una versión **más nueva** que la del `dcctl` que se ejecuta, y instalarla con este `dcctl` no ayudaría: el registro de instalación nombra el `dcctl` que ejecutó la instalación, no el `--version` que recibió. Obtén el `dcctl` de la versión más nueva, ejecuta `dcctl install` con él y después actualiza. No se ven afectados `--version` igual a la versión del `dcctl` en ejecución, ni una etiqueta de un registro propio (`--registry`). Una actualización sin `--version` se rechaza cuando la instancia está declarada en una versión más nueva que la del `dcctl` en ejecución y, desde v1.16, cuando sustituiría por etiquetas las imágenes fijadas de la versión de la instancia (consulte [v1.16.0](#v1160-before-upgrade)). Ninguno de los dos rechazos tiene una forma de omitirse.

Ejecute cualquiera de los dos con `--dry-run` primero si quiere ver qué movería. `dcctl
upgrade` toma el clúster de destino del propio registro de la instancia en lugar de
adivinarlo, y dice cuál es.

:::warning Actualice la plataforma antes que los agentes de borde
Un agente de borde en el [enlace ascendente de pasarela](./edge-services.md#gateway-identity) publica en el espacio de nombres de pasarela. Una plataforma cuyo `event-sources` no conoce ese espacio de nombres, con `infrastructure.nats.mqttFailClosed` activado, confirma esos mensajes en el broker y los descarta, y nada en el agente lo muestra. Termine de actualizar el clúster y cada instancia (todas las réplicas de `event-sources` y de `device-management`, y las concesiones del broker) antes de reiniciar cualquier agente en una versión que lo use. Un agente cuyo broker no se ha actualizado no puede suscribirse a sus avisos y no informa de su enlace ascendente como conectado.
:::

:::tip Lee todas las credenciales y no acuña ninguna
`dcctl upgrade` conserva aquello sobre lo que la instancia está funcionando: las contraseñas
propietarias de las bases de datos, la autoridad y los inicios de sesión del bróker, el secreto
entre servicios, la clave raíz del almacén de secretos y —cuando el clúster los ejecuta— la
contraseña de administrador del panel de monitoreo y la credencial del almacén de objetos de
respaldo interno del clúster. Un cambio de versión no puede convertirse en un cambio de
credenciales.

Esto está verificado, no solo afirmado. Se comprobó la actualización de una instancia en
funcionamiento comparando un resumen criptográfico (digest) de cada una de esas credenciales
antes y después, y lo único que había cambiado era la etiqueta de imagen: en todos los
servicios, en la consola y en el operador.
:::

:::warning Una actualización no sirve para rotar credenciales
Como las conserva por diseño, no rota nada. Si necesita cambiar una credencial, una
actualización no lo hará — y para varias de ellas hoy no existe un procedimiento admitido.
:::

:::note Mueve una versión, no la forma de una instancia
El perfil, la topología y las áreas funcionales habilitadas provienen de la propia declaración
de la instancia —lo que `dcctl bootstrap` registró en el clúster—, no de flags escritos aquí.
Cambiar lo que una instancia *es* es una pregunta distinta con respuestas distintas: subir el
número de réplicas, por ejemplo, no vuelve a replicar los streams de mensajería que se crearon
con el número anterior. Para añadir un área funcional a una instancia en marcha, usa
[`dcctl enable-area`](./bootstrap.md#enable-area), que la registra en esa declaración.

Una cosa queda además deliberadamente fuera de este comando: no toca los datos de las bases de
datos más allá de dejar que los servicios ejecuten sus propias migraciones, y nunca cambia el
tamaño de un volumen.
:::

### El ajuste del operador se conserva {#upgrade-tuning}

Una actualización no cambia la forma de una instancia, pero sí conserva el ajuste que le diste. Un archivo de valores pasado a `dcctl bootstrap --values` o a `dcctl upgrade --values` se registra en la instancia y lo aplica de nuevo cada actualización posterior; `--reset-values` lo elimina. Consulta [Ajustar una instancia](./tuning-an-instance.md).

La confirmación MQTT a prueba de fallos se conserva del mismo modo: `--mqtt-fail-closed` en `dcctl bootstrap` o `dcctl upgrade` se registra en la instancia, y una actualización que omite el indicador conserva lo registrado, activado o desactivado. Consulta [MQTT con fail-closed](./observability.md#mqtt-fail-closed).

### Las credenciales aprovisionadas se conservan {#upgrade-provisioned-credentials}

Las credenciales que diste a `dcctl` con un archivo, las [claves precompartidas de LwM2M](./edge-services.md#lwm2m-identities) y las [contraseñas del broker de Sparkplug](./edge-services.md#sparkplug-sources), se guardan en Secrets que `dcctl` escribe él mismo, fuera de la versión de Helm. Una actualización no los toca y no lee nada secreto de la versión. La primera actualización de una instancia aprovisionada con claves LwM2M por una versión anterior las traslada a su propio Secret antes de que cambie la versión; las revisiones anteriores del historial de Helm siguen teniendo los valores antiguos, así que rota las claves después si eso te importa. Los ajustes que pusieras a mano en el bloque `lwm2m-ingest` de la versión ya no se conservan entre actualizaciones (solo las identidades y su proyección); ponlos en un [archivo de valores](./tuning-an-instance.md) indicado con `--values`. Quitar una clave, o todo el Secret en una retirada, espera a que la release haya terminado bien, así que una actualización fallida nunca deja un pod que sigue en ejecución sin una clave que lee cuando su contenedor se reinicia; si la release termina bien y solo falla esa limpieza, `dcctl` avisa con el comando que la termina.

### Qué aplica una actualización a la infraestructura {#upgrade-infrastructure}

Antes de mover los servicios, `dcctl upgrade` aplica la configuración de OpenTofu de la
instancia, la misma que aplicó `dcctl bootstrap` al crearla. Esa configuración contiene los
servidores NATS de la instancia y su almacén de eventos: la imagen, los ajustes y la ubicación
de la base de datos, y su configuración de respaldo y archivado. La actualización planifica
primero y muestra lo que va a cambiar; con `--dry-run` muestra el plan y se detiene. Necesita
`tofu` en el `PATH`, como un bootstrap, y preparar la configuración consulta el registro de
proveedores (o su réplica) por sus proveedores; una ejecución en seco también lo hace, en el
directorio de trabajo local en el que planifica.

Conserva aquello con lo que funciona la instancia. Conserva todas las credenciales, como se
indica arriba. El volumen de JetStream y el del almacén de eventos conservan su tamaño. Si esta
versión crea otro tamaño para las instancias nuevas, la actualización lo dice, y
[Volumen del almacén de eventos](./bootstrap.md#event-store-volume) muestra cómo ampliar uno
usted mismo. El almacén de eventos conserva la ruta bajo la que archiva, y un almacén restaurado
conserva el archivo desde el que se restauró.

Se niega, sin cambiar nada, cuando:

- **Esta máquina no tiene el estado de la instancia.** El estado de la configuración vive en
  `~/.devicechain/instances/<instancia>/` en la máquina que la creó. Ejecute allí la
  actualización, o copie antes ese directorio. Contiene credenciales, así que manténgalo privado
  (modo `0700`).
- **El plan borraría o reemplazaría algo que gestiona la configuración**, como el bróker o el
  almacén de eventos. El rechazo dice qué. Las notas de una versión así explican cómo pasar a
  ella. Esto juzga los recursos que gestiona la configuración; un objeto que desaparece dentro de
  uno de ellos se muestra como un cambio de ese recurso.
- **El plan acortaría la ventana de recuperación del almacén de eventos o dejaría de declarar un
  lector de analítica** que nada de lo que lee esta actualización declara. Son valores puestos a
  mano, y aplicar sin ellos podaría respaldos o dejaría sin gestionar la contraseña de un lector.
  Declárelos como se describe abajo y vuelva a ejecutar la actualización.
- **El plan desactivaría los respaldos del almacén de eventos.** Ninguna declaración lo deja
  pasar: `dcctl` decide si los respaldos están activos según cómo se instaló el clúster.
  `--skip-infrastructure` mueve los servicios y deja el almacén de eventos como está.
- **El bróker o el almacén de eventos no está sano antes de empezar**, por ejemplo un servidor
  que no está listo o un almacén a mitad de una conmutación por error. Recupérelo primero. La
  única excepción es un bróker cuyo último despliegue gradual no terminó, con algunos servidores
  ya en los ajustes nuevos y uno de ellos sin estar listo. Solo una aplicación puede cambiar los
  ajustes hacia los que avanza, así que la actualización aplica sobre él, lo indica junto al plan
  y espera a que los ajustes nuevos terminen de desplegarse. Un bróker al que le falta un servidor
  con los ajustes que ya ejecutan todos, por ejemplo tras perder un nodo, se sigue rechazando.
- **El plan cambia la imagen del almacén de eventos y sus ajustes a la vez** en un almacén de más
  de una instancia, algo que rechaza el operador de la base de datos. El rechazo indica el orden
  en que aplicarlos.

`--skip-infrastructure` mueve solo los servicios, como hacían las actualizaciones anteriores a
esta versión, y al terminar dice lo que dejó sin aplicar.

**Valores que usted mismo dio a la configuración.** Una actualización aplica la configuración con
los valores de `dcctl`, como hace un bootstrap. Un valor se conserva cuando está declarado en un
archivo `terraform.tfvars` o `*.auto.tfvars` junto al estado de la instancia, en
`~/.devicechain/instances/<instancia>/infra/instance/`, o en una variable de entorno
`TF_VAR_<nombre>`: OpenTofu lee ambos en cada aplicación que ejecuta `dcctl`. Un valor pasado a
mano con `-var` no se conserva. Entre los valores que se indica fijar así están
`backup_retention_tsdb`, `timescale_analytics_readers` (consulte
[Acceso SQL y BI](../guides/sql-and-bi-access.md)) y los del bróker `nats_cpu_request`,
`nats_memory_request` y `nats_memory_limit`. Una solicitud o un límite del bróker que la
actualización bajaría se muestra como aviso junto al plan.

Esto solo funciona para una variable que `dcctl` no pasa por sí mismo, porque OpenTofu deja que un
`-var` en la línea de órdenes prevalezca sobre esos archivos y sobre `TF_VAR_`. `dcctl` pasa, en
cada aplicación:

- **en una instancia instalada con `--compact`**, las solicitudes del bróker `nats_cpu_request` y
  `nats_memory_request`, y los tamaños de sus volúmenes. Fijar esas solicitudes en
  `terraform.tfvars` no tiene efecto en una instancia compacta. `nats_memory_limit` no está entre
  ellas.
- **según cómo se instaló el clúster**, si los respaldos de base de datos están activos
  (`enable_database_backups`), la clase de instantánea (`backup_snapshot_class`) y la ubicación de
  las bases de datos en los nodos. Cámbielos con `dcctl install`, no en ese archivo.

Los avisos y rechazos de la actualización indican en qué caso está cada valor.

Lo que ve una instancia en marcha:

- **Los servidores NATS se reinician cuando cambian sus ajustes.** Con `--ha` se reinician de
  uno en uno; cada uno está Ready antes de que se detenga el siguiente. Sin `--ha` se reinicia el único servidor y el
  bróker no está disponible mientras tanto, normalmente alrededor de un minuto. Los servicios y
  los dispositivos se reconectan solos; las publicaciones hechas entretanto se rechazan. Si el
  nodo no tiene sitio para las nuevas solicitudes del servidor, este queda en `Pending`: con
  `--ha` los otros dos siguen atendiendo, pero sin `--ha` el bróker sigue **caído** hasta que haya
  sitio, y la actualización falla tras hasta 15 minutos diciéndolo.
- **La devolución de llamada de autenticación de dispositivos va cifrada y sus claves cambian de
  sitio.** La contraseña de un dispositivo cruzaba el bróker en claro hacia cualquier servicio que
  escuchara. `dcctl upgrade` crea un Secret llamado `dci-<instancia>-callout` con la semilla de
  firma de la devolución de llamada y una nueva semilla de cifrado, montado solo en
  `device-management`; la configuración de la instancia conserva únicamente sus mitades públicas. La
  primera actualización que lo hace aplica el bróker en dos pasos para que los dispositivos sigan
  conectando: primero se despliegan los servicios con un respondedor que lee solicitudes cifradas y
  sin cifrar, y solo después se vuelve a aplicar el bróker con el cifrado activado. Ese segundo paso
  es un reinicio progresivo más de los servidores NATS. Los dispositivos conectados al servidor que
  se reinicia se reconectan solos, en segundos con `--ha`; sin `--ha` el bróker no está disponible
  el minuto habitual. Si el segundo paso falla, los dispositivos siguen conectando, y ejecutar
  `dcctl upgrade` de nuevo lo termina.
- **Todos inician sesión una vez más, y el estado de inicio de sesión pasa a una cuenta propia.** Los
  tokens de actualización, los códigos de autorización OAuth, los registros de inicio de sesión único
  y la limitación de intentos vivían en la cuenta NATS que comparten todos los servicios, donde
  cualquier credencial de servicio podía leerlos o copiarlos a un stream propio. `dcctl upgrade` crea
  una credencial nueva y un Secret llamado `dci-<instancia>-identity` que guarda su contraseña y se
  monta solo en `user-management`. El bróker recibe una cuenta `IDENTITY` aparte, a la que solo esa
  credencial puede entrar y que no comparte nada con la otra cuenta. Los buckets antiguos se
  **eliminan, no se copian**: sus tokens eran legibles por todos los servicios, así que trasladarlos
  mantendría viva la exposición. Todas las sesiones anteriores a la actualización terminan: las
  personas vuelven a iniciar sesión en la consola y los paneles, y los clientes MCP y OAuth vuelven a
  autorizar. Los tokens de acceso ya emitidos siguen funcionando hasta que caducan, 15 minutos por
  defecto. Mientras `user-management` se actualiza, un inicio de sesión o una renovación de token que
  llegue a un pod que aún ejecuta la versión anterior puede fallar con un error durante unos segundos;
  al reintentarlo funciona. Nada se pierde en silencio: `user-management` registra los buckets que eliminó la primera
  vez que arranca, y `dcctl upgrade` lo indica al terminar. El bróker se reinicia una vez, servidor a
  servidor con `--ha`, para añadir la cuenta. `user-management` se niega a arrancar si la instancia
  dice que la cuenta existe y falta su contraseña, en lugar de recurrir a la cuenta compartida.
- **Cada área recibe una credencial propia para el bróker.** Hasta ahora todos los servicios entraban
  al bróker de mensajes con una sola credencial compartida, de modo que cualquier pod podía presentar,
  y cualquier fuga de su configuración exponía, la credencial de todos. `dcctl upgrade` crea una
  credencial por cada área que usa el bróker, y otra para la administración del bróker, y guarda cada
  una en un Secret llamado `dci-<instancia>-nats-<área>` que se monta solo en el pod de esa área.
  `mcp` y `ai-inference` nunca abren una conexión con el bróker y no montan ninguna. Cada credencial
  queda limitada a lo que usa su área, y a nada más: los streams en los que escribe, los consumidores
  con los que lee (con nombre exacto, así que un área no puede reescribir, tomar mensajes de ni
  confirmar los de otra), los buckets clave-valor que abre y
  sus propios subjects de respuesta. Una credencial ya no puede publicar en los streams de otra área,
  escribir en la caché de otra ni suscribirse a las respuestas de otra. Los permisos se generan a
  partir de las mismas declaraciones contra las que se comprueban los servicios, así que no pueden
  quedar por detrás de lo que un servicio hace. La credencial compartida sigue en su sitio junto a
  las nuevas durante esta actualización, con los permisos que siempre tuvo, de modo que los servicios que aún no se han
  reiniciado siguen conectándose; hasta la siguiente actualización
  sigue en la configuración que lee cada pod, así que un pod aún puede presentarla, y esto todavía no es una frontera frente a un
  servicio comprometido. Ejecute `dcctl upgrade` una vez más para retirarla. Cuando cada área ya usa su propia credencial y la actualización anterior terminó, esa
  actualización elimina la credencial compartida del bróker y de la configuración de la instancia, con un reinicio más del bróker, y su
  resumen final indica qué fase se ejecutó (o por qué no retiró la credencial). Una instancia nueva nunca tiene una credencial
  compartida. Una vez retirada, no se admite volver a una versión anterior: ejecute de nuevo el `dcctl upgrade` más reciente. Dos permisos son
  más amplios a propósito: event-sources conserva permisos de actualización sobre los almacenes MQTT
  del bróker, y user-management puede purgar los datos de un tenant eliminado en todos los streams, salvo los
  consumidores con los que event-sources conserva la durabilidad de los mensajes confirmados.
  Una instalación que ejecuta el chart sin dcctl y aporta su propio bróker puede imprimir los mismos
  permisos con `dcctl broker permissions`. El bróker se
  reinicia una vez, servidor a servidor con `--ha`, para añadir los usuarios. Un área se niega a
  arrancar si la instancia dice que las credenciales existen y falta la suya, en lugar de recurrir a la
  compartida. Las credenciales existentes nunca se reemplazan: una actualización crea solo las que faltan.
- **Los streams y buckets los crea ahora una única credencial de administración, antes de que los servicios
  se actualicen.** La configuración de un stream decide qué se almacena bajo qué subject, de modo que dejar que
  cada servicio creara y cambiara los streams que usa permitía que cualquiera de ellos remodelara un stream para
  capturar o falsificar mensajes. El chart ejecuta ahora un job, `<instancia>-broker-admin`, antes de cada instalación y
  actualización (un hook de Helm pre-install y pre-upgrade). Entra con la credencial de administración del
  bróker, que ningún Deployment monta, y hace lo que antes hacía cada servicio por su cuenta al arrancar:
  crea lo que falta, restablece los subjects, la ventana de duplicados, la política de descarte, los límites de tamaño y el
  número de réplicas de lo que existe y, para el único stream de captura que una versión anterior creó con otra
  retención, espera a que su lector lo vacíe antes de recrearlo como se declara. Esa espera puede tardar unos
  minutos. Un servicio ya no crea ni cambia nada: comprueba que cada stream y bucket que abre coincide con lo
  que declara su versión, y se niega a arrancar, indicando el stream y en qué difiere, cuando falta alguno o es
  incorrecto. Si el job falla, la actualización falla antes de que se actualice ningún servicio, y `dcctl upgrade`
  muestra el log del job; los servicios de la versión anterior siguen funcionando. `dcctl broker reconcile
  <instancia>` ejecuta de nuevo el mismo job, que es también la forma de recuperar un stream o bucket borrado a mano.
  Las credenciales de área ya no tienen derecho a crear, actualizar ni borrar un stream o bucket, con dos
  excepciones que se mantienen a propósito: event-sources conserva sus derechos sobre los almacenes MQTT propios
  del bróker, y user-management conserva el derecho a borrar las copias antiguas de los buckets de inicio de sesión.
  Las reproducciones del stream resolved-events que hace event-processing (su puesta al día tras un reinicio, el
  relleno de huecos en vivo y la vista previa de reglas) leen ahora el stream por secuencia, lo que no crea ningún consumidor en
  el bróker, así que ningún área tiene derechos sobre los consumidores de otra área en un stream de mensajes; el job de
  administración activa para ello las lecturas directas del stream. Con esto cambian dos comportamientos. La vida útil de los buckets de caché queda fijada en cinco minutos, porque
  los crea el job y ya no se la pide a cada servicio; los ajustes de tiempo de vida de la caché de
  device-management limitan solo cuánto tiempo conserva una réplica una entrada en su propia memoria. Y un
  número de réplicas aumentado en la configuración de la instancia surte efecto cuando se ejecuta el job, en la
  siguiente actualización, y no en cada reinicio de pod. Un pod de la versión anterior que se reinicia después de
  actualizar el bróker pero antes de que el job se haya ejecutado es rechazado cuando intenta reconfigurar un stream; avance a la
  versión nueva y arrancará. Una instalación que ejecuta el chart sin dcctl necesita tener listos el namespace y el Secret de
  la credencial de administración antes de la primera instalación, porque el job se ejecuta antes de que el chart cree nada;
  puede desactivar el job con `brokerAdmin.enabled=false` y crear los streams y buckets por su cuenta con la imagen
  `dc-broker-admin`.
- **El almacén de eventos se reinicia cuando cambian sus pods**, por ejemplo por una imagen o una
  ubicación nuevas. Un cambio solo de ajustes se recarga sin reinicio. Con `--ha` se reinician
  primero las réplicas en espera y después el rol primario pasa a una de ellas. Sin `--ha` se
  reinicia la única instancia, y event-management no puede almacenar eventos hasta que vuelva.
  Esos eventos esperan en el stream de ingesta y se reintentan, y uno solo se abandona tras unos
  cuatro minutos de reintentos fallidos.
- **Los dos pueden reiniciarse a la vez.** Se aplican juntos, y la actualización espera a que
  ambos estén sanos antes de mover los servicios.

Una versión que cambie la imagen del almacén de eventos llega ahora por este paso a las
instancias existentes: sus instancias se reinician con ella. Las notas de una versión así dicen
qué más necesita.

#### Se reparte el liderazgo del broker {#upgrade-broker-leadership}

Reiniciar de forma gradual los servidores del broker deja al reiniciado en último lugar sin liderar ningún stream
ni consumidor, mientras los demás lideran todo; con una carga medida, eso casi duplicó la latencia de confirmación
de publicación. Cuando los servicios ya se han reiniciado, una actualización que tocó el broker pide al líder de cada
stream y consumidor sobrecargado que ceda el liderazgo a una réplica al día, e imprime cuántos lidera cada servidor
antes y después. Los movimientos se hacen de uno en uno, y cada uno espera a que el nuevo líder esté al día antes del siguiente. El paso está acotado y es de mejor esfuerzo: si no puede terminar, avisa y la actualización sigue
siendo correcta.
Los streams con datos de dispositivo ya confirmados al dispositivo no se reequilibran deliberadamente nunca: los streams MQTT del broker, el stream de captura de dispositivos y todo stream en el que escribe un servicio de ingesta. Un cambio de líder en ellos ha perdido mensajes que se habían dicho seguros a los dispositivos, así que ninguna ganancia de latencia lo compensa y no hay opción para incluirlos. Su desequilibrio se resuelve en el siguiente reinicio del broker, o por sí solo. `dcctl broker rebalance <instance>` ejecuta el mismo paso a demanda, para un broker reiniciado de otro modo.
Antes de equilibrar, el stream que transporta cada evento resuelto se aparta del servidor que lidera la captura de dispositivos o el stream de entrada, que el equilibrado por sí solo podía dejar en un mismo servidor. El resumen termina indicando dónde se lideran esos streams: el de eventos resueltos aparece como "separated"; como "SHARED" cuando ninguna réplica al día está en un servidor libre (menos servidores que streams de este tipo, un servidor libre que no tiene réplica de él, como con cinco servidores y tres réplicas, o réplicas retrasadas); y como "NOT CONFIRMED" cuando el movimiento falló o se omitió. Los streams de captura y de entrada nunca se mueven, así que si un mismo servidor lidera ambos, la línea lo indica como información, y se resuelve en el siguiente reinicio del broker.

### Qué más comprueba una actualización {#upgrade-checks}

Dos cosas viajan con ella, porque un cambio de versión es lo que le ocurre de forma fiable a
una instancia en funcionamiento, y un calendario no.

**El certificado del bróker.** El bróker de mensajería sirve un certificado válido durante un
año, emitido por una autoridad que `dcctl` acuña en el arranque inicial y conserva en el
clúster. Una actualización vuelve a emitir ese certificado cuando está dentro de sus últimos 30
días, o cuando ya no cubre todos los nombres por los que los bróker se llaman entre sí —que es
lo que le hace escalar una instancia a un certificado que, por lo demás, sigue holgadamente en
vigor. La reemisión se hace bajo la **misma** autoridad, así que nada tiene que volver a
confiar en nada. Cuando solo cambia el certificado, el bróker **no** se reinicia: intercambia el
certificado en caliente, y la actualización espera, hasta cinco minutos, a que todos los bróker
informen del vencimiento del certificado nuevo. Si un bróker no ha cambiado en ese tiempo, la
actualización avisa y reinicia los bróker para que ninguno siga sirviendo el certificado
antiguo. Los bróker se reinician de inmediato cuando cambia algo más que el certificado: la
autoridad o el número de servidores. Si la actualización cambia además la imagen o la
configuración del bróker, ese cambio ya los reinicia. Fuera de esas condiciones la comprobación
se ejecuta y no hace nada.

Ese certificado lo acuña y lo renueva `dcctl`, no cert-manager, que emite los certificados web
de la instancia y no interviene en el del bróker. El certificado del bróker está en el Secret
`dc-nats-tls` del namespace de la instancia, y es `dcctl upgrade` quien lo reescribe. Un bróker
al que se entrega un certificado nuevo bajo la misma autoridad lo sirve a las conexiones nuevas
sin recargar su configuración, así que el cambio de certificado no corta las sesiones MQTT que
ya mantiene. Un reinicio que sí haga la actualización es un reinicio progresivo corriente, un
bróker cada vez, y reconecta los dispositivos como cualquier reinicio del bróker.

Una instancia arrancada antes de que `dcctl` conservara esa autoridad no puede tener su
certificado reemitido en sitio. La actualización lo indica y continúa en lugar de fallar;
recrear la instancia es lo que acuña una autoridad y un certificado nuevos.

**El depósito (escrow) de la clave raíz.** Cada actualización comprueba que el artefacto de
depósito de esta instancia siga protegiendo la clave sobre la que la instancia está realmente
funcionando. Esa comprobación **no necesita contraseña**: el artefacto registra una huella de
la clave que protege, así que compararla con la que está en uso no abre nada.

| Qué encuentra | Qué hace |
|---|---|
| El artefacto protege la clave en uso | Lo indica y lo deja intacto |
| El artefacto protege una clave **distinta** | Avisa con claridad. Lo más habitual es que pertenezca a una instancia anterior con el mismo nombre, y restaurar desde él recuperaría un clúster incapaz de leer sus propios secretos |
| No hay artefacto | Escribe uno, si usted pasó `--escrow-passphrase-file` (o fijó `DCCTL_ESCROW_PASSPHRASE`). Si no, avisa de que la única copia de la clave raíz está dentro del clúster |

Así es como una instancia creada al principio con `--no-escrow` obtiene un depósito más tarde.
Ninguno de esos desenlaces hace fallar la actualización: un problema de depósito trata de un
desastre futuro y la actualización que tiene delante trata de la instancia en funcionamiento, y
un operador que no puede actualizar rodeará la comprobación en lugar de arreglarla.

:::note La mitad de la instancia solía ser un `helm upgrade`
El procedimiento era: volcar a un archivo los valores de la versión desplegada actual con `helm
get values`, volver a pasarlos con `-f` junto a la nueva etiqueta de imagen, borrar el archivo
porque contenía sus secretos, y después mover el operador por separado.

Ese baile existía únicamente porque la versión desplegada de Helm era donde vivían las
credenciales generadas de la instancia, y Helm parte de los valores predeterminados del chart
en cuanto se le pasa cualquier valor —de modo que una actualización que no las trasladara a
mano las perdía. Ahora `dcctl` es el dueño del documento de configuración, la versión desplegada
ya no contiene esas credenciales, y el paso que le decía que escribiera sus secretos en un
archivo simplemente desaparece.

El hueco que aquella forma dejaba abierto era una actualización que se detenía tras la mitad
de `helm`: dejaba los servicios nuevos ejecutándose contra el controlador con el que se arrancó
la instancia por primera vez, indefinidamente y sin ningún error que lo indicara. Eso es lo que
cierra el rechazo descrito más arriba: los dos comandos siguen siendo dos, porque el operador
pertenece al clúster y la versión desplegada pertenece a la instancia, pero `dcctl upgrade`
lee ahora qué operador lleva el clúster y lo dice: rechaza cuando puede distinguirlos, y avisa
cuando no puede.
:::

Lo que hace que el despliegue sea seguro:

- **Aumentar antes de terminar.** Los Deployments usan por defecto una estrategia `RollingUpdate` con
  `maxUnavailable: 0` y `maxSurge: 1`, de modo que un pod nuevo debe pasar su sonda de disponibilidad
  `/readyz` **antes** de que se elimine un pod antiguo, y la capacidad nunca disminuye durante el
  despliegue. Cuatro áreas se distribuyen en cambio con `strategy: Recreate` y una sola réplica, porque
  solo uno de sus pods puede servir a la vez: `event-processing` (el motor de reglas es un escritor
  único), `mcp` (la sesión de un cliente vive en el pod que la abrió), `sparkplug-ingest` (un Sparkplug
  Host por pod) y `lwm2m-ingest` (un socket CoAP/UDP por pod). En ellas, todos los pods antiguos se
  detienen antes de que arranque el nuevo, así que un despliegue tiene una breve brecha por diseño; y
  el chart rechaza `Recreate` con más de una réplica. Desde v1.17, `notification-management` también
  usa siempre `Recreate`, con cualquier número de réplicas, así que las notificaciones de alarmas se
  pausan mientras se reemplaza.
- **Apagado ordenado / drenaje de conexiones.** Cuando se le pide a un pod que termine, primero
  informa "no listo" (de modo que el Service deje de enrutarle nuevas solicitudes), espera una breve
  ventana de drenaje para que ese cambio se propague, y solo entonces termina el trabajo en curso y
  se apaga. Configure la ventana con `shutdownDrainSeconds` (por defecto `5`), mantenida de forma segura
  por debajo de `terminationGracePeriodSeconds` (por defecto `30`). Ambos forman un único presupuesto
  y los servicios lo verifican: el drenaje puede ocupar como máximo **la mitad** del período de gracia,
  porque la ventana solo espera — terminar las solicitudes en curso, drenar los consumidores del bróker
  y cerrar el pool de base de datos ocurren después de ella, y el kubelet envía SIGKILL cuando el
  período de gracia expira, haya terminado eso o no. Una ventana mayor se rechaza al arrancar el
  servicio (y en `dcctl bootstrap`, antes de instalar nada), en lugar de descubrirse cuando un pod ya
  se está apagando. Ponga `shutdownDrainSeconds: 0` para omitir el drenaje por completo, lo que encaja
  con una ejecución de una sola instancia sin ningún Service del que retirarse.
- **Migraciones de esquema coordinadas.** Los servicios ejecutan migraciones de base de datos bajo un bloqueo
  a nivel de base de datos, de modo que cuando varias réplicas se inician a la vez, exactamente una aplica las
  migraciones y el resto espera; sin condiciones de carrera, sin DDL duplicado.

:::tip Ejecute al menos dos réplicas en producción
Para seguir sirviendo durante un despliegue, ejecute `replicas: 2` (o más) para cada área que
pueda servir desde más de un pod, de modo que el despliegue siempre tenga un pod activo sirviendo tráfico.
Una sola réplica igualmente tiene una breve brecha mientras se reemplaza su único pod.
Configúrelo globalmente con `--set replicas=2`, o por área bajo
`functionalAreas.<area>.replicas`. Las cuatro áreas de un solo pod mencionadas arriba son la excepción:
`mcp`, `sparkplug-ingest` y `lwm2m-ingest` rechazan más de una réplica con cualquier estrategia, y
`event-processing` acepta una segunda réplica solo como reserva en caliente, con `strategy: RollingUpdate`
configurada junto a ella; en cualquier otro caso el renderizado falla y explica por qué. Un
`PodDisruptionBudget` se genera automáticamente para cualquier área con más de una réplica, de modo que
los drenajes de nodo no puedan expulsar a todas las réplicas a la vez.

Los techos de tasa los aplica cada réplica por separado, de modo que dos réplicas de `event-sources`,
`outbound-connectors` o `ai-inference` pueden admitir hasta el doble del techo de un inquilino. Consulte
[Gobernanza](../concepts/governance.md#per-replica).
:::

### El formato de los eventos en el bróker {#event-wire-format}

Cada evento que envía un dispositivo cruza el bróker dos veces como mensaje en un flujo retenido:
una vez tal como se recibió, y otra resuelto contra su dispositivo.
`infrastructure.messaging.wireFormat` en la configuración de la instancia define cómo se codifican
esos mensajes:

| Valor | Codificación |
| --- | --- |
| `compact` | **El valor por defecto desde `v0.24.0`.** Cada instante como un recuento de nanosegundos y el sello de cada credencial de dispositivo en binario. Alrededor de un tercio más pequeño por mensaje, lo que significa menos disco, red y retención del bróker por evento. |
| `legacy` | Cada instante como texto y cada sello en su forma de texto, byte a byte lo que escribían `v0.22.0` y anteriores. `v0.23.0` lo escribe por defecto. |

Cualquier otro valor, incluido `Compact`, se rechaza: el servicio no arranca y su registro nombra
la clave. Forma parte de la configuración montada, como el
[nivel de registro](./observability.md#el-nivel-de-registro), y se establece de la misma forma.

- **Todas las versiones desde `v0.23.0` leen ambos.** Los mensajes escritos en la forma `legacy`
  antes de una actualización siguen en los flujos retenidos y se leen como antes, incluida la
  vista previa de repetición de una regla de detección sobre una ventana que empezó antes de la
  actualización.
- **Actualice pasando por `v0.23.0`, no directamente desde `v0.22.0` o anteriores.** `v0.22.0` y
  anteriores solo leen `legacy`: un servicio en una de ellas descarta un mensaje `compact`, o lo
  aparta como fallido, así que una actualización gradual desde una de ellas directamente a una
  versión que escribe `compact` pierde los eventos escritos mientras los pods antiguos y nuevos
  funcionan a la vez. Actualice primero cada instancia a `v0.23.0`, espere a que todos los pods la
  ejecuten y solo entonces actualice a la versión posterior. En una instalación con el chart puede,
  en su lugar, establecer `legacy` para la actualización y quitarlo cuando todos los pods se hayan
  renovado. `dcctl` no tiene opción para establecerlo.
- **Volver atrás a `v0.23.0`** no requiere nada en cuanto al formato: lee los mensajes `compact`
  que escribió una versión posterior.
- **Volver atrás a `v0.22.0` o anterior** requiere establecer `legacy` primero, y que los
  consumidores hayan vaciado de los flujos todo mensaje `compact`.

### Sobres de eventos {#event-envelopes}

Un sobre de eventos lleva varios eventos de un mismo tenant en un único mensaje del flujo
resolved-events (y, para los eventos tal como se recibieron, del flujo inbound-events), en lugar de
un mensaje por evento. Reduce el trabajo que hace el bróker por evento. Lo activan dos ajustes, y
**ambos están desactivados por defecto**: `infrastructure.messaging.envelopes.resolved`
(device-management escribe los eventos resueltos como sobres) e
`infrastructure.messaging.envelopes.inbound` (event-sources escribe los eventos de entrada como
sobres, esperando como máximo `inboundLingerMillis`, 5 por defecto y 10 como máximo, a un segundo
evento de un tenant con mucho tráfico). Se establecen en un archivo de valores bajo
`instance.config.infrastructure.messaging.envelopes`; consulte [Ajustar una instancia](./tuning-an-instance.md).
Leer no es un interruptor: desde `v1.1.0` todos los servicios leen sobres y mensajes de un solo
evento por igual, sean cuales sean los valores; los valores solo deciden si un servicio los
escribe. Todas las reglas siguientes valen para cualquiera de los dos y para ambos.

- **Cuándo es seguro activarlo.** Cuando todos los pods de la instancia ejecutan `v1.1.0` o
  posterior, y no antes. Un pod de una versión anterior no puede leer un sobre y lo aparta como
  fallido, y los eventos que contiene se pierden para ese pod. Actualice primero, espere a que todos
  los pods se hayan renovado y entonces establezca el valor.
- **Qué hace el motor de detección con un duplicado.** En casos raros, como una confirmación
  perdida durante un reintento, un evento llega dos veces al flujo. El almacenamiento de eventos y
  el estado de los dispositivos ya lo absorben. Con el valor activado, el motor de detección
  también recuerda la identidad de cada evento que aplicó durante los últimos diez minutos
  aproximadamente de tiempo del bróker (el intervalo de reentrega de la propia plataforma), omite
  una segunda copia y la cuenta en `detect_duplicate_events_skipped_total`. Una tasa sostenida
  distinta de cero significa que algo aguas arriba está almacenando eventos dos veces. Con el valor
  desactivado el motor de detección no guarda esa memoria y su coste y comportamiento no cambian.
  La identidad es la que usa el almacenamiento de eventos, de modo que dos lecturas idénticas de un
  mismo dispositivo en el mismo nanosegundo se cuentan una sola vez en ambos.
- **Qué cuesta.** Con unos 20 000 eventos por segundo la memoria guarda unos 12 millones de
  identidades, unos 540 MB (extrapolado), solo en el líder de detección (un suplente la construye
  al asumir el cargo). Medido, añadió unos 190 MB con 6 000 eventos por segundo y unos 300 MB con
  12 000, aproximadamente 45 a 55 bytes por identidad; con 5 000 eventos por segundo, calcule unos
  150 MB. Con un ajuste activado, dimensione `event-processing` como se describe en
  [Dimensionamiento de los servicios](./bootstrap.md#service-sizing). Por encima de unos 25 000 eventos por segundo
  se aplica un tope y la memoria cubre menos de diez minutos (unos 2,7 minutos con 100 000 por
  segundo). Tras un reinicio o un cambio de líder, el motor de detección vuelve a leer los últimos
  diez minutos del flujo antes de continuar, así que ese paso tarda más en un flujo con mucho
  tráfico; se informa en `detect_guard_prime_seconds` y `detect_guard_prime_events_total`, y
  `detect_guard_prime_partial_total` cuenta las veces que el flujo ya no llegaba tan atrás.
- **Qué no cubre.** Una copia que llega más de diez minutos después de la primera, por ejemplo
  cuando se recrea un consumidor de entrada y vuelve a entregar desde su inicio, el motor de
  detección la aplica una segunda vez, lo que puede contarla dos veces en una regla de conteo o de
  ventana.
- **Desactivarlo.** Establezca el valor en `false`. Los sobres que ya están en el flujo permanecen
  hasta que caducan o se consumen, y se siguen leyendo.
- **Pasar a una versión anterior a `v1.1.0`.** `dcctl upgrade` registra cuándo se activa el valor
  y, cuando se desactiva, registra la posición del mensaje más reciente de los flujos de entrada y
  resuelto. Pasar a una versión anterior a `v1.1.0` se rechaza mientras el valor esté activado,
  mientras alguno de los flujos conserve un mensaje anterior a la desactivación, mientras falte el
  registro de cuándo se desactivó (ejecute `dcctl upgrade` una vez más en la versión actual para
  crearlo) y cuando se encuentra un sobre en una muestra de los flujos (el mensaje retenido más
  antiguo y los 256 más recientes de cada uno, lo que también detecta un valor cambiado fuera de
  `dcctl`). También se niega cuando no puede comprobarlo o cuando el destino no es una etiqueta de
  versión. Una ejecución que no cambia de versión nunca se rechaza. `--allow-envelope-downgrade`
  omite el rechazo con una advertencia: un servicio de la versión anterior aparta un sobre como
  fallido y los eventos que contiene se pierden para ese servicio.

## Actualizar desde una versión anterior {#pre-declaration-recreate}

<a id="v090-baseline-squash"></a>
<a id="v0100-event-key"></a>

Una instancia inicializada con la **`v0.16.0`, o con cualquier versión anterior, no puede actualizarse a una versión posterior**. `dcctl upgrade` se niega en lugar de intentarlo, y esa negativa no cambia nada: la release de Helm, el operador y todas las filas quedan como estaban. Lo mismo vale para las dos versiones anteriores a las que no se podía llegar in situ, la `v0.9.0` (la cadena de migraciones de cada servicio sustituida por una única línea base congelada) y la `v0.10.0` (una clave primaria nueva en las tablas de eventos): una instancia tan antigua como para necesitar cualquiera de las dos queda por debajo de este límite.

`dcctl bootstrap` registra una **declaración**, un objeto de alcance de clúster que dice qué es la instancia: su perfil, su topología, cómo se expone y qué áreas funcionales ejecuta. `dcctl upgrade` la lee para saber qué desplegar. Las versiones hasta la `v0.16.0` incluida no escribían ninguna, así que no hay nada que leer, y la negativa lo dice:

```
instance "devicechain" IS in this cluster — named by the DeviceChain Helm releases in this
cluster — and it carries no declaration, so it was built by a release older than the one
that began recording them.
```

No hay ninguna capa de compatibilidad, y antes de la `v1.0.0` no la habrá: una declaración inventada a posteriori sería una conjetura aplicada sobre una instancia en funcionamiento. Si una versión posterior sube este límite, sus notas lo indican.

**Para pasar a una versión posterior, recree la instancia y el clúster que la contiene:**

```bash
# Exporte antes lo que necesite: esto descarta las bases de datos.
dcctl destroy local devicechain --without-state   # elimina la instancia; el clúster antiguo va después
kind delete cluster --name devicechain     # y el clúster que preparó la versión anterior
dcctl install local                        # prepara un clúster nuevo
dcctl bootstrap local devicechain
```

Para un clúster al que se accede con `--kube-context`, que `dcctl` nunca elimina, pase ese `--kube-context` también a `destroy`, recree el clúster con lo que lo creó y páselo además a `install` y `bootstrap`. `dcctl upgrade` imprime esta receta cuando se niega.

Ahora `dcctl` guarda su estado local en `~/.devicechain/instances/<instance>/`. Las versiones anteriores lo guardaban en `~/.devicechain/<instance>/`, que el nuevo `dcctl` no lee, no lista ni elimina, de modo que `destroy` deduce el clúster a partir del nombre de la instancia y necesita `--without-state`. Cuando la instancia ya no exista, elimine usted mismo ese directorio antiguo (`rm -rf ~/.devicechain/<instance>`; contiene el estado de la infraestructura en texto claro) y no toque `~/.devicechain/escrow/`: allí vive el artefacto de custodia de la clave raíz, que sigue abriendo las copias de seguridad de la base de datos de esa instancia ([Recuperación ante desastres](./disaster-recovery.md#after-destroy)).

:::caution Exporte primero: recrear descarta sus datos
La [protección de destrucción](#data-durability) protege las bases de datos frente a una
operación corriente de `helm`, no frente a un `dcctl destroy` deliberado. Si la instancia
contiene telemetría, definiciones de dispositivos o paneles que le importan, vuélquelos antes
de empezar.
:::

Cuando esté en una versión que registra una declaración, las actualizaciones normales in situ se reanudan.

## Versiones recientes {#recent-releases}

Las tres líneas de versiones más recientes se documentan completas, de la más nueva a la más antigua. Dentro de una línea, las notas de una versión de parche van antes que las de la versión que corrige.

### v2.0.0 — firmware en los cambios masivos, sustitución de hardware más segura y paneles que se pueden compartir {#v200-upgrade}

#### Antes de actualizar a v2.0.0 {#v200-before-upgrade}

- **La actualización de v1.18 a v2.0 es una pausa planificada: toda la instancia se detiene.** `dcctl upgrade` muestra el plan y te pide que lo aceptes. En un script, usa `--accept-major-pause`. Después detiene todos los servicios de la instancia, lleva las bases de datos a v2.0 e inicia los servicios de v2.0. La API y la consola no están disponibles hasta que termina. La duración depende del tamaño de tus bases de datos. Las actualizaciones posteriores dentro de v2 siguen siendo graduales. Sigue este orden:
  1. **Mientras sigas en v1.18, termina los preparativos de esta sección**: el almacenamiento de Instance, el Gateway, los ámbitos de OAuth, `read committed`, las sustituciones de hardware, los despliegues de firmware, y los comandos y ciclos de campaña abiertos.
  2. **Haz una copia de seguridad de las dos bases de datos**, la relacional y la de eventos, y comprueba que puedes restaurarla. Guarda con ella la copia de custodia de la clave raíz y tu archivo de valores. Sin ellos no hay forma de volver a v1.18. Consulta [Recuperación ante desastres](./disaster-recovery.md#two-tiers).
  3. **Ejecuta `dcctl install` con el `dcctl` de v2.0**, una vez para el clúster.
  4. **Ejecuta `dcctl upgrade <provider> <instance>`** para cada instancia. Añade antes `--dry-run` para ver el plan sin cambiar nada.
- **Es posible que la telemetría enviada durante la pausa no se almacene.** No se aceptan mensajes de HTTP, LoRaWAN, LwM2M, Sparkplug ni MQTT externo. Los mensajes MQTT de los dispositivos se conservan solo en el búfer limitado del broker. Incluso los mensajes confirmados se pueden perder si se llena o si el broker cambia de líder, y puede que los dispositivos no logren conectarse. Elige un momento de poca actividad y, si es posible, haz que los dispositivos vuelvan a enviar los datos después.
- **Retira lo que impediría iniciar la pausa.** La actualización se niega a continuar y deja la instancia en v1.18 si encuentra cargas de trabajo tuyas en el espacio de nombres de la instancia, una sesión tuya en la base de datos, un Deployment en pausa o un número de réplicas `0` en tus valores.
- **Si la actualización se interrumpe, ejecuta de nuevo el mismo comando** con las mismas opciones. Si se detuvo antes de que empezara la migración de las bases de datos, dcctl continúa o devuelve la instancia a v1.18. A partir de ese punto solo continúa. Si una ejecución anterior todavía retiene el clúster o dejó una revisión de Helm sin terminar, dcctl muestra el comando que debes ejecutar primero.
- **Actualiza de v1.18 a v2.0 con `dcctl`.** Una instancia instalada directamente con Helm no tiene ninguna actualización in situ admitida a v2.0. No ejecutes `helm upgrade` a v2.0 sobre ella: no detiene antes los servicios de v1.18 ni crea los nuevos inicios de sesión de base de datos.
- **Lleva todas las instancias a v1.18.0 y prepara el almacenamiento de Instance.** Cada instancia declarada en el clúster debe ejecutar la versión publicada v1.18.0, con el despliegue terminado, antes de que ejecutes `dcctl install` con v2.0. Una instancia con una versión anterior pasa primero a v1.18.0.
  - Si la CRD de Instance aún usa `v1beta1` para el almacenamiento, pide al responsable de las instantáneas que verifique la restauración desde una instantánea del plano de control de Kubernetes guardada fuera del clúster. Antes de ejecutar `dcctl install` con v1.18 para cambiar el almacenamiento a `v1`, registra la instantánea en el ConfigMap `dc-instance-storage-snapshot` del espacio de nombres del operador. Indica la referencia de la instantánea en `snapshotRef`, asigna a `crdUID` el UID de la CRD de Instance activa y establece `restoreVerified=true`.
  - Cuando la CRD pase a `v1`, ejecuta `dcctl instances rewrite-storage --kube-context <context>` para reescribir los objetos almacenados. Vuelve a ejecutarlo si la reescritura sigue incompleta. Si el comando indica `[v1]` sin una prueba válida de reescritura, sigue sus instrucciones para restaurar `v1beta1` en `status.storedVersions` y vuelve a ejecutarlo. Comprueba que `v1` sea la versión de almacenamiento y la única entrada de `status.storedVersions`. v2.0 comprueba además que la reescritura haya concluido o que exista un registro de que el almacenamiento se inició en `v1`.
  - Usa `apiVersion: core.devicechain.io/v1` en tus manifiestos de Instance. La política de versiones cubre Instance `v1` a partir de v2.0. Kubernetes seguirá sirviendo `v1beta1` durante toda la serie v2.x y devolverá un aviso de obsolescencia.
  - Completa los pasos de migración a Gateway y de OAuth que se indican a continuación y espera a que todos los servicios terminen de desplegarse en v1.18. Para actualizar con `dcctl`, las imágenes de v1.18.0 deben ser las publicadas y estar fijadas por digest. Usa las imágenes publicadas para tu compilación de `dcctl` v2.0. La instalación de v2.0 comprueba qué versiones están en ejecución y que se aplique la regla de OAuth en todas las instancias declaradas.
  - La identidad de Kubernetes que ejecuta `dcctl install` o `dcctl upgrade` necesita el permiso `get` sobre `nodes` en todo el clúster. Los comandos consultan el nodo de cada pod pertinente para cotejar el resumen de la imagen en ejecución con el índice de imágenes para la plataforma de ese nodo.
  - Antes de ejecutar `dcctl install` con v2.0, reconcilia los releases de Helm de DeviceChain que carezcan de una declaración de Instance activa. La instalación se detiene si falta alguna.
  - Cuando termines los preparativos que se indican a continuación, ejecuta `dcctl install` con v2.0 y luego `dcctl upgrade` para cada instancia gestionada con `dcctl`. Completa la actualización antes de habilitar o deshabilitar áreas. Si la actualización se atasca, sigue el [procedimiento de recuperación de una actualización pendiente](#v1170-before-upgrade) para completarla.
  - Al añadir device-state a una instancia, configura `functionalAreas.device-state.config.projection.deviceAffinity: 'off'` en el archivo de valores para esa actualización. Con la afinidad activa, la actualización rechaza añadir device-state si falta su Deployment.
  - Si mantienes permisos personalizados de NATS para la versión preliminar de MQTT 5, actualízalos antes de actualizar la instancia. Permite que el receptor de MQTT 5 publique en `$DC.<instanceId>.mqtt5-policy.v1` y que device-management se suscriba. Deniega ambas operaciones a la cuenta compartida antigua si aún existe. `dcctl` actualiza estos permisos en los brokers que gestiona.
  - Si una actualización indica que faltan los Secrets de acceso de la versión preliminar de MQTT 5, restáuralos desde una copia de seguridad antes de reintentar. Si la primera activación se interrumpió antes de guardarlos, restaura la configuración del broker anterior a la activación y vuelve a intentarlo.
- **Sigue el procedimiento que corresponda a tu instalación.** Para una instancia nueva, usa `dcctl install` y `dcctl bootstrap` o el [instalador de terminal](./install-terminal-ui.md) de esos comandos. Una instancia instalada directamente con Helm no tiene ninguna actualización in situ admitida a v2.0. Consulta [Actualizar una instalación existente de Helm](#chart-only-upgrade).
- **Migra el tráfico al Gateway con `dcctl` v1.18.** Si gestionas la instancia con `dcctl` y todavía usa rutas de Ingress, sigue la [guía de migración a Gateway](./ingress-cutover.md).
  1. Ejecuta `dcctl install <provider>` para preparar el clúster, seguido de `dcctl upgrade <provider> <instance> --ingress-controller auto` para cada instancia afectada. Cambia la clase de Gateway o los nombres de host en este paso. Configura `ingress.gateway.className` en el archivo de valores, edita `spec.host` de la instancia para HTTP o pasa `--mqtt-host` para MQTT.
  2. Espera a que el Gateway indique `Programmed` y la GatewayClass y las rutas indiquen `Accepted`. Comprueba TLS y el tráfico por el Gateway y luego cambia el DNS donde corresponda. En un clúster local donde el controlador antiguo ocupa los puertos 80 y 443, usa el comando `kubectl port-forward` para Traefik que imprime `dcctl install`.
  3. Ejecuta `dcctl upgrade <provider> <instance> --drop-legacy-ingress` en v1.18 una vez migrado el tráfico. Antes de ejecutarlo, comprueba con `kubectl -n dci-<instance> get gateway devicechain` que el Gateway indique `Programmed`. Ejecuta `kubectl -n dci-<instance> get httproute -o yaml` y revisa `status.parents` en cada ruta de la instancia. La entrada del Gateway `devicechain` debe indicar `Accepted=True` y su `observedGeneration` debe coincidir con `metadata.generation` de la ruta. Si el Gateway usa HTTPS, el comando de v1.18.0 comprueba que el certificado esté listo y verifica su emisor. Si retiras las rutas con v2.0, el comando también exige un Gateway `Programmed`, una GatewayClass `Accepted` y que las HTTPRoutes del chart desplegado estén `Accepted` por ese Gateway. El comando de v2.0 se detiene si faltan los Secrets de HTTPS que proporcionaste o están incompletos, y avisa si el DNS sigue apuntando al controlador antiguo o no se puede verificar.
  4. Después de la migración, retira un controlador antiguo gestionado por `dcctl` con `dcctl install <provider> --remove-legacy-ingress`. También puedes hacerlo con v2.0. Si `dcctl` gestiona el controlador antiguo pero no puede verificar su release de Helm, detiene la instalación. Un controlador gestionado por separado se conserva. Para comprobar la propiedad si usas un estado de OpenTofu separado, consulta la [guía de migración a Gateway](./ingress-cutover.md).
- **Si ejecutas tu propio ingress-nginx con el nombre de release original (`ingress-nginx`).** `dcctl` lee la propiedad de su propio estado y nunca adopta ni retira un controlador que no instaló. Tienes tres opciones:
  1. Lo más seguro: termina primero la migración al Gateway en v1.18. Cuando el Gateway ya sirve la instancia, `dcctl install` y `dcctl upgrade` de v2.0 dejan tu controlador sin cambios, y `--remove-legacy-ingress` no encuentra nada que retirar. En un clúster local tu controlador conserva los puertos 80 y 443, así que accede a Traefik por su NodePort o con `kubectl port-forward`.
  2. Si el controlador ya está en el clúster antes del `dcctl install` de v1.18.0, un `dcctl install` normal falla con `cannot re-use a name that is still in use` y deja el clúster a medio instalar; después, `dcctl upgrade` y `bootstrap` se niegan hasta que la instalación termine. Ejecuta en su lugar `dcctl install <provider> --remove-legacy-ingress`. Deja tu controlador sin cambios. Se detiene sin cambiar nada mientras algún Ingress use la clase `nginx`, incluidos los Ingress de tus propias aplicaciones y una instancia que aún se sirva con objetos Ingress.
  3. En otro caso, desinstala tu controlador antes del paso de v1.18 para que `dcctl` instale y registre el suyo. Esto interrumpe todos los hosts que ese controlador atiende: planifica una ventana de mantenimiento.
- **Comprobaciones y ajustes de Gateway en v2.0.** El chart de v2.0 ya no genera objetos Ingress. Una actualización o sincronización que los elimine puede retirar rutas que aún reciben tráfico. La comprobación inicial de `dcctl install` se detiene antes de actualizar el operador, la CRD o el registro de instalación si hay Ingresses atribuibles a una instancia sin un Gateway activo. Un Gateway activo basta para superar esa comprobación inicial. Completa las comprobaciones de tráfico y la migración antes de actualizar. Para enumerar los Ingresses activos de la instancia, usa `kubectl -n dci-<instance> get ingress`.
  - El chart solo puede detectar los Ingresses antiguos si puede enumerarlos, si tienen las anotaciones del release o los nombres de v1.18, y si `ingress.removeLegacyRoutes` no está configurado o es falso. El renderizado sin conexión y las simulaciones desde el cliente omiten la comprobación en vivo. `dcctl` también revisa el manifiesto de Helm anterior y activa `ingress.removeLegacyRoutes` tras superar las comprobaciones de retirada.
  - `ingress.controller` solo acepta `gateway` y `dcctl` rechaza `--ingress-controller nginx`. El chart ya no acepta `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` ni `ingress.legacy`. En un archivo de valores de `dcctl`, la CLI avisa e ignora los tres primeros si ya estaban registrados, rechaza valores nuevos o modificados y rechaza cualquier valor de `ingress.legacy`. Los ajustes ya retirados que figuren en el release anterior se descartan.
  - Las opciones `--drop-legacy-ingress` y `--remove-legacy-ingress`, y `dcctl install --aws-nlb nginx` o `all` están obsoletas y siguen funcionando en v2.0.
- **Aplica la regla de ámbitos de OAuth en todas las instancias existentes mientras sigan en v1.18.**
  - Actualiza primero los clientes OAuth. Desde v1.2 está obsoleto indicar un `resource` con `scope` vacío o ausente en una solicitud `client_credentials`. En v2.0, `/oauth/token` la rechaza con `invalid_scope`. Envía un ámbito explícito, como `read-only`, u omite `resource` si el cliente necesita un token de escritura sin vincular.
  - Configura `functionalAreas.user-management.unscopedClientCredentials` como `enforce` en los valores que conservarás para la actualización.
  - Si la instancia se instaló con dcctl, aplica los valores con `dcctl upgrade` de v1.18. Espera a que todas las réplicas de user-management terminen el despliegue con la regla activa antes de ejecutar `dcctl install` de v2.0, que comprueba las cargas de v1.18 de cada instancia declarada.
  - En v2.0, `observe` emite un aviso al arrancar y se aplica la regla de ámbitos.
  - En las consultas de `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, usa `verdict="rejected"` en lugar de `verdict="would_reject"`.
- **Termina las sustituciones de hardware antes de actualizar.** Mientras sigas en v1.18, guarda las credenciales de la unidad nueva y confirma que puede conectarse. La actualización bloquea `replaceDevice`, y después la v2.0 rechaza las sustituciones hasta que el censo de escritores esté activado. **Si sustituías dispositivos en v1.18 y quieres seguir haciéndolo, activa el censo** como se describe más abajo, en «Prepara el censo de escritores». **Un dispositivo que se sustituyó en v1.18 no se puede sustituir de nuevo en v2.0**: registra su hardware nuevo como un dispositivo nuevo.
- **Termina o cancela los despliegues de firmware antes de actualizar.** v2.0 no actualiza los dispositivos a los que un despliegue de v1.18 aún no ha llegado, y ese despliegue sigue abierto. Cancélalo e inicia uno nuevo después de actualizar.
- **Deja que terminen los comandos de los dispositivos con HTTP pull antes de actualizar.** v2.0 no entrega un comando que v1.18 puso en cola para un dispositivo del canal HTTP pull, ni acepta la confirmación o la respuesta del dispositivo a ese comando. Deja que los dispositivos recojan y respondan antes sus comandos, o vuelve a enviar los pendientes después de actualizar. Los dispositivos MQTT no se ven afectados.
- **Deja que terminen los ciclos de las campañas antes de actualizar.** Una campaña planifica cada ciclo hasta 36 horas antes. En un ciclo que planificó v1.18, v2.0 omite cada dispositivo al que aún no se ha enviado el comando, con el motivo `DEVICE_REPLACED`. Si ese ciclo debe ejecutarse, elimina la campaña y vuelve a crearla después de actualizar.
- **Después de la actualización, un reintento llega a menos dispositivos.** Al reintentar un lote de comandos o un ciclo de campaña no se incluyen los dispositivos rechazados la primera vez, ni los de un lote o ciclo enviado antes de la actualización. Envía un comando nuevo a esos dispositivos.
- **Si la actualización se detiene en el bloqueo de sustitución,** corrige la causa y vuelve a ejecutar `dcctl upgrade`. El registro indica el paso que falló.
  - **Tiempo de espera agotado de un bloqueo o una conexión:** otra sesión mantiene un bloqueo que necesita la migración, o la base de datos no tiene conexiones libres. El error indica la tabla cuando la base de datos la informa. Finaliza la sesión que bloquea.
  - **El bloqueo no está activo:** falta, está desactivado o se modificó, por ejemplo tras un cambio manual o una restauración. Inicia sesión en la base de datos relacional con las credenciales del Secret `dci-<instance>-rdb-dm-serve`. Si solo se desactivó, ejecuta `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`. Si falta su disparador o su función, o se modificaron, ejecuta `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';` y comprueba que indica exactamente una fila eliminada. La siguiente ejecución de la actualización vuelve a instalar el bloqueo.
- **Usa `read committed` para escribir en PostgreSQL.** Las instalaciones de PostgreSQL con los valores predeterminados no requieren cambios. La base de datos rechaza los cambios en los atributos `SHARED` de un dispositivo, y los cambios de la partición o la fijación de un inquilino, con cualquier nivel de aislamiento más estricto.
  - Antes de actualizar, ejecuta `SHOW default_transaction_isolation;` en la base de datos de la instancia con el inicio de sesión de la instancia. Si responde otra cosa, restablece a `read committed` el ajuste del servidor, de la base de datos o de la cuenta, y reinicia cualquier gestor externo de conexiones, como PgBouncer, para que sus conexiones usen el nuevo valor. Mantén el ajuste después de actualizar.
  - `dcctl upgrade` comprueba, antes de detener los servicios, cada cuenta que escribe atributos de dispositivo. Si se niega a continuar, sigue las instrucciones que muestra y vuelve a ejecutarlo.
- **Eliminar un inquilino retira su token para siempre.** Deja de reutilizar los tokens de inquilinos eliminados y adapta los scripts de aprovisionamiento que lo hacen. Un token nuevo ya no puede coincidir con el de un inquilino eliminado o activo, y cambiar solo las mayúsculas no cuenta como diferencia. El nombre visible puede seguir siendo el mismo, y los inquilinos existentes no se ven afectados.
  - Antes de actualizar, compara tus inquilinos con el historial de eliminaciones. A un inquilino creado con un token reutilizado todavía puede llegarle una eliminación o un mensaje tardío del anterior. Busca también tokens activos que solo difieran en las mayúsculas.
  - Tras una restauración, concilia el historial de tokens antes de crear inquilinos.
- **device-management y command-delivery usan sus propios inicios de sesión en la base de datos.** Durante la pausa, `dcctl upgrade` pasa cada uno de los dos esquemas a un rol propio y da al servicio un inicio de sesión que actúa como ese rol: `<id>_dm-serve` y `<id>_cd-serve`. El inicio de sesión de la instancia, `<id>`, ya no puede leer ni escribir estos dos esquemas, así que cambia cualquier script o informe que los lea con él.
  - Los dos toman sus conexiones del límite que ya tenía la instancia.
  - Si restauras una copia de seguridad anterior a este cambio, `dcctl bootstrap` hace el traspaso antes de iniciar los servicios.
  - Para rotar una de estas contraseñas, elimina solo su Secret del espacio de nombres de la instancia y ejecuta `dcctl upgrade`. Los Secrets siguen el patrón `dci-<instance>-rdb-<area>-<purpose>`, con `dm` o `cd` y `serve`, `migrate` o `purge`. Rotar una contraseña `serve` reinicia los pods de ese servicio.
- **Solo los inicios de sesión de los propios servicios pueden escribir los atributos de dispositivo, los comandos y los registros de control relacionados.** PostgreSQL rechaza cualquier otro inicio de sesión, incluido un superusuario, con el error `writer below control protocol floor`. Si tienes un script que escribe en estas tablas, usa la API en su lugar.
- **Deja margen para algunas conexiones más.** La eliminación de inquilinos usa ahora su propio inicio de sesión en la base de datos, `<id>_tenant-purge`, que necesita 4 conexiones más en el almacén relacional por cada instancia. `dcctl upgrade` lo crea con su Secret `dci-<id>-rdb-tenant-purge` y se niega a continuar, antes de cambiar nada, si no hay espacio. User-management no arranca sin él: si se elimina el Secret, ejecuta `dcctl upgrade` para volver a crearlo. Si limitas las conexiones a NATS, permite una más por cada pod de `command-delivery`, `device-management` y `update-management`.
- **Con update-management instalado, device-management se reinicia una vez más al final de la actualización.** dcctl envía el release de Helm una segunda vez, lo que abre los despliegues de firmware. Hasta entonces no están disponibles. Si dcctl se interrumpe entre los dos pasos, el siguiente `dcctl upgrade` los abre. La actualización crea además un Secret más, la credencial con la que device-management accede a update-management.
- **Los dispositivos que consultan comandos por HTTP deben actuar solo después de que se acepte su acuse.** El dispositivo ya debía acusar recibo de un comando antes de actuar. Ahora también debe esperar la respuesta `204`. Si se agota el tiempo de espera, o ante un `429` o un `5xx`, debe volver a enviar el acuse. Ante un `401`, debe renovar antes la credencial. Ante un `403`, un `404` o un `409`, debe detenerse y descartar el comando. Revisa el firmware que actúa sin leer la respuesta. El SDK de C# ya lanza una excepción ante cualquier respuesta distinta de `204`. Consulta [Consulta de comandos por HTTP](../concepts/commands.md#http-command-pull).
- **Revisa los webhooks de enlace descendente LoRaWAN antes de actualizar.** Comprueba el borrador y la última versión publicada de cada conector. Quita de `headers` y `authHeader` los nombres que empiecen por `X-DC-` o sean `Proxy-Authorization`, sin distinguir mayúsculas de minúsculas. En `authHeader`, usa la cabecera predeterminada `Authorization` u otra que acepte tu servidor de red. Vuelve a introducir el token de la API, guarda y publica el conector. v2.0 marca los comandos afectados como `UNSENT` y registra el motivo en los mensajes fallidos. Para verlos, ejecuta `dcctl dead-letters list` con `--kind command --source outbound-connectors`.
- **Antes de cada actualización posterior, devuelve a `SHADOW` los inquilinos que aplican las retenciones de control.** Esto no afecta al paso desde v1.18, donde ningún inquilino puede aplicarlas. Se aplica cuando uses la [aplicación de retenciones](../guides/enforcing-control-holds.md#upgrade) en v2.0, incluidas las versiones candidatas: devuelve cada inquilino, espera a que el retorno esté en `COMPLETE`, actualiza, espera a que termine el despliegue y vuelve a solicitar la aplicación. Si un inquilino todavía aplica las retenciones cuando arrancan pods de otra versión, se detiene con `RECOVERY_REQUIRED` y no se aceptan ni se envían comandos para él hasta que lo devuelvas a `SHADOW`.
- **Elimina los miembros JSON duplicados del Secret de configuración de la instancia que administres.** Helm ahora los rechaza en el Secret y en su copia montada. Elimina los duplicados antes de actualizar sin cambiar la configuración efectiva. Con `instance.existingSecret`, establece `instance.existingSecretChecksum` con el hash SHA-256 del documento `instance-runtime` actualizado. Con `instance.configMountSecret`, crea una nueva copia versionada que contenga ambas entradas corregidas y apunta ese valor a ella. Conserva la clave raíz existente en el Secret dedicado y en la entrada `instance`, y omítela de `instance-runtime`.
- **Elimina las variables que ahora define el chart.** El chart define `DC_POD_NAME`, `DC_NODE_NAME` y `DC_COMMAND_RELEASE` para el servicio de entrega de comandos. Las entradas con esos nombres en `functionalAreas.command-delivery.extraEnv` se ignoran y se pueden eliminar.
- **Importaciones del SDK de widgets.** En v2.0, importa estos nombres desde `@devicechain/widget-sdk` en lugar de `@devicechain/widgets`: `pickSample`, `optBoolean`, `WidgetProps`, `WidgetComponent`, `WidgetFrame`, `WidgetSubjectProvider`, `WidgetSelectProvider`, `useWidgetSelect`, `WidgetTimeZoneProvider`, `useWidgetTimeZone`, `WidgetThemeRootProvider`, `useWidgetThemeRoot`, `WidgetCandidatesProvider`, `useWidgetCandidates`, `useFlashOnChange`, `flashTextStyle`, `flashBackgroundStyle`, `FlashValue`, `fitValueFont`, `useMeasurementStream`, `useAlarmStream`, `useCommandStream`, `useLocationStream`, `useDatasourceAvailability`, `useDashboardHub`, `useHubConnectionState`, `HubConnectionBadge`, `useResolvedBindings`, `useViewerBindings`, `useSlotCandidates`, `useCandidates`, `css`, `FlashDirection`, `WidgetFrameProps`, `WidgetSelect`, `WidgetCandidates`, `MeasurementStreamState`, `AlarmStreamState`, `CommandStreamState`, `LocationStreamState`, `CandidatesState`, `DatasourceAvailability`, `HubConnectionBadgeProps`, `ThemeVar`.
- **Importaciones de ECharts.** Importa estos nombres desde `@devicechain/widget-sdk/echarts` en lugar de `@devicechain/widgets`: `EChart`, `buildLineOption`, `buildGaugeOption`, `resolveChartTheme`, `useChartTheme`, `EChartOption`, `LineChartOptions`, `GaugeChartOptions`, `ChartTheme`.
- **Otras importaciones de widgets.** Usa `BuiltinOptionIssue` de `@devicechain/widgets` en lugar de `OptionIssue`. Sustituye `WIDGET_CHANNEL[id]` por `builtinWidgetDescriptors[id].channel` y `WIDGET_BINDS_DATASOURCE[id]` por `builtinWidgetDescriptors[id].datasource.mode !== 'none'`. Sustituye `isTerminalStatus` por `isTerminalCommandStatus` de `@devicechain/dashboards`.
- **Switches exhaustivos de TypeScript.** Si tu código usa un switch exhaustivo sobre `DatasourceSelector['kind']` o `DatasourceSelectorKind` de `@devicechain/dashboards`, añade `case 'fleet'`. Incluye también `fleet-total` en los switches exhaustivos sobre `WidgetType`.
- **Prepara el censo de escritores si sustituyes dispositivos o piensas aplicar las retenciones de control.** Ambas cosas lo necesitan, y está desactivado por defecto. Actívalo con `claimReadinessCensus.enabled: true` en un archivo de `--values` para `dcctl upgrade`. El archivo reemplaza los valores registrados para la instancia, así que conserva en él tus demás ajustes. Para sustituir dispositivos puedes activarlo en cualquier momento, también para inquilinos que ya existen. Para aplicar las retenciones de control, actívalo antes de crear los inquilinos que deban aplicarlas más adelante.
  - Requiere Kubernetes 1.30 o posterior y las imágenes de la versión que instala `dcctl`. La cuenta que ejecuta `dcctl` debe poder gestionar un Role y un RoleBinding en `kube-node-lease`, leer el Secret `dc-<instance.id>-owner-tls` en el espacio de nombres de la instancia y crear un ClusterRole y un ClusterRoleBinding para TokenReview.
  - Omite `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` y `DC_OWNER_POD_NAME` de `extraEnv`. Si el chart crea la cuenta de servicio compartida, elige un `serviceAccount.name` distinto del de las cuentas dedicadas. El chart rechaza esos conflictos.
  - Cuando vuelvas a desactivar el censo, ejecuta la actualización sin `--skip-infrastructure` para retirar los permisos adicionales.
- **Si habilitaste el proveedor de flota opcional en v1.18.** Lo instalaste con Helm, así que actualízalo con [`helm upgrade` y tu archivo de valores del proveedor](https://docs.devicechain.io/es/deployment/fleet-manager#rerun). `dcctl fleet-manager install` rechaza un release con `provider.enabled`, y `dcctl fleet-manager provider upgrade` solo sirve para un proveedor instalado con dcctl. Antes, haz lo siguiente:
  - Crea un Secret de base de datos nuevo con `ca.crt` y un `dsn` que use `sslmode=verify-full` y un nombre de host que coincida con el certificado del servidor. Indícalo en `provider.databaseSecretName` y conserva el Secret anterior hasta que termine el despliegue.
  - Si tus valores incluyen `provider.console`, da a cada uno de sus Secrets un nombre que no use ningún otro Secret del proveedor ni de extracción de imágenes (de forma predeterminada, `fleet-standing`, `fleet-console-trust` y `fleet-browser`). De lo contrario, la actualización falla con `providerIdentity requires dedicated Secret names`.
  - Evita que las claves de adopción lleguen a los registros de PostgreSQL. Para el usuario de ejecución de la flota, configura `log_parameter_max_length` y `log_parameter_max_length_on_error` en `0`, y `debug_print_parse`, `debug_print_rewritten` y `debug_print_plan` en `off`. Si `auto_explain` está cargado, configura `auto_explain.log_min_duration` en `-1`. Desactiva la auditoría de parámetros y evita que el proveedor y dcctl pasen por proxies que registren SQL. Estos ajustes se aplican en el siguiente inicio de sesión, así que reconecta los grupos de conexiones de v1.18 y compruébalos con `SHOW` antes de actualizar. Si no puedes comprobarlos, pausa la adopción. Conserva los ajustes después.
- **Scripts que ejecutan `dcctl install`.** Pasa `--ui=plain` para conservar la salida y las preguntas en texto, incluso en un terminal interactivo. Con el ajuste predeterminado de v2.0, el comando sigue usando texto si se ejecuta sin terminal o con algún flujo redirigido.
- **SDK de .NET y Unity: lecturas de hace más de un año, aproximadamente.** `EmitMeasurementsAsync` y `EmitLocationAsync` lanzan ahora `ArgumentOutOfRangeException` cuando `occurredTime` tiene más de 365 días y 23 horas de antigüedad, antes de enviar nada. La plataforma rechaza las lecturas de más de 366 días. Antes, MQTT podía confirmar una lectura así que la plataforma descartaba después. Si tu aplicación sube lecturas antiguas, controla la excepción antes de actualizar el SDK.
- **Prepárate para el inventario de eSIM si tus dispositivos lo informan.** DeviceChain ya puede registrar la eSIM de un dispositivo: su EID y sus perfiles. Los informes solo registran inventario y nunca cambian de perfil.
  1. Si PostgreSQL registra o muestrea sentencias, establece `log_parameter_max_length = 0` para el inicio de sesión de base de datos de device-management. De lo contrario, se pueden rechazar las búsquedas por identificador exacto y las escrituras de inventario.
  2. Después de actualizar, concede `device:esim:identifiers:read` a los roles que necesiten ver EID e ICCID completos o filtrar por identificador exacto. Los demás ven los últimos cuatro dígitos.
  3. Permite que los dispositivos publiquen `esim.inventory` por MQTT. Los informes anteriores a la actualización deben enviarse de nuevo. Un operador con `device:write` y `device:esim:identifiers:read` para todo el inquilino puede introducir el inventario de un dispositivo con `seedDeviceEsim`, que devuelve `false` si el dispositivo ya envió un informe.
- **Informes de eSIM de equipos sustituidos antes de actualizar.** Después de actualizar, vuelve a conectar la unidad nueva y reenvía su inventario de eSIM. Si guardaste el último `replacement.id`, añade `~{replacementId}` al tema de informes y la unidad se identifica de inmediato. En el tema habitual, publica con QoS 0 o 1 cuando hayan pasado más de 13 horas desde la sustitución o desde que se deshabilitó, eliminó o trasladó la última credencial del equipo anterior, lo que ocurra más tarde. Los informes rechazados por este motivo se cuentan como `replaced_unit` y se envían al flujo de mensajes fallidos del dispositivo.
- **Vuelve a publicar los borradores de intenciones pendientes después de actualizar.** Solo importa si piensas usar la revisión de promoción de intenciones (versión preliminar). Una versión publicada en v1.18 no tiene autores registrados, así que haz un cambio nuevo y publícala antes de solicitar una revisión. Concede `intent:actuation-policy` a los roles personalizados que deciden si un inquilino usa las revisiones.
- **Se rechazan los enlaces públicos nuevos con ajustes de gráficos que no pueden mostrar.** v1.18 aceptaba esos gráficos, pero la vista pública ignoraba los ajustes y dibujaba promedios por intervalo. v2.0 indica el gráfico y rechaza el enlace. Para compartir un gráfico, usa Línea, desactiva la comparación de períodos, agrupa por medición, elige Promedio y deja el ancho de intervalo en Automático. Publica el panel y luego crea el enlace. Los paneles con totales de flota no se pueden compartir.
- **Después de actualizar, recarga todos los editores de paneles abiertos.** Un editor de v1.18 que siga abierto en el navegador elimina los nuevos ajustes **Pase de escenas** y **Profundidad** al guardar. Se niega a abrir un panel que use estados de detalle, el inventario de la flota o el contexto de la vista en las descargas.

#### Novedades de v2.0.0 {#v200-whats-new}

- **Estas interfaces salen de la vista previa en v2.0.** La [política de versiones](./versioning-policy.md) las cubre ahora:
  - **Comandos y aprobaciones:** la verificación `stepUp` dentro de la sesión y la evidencia `originClass` de comandos y lotes.
  - **Copias de seguridad:** las copias de streams y objetos, con verificación y planificación de la restauración.
  - **Dispositivos:** la renovación X.509 en el mismo dispositivo, y el descubrimiento y la edición de capacidades de perfil con el vocabulario de iluminación.
  - **Agentes de IA:** los nombres de skills de MCP, las URI de recursos y los nombres de prompts, y las herramientas MCP que leen planes de intención, detalles, historial de versiones, informes en modo sombra, recuentos de configuración y eventos.
  - **Intenciones, retenciones y uso:** la habilitación opcional del área de automatización y `automationInfo`, las operaciones GraphQL que observan, previsualizan, redactan y publican intenciones y leen los resultados en modo sombra, las que registran retenciones de control y consultan qué rechazarían, y las dos consultas administrativas de uso. Estas informan de límites inferiores diarios en números enteros.
  - **Comandos de `dcctl`:** `setup` y `doctor` con sus códigos de salida, `rollout-fence status`, los comandos de consulta y ciclo de vida de `intent`, incluido `preview`, `usage export` para el uso diario de eventos, y `fleet-manager install` y `uninstall` para el observador, con el recurso `FleetManager` y los valores del chart del observador.
  - **Consola:** el idioma alemán.
- **Siguen en vista previa:** la aplicación de las retenciones de control, las retenciones pendientes, la revisión para la promoción de intenciones, la activación de intenciones, las escrituras de `rollout-fence`, el proveedor de flota opcional y `dcctl usage export --include-admissions`.
- **Instala DeviceChain con `dcctl`.** Sigue la [guía de instalación](./bootstrap.md) para preparar el clúster con `dcctl install` y crear una instancia con `dcctl bootstrap`. Ambos comandos ofrecen un [instalador de terminal](./install-terminal-ui.md). En v2.0, `dcctl install` lo abre de forma predeterminada en un terminal interactivo. Usa salida de texto sin formato en CI, si se redirige un flujo o si se usa `--yes`, `--dev` o `--dry-run`. Usa `dcctl upgrade` para actualizar la instancia. Si ya instalaste una instancia con Helm, consulta [la actualización de una instalación existente de Helm](#chart-only-upgrade).
- **Las retenciones de control pueden rechazar (vista previa).** Un operador de la plataforma puede cambiar los inquilinos de `SHADOW` a `ENFORCE`, uno por uno. En ese modo, una retención activa rechaza con `CONTROL_HOLD` las escrituras de configuración compartida y los comandos que cubre, salvo la acción directa de una persona. La actualización no cambia ningún inquilino: en `SHADOW`, una retención se registra de inmediato y no bloquea nada. Consulta [Aplicar las retenciones de control](../guides/enforcing-control-holds.md).
  - Solo se pueden cambiar los inquilinos creados en la v2.0 con el censo de escritores activado. Los que actualizas desde v1.18 permanecen en `SHADOW`.
  - Solo se cubren los comandos por MQTT 3.1.1, por lo que la recogida de comandos por HTTP, la configuración deseada, las conexiones MQTT 5 y las actualizaciones de firmware quedan cerradas para un inquilino mientras aplica las retenciones.
  - La API de administración solicita la aplicación, cancela una solicitud y devuelve un inquilino a `SHADOW` después de que un operador confirme las retenciones que dejan de tener efecto. `tenantControlAdmissionReadiness` indica qué impide el cambio de un inquilino.
  - Si un proceso de entrega de comandos se detuvo mientras enviaba, la aplicación queda bloqueada para todos los inquilinos. `blockedCommandPublishers` muestra esos procesos. Cuando te hayas asegurado de que ese proceso está detenido definitivamente, `assumeCommandPublisherSends` registra que sus comandos pueden haberse entregado. No se vuelven a enviar nunca y terminan con un resultado desconocido.
- **Al sustituir el hardware de un dispositivo se cierra antes el trabajo de la unidad anterior.** Antes de que la unidad nueva tome el relevo, la plataforma cierra los comandos y las actualizaciones de firmware destinados a la anterior y termina su conexión. Si una sustitución se detiene a medias, puede continuarla cualquiera que pueda modificar dispositivos.
  - El historial indica si se cerró todo o si un operador confirmó lo que no se podía descartar. Un inquilino que no aplica las retenciones de control siempre necesita esa confirmación.
  - Las reglas todavía pueden combinar lecturas de ambas unidades.
  - La sustitución necesita update-management y el censo de escritores. La instalación predeterminada incluye update-management, pero el censo está desactivado por defecto. Si falta cualquiera de los dos, `replaceDevice` se rechaza. Consulta [cómo activar el censo](../guides/enforcing-control-holds.md#census), que requiere Kubernetes 1.30 o posterior.
  - `DeviceReplaceResult.sessionsEnded` es nuevo en el esquema de GraphQL. `false` indica que la plataforma no pudo confirmar que las sesiones de la unidad anterior terminaron. El resultado incluye igualmente la credencial de un solo uso de la unidad nueva.
- **Vuelve a enviar comandos tras sustituir una unidad física.** Desde el historial de comandos de la consola o la API de entrega de comandos, puedes reenviar un comando finalizado a la unidad que está en servicio. El comando nuevo queda vinculado al original. Si se desconoce el resultado, debes confirmar que el original pudo haberse ejecutado ya.
- **Los comandos de las reglas siguen funcionando cuando una lectura no identifica ninguna unidad física.** Una regla que se activa con lecturas MQTT ordinarias, con un grupo de dispositivos o con un silencio que ninguna lectura inició sigue enviando su comando: al dispositivo original, y a un reemplazo solo cuando la regla se activó al menos un minuto después de que el reemplazo asumiera la entrega de comandos. Para un silencio, el momento que cuenta es cuando se recibió la lectura que lo inició, no cuando se activó la regla. Tras una sustitución, una lectura que la unidad anterior envió con QoS 2, o que tu propio broker retuvo, todavía puede activar una regla para la unidad nueva.
- **Configura la renovación de certificados en el perfil de aprovisionamiento.** En la consola, los miembros con el permiso `device:write` pueden habilitar la renovación en el dispositivo, establecer un periodo de gracia (en horas o días) para renovar tras la caducidad y retirar el certificado anterior cuando el de reemplazo se conecte correctamente por primera vez.
- **Firmware en Cambios masivos.** Despliega un artefacto en una lista ordenada de dispositivos con límites de tasa y concurrencia y una prueba opcional en el primer dispositivo. Revisa la huella sellada del artefacto y el firmante registrado antes de iniciar, y consulta las reservas y los resultados en la página del cambio.
- **SDK de Python para dispositivos (versión preliminar).** Instala el [SDK de Python](../reference/python-sdk.md) desde `sdks/python` para enviar eventos y responder a comandos por MQTT con TLS. Requiere Python 3.10 o posterior. Los dispositivos pueden usar un token de acceso o un certificado X.509. El SDK está en versión preliminar y falta una comprobación de interoperabilidad con un broker real.
- **Enlaces públicos a paneles.** Cuando un operador de la instancia los activa para un inquilino, los miembros autorizados pueden crear, copiar y revocar enlaces a paneles publicados desde Compartir en la consola. Cualquiera que tenga un enlace válido puede ver esa versión publicada y las lecturas disponibles de sus dispositivos sin iniciar sesión. La vista es de solo lectura, y un enlace sigue mostrando su versión guardada aunque se publique otra más reciente. La función sigue desactivada por defecto y se conservan las listas de inquilinos autorizados.
- **Vistas de detalle y paneles a página completa.** Abre desde un panel vistas de detalle de un dispositivo y vuelve mediante la ruta de navegación. Se crean y previsualizan en la consola. Los enlaces públicos pueden mostrar vistas de detalle dentro de su alcance de dispositivos y medidas, hasta 12 niveles. La página completa ocupa toda el área visible y conserva la apariencia del panel.
- **Profundidad para los paneles.** En el editor, elige **Profundidad** en **Aspecto del tablero** para añadir sombras en capas o un acabado de vidrio. Un panel solo se eleva si muestra una alarma o una lectura que alcanza un umbral de nivel `major` o `critical`. Crea un enlace público nuevo para mostrar este aspecto en un panel que ya habías compartido.
- **Quitar la profundidad o un pase de escenas mediante la API.** `canvas.depth` y `broadcast` se conservan al reemplazar un borrador. Para eliminar uno, envía `clearSettings` con `CANVAS_DEPTH`, `BROADCAST` o ambos, junto con el `expectedUpdatedAt` actual del borrador. De lo contrario, el servidor responde `DASHBOARD_SETTING_CLEAR_REQUIRED`.
- **Pases de escenas en paneles.** Crea un pase programado con un panel y sus widgets desde **Pase de escenas** en el editor y abre el panel publicado en modo quiosco. El pase puede mostrar las alarmas nuevas de los dispositivos que usa el pase y retomar la escena. Muestra los problemas de conexión o de datos en pantalla y respeta la preferencia de movimiento reducido. Los botones de anterior, pausa y siguiente se atenúan tras unos segundos sin actividad y reaparecen al usar el puntero, la pantalla táctil o el teclado, o al enfocar uno de ellos.
- **Galería de plantillas de paneles.** Abre **Paneles → Nuevo panel** para explorar ocho diseños con vista previa, incluidos edificio inteligente, energía, cadena de frío, calidad del aire interior y un panel de operaciones. Consulta qué dispositivos usa cada diseño y elige una plantilla para crear un borrador.
- **Widget de totales de flota y API de últimas lecturas.** Resume las últimas lecturas de una medición por grupo de dispositivos, tipo de dispositivo o cliente: suma, promedio, mínimo, máximo o número de dispositivos que informan. La tarjeta abarca los dispositivos a los que puede acceder el usuario, muestra cuándo se calculó e indica cuántos dispositivos contribuyeron, por ejemplo 48 de 50 con dos lecturas antiguas. Los enlaces públicos no admiten totales de flota.
  - `fleetLatestMeasurement`, en la API de estado de dispositivos, devuelve las mismas estadísticas y requiere `state:read` y `device:read`. Rechaza objetivos con más de 20.000 dispositivos visibles y resultados con unidades desconocidas o distintas entre sí, y devuelve un código de error en vez de un resultado parcial.
  - `fleetMeasurementMembers`, en la API de gestión de dispositivos, enumera los miembros visibles y requiere `device:read`. Indica un valor de 1 a 20.000 en `cap`. Si tu acceso está limitado a un ámbito, consulta un grupo o cliente de ese ámbito.
- **Inventario de flota en los paneles.** Activa el inventario en una ranura de dispositivo para recorrer la lista por páginas, explorar la jerarquía de activos o elegir un grupo de dispositivos estático o dinámico publicado. Al elegir un dispositivo, se actualizan los widgets vinculados a la ranura.
- **Mapas de flotas en los paneles.** Active la agrupación de posiciones cercanas para explorar los dispositivos de un grupo con el teclado e identificar posiciones desactualizadas. Añada al mapa los límites de las geocercas seleccionadas para los usuarios con acceso.
- **Planos interactivos.** En un panel en directo, selecciona un marcador de imagen para elegir un dispositivo o sala para los widgets vinculados, o para abrir un panel publicado. Los marcadores pueden mostrar nombres y lecturas en directo con unidades. Tienen colores de umbral y nombres de banda accesibles.
- **Barras, áreas y comparación de períodos en series temporales.** Representa las estadísticas por intervalo con barras o áreas y compara la misma estadística con una ventana anterior. Los datos anteriores mantienen sus fechas originales en el gráfico y en el CSV. Se identifican los intervalos sin datos y se marcan como parciales los que quedan cortados por la ventana. La comparación se omite si las ventanas se solapan o si el desplazamiento no es un número entero de intervalos. Las ventanas agrupadas por intervalo y las exportaciones CSV empiezan y terminan ahora en minutos enteros. Los gráficos existentes conservan sus ajustes. Los enlaces públicos solo muestran gráficos de líneas.
- **El mapa mundial integrado sigue tu tema.** Los widgets de mapa y el editor de geocercas cambian entre claro y oscuro sin restablecer la vista, los marcadores ni la geocerca que estás dibujando. Los mapas con proveedor de teselas siguen mostrando las teselas de ese proveedor.
- **Evidencias del tablero de operaciones.** Activa la opción para incluir la selección, el intervalo y el estado de actualización en las descargas ZIP. Los controles del quiosco se ajustan en filas sobre el tablero y la lista de reproducción reintenta una precarga fallida tras una pérdida de conexión.
- **Widgets de panel más fáciles de leer y usar.**
  - Las tablas de alarmas, las cronologías y las leyendas de los gráficos usan los nombres visibles cuando están disponibles, o la clave de la alarma si falta el nombre. Los usuarios pueden filtrar por gravedad o estado las filas ya cargadas de una tabla de alarmas.
  - Las tarjetas de última lectura, los indicadores y las tarjetas de estadísticas pueden mostrar la etiqueta del umbral activo. Las tarjetas de estadísticas pueden señalar una disminución como mejora, por ejemplo cuando baja el consumo.
  - Los símbolos, tarjetas y contadores que muestran un dispositivo pueden seleccionarlo para otros widgets del panel. El widget SCADA añade nueve símbolos de energía.
  - Los intervalos de tiempo, las selecciones y la información emergente son ahora controles propios de DeviceChain y se manejan con el teclado. Las etiquetas largas se ajustan, se desplazan o se abrevian en lugar de cortarse. Los paneles existentes no requieren cambios.
- **Los comandos de los paneles no se envían dos veces.** El botón Enviar permanece deshabilitado mientras el widget espera la respuesta, y se ignora el segundo clic de un doble clic. Si se pierde la respuesta, un reintento con el mismo dispositivo, comando y contenido reutiliza el token de envío para que el servidor lo reconozca. Una aplicación personalizada debe transmitir el `{ token }` que recibe en el cuarto argumento opcional de `WidgetActions.sendCommand`, en `@devicechain/dashboards`.
- **Los widgets de comando conservan el estado real más reciente.** Una lectura observada antes pero entregada tarde ya no sustituye a una más reciente.
- **Cronología de alarmas y transiciones de presencia.** Ambos widgets leen ahora hasta 1.000 entradas de un intervalo en lugar de 100, continúan desde la última aunque lleguen entradas nuevas y se vuelven a cargar con el botón Actualizar del panel tras una lectura fallida. La cronología indica que solo muestra el último ciclo de cada alarma.
- **Al guardar un panel se conservan los campos desconocidos.** Cuando la consola puede abrir un panel, al guardarlo o exportar su JSON conserva los campos y widgets que esta versión del editor no reconoce. Al exportar como plantilla se omiten los campos, las opciones de widgets y los widgets desconocidos.
- **Inventario de eSIM.** La pestaña eSIM del dispositivo muestra el inventario y su origen, y los operadores autorizados pueden registrarlo allí. La lista de dispositivos, su exportación CSV y GraphQL filtran los dispositivos por inventario o proveedor de conectividad. Un EID o ICCID pertenece a un solo dispositivo del inquilino a la vez. Las búsquedas por identificador exacto se mantienen fuera de la URL, y las herramientas de MCP respetan el permiso del usuario sobre los identificadores.
- **Inicio de la consola.** Consulta en una sola página las alarmas activas, las desconexiones recientes, los cambios masivos, los despliegues y los elementos pendientes de tu aprobación. Los paneles que aparecen dependen de tus permisos. Si el registro de dispositivos está vacío, verás cómo conectar el primero y comprobar que llegan sus datos.
- **Demostración en vivo en el inicio de la consola.** En un inquilino sin dispositivos, inicia una demostración con 12 sensores de cámaras frigoríficas y consulta temperaturas, lecturas de puertas y una alarma en un panel publicado. La demostración se ejecuta en la pestaña del navegador. Puedes reanudarla tras recargar la página o eliminar sus recursos desde el inicio.
- **Resumen del dispositivo.** En **Dispositivos**, selecciona un dispositivo y abre **Resumen** para ver su estado de conexión, últimas lecturas, alarmas activas, ubicación, tareas pendientes y actividad reciente. Puedes reconocer alarmas desde el resumen si tienes permiso.
- **Busca desde la cabecera de la consola.** Abre Buscar o pulsa Ctrl+K (⌘K en Mac) para ir a una página, buscar dispositivos, paneles y otros recursos por nombre o token, abrir el formulario de un dispositivo o panel nuevo, o cambiar entre el tema claro y el oscuro.
- **Filtra la lista de dispositivos por estado.** El nuevo filtro de estado muestra solo los dispositivos en línea, fuera de línea o desconectados, con páginas y totales correctos en toda la flota. Los totales En línea y Fuera de línea del inicio abren la lista ya filtrada. El estado reemplaza a los demás filtros de la lista y no se combina con ellos. En una búsqueda `deviceStates`, indica `ASSERTED` o `INFERRED` en el campo opcional `presenceSource` para distinguir una desconexión notificada del silencio.
- **Inicia cambios masivos en la consola.** Abre **Cambios masivos → Iniciar un cambio** para revisar un cambio de ajuste compartido en una lista de dispositivos antes de iniciarlo. Puedes seguir el progreso y los resultados individuales, pausar el cambio, previsualizar la reanudación, abortar o crear una reversión para aprobarla por separado. La consola muestra el último error que admite reintento, cuántos dispositivos esperan un reintento y por qué espera el envío. GraphQL añade `BulkChange.lastErrorAt`, `BulkChangeLine.lastErrorAt` y `BulkChangeProgress.retrying`. El filtro de tipos de cambio señala los que siguen en versión preliminar.
- **Una consola más accesible.** Puedes abrir con el teclado cualquier fila de una lista, conectar las reglas del lienzo sin ratón y pasar por alto la navegación con **Saltar al contenido**. Los diálogos devuelven el foco al control que los abrió. Los botones, menús y mensajes tienen nombres accesibles, y los textos de bajo contraste se oscurecieron en ambos temas.
- **La consola funciona en teléfonos y pantallas estrechas.** Las páginas ya no se desplazan lateralmente, los títulos y las acciones pasan a la línea siguiente, las tablas anchas se desplazan con el dedo o el teclado y las áreas táctiles son mayores. Los filtros de las listas y las acciones de los paneles se abren desde un solo botón cada uno. Los campos de fecha y hora siguen el tema y el idioma de la consola.
- **Campos numéricos de la consola.** Conservan los dígitos que escribes y no cambian al desplazar la página. Un formulario que antes habría guardado sin aviso el último número válido mantiene ahora desactivado el botón de guardar, e indica el motivo, mientras un campo contiene texto que no es un número.
- **Una página que no carga se puede reintentar.** Tras una actualización que reemplaza los archivos de la consola bajo una pestaña abierta, o si se corta la conexión, una página o panel que no cargaba mostraba un error cuyo botón **Reintentar** no hacía nada. Ahora vuelve a pedir la página, y junto a él se ofrece **Recargar**.
- **Los inquilinos se muestran por su nombre.** El selector de inicio de sesión, el menú para cambiar de inquilino, la consola de administración, el visor de paneles y la página de consentimiento de OAuth muestran el nombre del inquilino junto con su ID, para que puedas distinguir los que tienen el mismo nombre. Un inquilino sin nombre aparece por su ID. Los clientes pueden solicitar `tenantName` en la lista de membresías y seguir seleccionando el inquilino por su ID.
- **`dcctl` acepta el nombre de un inquilino donde admite `--tenant`.** Un ID exacto tiene prioridad. Si dos inquilinos comparten el nombre, dcctl muestra sus ID. Un comando que cambia algo sin terminal necesita el ID.
- **Los inquilinos nuevos reciben un ID generado.** La consola genera un UUID y lo muestra con un botón para copiarlo, y `createTenant` genera uno si omites el token. Si se pierde una respuesta, reintentar con el mismo ID confirma el inquilino en lugar de crear otro, así que un cliente de la API que pueda reintentar debe guardar y enviar su propio UUID. `dcctl tenant create` hace lo mismo, y `--resume` reenvía una solicitud guardada. Todavía puedes elegir un ID mediante la API, y los inquilinos existentes conservan el suyo.
- **`dcctl` reintenta las descargas de charts tras fallos de red.** Al instalar, actualizar o recuperar, solo reintenta si todos los errores notificados se deben a fallos de red al descargar el chart.
  - Se hacen hasta tres intentos, con esperas de 5 y 15 segundos. Solo se programa un reintento si la espera cabe en los diez minutos desde el inicio del primer intento. Antes de volver a aplicar los cambios, `dcctl` verifica que la identidad del clúster siga siendo la misma y que aún conserve el bloqueo del clúster. Si se agotan los reintentos, el error indica el servidor y el número de intentos. Vuelve a ejecutar el mismo comando `dcctl install` para reanudar una instalación interrumpida.
- **`dcctl upgrade` comprueba el bloqueo del clúster antes de registrar la configuración de la actualización.** Si otro proceso asume el bloqueo mientras el comando lee la declaración de la instancia, la ejecución original se detiene antes de registrar la versión de destino y su configuración.
- **Eliminación de instancias más segura.** `dcctl destroy` se detiene si Helm devuelve un error de desinstalación distinto de una ausencia confirmada del release o si su registro todavía existe. La infraestructura y la base de datos se eliminan una vez confirmada la ausencia del release.
- **Verificación del esquema de la base de datos al arrancar.** Si una consulta agota el tiempo de espera, el registro del pod identifica la consulta y Kubernetes reinicia el pod para volver a intentarlo. La causa probable es un bloqueo o una base de datos ocupada. Durante un reintento, localiza la sesión en espera en `pg_stat_activity` de PostgreSQL y usa `pg_blocking_pids(pid)` para identificar las sesiones que la bloquean.
- **Historial de alarmas.** Device Management registra ahora cada ciclo de una alarma. De las alarmas anteriores a la actualización solo puede recuperar el último ciclo almacenado, y omite las resueltas cuyas horas de inicio y resolución coinciden. Los ciclos se eliminan 30 días después de resolverse. Puedes cambiarlo con `functionalAreas.device-management.config.alarmCycleRetentionDays`. Los ciclos abiertos y la propia alarma se conservan.
- **Las alarmas se nombran igual en todas partes.** La página de alarmas, la pestaña de alarmas de un dispositivo, los paneles y el inicio muestran el nombre definido de la alarma y el nombre del dispositivo. La clave de la alarma y el token del dispositivo solo aparecen cuando no hay nombre. Los clientes de GraphQL pueden solicitar el nombre de la alarma, la métrica y la unidad de la última lectura y el nombre del dispositivo. Para ello se requiere `device:read` para todo el inquilino, además de acceso a la alarma. Las alarmas anteriores a la actualización pueden carecer de estos detalles hasta que se vuelvan a activar.
- **Las notificaciones de alarmas se recuperan mejor.** Cada destino recibe su turno antes de reintentar los que fallaron, y se omiten los que ya aceptaron el aviso. Otro planificador puede asumir un nivel de escalado interrumpido, incluido el último. Los destinos que quedan sin entregar se indican en un mensaje fallido. Una caída todavía puede repetir un aviso.
- **Cambios en los canales de notificación.** La dirección y la credencial de un canal se guardan ahora juntas. Cada entrega lee ambos valores justo antes del envío y los conserva para todos los reintentos de ese envío. Si en v1.18 falló el guardado de un canal, comprueba su dirección y vuelve a introducir la credencial después de actualizar.
- **Un comando se comprueba de nuevo en el momento de enviarlo.** Ya no se envía un comando que caducó, o cuyo dispositivo se deshabilitó, mientras la plataforma esperaba un bloqueo de la base de datos. La comprobación que un transporte hace justo antes de actuar ahora incluye también la caducidad y el dispositivo deshabilitado. El comando de un dispositivo deshabilitado queda en `HELD` hasta que se habilite el dispositivo. Un comando rechazado porque caducó suele terminar como `EXPIRED`, pero todavía puede terminar como `TIMEOUT` si el barrido de caducidad llega a él antes de que se registre el rechazo.
- **Respuestas de comandos perdidas.** Antes de marcar un comando como fallido, el servicio de entrega de comandos comprueba ahora que la respuesta corresponda al mismo dispositivo y al mismo envío. Una respuesta sin esa prueba queda visible en los mensajes fallidos y no modifica el comando.
- **Recuperación de comandos.** Un comando pendiente se reintenta cuando el dispositivo se activa por LwM2M solo si tanto la ruta registrada como la presencia actual indican LwM2M. Los intentos sin ruta registrada permanecen en `SENT` hasta que se resuelven o se agota el tiempo de espera. El registro indica qué ruta eligió DeviceChain, no qué recibió el dispositivo.
- **Los reintentos de campaña conservan su estado.** Si un reintento se interrumpió en v1.18 y dejó dispositivos marcados como rechazados, ejecútalo de nuevo. Corrige el resumen del ciclo sin volver a enviar sus comandos.
- **Actualizaciones de dispositivos.** Un dispositivo recibe en su siguiente sincronización una oferta de actualización que se perdió, y las actualizaciones terminadas ya no ocultan las activas de otros componentes. Una descarga se rechaza antes de enviar datos si su autorización caduca o su asignación se cancela mientras se abre el archivo. Dos cargas de artefactos que empiezan en el mismo instante ya no se pueden confundir.
- **Revisión de promoción de intenciones (versión preliminar).** Los inquilinos pueden habilitar la revisión de una intención publicada concreta tras observar durante al menos 24 horas lo que haría su plan. La aprobación dura siete días. Solicita la renovación a partir del último día. Requiere nuevos votos independientes sobre el mismo plan vigente y no puede prolongar la aprobación más allá de 90 días desde la solicitud original. Mientras la renovación esté pendiente, la aprobación anterior sigue visible hasta que caduque. La activación de intenciones no está disponible en esta versión preliminar.
- **Consola del proveedor de flota (vista previa).** El proveedor de flota opcional tiene ahora una consola web con su propio inicio de sesión. Los usuarios con permiso sobre un proyecto pueden consultar el inventario y aceptar planes de observación. Aceptar un plan registra una revisión y no cambia nada en la instancia. El inicio de sesión usa cuentas de DeviceChain y, si quieres, un emisor externo de OpenID Connect.
  - Para instalarla, [prepara las dos bases de datos del proveedor](https://docs.devicechain.io/es/deployment/fleet-provider-databases) y usa los comandos `dcctl fleet-manager provider`: `bootstrap`, `install`, `enroll`, `finalize` y otra vez `install` para publicarla. `--dry-run` previsualiza una instalación. La consola permanece privada hasta que dcctl ha comprobado todos los puntos de conexión por HTTPS. Consulta [Publicar la consola del proveedor](https://docs.devicechain.io/es/deployment/fleet-manager#provider-console).
  - `provider rotate` sustituye una contraseña de base de datos, la clave de adopción, la clave de firma o la confianza del emisor, y `--abort` deshace una rotación que todavía no ha cambiado nada. Prevé una interrupción del inicio de sesión. Consulta [Rotar una credencial](https://docs.devicechain.io/es/deployment/fleet-provider-databases#rotate).
  - `provider uninstall` conserva el observador y las bases de datos, así que puedes volver a instalar la consola. `provider restore` recupera una pareja de copias de seguridad de las bases de datos. Algunas secuencias todavía no se admiten: después de restaurar o reinstalar no puedes actualizar ni rotar, y después de rotar no puedes desinstalar.
  - `provider upgrade` solo puede reparar una consola que ya ejecuta la misma versión v2 que dcctl. v2.0.0 no tiene ninguna ruta aprobada hacia una versión posterior.
  - La identidad que ejecuta dcctl necesita `get` sobre `nodes` en todo el clúster. No uses dcctl v1.18 con una consola instalada por la v2.0: su desinstalación deja rutas, bases de datos, claves y Secrets.
- **El proveedor de flota puede adoptar instancias v1.18.0 (vista previa).** El proveedor v2.0 crea planes de adopción para instancias que ejecutan v1.18.0 y sigue aceptando los planes vigentes que emitió el proveedor v1.18.0.
- **Los cambios del observador de flota usan el bloqueo de clúster de dcctl.** La instalación, la actualización y la desinstalación indican quién tiene el bloqueo activo. La actualización y la desinstalación se detienen si el release de Helm cambió después de la comprobación. En un clúster de gestión nuevo, dcctl crea el espacio de nombres del operador para guardar el bloqueo. Una cuenta que no puede crear el espacio de nombres del operador recibe una advertencia y continúa sin el bloqueo.
- **Cambios de sesión y cancelación de solicitudes en el SDK de cliente.** `@devicechain/client` acepta un `AbortSignal` en `RequestOptions.signal`. Configurar una función distinta para obtener el token de acceso limpia la caché del esquema. Si tu aplicación conserva la misma función al iniciar o cerrar sesión o cambiar de inquilino, llama a `invalidateAuthSession()`. Usa `getAuthSessionGeneration()` para leer la generación de sesión actual y `subscribeAuthSession()` para recibir avisos de cambios. Cuando se habilita la negociación de esquemas, la detección autenticada del esquema tiene un plazo de 15 segundos.
- **Una demostración de gestión energética en un campus.** Ejecuta `dcctl sim create campus --manifest campuspulse` y luego inicia `dc-simulator --handshake <file>` con el archivo generado. En el panel del campus Alderbank puedes ver la demanda eléctrica de ocho edificios, comparar el consumo por hora con el día simulado anterior y consultar la generación solar y la carga de la batería. Usa el plano, la lista de edificios o las alarmas para investigar una posible fuga en la piscina, un pico de demanda en la biblioteca o un fallo del inversor solar. Cada día simulado dura 24 minutos.
- **Un escenario de demostración de oficina inteligente.** Ejecuta `dcctl sim create office --manifest officepulse` y luego inicia `dc-simulator --handshake <file>` con el archivo generado. El simulador aprovisiona un edificio de dos plantas, ocho salas que informan de temperatura, humedad, CO2 y personas, y contadores de electricidad y agua, en un día comprimido de 24 minutos. También publica un panel con salas por planta con planos, electricidad y agua por hora junto al período anterior, etiquetas de banda y alarmas que se pueden filtrar y abrir.
- **Una demostración de la calidad del aire urbano.** Crea una simulación con `dcctl sim create airpulse --manifest airpulse` y luego ejecuta `dc-simulator --handshake <file>` con la ruta indicada. En el panel de calidad del aire de Brackenford puedes ver cuáles de las 12 estaciones al aire libre envían datos y dónde hay alarmas activas. Selecciona una estación en el mapa de distritos o en la clasificación por índice de calidad del aire para comparar sus mediciones del último día simulado con los límites de demostración. Cada día de 24 minutos incluye una subida de ozono por la tarde, un pico de tráfico por la mañana y una estación que deja de enviar lecturas.
- **Simulador de carreras de drones.** El manifiesto `drone-race` del simulador ejecuta una carrera reproducible de ocho drones con telemetría 3D y tiempos de referencia por puerta y por vuelta. Para un archivo de handshake de `drone-race`, ejecuta `dc-simulator --handshake <file> --race-output <new-directory>`. El directorio de salida debe ser nuevo. Allí se guardan `telemetry.ndjson` y `truth.json`. Las grabaciones del panel conservan la elevación cuando está disponible.
- **Un mensaje fallido ya no se pierde si la base de datos o el broker están caídos.** El aviso de una entrega agotada espera ahora y se reintenta hasta que se escribe el mensaje fallido. Si un servicio no puede escribirlo en su último intento de entrega, el registrador puede guardarlo después mientras se conserve el mensaje original. Así se recupera el registro del fallo. La operación fallida requiere una recuperación por separado. `MaxDeliveryRecordsWaiting` puede dispararse durante una caída así y se resuelve cuando se escriben los mensajes.
- **La última lectura de un dispositivo ya no se pierde tras fallos repetidos de fusión.** Cuando la fusión del estado en vivo de una lectura fallaba en todos los intentos de entrega, la lectura se daba por resuelta sin aplicarse. Ahora el estado de dispositivo la repara, conserva una lectura más reciente si ya había llegado y lo intenta de nuevo si la reparación falla. Cuando dos réplicas cambian a la vez el estado del mismo dispositivo, la que pierde reintenta de inmediato en lugar de esperar una nueva entrega.
- **Persistencia de eventos.** El servicio de gestión de eventos espera la confirmación del bróker de que se registraron los informes de eventos fallidos antes de confirmar la recepción de los mensajes de origen. Si falla la publicación, el bróker puede volver a entregar el mensaje dentro del límite de entregas vigente.
- **Resúmenes de eventos y uso diario.** Las actualizaciones y los rellenos de los resúmenes conservan sus propios límites de tiempo, reintentan un cambio interrumpido y ya no afectan a los límites de otras consultas. El uso diario de eventos conserva todas las horas del día mientras se pone al día tras una interrupción, y un reloj adelantado ya no puede cerrar una hora antes de tiempo.
- **Las tareas en segundo plano ya no se detienen por un bloqueo residual de la base de datos.** En v1.18, una operación de bloqueo fallida podía dejar una conexión del grupo con el bloqueo y retrasar la purga de inquilinos o la limpieza de atributos. Ahora una tarea descarta la conexión si no puede confirmar que obtuvo o liberó el bloqueo. `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` cuenta estos casos y se espera que sea cero. Las tareas simultáneas de device-management tampoco se detienen ya entre sí cuando solo hay dos conexiones disponibles.
- **El fallo de un inquilino ya no retiene a los demás.** Las actualizaciones de propiedad y eliminación, la clasificación de alarmas, el vencimiento de propuestas y los plazos de actualización continúan para los demás inquilinos cuando el trabajo de uno falla o se acumula. El vencimiento sigue ahora el reloj de la base de datos, así que una réplica con el reloj adelantado no puede dar nada por vencido antes de tiempo.
- **Un inquilino eliminado sigue eliminado.** Las dos bases de datos siguen rechazando las escrituras con un ID de inquilino retirado después de que se completa la eliminación.
  - Los eventos esperan, sin confirmarse, mientras no se pueda verificar el estado de un inquilino. La nueva alerta `EventPersistenceFenceConflict` avisa al operador para que investigue.
  - Durante una purga, un dispositivo LwM2M que se vuelve a registrar recibe `4.03 Forbidden`.
  - Una restauración se detiene antes de iniciar los servicios si las bases de datos recuperadas no coinciden sobre una eliminación. Consulta [Recuperar la instancia](./disaster-recovery.md#recover).
- **La devolución de la presencia a inferida informa del progreso parcial.** Si falla una publicación, GraphQL indica cuántos eventos confirmó el bróker en esa página y el último cursor confirmado. `dcctl` muestra el progreso e indica que se puede volver a ejecutar el comando de forma segura. Cada declaración de presencia sin sesión tiene su propio identificador de deduplicación.
- **Errores de acceso a NATS más claros.** Los servicios informan de inmediato de un fallo permanente al arrancar, como un acceso rechazado, en lugar de hacerlo solo al vencer el plazo de arranque, y excluyen las credenciales de esos mensajes. Si a una cuenta estática de NATS le falta el bloque de permisos, la comprobación de la configuración indica cuál es. Corrígela con el documento que genera `dcctl broker permissions`.
- **Rotación de credenciales de integraciones HTTP.** Cuando una réplica detecta que se ha rechazado una credencial, solo las consultas pendientes de dispositivos y decodificadores que usan esa credencial devuelven HTTP 503. Reintenta esas solicitudes con la credencial vigente. Los mensajes ascendentes y los acuses de recibo que ya usan la nueva credencial pueden completarse con normalidad. Una solicitud ya admitida antes de que se desactive una integración aún puede completarse.
- **Caídas del broker.** Los servicios conservan el búfer de reconexión habitual durante interrupciones de menos de una hora. Si la conexión principal o la de identidad permanece interrumpida durante aproximadamente una hora, el servicio cierra esa conexión y descarta los mensajes pendientes, la sonda de vitalidad falla y Kubernetes reinicia el pod. Los mensajes de MQTT externo tienen un límite independiente de aproximadamente una hora en las colas locales, que puede sumarse al tiempo de desconexión.
- **Inicio de sesión.** El punto de conexión de tokens de OAuth acepta en cualquier réplica un código recién emitido y responde `server_error` en lugar de `invalid_grant` si el almacén de códigos no responde. Se rechaza una invitación que caduca mientras se está aceptando. Una configuración de SSO interrumpida no deja una conexión incompleta, y un rol predeterminado no se puede eliminar mientras se está asignando. El visor de paneles cierra la sesión de inmediato y avisa si el servidor no lo ha confirmado en cinco segundos.
- **Credenciales de proveedores de IA.** Un proveedor nuevo y su clave se guardan ahora juntos, y la dirección y la clave se leen juntas. Antes, la generación de un borrador de regla o la prueba de un proveedor durante una modificación podía enviar la clave nueva a la dirección anterior. La selección del modelo y la consulta de la clave tienen un límite conjunto de cinco segundos. Si la base de datos tarda más, el borrador o la prueba falla sin contactar al proveedor.
- **Cambios masivos.** Un cambio masivo que caduca mientras se procesa su solicitud de inicio queda sin iniciar, y la solicitud devuelve un error de caducidad. Si usas la versión preliminar con instantáneas, esos cambios vuelven a iniciarse unos 35 segundos después de actualizar, cuando se ha comprobado que todos los pods de device-management ejecutan la misma versión. Hasta entonces, iniciar o reanudar responde `BULK_CHANGES_NOT_ACTIVATED`: repite la solicitud.
- **Los cambios simultáneos de dispositivos responden `STALE_WRITE`.** La creación, edición, traslado o eliminación de credenciales, el restablecimiento del aprovisionamiento, la eliminación de perfiles, la asignación de una puerta de enlace, los cambios de dispositivos y de tipos de dispositivo y las decisiones sobre alarmas delegadas se reintentan ahora durante un breve periodo cuando otra escritura ocupa las mismas filas. Si el conflicto continúa, responden `STALE_WRITE` y no se ha escrito nada: vuelve a leer los datos y repite la llamada.
  - El registro por HTTPS con clave y secreto de aprovisionamiento responde `503 PROVISIONING_UNAVAILABLE` con `Retry-After: 1` si el dispositivo sigue ocupado. El registro por certificado a través de MQTT recibe el rechazo de conexión habitual. El dispositivo puede volver a conectarse.
  - Una importación de dispositivos que se detiene indica cuántos dispositivos ha creado. Al repetirla, esas filas aparecen como `EXISTS`.
- **Un token reutilizado ya no lleva al registro equivocado.** Si se elimina un registro y se crea otro con el mismo token mientras una solicitud está en curso, la solicitud deja intacto el registro nuevo.
  - La eliminación más lenta de un tipo, una ventana de mantenimiento o un canal o una política de notificación responde `false`. La edición de una integración de entrada o de un perfil de aprovisionamiento responde `NOT_FOUND`.
  - El reintento de un lote o de una campaña rechaza el token de dispositivo reutilizado con `RETRY_NOT_ELIGIBLE` en lugar de enviar el comando antiguo al dispositivo nuevo. Con `allowPartial`, los demás dispositivos se reintentan igualmente.
  - Las listas de eventos, los resúmenes de mediciones y las vistas previas de métricas calculadas devuelven los datos de un solo dispositivo. Una integración que se vuelve a crear no hereda muestras de tramas, y la limpieza de eventos conserva lo que pertenece al registro nuevo.
- **Los totales de las listas coinciden con sus filas.** Las listas de miembros, invitaciones y cuentas de servicio y las de notificaciones leen ahora cada página y su total de una misma instantánea de la base de datos.
- **Cambios hechos en el mismo momento.** Un perfil de dispositivo publicado recoge sus métricas, comandos y reglas de un mismo estado del borrador. Una alarma nueva usa una única vista coherente de los propietarios del dispositivo para determinar quién puede verla. Un evento o una alarma que coincide con un cambio usa el dispositivo, el perfil o el ámbito ya modificados. Un dispositivo deshabilitado sigue deshabilitado si llega tarde una habilitación anterior, y sus informes en curso ya no cambian su estado de configuración.
- **Los registros eliminados siguen eliminados y no quedan tipos ni perfiles huérfanos.**
  - Una escritura que nombra un tipo, un perfil u otro elemento padre ya no lo recupera si se eliminó un momento antes. La escritura falla con «no encontrado». Quedan dos casos sin cubrir cuando se elimina un dispositivo mientras se crea o se canjea su reclamación: la reclamación todavía puede registrar ese dispositivo, o puede quedar un vínculo de propiedad con él.
  - Mover un dispositivo a otro tipo, o un tipo o una definición a otro perfil, responde `STALE_WRITE` cuando otra solicitud está cambiando las mismas filas. No se ha escrito nada: vuelve a leer los datos e inténtalo de nuevo.
  - No se puede eliminar un tipo o un perfil en uso. La eliminación de un perfil que sigue recibiendo escrituras desiste tras unos cinco segundos y no elimina nada.
- **Comprueba una vez si v1.18 dejó registros huérfanos.** Después de actualizar, ejecuta esta consulta en cada base de datos que contenga datos de device-management. Solo lee y no debería devolver filas. Si aparece un perfil de aprovisionamiento, los registros de dispositivos que lo usan fallan con `PROVISIONING_MISCONFIGURED`.

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  Cambia cada perfil de aprovisionamiento que aparezca a un tipo existente, o elimínalo. Asigna a cada tipo de dispositivo un perfil existente, o quita su perfil. Elimina cada definición. La consulta no puede encontrar un elemento padre que v1.18 recuperó, porque ese elemento existe de nuevo. Vuelve a eliminarlo.
- **Textos de la consola en español y alemán:** 11 etiquetas que mostraban signos de interrogación en lugar de letras acentuadas, sobre todo en los ajustes de zonas activas de los paneles, vuelven a ser correctas. El texto alemán de una eliminación de inquilino terminada indica ahora que el token del inquilino queda retirado; decía que se podía volver a usar. Los textos en español y alemán que se muestran justo antes de empezar el borrado ya no lo llaman recuperación de datos.
- **Textos de la consola en chino simplificado:** 21 etiquetas que solo mostraban signos de interrogación, como el botón de filtros en un teléfono y los ajustes de zonas activas de los paneles, ahora muestran su texto.

### v1.18.0 — el puente hacia v2.0, los cambios masivos en la Consola y paneles más completos {#v1180-upgrade}

#### Antes de actualizar a v1.18.0 {#v1180-before-upgrade}

- **Actualiza con el `dcctl` propio de v1.18.** Descarga el `dcctl` de la versión v1.18 a la que vas a pasar, ejecuta `dcctl install` con él y después `dcctl upgrade <proveedor> <instancia> --version <etiqueta>`. Un `dcctl` de v1.17 rechaza el destino más reciente. Para verificar la versión, ejecuta `hack/verify-release-signatures.sh` de la misma etiqueta: el script que se distribuyó con v1.17 comprueba un solo chart, y v1.18 publica dos. Consulta [Verificar las versiones](./verifying-releases.md).
- **Recupera hacia delante cualquier actualización de Helm atascada.** Deja `--atomic` desactivado. Si una release queda pendiente, sigue el procedimiento de recuperación de releases pendientes en las [instrucciones de actualización a v1.17](#v1170-before-upgrade). Este procedimiento sustituye la recomendación de revertir la release que figura en las notas de v1.16.
- **Las solicitudes del ejecutor ahora detienen el mantenimiento.** El ejecutor sigue sin ejecutar acciones. `dcctl destroy`, las actualizaciones, los cambios de área y la liberación o recuperación manual se detienen si hay operaciones incompatibles, incluso sin inscripción. `dcctl install` ahora comprueba en todo el clúster si hay operaciones pendientes o si el destino controla el estado de la infraestructura, así que pausa las solicitudes del ejecutor antes de ejecutarlo. Concede a los operadores permiso para listar los recursos InstanceOperation y leer el ConfigMap `dcctl-infra-custody` en el espacio de nombres del operador. Concede a quien realiza la instalación permiso para listar los recursos InstanceOperation y leer `dc-k8s-system/dcctl-infra-custody`. Si una API del ejecutor no está disponible, concede el permiso `get` sobre su CustomResourceDefinition para que dcctl pueda verificar que no existe. Si el destino controla el estado de la infraestructura, usa la versión correspondiente para devolver el control primero. Si la versión de la API o el protocolo del ejecutor es más reciente, usa la versión correspondiente de dcctl incluso para solicitudes antiguas. Los registros de custodia con datos binarios también detienen el mantenimiento. `dcctl executor unenroll --force` solo puede rechazar solicitudes de los protocolos 1 o 2 que aún no se hayan iniciado. Si el ejecutor ya no existe, sigue las instrucciones de `dcctl executor unenroll --help` para verificar que todo se haya detenido y realizar la recuperación de forma segura.
- **Envía un ámbito con cada recurso de OAuth.** Desde v1.18 puedes configurar el valor de Helm `functionalAreas.user-management.unscopedClientCredentials` como `enforce` para rechazar las solicitudes de `client_credentials` que indiquen un `resource` sin un `scope`. Puedes hacerlo durante la actualización a v1.18 o después. Surte efecto a medida que cada pod de user-management se sustituye por uno de v1.18, así que el rechazo solo es fiable cuando todas las réplicas de user-management que atienden solicitudes lo aplican. Los tokens ya emitidos siguen siendo válidos hasta que caducan. Mantener user-management en una imagen anterior, o revertirlo, vuelve a permitir la emisión. El ajuste se guarda en la instancia, dentro de su clúster, así que vuelve a pasar tu archivo de valores cuando restaures en un clúster nuevo. Actualiza los clientes ahora para prepararte para el cambio previsto a `enforce` como valor predeterminado en v2.0. En el modo predeterminado `observe`, usa el contador `devicechain_usermanagement_oauth_unscoped_client_credentials_total` para saber cuántas solicitudes quedan y busca cada `client_id` en el registro de advertencias. Para desactivar el rechazo, configura `observe`; no elimines el valor.
- **Busca en `extraSecrets` el Secret de configuración de un área.** Si usas el chart de Helm directamente con el área `automation` habilitada, el chart rechaza ahora una entrada de `extraSecrets` llamada `dci-<instance.id>-config-automation` o `dci-<instance.id>-config-automation-migrate`. Elimina la entrada antes de actualizar. Si `instance.existingSecret` está configurado, te corresponde escribir esos Secrets fuera del chart. Si tu release creó alguno a partir de la entrada, ejecuta antes `kubectl -n dci-<instance.id> annotate secret <name> helm.sh/resource-policy=keep` sobre él. De lo contrario, Helm elimina el Secret durante la actualización y el siguiente pod de automation no puede arrancar.
- **Propiedad de dispositivos que aún no han enviado datos.** Un cambio de propietario que llega al estado en vivo antes del primer informe de un dispositivo se guarda ahora aparte del estado en vivo hasta que llega ese informe, de modo que los pods de la versión anterior siguen procesando los primeros informes con normalidad mientras avanza la actualización. Si un pod de la versión anterior procesa el cambio de propietario o el primer informe del dispositivo durante la actualización, el dispositivo muestra los propietarios que traía su informe, que pueden ser los anteriores, hasta que la siguiente reconciliación periódica (cada diez minutos) aplica la propiedad más reciente. Hasta entonces, los usuarios con el ámbito del propietario anterior pueden seguir leyendo el estado en vivo y las últimas lecturas de ese dispositivo, y la reconciliación no puede deshacer una lectura ya servida, así que evita transferir la propiedad de dispositivos mientras conviven pods antiguos y nuevos de device-state. Esa reconciliación solo se ejecuta si `infrastructure.serviceAuth.secret` y los puntos de conexión de device-management y user-management están configurados, algo que `dcctl` hace por ti. Si instalas el chart por tu cuenta, comprueba que estén definidos antes de actualizar: sin él, device-state registra `Orphan sweep disabled` y ese dispositivo puede conservar los propietarios anteriores hasta que vuelva a enviar datos.
- **Cambios masivos con listas explícitas de dispositivos.** Al crear un cambio `config.set`, pasa un valor `LONG` que pueda representarse con exactitud. Una solicitud nueva que antes redondeaba el valor ahora devuelve `INVALID_REQUEST`. Los cambios masivos creados antes de la actualización se siguen reproduciendo tal como se registraron. Si activas `fleetSnapshotScalePreview.enabled`, cada réplica con la vista previa activada pausa la aplicación de todos los cambios masivos, incluidos los de listas explícitas, hasta que su censo de pods permita iniciar cambios por instantánea. Comprueba `bulkChangeSnapshotCapabilities.startActivated` después de activar la vista previa.
- **Los contadores particionados para cambios masivos con instantáneas están desactivados de forma predeterminada.** Deja `DC_FLEET_STRIPED_ACCOUNTING` sin definir hasta que **todas las réplicas de device-management ejecuten esta versión** y ningún proceso anterior pueda acceder a la base de datos. Si has activado la vista previa de instantáneas de 100 000 dispositivos, establece entonces el valor en `true` para usar particiones en los nuevos planes de instantáneas una vez que converja el censo de pods. Cada nuevo plan de instantánea vuelve entonces a comprobar los pods en ejecución y se rechaza, sin crear nada, si alguno es de otra versión. Esa comprobación no puede ver un pod anterior que se inicie justo después ni un proceso anterior que se ejecute fuera del clúster, y un proceso anterior leería contadores a cero en una operación particionada. No inicies nunca una versión anterior contra esta base de datos una vez que la opción haya estado activada. Las operaciones existentes conservan sus contadores aunque desactives la opción más adelante. Las listas explícitas de dispositivos siempre usan los contadores originales.
- **Proveedor de flota (previsto para la versión preliminar de v2.0).** Al desplegar el proveedor de la versión preliminar de v2.0, aplica la migración de flota y actualiza los permisos del proveedor. Aprovisiona una clave de adopción por proyecto y habilita la seguridad a nivel de fila en PostgreSQL cuando todos los pods del proveedor que atienden solicitudes tengan la nueva imagen y las claves. Si creaste previamente el usuario de PostgreSQL del chart de Helm con permisos limitados a SELECT, aplica las migraciones de flota y los permisos indicados en el README del chart antes de actualizar el proveedor: el rol los necesita para emitir y aceptar comprobantes de adopción en modo de solo observación. Sigue las [instrucciones de instalación del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api).

#### Novedades de v1.18.0 {#v1180-whats-new}

- **Prepárate para v2.0.** En v1.18, `dcctl upgrade` (también con `--dry-run`) avisa si la instancia aún usa ingress-nginx, si user-management ha observado solicitudes `client_credentials` con un recurso pero sin ámbito o si no se puede verificar la migración del almacenamiento de Instance a v1. Sigue los pasos indicados antes de actualizar a v2.0. Estos avisos no bloquean la actualización.
- **Reintentos más seguros con `dcctl install` y `dcctl upgrade`.** La instalación se detiene si hay una release de Helm de DeviceChain pendiente y explica cómo continuar sin revertirla. La actualización vuelve a comprobarlo con el bloqueo del clúster antes de escribir los archivos locales de infraestructura. La simulación genera el plan en un directorio temporal. Si la planificación falla, el mensaje indica qué archivos podrían haber cambiado y si se eliminó el plan guardado.
- **Un `dcctl upgrade` interrumpido conserva los ajustes que le diste.** `dcctl upgrade` ahora registra en la instancia, en una sola escritura, la versión, tu superposición de `--values`, `--dev-allow-egress` y `--ingress-controller`. Antes, una ejecución detenida entre esas escrituras podía dejar registrada la versión nueva sin los ajustes nuevos, y una repetición sin opciones desplegaba entonces los anteriores.
- **Las comprobaciones de instalación continúan.** Si Docker o el clúster de Kubernetes deja de responder, `dcctl install` indica qué comprobación agotó el tiempo de espera, completa las demás y muestra el resumen. Esto también se aplica a `--dry-run`. En Windows y macOS, la comprobación previa a la instalación muestra una advertencia y continúa si el volumen del sistema deja de responder al consultar el espacio libre.
- **Aclaración sobre la compatibilidad de los cambios masivos.** Las operaciones originales de GraphQL de cambios masivos y los comandos originales de `dcctl bulk-change` están cubiertos por la política de compatibilidad desde v1.12. La comprobación de preparación está cubierta desde v1.11, las instantáneas de destino de flota desde v1.13, los resúmenes de estado de flota desde v1.14 y la evidencia firmada desde v1.16. El descubrimiento de capacidades de instantáneas está cubierto a partir de v1.18. Ejecutar `config.set` sobre una instantánea sigue siendo una función en vista previa que requiere activación explícita. Los tipos `facets.set`, `devices.setEnabled` y `groups.membership` también siguen en vista previa.
- **Cambios masivos en la Consola.** Los miembros con acceso a todo el inquilino y permiso de lectura de dispositivos pueden consultar y filtrar los cambios masivos y revisar el estado de ejecución, el estado de las evidencias, el contrato, los totales de la operación y los resultados por línea. Cuando el cambio tiene un plan de oleadas sellado, la Consola muestra los recuentos de destinos previstos.
- **Cambios masivos con instantáneas.** En las instalaciones que han activado los cambios masivos con instantáneas de 100 000 dispositivos y cuyo censo de pods ha convergido, las réplicas se reparten ahora los primeros intentos y los reintentos por rango de objetivos y asumen el trabajo de una réplica que ha desaparecido. La activación opcional y sus requisitos no cambian, y no se necesitan ajustes nuevos.
- **Preparación para activar las reclamaciones.** Si se agota el tiempo de espera de una comprobación de capacidades de escritura, se reintenta una vez. Los pods identificados como escritores del otro servicio siguen bloqueando la preparación si comparten credenciales de la base de datos.
- **Aprobación de la detección de proveedores de identidad.** Si una actualización reemplaza los puntos de conexión detectados mientras un administrador los está aprobando, se rechaza la aprobación aunque la actualización reutilice la marca de tiempo guardada.
- **Comprobación previa de la repetición de eventos fallidos (vista previa).** `dcctl replay preflight` es un diagnóstico oculto que informa de los bloqueos de activación. La repetición de eventos fallidos sigue deshabilitada en v1.18.
- **Chart del gestor de flota (vista previa).** v1.18 publica el chart de Helm `devicechain-fleet` para el observador del gestor de flota. La imagen firmada `fleet-provider` y su API HTTPS están previstas para la versión preliminar de v2.0.
- **Adopción mediante el proveedor de flota (prevista para la versión preliminar de v2.0).** Con el permiso de proyecto `adoption:accept`, podrás aceptar un plan vigente mediante `POST /instance-adoptions`. La instancia queda en el inventario en modo `observeOnly`. La adopción no permite ejecutar operaciones.
- **Navegación entre paneles.** Los autores pueden añadir un selector filtrado por tipo de dispositivo y vincular filas de tablas, marcadores de mapas y tarjetas de último valor con paneles de detalle publicados. Los visores de la consola y de paneles conservan el dispositivo y el intervalo elegidos al abrir el detalle y permiten volver al panel anterior.
- **Paneles: lecturas exactas y cambios entre períodos.** Los autores pueden iniciar los gráficos e indicadores con lecturas exactas, elegir la estadística y la resolución del historial de los gráficos y mostrar los cambios respecto al período anterior en las tarjetas de último valor y de estadísticas. Estas opciones se activan de forma explícita. Los gráficos comparativos ahora muestran los errores al consultar lecturas exactas e indican los resultados parciales cuando una búsqueda histórica alcanza su límite de páginas. Los componentes con estas opciones activadas avisan si su fuente de datos no puede proporcionar lecturas exactas o el historial de comparación. Las tarjetas de último valor y de estadísticas usan el límite correcto del período anterior.
- **Paneles: revisión de comandos.** Los autores pueden exigir una confirmación antes de que los botones, deslizadores, controles de incremento e interruptores envíen un comando. También pueden vincular una medición de telemetría para mostrar el último estado observado del dispositivo junto al estado de entrega del comando.
- **Paneles: tablas de flota y detalles del dispositivo.** Las tablas de flota pueden mostrar y ordenar por presencia, última actividad, tipo de dispositivo, ubicación de instalación, áreas y metadatos seleccionados. Los paneles existentes conservan sus columnas. Las aplicaciones que alojan paneles pueden registrar la tarjeta `devicechain/entity-info` para mostrar estos datos de un dispositivo.
- **Vistas de distribución en los paneles.** Añade un histograma de lecturas individuales o un mapa de calor de calendario diario para una medición de un dispositivo. El histograma señala los resultados parciales si el intervalo del panel contiene más filas de las que se pueden examinar. El calendario muestra los días en UTC y distingue los ceros de las lecturas ausentes.
- **Paneles: revisión de incidentes.** Los autores pueden habilitar la selección de intervalos con el teclado en gráficos de un solo dispositivo que sigan el intervalo del panel. Aplica la selección al panel y usa el enlace del intervalo fijo para compartir el incidente. El widget Registro de eventos muestra páginas de eventos registrados para el dispositivo y el intervalo seleccionados.
- **Paneles: historial de incidentes.** Añade una cronología con el último ciclo de cada alarma y una franja con los eventos de conexión y desconexión registrados. Ambos widgets siguen el dispositivo y el intervalo seleccionados e indican si la consulta está incompleta.
- **Paneles: mapas.** Los mapas pueden colorear los marcadores de dispositivos según un intervalo de medición, la gravedad de las alarmas activas o la presencia. Activa las flechas de rumbo y las etiquetas de medición cuando las necesites, y añade una capa de marcadores en las posiciones de activos y los límites de áreas que tengas permiso para ver.
- **Planos en vivo y Markdown.** Coloca marcadores sobre una imagen del panel para ver las lecturas de los equipos y resaltar los valores de advertencia. Usa el widget Markdown para añadir notas operativas con enlaces HTTPS.
- **Paneles en pantallas de monitoreo.** Descarga desde el visor un ZIP con los datos CSV y las imágenes de los gráficos de los widgets visibles. El visor muestra la última actualización y avisa si falla. La rotación de paneles puede recuperarse si se inicia durante una pérdida de conexión.

### v1.17.0 — los cambios masivos activan dispositivos y editan la pertenencia a grupos {#v1170-upgrade}

#### Antes de actualizar a v1.17.0 {#v1170-before-upgrade}

- **Detención de comandos de agentes durante la actualización.** Complete la actualización de command-delivery antes de depender de la recuperación entre réplicas. La réplica receptora deja de enviar inmediatamente los comandos propuestos por agentes. Las demás réplicas actualizadas se detienen en la siguiente comprobación correcta de entregas pendientes, normalmente en un segundo. Una comprobación fallida o una réplica anterior pueden prolongar el retraso hasta 30 segundos. Los comandos ordinarios no se ven afectados. Las réplicas actualizadas rechazan los envíos de agentes hasta que el bróker proporciona el registro compartido de solicitudes de detención. Intentan registrar cada solicitud de detención antes de aplicarla y pueden recuperar una solicitud registrada aunque el mensaje original caduque (a los siete días) o se descarte (al alcanzar el límite de 1 MiB). Las réplicas anteriores no consultan ese registro. Si falla el registro, otra réplica solo puede asumir la solicitud mientras el bróker aún pueda entregarla. Repita la solicitud de detención si el mensaje se pierde o se detiene la última réplica que la retiene. Cuando termine la actualización, repita cada solicitud de detención de agentes emitida mientras se ejecutaban pods de command-delivery de ambas versiones: si una réplica anterior abandonó su última entrega, las réplicas actualizadas no reciben aviso y siguen enviando comandos.
- **Inferencia de IA.** Si configura `inferenceRequestsPerMinute`, compruebe que la tasa siga siendo positiva al convertirla a solicitudes por segundo. Al iniciarse, el servicio ahora rechaza las tasas que se redondean a cero. Las tasas fraccionarias habituales y los valores predeterminados se mantienen.
- **Edición de proveedores de IA.** Editar una descripción ya no vuelve a activar un proveedor desactivado al mismo tiempo. Si falla la rotación de la clave, se conservan la configuración y la versión del proveedor. Si dos administradores eliminan la misma asignación de modelo, solo quien la elimina recibe `true`.
- **Habilitar o deshabilitar dispositivos en bloque (Preview).** `devices.setEnabled` requiere los permisos de flota habituales para cambios masivos, la aplicación del protocolo de escritura y la verificación de que no queden registros huérfanos. No hace falta activar la función por separado. Indica una lista explícita de tokens de dispositivos y establece `devicesSetEnabled.enabled` en `true` o `false`. Se omiten los dispositivos que ya están en el estado solicitado. Cada cambio confirmado registra `SERVER_APPLIED` sin esperar un informe del dispositivo. Durante una actualización gradual, usa los puntos de conexión actualizados para crear cambios y consultar el progreso. Un punto de conexión de v1.16 puede indicar por error que se requiere un informe del dispositivo.
- **Cambios en bloque de pertenencia a grupos estáticos (versión preliminar).** Mantén la función desactivada hasta actualizar todos los pods de device-management y detener los antiguos. Los pods antiguos pueden eliminar grupos sin adquirir el bloqueo de pertenencia. Después, configura `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true` en device-management y comprueba `bulkChangeReadiness` en cada pod. Usa `groups.membership` con una lista explícita de tokens de dispositivos, `groupsMembership.groupToken` con el token de un grupo estático de dispositivos que no sea un ámbito de acceso, y la acción `action` con valor `ADD` o `REMOVE`. Se omiten los dispositivos que ya están en el estado solicitado. Cada cambio confirmado registra `SERVER_APPLIED` sin esperar un informe del dispositivo.
- **Pertenencia a grupos estáticos en versión preliminar.** Hasta que se actualicen todos los pods de device-management y se detengan los antiguos, deja `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED` sin definir, en blanco o en `false`. Solo `true` activa la función. Cualquier otro valor impide el arranque. Para aceptar un cambio nuevo, el servicio debe comprobar que la base de datos exige el protocolo de escritura de atributos y que no quedan atributos de dispositivo huérfanos.
- **Cancelación de lotes de comandos durante una actualización gradual.** Espere a que todos los pods de command-delivery ejecuten v1.17 antes de confiar en la cancelación para impedir reintentos. Un pod de v1.16 aún puede volver a poner en cola y reenviar un comando tras la cancelación. Los pods actualizados rechazan nuevas solicitudes para tomar comandos de lotes cancelados. Durante las primeras 24 horas tras la cancelación, sus barridos de entrega cancelan los comandos de esos lotes que sigan en cola, retenidos o aparcados solo si no consta su entrega. Estas cancelaciones se contabilizan en `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. La cancelación no puede retirar un comando ya enviado.
- **Entrega de comandos.** Antes de actualizar, revise `defaultCommandTtlSeconds`. Los valores superiores a `9223372036` ahora impiden el arranque porque pueden hacer que los comandos caduquen en el momento equivocado o que nunca caduquen. El valor cero sigue aplicando el plazo predeterminado de siete días.
- **Medición del uso de comandos.** La actualización instala en command-delivery disparadores de base de datos que cuentan los comandos aceptados, incluidos los que escriben los pods anteriores durante el despliegue. Si escrituras de comandos de larga duración impiden que la migración obtenga sus bloqueos tras cinco intentos breves, espere a que terminen las transacciones que los retienen y vuelva a intentar la actualización.
- **Las ediciones administrativas simultáneas ya no se anulan entre sí.** Evite las ediciones simultáneas hasta que user-management y notification-management terminen de actualizarse. Al actualizar un rol, los datos de registro de un cliente OAuth o una conexión con un proveedor de identidad, el servicio ahora rechaza su guardado si otro administrador cambió el registro entre la lectura y la escritura de su cambio; vuelva a cargarlo y aplique de nuevo su cambio. Antes, su guardado sobrescribía sin aviso los cambios del otro administrador con los valores que usted había cargado. Los clientes GraphQL también pueden enviar `expectedUpdatedAt` a `updateRole` para detectar cualquier cambio desde que se abrió el rol. La aprobación del documento de descubrimiento de un proveedor de identidad se rechaza del mismo modo si el documento cambió entretanto. Al editar una política de notificación o cambiar el nombre de un canal de notificación, ahora solo se escribe lo que usted cambió, por lo que se conservan los cambios de otro administrador en otros campos. Si el elemento se eliminó mientras lo editaba, al guardar se indica que no se encontró en lugar de volver a crearlo. Activar o desactivar un cliente OAuth solo cambia su indicador de activación e indica que no se encontró si el cliente se eliminó; los cambios simultáneos de ese indicador no se rechazan.
- **La admisión de control sigue en SHADOW.** La actualización activa disparadores de base de datos en device-management y command-delivery. Si escrituras de larga duración impiden que la migración obtenga los bloqueos tras tres intentos breves, espere a que termine la transacción y vuelva a intentar la actualización. Durante el proceso, una comprobación de preparación de la versión anterior puede indicar `DATABASE_GUARD_INCORRECT` para el guard actualizado de device-management. Compruebe el estado cuando se hayan actualizado todos los pods. Los nombres de sesión de PostgreSQL de estos servicios y de update-management, si está habilitado, identifican la compilación, el pod y el grupo de conexiones cuando se puede atribuir; en caso contrario usan `unattributed`.
- **Configuración de PostgreSQL.** Antes de actualizar, elimina los valores predeterminados de `devicechain.control_write` y `devicechain.attr_purge_tenant` en la base de datos y en los roles. Revisa también la configuración del servidor y las opciones de inicio de las conexiones. Si la sesión hereda un valor no vacío para cualquiera de estos marcadores, la migración de los controles de escritura puede fallar.
- **Configuración del apagado.** Al arrancar, los servicios rechazan `infrastructure.shutdown.drainSeconds` si supera el límite del temporizador o la mitad de `terminationGracePeriodSeconds`, incluso con valores muy grandes. Los valores predeterminados no cambian.
- **Migración de flujos.** Si se pierde la respuesta del intermediario a una solicitud de creación de un flujo, al reintentar la migración se rechaza el flujo de reemplazo si la secuencia inicial o la lista de asuntos no coincide. Revise los valores esperados en el mensaje de error antes de volver a intentarlo.
- **Uso compartido de paneles.** Si ha habilitado los enlaces públicos, configure `infrastructure.deviceManagement.hostname` con un nombre DNS o una dirección IP sin corchetes ni puerto. Un valor no válido impide que se inicie dashboard-management. Las revocaciones simultáneas cuentan y registran cada enlace una sola vez. Al guardar o restaurar un borrador, se indica que no se encontró el panel si otro panel ha reutilizado su token.
- **Comprueba la identidad de la copia antes de restaurar objetos.** `dcctl restore --plan --force-foreign` sigue permitiendo una identidad de instancia o de inquilino diferente. Incluso con `--force-foreign`, `--apply --only object-store` ahora exige una copia de toda la instancia (`tenant: "*"`) procedente de la instancia de destino. Las demás comprobaciones de restauración, incluida la de cobertura, siguen aplicándose.
- **Actualizaciones de LwM2M.** Al cambiar el orden de las identidades en `--lwm2m-identities`, los pods antiguos ya no intercambian claves entre dispositivos al reiniciarse. Si `dcctl` avisa de que el despliegue sigue en curso, repita la actualización con el mismo archivo cuando termine el despliegue para eliminar las claves que ya no se usan.
- **Eliminación de inquilinos.** `dcctl tenant-deletion status --wait` sigue la primera eliminación que encuentra aunque otro inquilino reutilice el token entre consultas.
- **Recuperación de flujos y puntos de control.** Si `dcctl` no puede confirmar que conserva el bloqueo del clúster, se detiene antes de la siguiente escritura e indica el paso bloqueado. Antes de volver a intentarlo, compruebe la conexión con el clúster y quién tiene el bloqueo.
- **Desactivación del reconocimiento delegado de alarmas.** Antes de configurar `DC_DELEGATED_ALARM_ACK_ENABLED=false`, revisa las invitaciones pendientes y los roles de los miembros. Mientras la función esté desactivada, no se podrán aceptar invitaciones con permisos de delegación. Retira esos permisos antes de asignar los roles, ampliar el ámbito de acceso de un miembro o reactivar su membresía.
- **Reconocimiento delegado de alarmas (versión preliminar).** El esquema GraphQL de gestión de dispositivos incorpora operaciones para previsualizar y enviar una propuesta para un cliente, consultar tus comprobantes y revisar, aprobar o rechazar la propuesta de otra persona. El envío no modifica las alarmas. Mantén `DC_DELEGATED_ALARM_ACK_ENABLED=false` (valor predeterminado) hasta que se hayan actualizado todas las réplicas de user-management y device-management. Para activarlo, establece el valor en `true` en todas las réplicas de user-management y luego haz que un administrador con `alarm:write` y `role:write` conceda explícitamente `alarm:propose-delegated-ack` o `alarm:review-delegated-ack` en roles propios del inquilino. Los participantes necesitan una sesión de consola válida con ámbito de cliente y `alarm:read` sobre las alarmas de destino. La revisión debe hacerla otra persona con verificación de segundo factor de los últimos 15 minutos, y ambas personas deben seguir siendo elegibles. Ni los comodines ni las cuentas de servicio permiten proponer o revisar. Al desactivar la opción se bloquea la revisión incluso de las propuestas pendientes.
- **Marcas de tiempo de los eventos de dispositivos.** Antes de actualizar, reduzca `maxEventFutureSkewSeconds` si supera los 9.223.372.036 segundos. Los valores mayores pueden provocar un desbordamiento y desactivar el límite para las marcas de tiempo futuras. El servicio de gestión de dispositivos ahora los rechaza al iniciarse. Omita el ajuste para usar el valor predeterminado de 300 segundos.
- **Propiedad de los dispositivos.** Los pods de device-state actualizados mantienen pendientes los cambios de propietario si la base de datos sigue sin estar disponible durante la recuperación. También aplican los cambios válidos cuando no se puede guardar el mensaje en la cola de mensajes fallidos. Durante una actualización gradual, los pods antiguos aún pueden recibir y confirmar los avisos de recuperación sin aplicar el cambio. Espere a que se actualicen todos los pods de device-state antes de confiar en esta protección.
- **Estado del dispositivo.** Cuando están configurados el secreto de servicio y los puntos de conexión de device-management y user-management, los pods actualizados concilian la propiedad de los dispositivos al iniciarse y cada diez minutos. Estas comprobaciones pueden reparar una transferencia omitida aunque el dispositivo no vuelva a enviar datos. Un cambio de propietario simultáneo puede aplazar la reparación a una pasada posterior. Termine el despliegue de device-state antes de confiar en esta vía de recuperación.
- **Los valores de atributo LONG deben ser exactos.** Establecer un atributo `LONG`, importar un valor de faceta `LONG` o crear un cambio masivo de configuración con un valor `LONG`, ya sea a partir de una lista explícita de dispositivos o de una instantánea, ahora rechaza un valor que no se puede almacenar sin modificarlo, como `9007199254740993.0` (antes se almacenaba como `9007199254740992`), `1e-400` (se almacenaba como `0`) o `-9223372036854775809` (se almacenaba como `-9223372036854775808`). Las escrituras exactas se aceptan y se almacenan como antes, incluidas `3.0` y `1e3` (se almacenan como `3` y `1000`); los valores ya almacenados no cambian y los cambios masivos creados antes de la actualización se siguen repitiendo tal como se crearon. Mientras los pods antiguos y nuevos coexisten durante la actualización gradual, una escritura atendida por un pod antiguo todavía puede redondearse. Para corregir un valor redondeado, vuelve a escribir el valor deseado a través de un pod actualizado.
- **Historial de cambios masivos.** La actualización crea un índice nuevo sobre las líneas de cambios masivos conservadas. Las escrituras en esas líneas quedan en espera mientras se crea el índice. Reserva más tiempo si conservas un historial extenso.
- **Consultas en caché durante la actualización.** Cuando v1.17 añade columnas, los pods de v1.16 pueden devolver `cached plan must not change result type` (SQLSTATE `0A000`) la primera vez que cada conexión a la base de datos reutiliza una sentencia afectada, y de nuevo tras otro cambio de esquema dentro de la misma actualización. Puede ocurrir al consultar las cabeceras, las líneas y el estado de ejecución de cambios en bloque, los inquilinos y sus niveles y los envíos descendentes de LoRaWAN a la espera del acuse de recibo del dispositivo, así como al listar o publicar conectores salientes.
  Ante este error, reintenta una sola vez la solicitud de solo lectura. La conexión descarta el plan obsoleto, pero el reintento puede usar otra conexión. Una transacción fallida debe revertirse y reintentarse completa. Si el error se repite, espera a que termine la actualización. No vuelvas a enviar un cambio en bloque ni repitas una escritura solo por este error. Las siguientes ejecuciones programadas retoman el procesamiento, la caducidad, la retención o la liquidación de cambios en bloque que se hayan interrumpido.
- **Versión preliminar del proveedor de flota.** Antes de actualizar, si se ha definido `DC_PROVIDER_CLUSTER_READERS`, compruebe que apunta a un archivo con un arreglo JSON. Cada entrada debe contener solo `project`, `clusterId` y `kubeconfig`, una vez cada uno y con texto que no esté en blanco. Si una entrada o un kubeconfig no es válido, el proveedor se detiene antes de iniciar los lectores. Los proveedores más recientes también pueden planificar la adopción de instancias con v1.15.0 o v1.16.0. La creación de instancias y la ejecución de operaciones siguen sin estar disponibles en esta compilación.
- **Estado de pertenencia a grupos en endpoints anteriores.** Cuando se consulta un cambio masivo de pertenencia a grupos a través de un endpoint que no puede informar de los recuentos aplicados por el servidor, `dcctl` muestra esos recuentos como no disponibles en lugar de un número. Vuelve a consultar contra un endpoint actualizado.
- **Las notificaciones de alarmas se interrumpen mientras se sustituye notification-management.** Desde v1.17, `dcctl upgrade` y Helm despliegan `notification-management` con la estrategia `Recreate`, aunque hayas elegido `RollingUpdate`, en esta actualización y en cada despliegue posterior de esa área: todas las réplicas anteriores se detienen antes de que se inicie una nueva, y se conserva el número de réplicas configurado. Los envíos en curso disponen de su tiempo de apagado para registrar el estado de escalamiento y de limitación de frecuencia. Los envíos, los recordatorios y la API del área se interrumpen durante el reemplazo; después, las nuevas réplicas procesan las alarmas pendientes, dentro de los límites de retención y reentrega del flujo. Programa la actualización para un momento en que no termine el horario de silencio de ninguna política ni ninguna ventana de supresión de alarmas. Hasta que termine, no cambies las gravedades de las alarmas, los horarios de silencio ni las políticas de notificación, y no guardes una política habilitada: mientras no se hayan detenido las réplicas anteriores, una réplica de v1.16 puede enviar dos veces una notificación retenida si la política cambia durante el envío. Si un pod antiguo se queda en estado de terminación, confirma que su proceso ha terminado antes de forzar su eliminación. Si configuraste `DC_NOTIFICATION_ROLLOUT` en `functionalAreas.notification-management.extraEnv`, elimina esa entrada antes de actualizar: el chart ahora se niega a renderizarse con ella. Un pod de `notification-management` iniciado fuera del chart debe fijar `DC_NOTIFICATION_ROLLOUT=Recreate` para arrancar; inícialo solo cuando se hayan detenido todos los pods de la versión anterior.
- **Si la actualización a v1.17 se interrumpe, recupérala hacia delante.** No hay vuelta atrás: una vez que v1.17 ha migrado una base de datos, los pods de v1.16 no deben volver a ejecutarse contra ella. No ejecutes `helm rollback` ni actualices con `--atomic`, que revierte si algo falla; una reversión puede restaurar además la configuración de despliegue anterior cuando la base de datos ya puede haber cambiado. Si el despliegue falló o se estancó, corrige la causa y vuelve a ejecutar `dcctl upgrade` (en una instalación solo con el chart, vuelve a ejecutar `helm upgrade` sin `--atomic`). Si `dcctl` se niega porque la release de Helm quedó pendiente, sigue las instrucciones de **Una release de Helm que quedó pendiente se recupera hacia delante, nunca con una reversión** al final de esta sección.
- **Gravedad de las alarmas después de la actualización.** Los procesos actualizados comprueban por lotes la gravedad actual cuando corresponde un escalamiento, aunque coincidan los valores almacenados. Una resolución confirmada detiene los recordatorios. Si el servicio de alarmas no puede dar una respuesta utilizable, los recordatorios usan la gravedad almacenada, con el intervalo habitual y el límite de escalamientos de la política (`maxEscalations`), y la siguiente comprobación solo se hace cuando corresponde otro escalamiento; una alarma que ya alcanzó su límite puede no volver a comprobarse. El contador `unverified_escalations_total` distingue las decisiones de las reservas de envío realizadas e indica si la consulta no estaba disponible, si faltaba la alarma o si la respuesta no era válida. Los pods actualizados respetan los envíos en curso y, si una alarma se resuelve mientras se registra su primera notificación, los destinatarios reciben el aviso de resolución si la política lo permite.
- **Revise los puertos de las URL de MCP antes de actualizar.** Si `resourceUrl` o `issuerUrl` especifica un puerto, debe estar entre 1 y 65535 para que MCP se inicie. MCP ahora rechaza los resultados de envío de propuestas pendientes o existentes sin token de propuesta guardado, las consultas que devuelven un token distinto y las páginas de propuestas a las que les falta la lista de resultados o el total de registros. La herramienta de recuentos de configuración conserva los errores de resolución y solo indica que la versión de automatización es anterior cuando la validación del esquema rechaza el campo.
- **Cambios de miembros y roles.** Hasta que se actualicen todos los pods de user-management, evita editar a la vez los datos de un miembro y los permisos de sus roles. Ahora los cambios de operadores y administradores del inquilino sobre un mismo miembro se aplican de uno en uno. Antes de guardar, el servicio vuelve a comprobar la pertenencia actual al inquilino y qué roles puedes asignar. Si otro cambio simultáneo invalida tu solicitud, vuelve a cargar los datos del miembro y revisa sus roles y su ámbito de acceso antes de reintentar la operación.
- **Migraciones de bases de datos.** Si un servicio ejecuta migraciones al arrancar y su grupo de conexiones tiene `maxOpenConnections` en `1`, aumenta el valor a `2` como mínimo o usa `0` para aplicar el valor predeterminado antes de actualizar. Ahora el servicio indica un error de configuración en lugar de quedarse bloqueado al arrancar. El bloqueo de migración necesita una conexión y las sentencias de migración necesitan otra.
- **Las revisiones de inquilinos y niveles son opacas.** Devuelve sin cambios el `revision` que entregó GraphQL. Los pods actualizados ahora detectan una edición intermedia hecha por un pod anterior aunque esa edición no modifique el contador de revisión de la base de datos, y rechazan la escritura obsoleta con `CONFLICT`. Sigue evitando las ediciones simultáneas de inquilinos y niveles mientras dura la actualización progresiva. Hasta que se actualicen todos los pods de user-management, la consola reintenta una edición sin su revisión cuando le responde un pod anterior, por lo que una edición simultánea del mismo inquilino o nivel puede sobrescribirse sin `CONFLICT`.
- **Uso diario de IA y conectores (versión preliminar).** Los operadores con `usage:read` pueden
  consultar `tenantInferenceUsage` y `tenantConnectorUsage` en las respectivas API de administración
  con un token de identidad. Los recuentos son límites inferiores por fecha de registro en UTC,
  incluso los días con valor cero. Si falta una consulta o un punto de acceso durante una actualización
  gradual, los datos correspondientes no están disponibles.
- **Mensajes descendentes LoRaWAN confirmados.** Un pod de outbound-connectors de v1.17 guarda el acuse de recibo del dispositivo o la confirmación de que el mensaje se descartó antes de transmitirse (`NOT_DELIVERED`) para poder reintentar la publicación del resultado. Los pods anteriores no pueden marcar como agotado el tiempo de espera de un resultado guardado así. Mantén en ejecución los pods actualizados para completar los reintentos. Si un pod de v1.16 procesó el informe y falló la publicación, consulta los registros del servidor de red antes de reenviar el comando.
- **Cambios en los conectores.** Hasta que se actualicen todos los pods de outbound-connectors, evita cambiar el nombre de un conector y eliminarlo a la vez. Al cambiar el nombre de un conector publicado en v1.17, se protegen su historial y sus credenciales frente a una eliminación desde v1.16. Si la eliminación indica un conflicto, actualiza la lista y verifica el conector antes de volver a intentarlo.
- **Tablas de notificaciones de alarma.** La actualización guarda por separado el fin de la retención y el vencimiento de la reserva de entrega. También registra el orden de los cambios de severidad, el ciclo de alarma al que corresponden y si queda pendiente verificar la severidad.
- **Almacenamiento de cambios masivos.** La actualización añade el seguimiento de las revisiones del plan, las solicitudes de control y sus veredictos, y los límites de ritmo de envío. Las líneas anonimizadas omiten el veredicto de control, incluidas las que ya estaban anonimizadas antes de la actualización.
- **Revisiones de inquilinos y niveles.** La actualización añade en el servidor el seguimiento de revisiones de las ediciones de inquilinos y niveles. Los registros existentes, y los que creen los pods anteriores durante el despliegue, reciben automáticamente una revisión inicial.
- **Índice de uso de comandos.** La entrega de comandos crea un índice sobre los contadores diarios de uso mientras se siguen admitiendo comandos. Si una creación interrumpida deja un índice no válido, al ejecutar de nuevo la migración se elimina y se reconstruye.
- **Tablas de control de admisión.** La actualización añade tablas para el historial de activación, los cambios pendientes de activación y los límites de las acciones de control. La admisión se mantiene en modo `SHADOW`.
- **Decisiones de reconocimiento delegado de alarmas.** La actualización almacena la decisión final de cada propuesta revisada por separado de su comprobante original.
- **Almacenamiento de la planificación de cambios masivos.** La gestión de dispositivos añade a los cambios masivos una especificación de planificación, un punto de verificación y una marca de limpieza pendiente. Los planes existentes conservan su comportamiento anterior, y esta migración no activa la ejecución por instantánea.
- **Almacenamiento del proveedor de flota.** La actualización añade el registro de los intentos de entrega de cada envío de una operación. La ejecución de operaciones sigue sin estar disponible en esta versión.
- **Tablas de conectores salientes.** La actualización añade un contador de tramas para las confirmaciones de LoRaWAN, un índice para los reintentos y una reserva temporal para los mensajes de bajada cuyo envío se descartó antes de la transmisión. Una nueva referencia vincula el cambio de nombre de un conector con una versión concreta.
- **Almacenamiento del uso.** La actualización añade almacenamiento para los inventarios diarios de dispositivos, los cierres de inventario completados y los totales de uso importados, así como para los recuentos de comandos aceptados. El procesamiento del uso de comandos registra su avance para poder reanudarse después de una interrupción.
- **Nombres de host de los servicios.** Antes de actualizar, sustituye cualquier nombre de host de un servicio de infraestructura que contenga solo espacios en blanco por el nombre correcto. Ese valor ahora se considera un punto de conexión ausente, por lo que un servicio que lo necesite puede negarse a iniciarse o mantener desactivada la función que depende de él. Esto incluye la ingesta de LwM2M y Sparkplug.
- **Dispositivos registrados y comandos aceptados en el uso por inquilino.** La consulta de operaciones `tenantEventUsage` ahora puede devolver `registeredDevices`, el total al cierre del día UTC, que incluye los dispositivos que no envían eventos y los deshabilitados, y `commandsAccepted`, los comandos admitidos ese día UTC. Un lote cuenta un comando por dispositivo admitido. Una repetición idempotente o un intento de entrega no suma. Después de actualizar todos los pods que atienden solicitudes, usa `dcctl usage export --include-dimensions` para añadir ambos campos al CSV o JSON, después de las columnas de `--include-admissions` si se usan las dos opciones. Los días sin datos aparecen como campos vacíos en CSV o como `null` en JSON. Los ceros medidos aparecen como `0`. El total de dispositivos requiere una instantánea verificada a medianoche. Si se pierde el corte, ese día queda sin datos. Los totales de comandos empiezan el primer día medido en su totalidad. `complete=true` sigue indicando que las 24 agregaciones horarias de eventos están cerradas. Se excluyen los eventos almacenados después del cierre de su hora. La purga del inquilino borra estos datos junto con el uso de eventos.
- **Límites por nivel de las instantáneas de flota durante el despliegue.** Espere a que terminen los despliegues de user-management y del frontend antes de editar los cinco nuevos límites por nivel (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` y `fleetAttemptsPerSecond`) y, después, vuelva a cargar las pestañas de la consola abiertas antes o durante la actualización. Un pod de v1.16 rechaza cualquier `config` enviado que contenga alguna de estas claves, aunque su valor no haya cambiado; si ocurre, vuelva a cargar el nivel tras el despliegue y reintente. Una edición de un nivel existente guardada por un pod de v1.16 conserva los últimos valores de estos cinco límites, incluidos los que haya eliminado. Una pestaña de la consola abierta antes de la actualización aún puede enviar su configuración antigua a un pod de v1.17, que la sustituye por completo, y un guardado de v1.16 simultáneo con la eliminación de un nivel puede volver a crear ese nivel con sus límites antiguos. No elimine niveles hasta que termine el despliegue.
- **Edición de inquilinos y niveles.** Evite los cambios simultáneos en un mismo inquilino o nivel hasta que terminen los despliegues de user-management y del frontend. Después, recargue todas las pestañas de la consola que estaban abiertas antes o durante la actualización y vuelva a abrir el inquilino o el nivel que esté editando. Un pod de v1.16 puede escribir una fila desactualizada, y un registro cargado desde un pod anterior carece de la revisión necesaria para detectar un guardado en conflicto, por lo que una pestaña antigua puede reenviar campos sin cambios, incluso al cambiar solo el nombre de un inquilino.
- **`dcctl upgrade` conserva la configuración de los perfiles de rendimiento.** Quitar las variables de arranque ya no elimina `pg_stat_statements` del almacén de eventos ni reinicia PostgreSQL por ese cambio. Al terminar las mediciones, establece explícitamente `TF_VAR_timescale_statement_stats=false`, `TF_VAR_nats_profiling_port=0` y `TF_VAR_nats_profiling_block_rate=0` al actualizar. El perfilador del bróker no requiere autenticación. Las actualizaciones también conservan los recursos del bróker, la compresión de rutas, los ajustes del almacén de eventos y los horarios de las copias de seguridad. Para cambiar un ajuste, indica el nuevo valor en el entorno o en los archivos de variables de la instancia.
- **Recuentos de admisiones en `dcctl usage export` (versión preliminar).** Añade
  `--include-admissions ai`, `--include-admissions connectors` o `--include-admissions ai,connectors`
  para incluir los recuentos diarios por fecha de registro en UTC. Cada recuento tiene la calidad
  `LOWER_BOUND` (límite inferior), incluso cuando `complete` es verdadero para los eventos.
  Cada servicio seleccionado requiere `usage:read`. Si un informe solicitado no está disponible
  durante una actualización, la exportación falla sin publicar datos. La salida predeterminada
  en CSV y JSON se mantiene sin cambios.
- **Medición del uso tras la actualización.** El recuento diario de dispositivos puede retrasar brevemente las escrituras en el registro en torno a la medianoche UTC. Si se pasa la hora de corte, el total de dispositivos al cierre de ese día queda sin determinar. El cierre del recuento de comandos aceptados también puede retrasar brevemente las escrituras de comandos. Ambas tareas tienen un límite de tiempo.
- **Revise el emisor de OAuth antes de actualizar.** Si configura `auth.issuerUrl`, incluya un nombre de host o una dirección IP. Omita el puerto o indique un valor entre 1 y 65535. La gestión de usuarios ahora rechaza los valores no válidos al arrancar.
- **Eliminación de inquilinos.** Si otra pasada de purga encuentra datos tardíos, el token del inquilino sigue reservado durante los nuevos plazos de espera. Espere a que termine la purga antes de eliminar el nivel del inquilino.
- **Inicio de sesión único.** Las ediciones simultáneas de las asignaciones de grupos del mismo inquilino en una conexión ahora reemplazan el conjunto completo. Evite las ediciones simultáneas hasta que se hayan actualizado todos los pods de gestión de usuarios.
- **Una release de Helm que quedó pendiente se recupera hacia delante, nunca con una reversión.** Esto sustituye la indicación anterior de revertir una release pendiente con `helm rollback`: no ejecutes `helm rollback` ni uses `--atomic` ante una actualización bloqueada, en ninguna versión. Desde v1.17, una reversión puede restaurar la configuración de despliegue anterior de `notification-management` cuando la base de datos ya puede haber cambiado. `dcctl upgrade`, `dcctl enable-area` y `dcctl disable-area` rechazan una release que quedó en `pending-upgrade`, `pending-install` o `pending-rollback` al inicio, antes de modificar nada, y lo comprueban de nuevo una vez que tienen el bloqueo del clúster. Un rechazo en esa segunda comprobación no cambia nada en el clúster, pero para entonces una actualización puede haber planificado la infraestructura, y el mensaje indica los archivos locales que esa planificación puede haber reescrito. Para recuperarla, asegúrate primero de que ninguna otra ejecución de `dcctl` esté aplicando la release. Si la ejecución anterior se abandonó, elimina el registro de la revisión atascada, el Secret `sh.helm.release.v1.<release>.v<revision>` en el namespace que indica el mensaje, a través del contexto de kube en el que se ejecuta la instancia. Así se conserva la última revisión desplegada, si existe. El mensaje imprime el comando exacto `kubectl --context=... delete secret` solo cuando todas sus partes contienen únicamente letras ASCII, dígitos y `-`, `_`, `.`, `:` o `@`, que los shells habituales (shells POSIX, Git Bash, PowerShell) transmiten sin cambios. En caso contrario, por ejemplo con un contexto que contiene `/`, como un ARN de EKS, nombra el Secret con palabras y no imprime ningún comando. Después, corrige lo que detuvo la ejecución anterior y vuelve a ejecutar el mismo comando de `dcctl` con los mismos argumentos y opciones.

#### Novedades de v1.17.0 {#v1170-whats-new}

- **Acceso a proveedores de IA.** Si dos solicitudes conceden al mismo tiempo acceso al mismo proveedor de IA a un inquilino o nivel, ahora ambas se completan correctamente. Si dos solicitudes revocan el mismo acceso, solo la que lo retira devuelve `true`.
- **Recuentos de configuración de automatización.** Se descartan los resultados si el inquilino pasa a estar inactivo mientras se espera un bloqueo. Las instantáneas cuyos recuentos por perfil contradicen los totales del grupo se marcan como `MALFORMED_SNAPSHOT`.
- **Recuentos de configuración de una intención.** Si una actualización pierde su concesión temporal o esta caduca mientras espera un bloqueo de la base de datos, Automatización descarta el resultado y conserva la instantánea anterior, si la hay.
- **Activación y desactivación masiva de dispositivos.** Al desactivar un dispositivo, se pone en cola una solicitud para cerrar su sesión. La línea puede indicar `SERVER_APPLIED` aunque la desconexión siga pendiente. Al reactivarlo, se vuelve a publicar su configuración más reciente.
- **Al desactivar la versión preliminar de pertenencia a grupos estáticos.** Una vez desactivada en todos los pods, las operaciones en bloque de pertenencia a grupos no pueden iniciarse, reanudarse ni aplicar más cambios. Usa `abortBulkChange` para liberar los cupos de ejecución que ocupan las operaciones en curso o en pausa. Se conservan los cambios ya aplicados. Los planes sin iniciar siguen caducando y se mantienen las reglas de retención habituales.
- **Cómo deshacer cambios masivos.** La reversión masiva solo admite cambios `config.set` creados a partir de una lista explícita de dispositivos; no está disponible para `facets.set`, `devices.setEnabled`, `groups.membership` ni los cambios basados en instantáneas. Para deshacer un cambio aplicado, envía una nueva operación que restablezca el estado anterior del dispositivo, la pertenencia al grupo, la faceta o el valor de configuración.
- **Plazos de los cambios masivos.** Si el servicio no puede interpretar los datos de confirmación de una línea, la deja pendiente para volver a comprobarla. Las demás líneas se siguen procesando a medida que vencen sus plazos.
- **`@devicechain/client`.** Usa la nueva área `outbound-connectors/admin` para consultar el uso de los conectores. Utiliza el token de identidad de forma predeterminada. Para detener las solicitudes tras cerrar sesión o cambiar de inquilino, proporciona la función opcional `RequestOptions.ownsSession` y haz que devuelva `true` solo mientras la sesión original siga siendo la actual. El cliente la consulta antes de cada envío, incluidos el descubrimiento del esquema y los reintentos tras un HTTP 401. Si devuelve `false`, se cancela ese envío con el error `session changed`.
- **Preparación del control de comandos.** Si los comandos activos de un mismo dispositivo discrepan sobre qué controles se aplican, la comprobación de disponibilidad indica que los veredictos están desactualizados. Los controles siguen sin aplicarse de forma obligatoria.
- **Entrega de comandos.** Los dispositivos que confirman por HTTP la recepción de un comando bidireccional ya no vuelven a recibirlo cuando su último evento llegó por LwM2M. Una vez actualizados todos los pods de command-delivery, cancelar un lote mientras falla un intento de entrega o un dispositivo está inaccesible también mantiene los comandos afectados fuera de la cola de entrega.
- **La entrega de comandos rechaza identidades de dispositivo incoherentes.** Cuando la gestión de dispositivos responde a una consulta de identidad con un token de dispositivo que no se pidió, o con el mismo token dos veces, la entrega de comandos rechaza toda la respuesta en lugar de usar una parte. Así, los envíos de comandos individuales y por lotes y la reconciliación de comandos retenidos no actúan sobre información de dispositivos incoherente: el comando se rechaza o se reintenta en lugar de enviarse al dispositivo equivocado.
- **Propuestas de comandos.** El total y la lista de propuestas de comandos de cada página ahora reflejan el mismo instante, aunque llegue otra propuesta mientras se carga la página.
- **Entrega de comandos.** Si el transporte confirma el envío antes de que venza el plazo para recibir el acuse del bróker, el comando permanece en estado `SENT` y puede recibir la respuesta del dispositivo. El vencimiento del plazo ya no provoca un envío duplicado ni marca el comando como no entregado.
- **Consulta de comandos.** El control de admisión sigue en modo `SHADOW` en v1.17. Sigue usando el proceso habitual de consulta y confirmación. El nuevo comportamiento de las comprobaciones de admisión está inactivo en esta versión. Limita cada consulta a los comandos pendientes al iniciar la búsqueda y devuelve los ya reservados aunque una reserva posterior falle o se aplace.
- **Comandos aceptados en el uso diario.** Tras un período sin consultas de uso, el servicio de entrega de comandos se pone al día por lotes. Los días ya finalizados siguen disponibles durante el proceso. Si falta un día reciente, repite la consulta para continuar.
- **Eliminación simultánea de un conector.** Si dos solicitudes eliminan el mismo conector, la segunda puede completarse sin hacer más cambios. Si otro conector ya utiliza el mismo token, la segunda solicitud devuelve un conflicto.
- **Consola.** Si selecciona otro inquilino antes de que termine el cambio, solo se aplica su última selección. Durante una actualización gradual, cambiar de inquilino o cerrar la sesión también cancela el reintento de guardar una regla que esperaba la renovación del token.
- **Consola.** Durante una actualización gradual, la consola deja de intentar guardar una regla si cambia de inquilino o cierra la sesión. Si cierra la sesión mientras cambia de inquilino, la sesión permanece cerrada aunque el cambio termine más tarde.
- **Preparación del control de comandos.** Los tiempos de espera agotados repetidamente al comprobar un tipo de comando en cola ya no impiden que command-delivery actualice los veredictos de control de los demás tipos de comandos en cola del inquilino, de modo que la evidencia de preparación del control de esos tipos se mantiene al día. La aplicación obligatoria sigue desactivada.
- **Vista previa del control de admisión.** La consulta de preparación del inquilino indica `prepared` y `active` por separado. El campo existente `ready` devuelve el mismo valor que `prepared`. Los datos de cada proceso de escritura ahora incluyen `writerProtocol`, `canEnforce` y `transports`. El censo completo es opcional para actualizar. Los procesos de escritura de esta versión siguen indicando que la aplicación de la política no está disponible, así que un censo completo por sí solo no basta para que el inquilino esté preparado. La aplicación de la política permanece desactivada y `active` sigue en falso.
- **Uso compartido de paneles.** Si se elimina un panel y otro reutiliza su token mientras se valida una solicitud para compartirlo, la solicitud ahora devuelve `NOT_FOUND`. El nuevo panel conserva sus destinatarios y enlaces compartidos.
- **La ayuda de `dcctl` ahora muestra las opciones booleanas como `--flag[=true|false]`.** Como antes, `--flag` equivale a `--flag=true`. Use `--flag=false` para desactivar la opción. Los comandos y scripts existentes siguen funcionando.
- **Estado de eliminación de inquilinos en `dcctl`.** Si el servidor devuelve un valor vacío de `purgeEpoch` para un inquilino en proceso de eliminación, `dcctl tenant-deletion status` ahora devuelve un error en lugar de mostrar la eliminación de un inquilino anterior.
- **Límites del reconocimiento delegado de alarmas.** Cada propuesta puede incluir hasta 100 alarmas y cada miembro puede enviar hasta 10 propuestas por hora con la misma membresía. Consulta el vencimiento en el comprobante y completa la revisión antes de esa hora. La propuesta caduca como máximo una hora después del envío.
- **Comprobantes de reconocimiento delegado.** Si pierdes el acceso a una sola de las alarmas incluidas en la propuesta, el comprobante indica `targetsWithheld=true` y devuelve `null` en `requestId`, `rationale` y `digest`.
- **Reconocimiento delegado de alarmas (versión preliminar).** Si pierdes la respuesta o sigues esperándola, repite la misma solicitud en la misma sesión con el identificador de solicitud y el resumen de la vista previa originales. Si aún tienes permiso para enviar propuestas, el reintento devuelve el comprobante original aunque después del envío se reactive una alarma o un dispositivo cambie de cliente. El comprobante solo muestra las alarmas que aún puedes ver. Si pierdes el permiso `location:read`, renueva tu token de acceso para seguir revisando alarmas que no revelen una ubicación.
- **Editor de roles del inquilino.** La consola solo muestra marcados los permisos de reconocimiento delegado de alarmas que se hayan concedido explícitamente, incluso en roles con `*`. Al desactivar la versión preliminar, puedes seguir viendo y quitando los permisos existentes. No puedes volver a concederlos mientras esté desactivada.
- **Ejecuciones simultáneas de `dcctl destroy`.** Cuando dos ejecuciones en la misma máquina apuntan a la misma instancia, la que no obtiene el bloqueo del clúster ya no borra el marcador local de la otra. Si el desmantelamiento se interrumpe, el marcador sigue impidiendo la inicialización y la actualización.
- **El plan de decodificación recordado de un dispositivo nunca se sirve pasado su límite de
  antigüedad.** Cuando no se puede consultar a device-management, las fuentes de eventos siguen
  sirviendo el último plan de decodificación autenticado de un dispositivo durante un tiempo
  limitado. Un plan que cruzaba ese límite mientras se consultaba a device-management se seguía
  sirviendo; ahora el límite se evalúa en el momento de responder.
- **Alarmas de dispositivos.** Si se elimina un dispositivo mientras una regla genera una alarma, ya no queda una alarma activa para el dispositivo eliminado. La corrección surte pleno efecto una vez actualizadas todas las réplicas de device-management.
- **Reutilización de un token de dispositivo.** Los pods de device-state actualizados aplican una eliminación tardía solo al registro de dispositivo que indica, de modo que un dispositivo de reemplazo que reutiliza el token conserva su estado actual, sus lecturas y su ubicación. Durante una actualización gradual, un pod anterior todavía puede aplicar la eliminación al dispositivo de reemplazo hasta que se sustituya.
- **Conciliación del estado del dispositivo.** El servicio conserva los registros de la página afectada si una consulta de conciliación devuelve un token de dispositivo inesperado o duplicado.
- **Estado de los dispositivos.** Si un dispositivo cambia de propietario antes de enviar su primer informe, el estado de los dispositivos no registra ese cambio. El dispositivo aparece primero con los propietarios que trae su primer informe. Hasta que la siguiente comprobación de propiedad los corrija, esos propietarios, incluso uno anterior, pueden ver el estado, las lecturas y la ubicación del dispositivo. La comprobación se ejecuta cada diez minutos si la conciliación de propiedad está configurada, y un cambio simultáneo o una consulta fallida pueden aplazar la corrección a una pasada posterior. Las versiones anteriores se comportan igual. Los pods de la versión anterior que siguen en ejecución durante una actualización gradual leen y escriben estos dispositivos con normalidad.
- **Estado de los dispositivos.** Si un pod se detiene durante una interrupción de la base de datos al procesar la última entrega de un cambio de propietario, el pod que lo sustituye puede recuperar el cambio del bróker cuando el registro de recuperación está disponible. El propietario anterior pierde entonces el acceso sin esperar a que el dispositivo vuelva a informar. El servicio también rechaza los identificadores de registro de dispositivo fuera del intervalo admitido antes de actualizar las lecturas almacenadas.
- **Propiedad de los dispositivos.** Las actualizaciones tardías de propiedad respetan las transferencias confirmadas y solo se aplican al dispositivo que indican, de modo que las lecturas actuales permanecen asociadas al dispositivo correcto y el propietario de un dispositivo de reemplazo solo ve las lecturas de ese dispositivo. Durante una actualización gradual, un cambio de propietario por sí solo ya no hace que un dispositivo aparezca como inactivo.
- **Mensajes de bajada confirmados de LoRaWAN.** En cada ronda de reintentos, el servicio procesa primero las confirmaciones de los dispositivos que ya tiene registradas y luego comprueba qué comandos han agotado el tiempo de espera.
- **Historial de eventos.** Al eliminar una entidad, ahora se quitan los enlaces obsoletos a eventos anteriores incluso si una escritura simultánea de eventos termina después de la limpieza inicial.
- **El procesamiento de eventos se reanuda tras reiniciar el flujo.** Si falla la reconstrucción del consumidor tras volver a crear el flujo, el siguiente líder lo reintenta para que los eventos nuevos puedan activar reglas sin esperar a que el flujo alcance su posición anterior. Si el líder pierde su concesión al publicar la última detección, deja el punto de control en manos de su sucesor.
- **Menor consumo de memoria al iniciar el procesamiento de eventos.** Las flotas grandes usan menos memoria durante el arranque y los cambios de líder. El servicio lee los dispositivos uno a uno y solo consulta el ciclo de vida de los que tienen estado de detección.
- **Reparaciones automáticas en el procesamiento de eventos.** Si una reparación falla a mitad de camino, el motor de reglas en ejecución aplica los cambios ya guardados en la lista de dispositivos y los valores de los umbrales. Reintenta cargar los cambios y las eliminaciones de reglas pendientes sin sustituir una versión activa más reciente del perfil. Cuando la reparación detecta que se eliminó un dispositivo, borra su estado de detección para que otro dispositivo con el mismo token pueda volver a activar alarmas.
- **Chart del gestor de flota.** Si generas los manifiestos directamente con el chart `devicechain-fleet`, debes indicar `image.tag` aunque hayas definido `image.digest`. También puedes ajustar `image.registry`, `image.pullPolicy`, `imagePullSecrets`, `resources.requests` y `resources.limits`.
- **Instalación del gestor de flota (vista previa).** `dcctl fleet-manager install --kube-context <context>` instala el gestor de flota en un clúster de gestión a partir del chart `devicechain-fleet` incluido en `dcctl`: la definición `FleetManager`, el único registro `FleetManager` del clúster y una réplica de la imagen del operador de esta versión, fijada por digest, que observa ese registro y nada más. Se ejecuta con una cuenta de servicio del clúster de gestión con acceso de solo lectura a los recursos `FleetManager`; no necesita credenciales de las instancias gestionadas, no modifica ninguna instancia y no ejecuta operaciones de flota. Ejecutarlo de nuevo actualiza la misma release; `dcctl fleet-manager uninstall --kube-context <context> --yes` lo elimina y conserva la definición y el namespace. Si elegiste otro espacio de nombres al instalarlo, indica el mismo con `--namespace <namespace>` al desinstalarlo. En esta versión el chart no se publica en un registro de charts. Los clústeres de instancias y el operador que gestiona `dcctl install` no cambian. Consulta [Gestor de flota](./fleet-manager.md).
- **Opciones de instalación del gestor de flota.** Añade `--dry-run` para comprobar el clúster y generar los manifiestos sin aplicar cambios. Elige el espacio de nombres con `--namespace` y un registro alternativo con `--registry`. Para seleccionar la imagen del operador, indica la etiqueta de versión con `--image-tag`. Puedes fijar esa imagen por su resumen criptográfico con `--image-digest`.
- **Cambios masivos a partir de instantáneas (vista previa).** El esquema GraphQL incorpora `snapshotToken`, `snapshotKeys` y `snapshotWaves` a la entrada de `createBulkChange`; un cambio basado en una instantánea envía una lista `deviceTokens` vacía. La consulta de capacidades de instantáneas mediante `bulkChangeSnapshotCapabilities` sigue en vista previa (Preview), y el contrato de revisión ahora admite hasta 16 claves de configuración. Durante una actualización gradual, los pods de v1.16 devuelven `contractVersion: 1` y `maxKeys: 1`, mientras que los de v1.17 devuelven `contractVersion: 2` y `maxKeys: 16`. Salvo que la vista previa a escala de flota descrita a continuación esté activada y en vigor en la réplica que responde, esa réplica devuelve `maxTargets: 256` y `startActivated: false`, y los tokens de los dispositivos se siguen indicando de forma explícita. Desde v1.16, `createFleetTargetSnapshot` permite capturar hasta 100.000 dispositivos sin activar ninguna opción; la opción de v1.17 solo controla la creación y la ejecución de cambios masivos a partir de esa instantánea.
- **Cambios masivos a escala de flota (vista previa).** En una instalación de prueba, añade `fleetSnapshotScalePreview.enabled: true` (por defecto `false`) a tu archivo de valores y aplícalo con `dcctl upgrade --values`; el archivo sustituye los valores registrados en la instancia, así que incluye en él los demás valores registrados. El nivel del inquilino debe permitir el tamaño solicitado, hasta 100.000 dispositivos: sin límites en el nivel, un cambio por instantánea se limita a 10.000 dispositivos, 20.000 líneas pendientes de envío y 50 intentos por segundo, así que primero aumenta `fleetTargetsPerOperation` y `fleetUnpostedLines` (y `fleetAttemptsPerSecond` para enviar más rápido). Cada réplica de device-management con la opción activada recibe permiso de solo lectura para listar los pods de su espacio de nombres. Durante 30 segundos, las comprobaciones deben indicar que todas las réplicas de device-management ejecutan la misma imagen con la opción activada. Hasta entonces, `bulkChangeSnapshotCapabilities.startActivated` sigue siendo falso en esa réplica y esta no envía cambios masivos, ni siquiera los de listas explícitas. La vista previa solo se abre cuando el entorno de ejecución de contenedores informa un digest de registro (`…@sha256:…`) para la imagen de device-management; una imagen cargada en los nodos sin él la mantiene cerrada. Después de activarla, comprueba que `startActivated` pase a ser verdadero o vuelve a desactivar la vista previa.
- **Ritmo de envío: v1.17 no garantiza rendimiento para 100.000 dispositivos.** Esta versión no certifica el rendimiento de los cambios masivos a escala de flota; los ofrece como vista previa opcional con el ritmo medido hasta ahora. Por defecto se solicitan 10 intentos por segundo, o menos si el nivel lo exige. Con tasas mayores, los clústeres de prueba enviaron unas 60–130 líneas por segundo para un solo cambio (13–28 minutos para 100.000 dispositivos), según el clúster y la carga de telemetría. En un clúster de una réplica que recibía 1.500 eventos por segundo, el percentil 99 del tiempo de confirmación de publicación MQTT pasó de 16,4 ms a 27,6 ms (+68 %) durante el envío. Está previsto un objetivo de 300 líneas por segundo para v1.18.
- **Antes de desactivar la vista previa, deja que terminen los cambios masivos.** Deja de enviar solicitudes nuevas, espera a que finalicen los cambios pendientes o cancélalos y espera a que terminen los envíos en curso. Durante una activación o desactivación gradual, algunas réplicas pueden aplicar brevemente las reglas de ritmo originales mientras otras aplican las de escala de flota. Un envío en curso puede confirmarse en la base de datos después de que el censo de pods retire la activación. El censo no detecta los procesos que sobreviven a la eliminación forzada de su pod. Comprueba que no quede ninguno antes de activar la vista previa. Mientras esté activa, solo debes forzar la eliminación de un pod de device-management si su proceso se ha detenido o se ha bloqueado su acceso a la base de datos hasta que se detenga. Con la vista previa desactivada, los límites de cambios masivos de cada inquilino solo cuentan las listas explícitas de dispositivos, de modo que el trabajo de instantáneas pendiente no bloquea nuevos cambios con listas explícitas; los límites de toda la instancia siguen contándolo todo. Durante esa activación o desactivación gradual, una réplica con la vista previa activada y otra con ella desactivada pueden responder de forma distinta a la misma solicitud de creación.
- **Límites de instantáneas de flota (vista previa).** Una vez terminados los despliegues de user-management y del frontend, y recargadas las pestañas de la consola abiertas antes, los operadores pueden fijar por nivel los límites de destinos por operación, líneas pendientes de envío, líneas en espera de evidencia, líneas conservadas e intentos de envío por segundo. Los nuevos campos de `tenantGovernance` devuelven null para los límites omitidos. Por sí solos, estos límites no habilitan los cambios masivos a partir de instantáneas, que requieren activar la vista previa a escala de flota, ni modifican los límites de las listas explícitas de dispositivos.
- **Límites por nivel para las instantáneas.** El máximo es de 100 000 para cada uno de los ajustes `fleetTargetsPerOperation`, `fleetUnpostedLines` y `fleetEvidenceOpenLines`, de 500 000 para `fleetRetainedLines` y de 400 para `fleetAttemptsPerSecond`.
- **Relaciones de grupo.** El servicio ahora coordina las altas y bajas de relaciones con la eliminación de grupos. Si el grupo o el dispositivo ya se ha eliminado, la creación de la relación falla para evitar referencias a entidades que ya no existen.
- **Notificaciones de alarma retenidas.** Al finalizar la retención, si falla el registro de un reintento para una política, el servicio sigue anotando las entregas correctas de las demás. Así se evita reenviar esas notificaciones al vencer la reserva de entrega.
- **Recordatorios de alarmas.** Si la gravedad disminuye mientras la primera notificación está retenida, los recordatorios posteriores usan la gravedad menor. Si la gravedad cambia durante la programación de un recordatorio, este espera hasta la siguiente pasada. Las políticas que comparten una alarma conservan sus reintentos cuando se omiten todos sus destinos aptos.
- **Mensajes entrantes de integraciones.** Cuando se rechaza una credencial de integración, una consulta pendiente ya no puede volver a guardar en caché un plan de decodificación obsoleto y afectar al enrutamiento de mensajes posteriores o al número de lecturas que se descuentan de la cuota del inquilino.
- **Solicitudes de integración.** Cuando una consulta de dispositivo detecta que una integración está deshabilitada, las comprobaciones de autenticación pendientes para el mismo token ahora devuelven HTTP 403 en lugar de 401. Rotar el token de una integración ya no borra los planes de decodificación en caché ni interrumpe su actualización para otras integraciones del mismo inquilino.
- **Solicitudes de integración.** Cuando el servicio de gestión de dispositivos rechaza una credencial, una comprobación de autenticación pendiente ya no puede volver a guardarla en caché. Si falla la consulta del decodificador cuando el plan almacenado en caché ya ha alcanzado el límite de 15 minutos, el remitente recibe HTTP 503 y puede volver a intentarlo.
- **Revocaciones, cambios de jerarquía y ediciones de roles a gran escala.** La revocación de los dispositivos de un perfil de aprovisionamiento, la desactivación de un ancla de confianza, el traslado de un activo con muchos hijos directos bajo un nuevo padre y el cambio de las autoridades de un rol de inquilino o de un miembro o rol en un inquilino grande ahora procesan los conjuntos grandes por lotes. Estas operaciones ya no fallan cuando afectan a más de 65.535 dispositivos, hijos directos o miembros; antes fallaban sin cambiar nada.
- **Preparación para la admisión de control.** La comprobación administrativa ya reconoce que el registro de cambios masivos admite las reservas de control. La admisión sigue en modo SHADOW. Las retenciones siguen registrando qué acciones se habrían rechazado y los cambios masivos existentes siguen ejecutándose.
- La herramienta `get_proposal` de MCP ahora indica un error si el servicio de gestión de dispositivos o de entrega de comandos no devuelve una propuesta u omite su token. Antes, la consulta podía parecer exitosa aunque la propuesta estuviera vacía.
- **Agregados por minuto.** Los nuevos bloques abarcan siete días en lugar de 70, lo que permite liberar espacio en disco antes. Los bloques existentes conservan su duración original.
- **Notificaciones de alarmas.** Una reducción de gravedad del ciclo anterior que llega con retraso ya no impide el escalamiento cuando la alarma vuelve a activarse. El servicio deja de reintentar el envío de notificaciones en cuanto detecta que se ha eliminado el inquilino.
- **Notificaciones de alarma.** Los cambios de gravedad tardíos ya no redirigen los recordatorios a una ruta obsoleta. Si un canal agota el tiempo de espera, otra notificación retenida ya no pierde un reintento cuando no se intentó ningún envío. Una vez actualizados todos los pods de notification-management, editar el horario de silencio respeta los envíos en curso. Las notificaciones retenidas por versiones anteriores pueden esperar hasta su hora de envío original.
- **Estado del despliegue.** El operador vuelve a evaluar `RolloutComplete` cuando solo cambia el resumen criptográfico del índice de imágenes en la especificación de un Pod. Si el operador no puede leer un Node, solo vuelve a intentarlo al cabo de 30 segundos si necesita conocer su plataforma para verificar la imagen en ejecución.
- **Actualizaciones de dispositivos.** Si dos operadores asignan distintas actualizaciones al mismo
  componente de un dispositivo a la vez, la solicitud rechazada ahora devuelve `UPDATE_IN_PROGRESS`.
  Un informe final repetido que contradice el resultado registrado ya no activa una corrección del
  registro de la versión instalada.
- **Conectores de salida.** Si se cambia el nombre de un conector mientras lo eliminas, la eliminación puede indicar un conflicto. Actualiza la lista antes de volver a intentarlo. La eliminación también borra las versiones publicadas justo antes. En los mensajes de bajada LoRaWAN confirmados, el servicio conserva la confirmación del dispositivo para reintentar si falla la publicación del resultado. Al buscar un enlace, eliminar otro conector ya no oculta un segundo destino coincidente. Hasta que se actualicen todos los pods de outbound-connectors, una eliminación que atienda un pod anterior todavía puede borrar un conector que nunca se publicó si se le cambia el nombre en ese mismo momento, junto con la credencial del conector renombrado, o un conector nuevo que tomó el nombre anterior. No cambies el nombre de un conector ni lo elimines al mismo tiempo mientras dure la actualización progresiva.
- **La reversión de un conector** devuelve el conector actualizado aunque otro conector reutilice su token.

- **El cambio de identificador de un conector** ahora rechaza la solicitud si el conector original ya cambió de identificador. Si el cambio se realiza correctamente, devuelve el conector actualizado aunque otro conector adopte de inmediato el nuevo identificador.
- **Los mensajes descendentes confirmados de LoRaWAN** conservan el resultado `NOT_DELIVERED` cuando el servidor de red confirma que descartó el mensaje antes de transmitirlo y hay que volver a publicar la respuesta.
- **Publicación saliente.** Si la consulta del conector se bloquea, el tiempo de espera vence antes de que el bróker pueda volver a entregar el mensaje. El servicio no envía nada en ese intento. Si el tiempo se agota en el último intento, el envío pasa a la lista de mensajes fallidos.
- **Enlaces compartidos de paneles.** Atrasar el reloj del servidor ya no reinicia la cuota de solicitudes que ese servidor aplica a cada enlace. Las solicitudes que superen el límite pueden recibir una respuesta HTTP 429.
- **Escritura directa de atributos SHARED.** Antes de bloquear el dispositivo, el servicio espera hasta 100 ms para obtener los datos de control y registra el veredicto en modo SHADOW, por ejemplo `ADMITTED` o `MANUAL_OVER_HOLD`. El resultado puede ser `UNKNOWN` si los datos llegan tarde, no están disponibles, no son válidos o han caducado, o si no se puede determinar el ámbito. Los cambios masivos y las importaciones siguen haciendo la comprobación sin esperar. El veredicto en modo SHADOW no impide la escritura.
- **Instantáneas de la base de datos.** Al elegir una copia de seguridad para recuperar los datos al
  inicio del período de retención, el operador ahora descarta las copias que ya se están eliminando.
  Si el período supera el límite admitido, el operador emite `SnapshotRetentionInvalid`, conserva
  todas las instantáneas de esa programación y mantiene la hora de la última comprobación correcta.
- **Las ventanas de mantenimiento se aplican de forma más fiable.** Ahora, la réplica que crea
  una ventana la aplica a la siguiente alarma que cumpla sus condiciones, aunque ya estuviera
  evaluando otra alarma. Una réplica con ventanas en caché detecta las sustituciones al evaluar
  la siguiente alarma. Si en la última consulta no encontró ventanas para un inquilino, solo
  vuelve a consultar cada cinco segundos. Por eso, una ventana creada en otra réplica puede
  tardar hasta cinco segundos en surtir efecto en la primera. Las réplicas que aún ejecutan
  la versión anterior mantienen el comportamiento previo hasta que se actualicen.
- **Eliminación de inquilinos y captura de eventos.** Si la reversión de una transacción restablece la restricción de escritura de un inquilino en proceso de eliminación, el servicio ahora rechaza las escrituras posteriores para ese inquilino en la misma transacción. Si JetStream agota el tiempo de espera al crear un flujo durante un cambio de retención, la migración se detiene salvo que la secuencia inicial y los temas del flujo de reemplazo coincidan con los solicitados.
- **Cambios simultáneos en inquilinos.** Si se añade un miembro mientras se elimina el mismo inquilino, solo una de las dos operaciones puede completarse. Esta protección se aplica por completo una vez actualizados todos los pods de user-management.
- **Eliminación de inquilinos.** Si otra réplica ya ha completado la eliminación, una purga retrasada se detiene para proteger los mensajes de un nuevo inquilino que use el mismo token. Si no se puede guardar el resultado de un barrido, el siguiente barrido que confirme que no quedan datos reinicia tanto el período de estabilización como el de reserva del token.
- **Conflictos al editar inquilinos y niveles.** Tras el despliegue, si otro operador guarda primero, la consola conserva el borrador de su formulario de inquilino o nivel y le pide que revise la configuración más reciente antes de volver a intentarlo. Así, al editar un límite de un nivel se respeta un nuevo requisito de autenticación de dos factores. Un reordenamiento de niveles en conflicto vuelve a cargar el orden actual. Los clientes GraphQL pueden enviar la `revision` del registro como `expectedRevision` o el orden original de los niveles como `expectedOrder` al reordenarlos. Si no coinciden, se devuelve `CONFLICT`. Si se omiten estas comprobaciones, la actualización se aplica sin condiciones.
- **Ediciones simultáneas de niveles.** Una vez actualizados todos los pods de user-management, las ediciones de niveles que omiten `config` conservan los cambios simultáneos de límites. La consola actualizada omite los campos sin cambios al editar niveles. Una edición aceptada que incluye `config` sustituye toda la configuración; una edición con un `expectedRevision` obsoleto se rechaza. Las actualizaciones de inquilinos que omiten `tierToken` conservan las reasignaciones simultáneas. Las consultas de gobernanza y la lista administrativa de inquilinos leen cada inquilino junto con su nivel.
- **Eventos ilegibles e inquilinos eliminados.** Los pods de event-management actualizados comprueban el estado de eliminación del inquilino antes de informar de un evento ilegible. Si la eliminación ya bloquea las escrituras de ese inquilino, no se crea ningún archivo del evento. Si no se puede leer el estado, por ejemplo durante una interrupción de la base de datos, el fallo se registra solo con metadatos. Los informes ya en cola, y los que procesan los pods anteriores durante la actualización, mantienen el comportamiento previo. Los eventos legibles se almacenan como antes.
- **Actualizaciones de dispositivos.** Si la base de datos registra una carga pero se pierde la confirmación, el contenido verificado sigue disponible. Si se retira el artefacto antes del envío, se rechazan las asignaciones directas y los despliegues se pausan con el motivo `ARTIFACT_NOT_ASSIGNABLE`.
- **Actualizaciones de dispositivos.** Si una actualización está en estado `UNKNOWN`, un informe de inventario que llega tarde ya no puede cambiar su estado a `UPDATED` o `FAILED` si la plataforma ya ha registrado una observación más reciente para ese dispositivo y componente. La corrección surte pleno efecto cuando se actualizan todas las réplicas de update-management.
- **Indicadores del visor de demostración.** Ahora se distinguen las lecturas de vista previa, los datos en directo y las reproducciones. El panel identifica la simulación grabada por su fecha y su identificador de ejecución. La vista incrustada avisa si se han ajustado las marcas de tiempo al momento actual.
- **Webhooks firmados.** La consulta del token de acceso y la de la clave de firma ahora comparten un único plazo. Cuanto más tarde en obtenerse el token, menos tiempo quedará para recuperar la clave.
- **La comprobación de preparación de las reservas de control tolera que la lectura de evidencia esté ocupada brevemente.** Cuando el relé de comandos y la sincronización correctiva de command-delivery ocupan ambas ranuras de evidencia, la comprobación reintenta ahora ese rechazo por ocupación durante un máximo de 100 ms dentro del margen de tiempo ya asignado, en lugar de informar de que la evidencia no está disponible. Si la evidencia sigue sin estar disponible, el registro de device-management indica la clase de error (por ejemplo `command_evidence_busy` o `deadline_exceeded`) sin detalles de la base de datos.
- **Problema conocido: el registro SHADOW de una retención de control puede tener un hueco.** Cuando varios inquilinos envían comandos programados a dispositivos retenidos en el mismo segundo, device-management puede rechazar una lectura de evidencia porque está ocupado. En ese caso, la decisión se registra como `UNKNOWN` con el motivo `CLAIM_STORE_UNAVAILABLE` en lugar de `WOULD_REFUSE`, y el registro de device-management indica `command evidence reader is at capacity`. El comando se envía con normalidad, porque la admisión de control sigue en SHADOW en v1.17. Interpreta esa fila como falta de evidencia, no como señal de que no había ninguna retención. Las versiones anteriores se comportan igual.
- **Espejo opcional de Docker Hub para clústeres kind locales.** Si `DCCTL_KIND_DOCKERIO_MIRROR` se establece con un host de registro, como `mirror.gcr.io`, el clúster kind que crea `dcctl` descarga primero las imágenes de `docker.io` a través de ese host y recurre a Docker Hub si falla. Por defecto la variable no está definida y, en ese caso, no cambia nada. El valor debe ser solo un nombre de host (sin esquema ni ruta), con puerto opcional; `dcctl` rechaza cualquier otro valor y, cuando está definida, imprime el espejo que utiliza.
- **El requisito de MFA o inicio de sesión único para un inquilino se aplica por completo o no se aplica.** El cambio y la relectura posterior del inquilino ocurren ahora en una sola transacción. Si el inquilino no se puede volver a leer tras la escritura, por ejemplo porque se purgó en ese mismo instante, el cambio se revierte y la solicitud falla, en lugar de informar de un error para un cambio que sí se había guardado.

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, mientras el sitio siga publicando esa versión; el sitio conserva las cuatro versiones más recientes, y un enlace a una versión anterior abre en su lugar la entrada de esa versión en esta página. Cada entrada enlaza también con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v1.16.0 — el almacenamiento de Instance pasa a v1 con un despliegue protegido {#v1160-upgrade}

<ReleaseNoteAnchor id="v1160-before-upgrade" /><ReleaseNoteAnchor id="v1160-whats-new" />

Notas completas: [documentación de v1.16](/1.16/deployment/releases-and-upgrades#v1160-upgrade). Versión en GitHub: [v1.16.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.16.0).

### v1.15.0 — las comprobaciones de permisos siguen al inicio de sesión y las bases de la API de Instance llegan como Preview {#v1150-upgrade}

<ReleaseNoteAnchor id="v1150-before-upgrade" /><ReleaseNoteAnchor id="v1150-whats-new" />

Notas completas: [documentación de v1.15](/1.15/deployment/releases-and-upgrades#v1150-upgrade). Versión en GitHub: [v1.15.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.15.0).

### v1.14.0 — la evidencia de los cambios masivos se firma para los auditores y los paneles se pueden compartir mediante enlace {#v1140-upgrade}

<ReleaseNoteAnchor id="v1140-before-upgrade" /><ReleaseNoteAnchor id="v1140-whats-new" />

Notas completas: [documentación de v1.14](/1.14/deployment/releases-and-upgrades#v1140-upgrade). Versión en GitHub: [v1.14.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.14.0).

### v1.13.0 — las decisiones de control se registran en modo sombra y las intenciones se pueden seguir a medida que cambian {#v1130-upgrade}

<ReleaseNoteAnchor id="v1130-before-upgrade" /><ReleaseNoteAnchor id="v1130-whats-new" />

Notas completas: [documentación de v1.13](/1.13/deployment/releases-and-upgrades#v1130-upgrade). Versión en GitHub: [v1.13.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.13.0).

### v1.12.0 — las intenciones publicadas se evalúan en modo sombra y las escrituras de estado de los dispositivos son más estables bajo carga sostenida {#v1120-upgrade}

<ReleaseNoteAnchor id="v1120-before-upgrade" /><ReleaseNoteAnchor id="v1120-whats-new" />

Notas completas: [documentación de v1.12](/1.12/deployment/releases-and-upgrades#v1120-upgrade). Versión en GitHub: [v1.12.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.12.0).

### v1.11.0 — las intenciones se pueden declarar y previsualizar, y las retenciones de control registran lo que rechazarían {#v1110-upgrade}

<ReleaseNoteAnchor id="v1110-before-upgrade" /><ReleaseNoteAnchor id="v1110-whats-new" />

Notas completas: [documentación de v1.11](/1.11/deployment/releases-and-upgrades#v1110-upgrade). Versión en GitHub: [v1.11.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.11.0).

### v1.10.0 — los dispositivos reciben cambios masivos, las métricas llevan texto y la instalación puede ser guiada {#v1100-upgrade}

<ReleaseNoteAnchor id="v1101-upgrade" /><ReleaseNoteAnchor id="v1101-before-upgrade" /><ReleaseNoteAnchor id="v1101-whats-new" /><ReleaseNoteAnchor id="v1100-before-upgrade" /><ReleaseNoteAnchor id="v1100-whats-new" /><ReleaseNoteAnchor id="v1100-install-terminal-ui" />

Notas completas: [documentación de v1.10](/1.10/deployment/releases-and-upgrades#v1100-upgrade). Versión en GitHub: [v1.10.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.1), [v1.10.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.0).

### v1.9.0 — las actualizaciones se despliegan por cohortes y las herramientas comprueban lo que sirve una instancia {#v190-upgrade}

<ReleaseNoteAnchor id="v190-before-upgrade" /><ReleaseNoteAnchor id="v190-whats-new" />

Notas completas: [documentación de v1.9](/1.9/deployment/releases-and-upgrades#v190-upgrade). Versión en GitHub: [v1.9.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.9.0).

### v1.8.0 — las ventanas de mantenimiento retienen los avisos de alarma y las entregas resisten las interrupciones {#v180-upgrade}

<ReleaseNoteAnchor id="v180-before-upgrade" /><ReleaseNoteAnchor id="v180-whats-new" />

Notas completas: [documentación de v1.8](/1.8/deployment/releases-and-upgrades#v180-upgrade). Versión en GitHub: [v1.8.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.8.0).

### v1.7.0 — las eliminaciones llegan a todos los servicios y las sesiones resisten las interrupciones {#v170-upgrade}

<ReleaseNoteAnchor id="v171-upgrade" /><ReleaseNoteAnchor id="v171-before-upgrade" /><ReleaseNoteAnchor id="v171-whats-new" /><ReleaseNoteAnchor id="v171-rollout-identity" /><ReleaseNoteAnchor id="v170-before-upgrade" /><ReleaseNoteAnchor id="v170-whats-new" /><ReleaseNoteAnchor id="v170-deletion-announcements" /><ReleaseNoteAnchor id="v170-deleted-anchor-shares" /><ReleaseNoteAnchor id="v170-deleted-device-alarms" /><ReleaseNoteAnchor id="v170-deleted-device-commands" /><ReleaseNoteAnchor id="v170-deleted-device-state" /><ReleaseNoteAnchor id="v170-deleted-device-updates" /><ReleaseNoteAnchor id="v170-deleted-entity-anchors" /><ReleaseNoteAnchor id="v170-shard-groups" />

Notas completas: [documentación de v1.7](/1.7/deployment/releases-and-upgrades#v170-upgrade). Versión en GitHub: [v1.7.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.1), [v1.7.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.0).

### v1.6.0 — permisos más estrictos y dispositivos conectados durante recargas del broker {#v160-upgrade}

<ReleaseNoteAnchor id="v160-before-upgrade" /><ReleaseNoteAnchor id="v160-values-commands" /><ReleaseNoteAnchor id="v160-broker-reload" /><ReleaseNoteAnchor id="v160-detection-stream-location" /><ReleaseNoteAnchor id="v160-solar-campaign-position" /><ReleaseNoteAnchor id="v160-action-authorities" /><ReleaseNoteAnchor id="v160-rule-ceiling" /><ReleaseNoteAnchor id="v160-review-deleters" /><ReleaseNoteAnchor id="v160-no-escalation" /><ReleaseNoteAnchor id="v160-device-relationship-refused" /><ReleaseNoteAnchor id="v160-new-relationship-event" /><ReleaseNoteAnchor id="v160-device-uplink-guessing" /><ReleaseNoteAnchor id="v160-http-credentials" /><ReleaseNoteAnchor id="v160-credential-resupply" /><ReleaseNoteAnchor id="v160-signing-key-follow" /><ReleaseNoteAnchor id="v160-nginx-snippets-off" /><ReleaseNoteAnchor id="v160-ops-port" /><ReleaseNoteAnchor id="v160-destroy-instance-name" /><ReleaseNoteAnchor id="v160-mcp-memory" /><ReleaseNoteAnchor id="v160-mcp-discovery" /><ReleaseNoteAnchor id="v160-api-checks" /><ReleaseNoteAnchor id="v160-command-holds" /><ReleaseNoteAnchor id="v160-campaign-planning" /><ReleaseNoteAnchor id="v160-tenant-fairness" /><ReleaseNoteAnchor id="v160-escalation-clock" /><ReleaseNoteAnchor id="v160-sparkplug-limits" /><ReleaseNoteAnchor id="v160-entity-attributes" /><ReleaseNoteAnchor id="v160-nats-shard-groups" /><ReleaseNoteAnchor id="v160-backup" /><ReleaseNoteAnchor id="v160-console-dashboards" /><ReleaseNoteAnchor id="v160-console-tab-session" /><ReleaseNoteAnchor id="v160-authoring-tools" /><ReleaseNoteAnchor id="v160-npm-deprecations" /><ReleaseNoteAnchor id="v160-decoder-redelivery-budget" /><ReleaseNoteAnchor id="v160-invalid-failures-name-the-device" /><ReleaseNoteAnchor id="v160-agent-metrics" /><ReleaseNoteAnchor id="v160-other-changes" /><ReleaseNoteAnchor id="v160-going-back" />

Notas completas: [documentación de v1.6](/1.6/deployment/releases-and-upgrades#v160-upgrade). Versión en GitHub: [v1.6.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.6.0).

### v1.5.0 — cambios de automatización revisados y aprobaciones de agentes vinculadas al inicio de sesión {#v150-upgrade}

<ReleaseNoteAnchor id="v150-before-you-upgrade" /><ReleaseNoteAnchor id="v150-dcctl" /><ReleaseNoteAnchor id="v150-configuration" /><ReleaseNoteAnchor id="v150-input-limits" /><ReleaseNoteAnchor id="v150-tightenings" /><ReleaseNoteAnchor id="v150-automation-review" /><ReleaseNoteAnchor id="v150-agent-actions" /><ReleaseNoteAnchor id="v150-lorawan" /><ReleaseNoteAnchor id="v150-observability" /><ReleaseNoteAnchor id="v150-concurrent-edits" /><ReleaseNoteAnchor id="v150-other-changes" /><ReleaseNoteAnchor id="v150-going-back" /><ReleaseNoteAnchor id="v150-known-issues" />

Notas completas: [documentación de v1.5](/1.5/deployment/releases-and-upgrades#v150-upgrade). Versión en GitHub: [v1.5.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.5.0).

### v1.4.0 — downlinks LoRaWAN confirmados, la carga útil propia de un dispositivo por MQTT y notificaciones que nombran el dispositivo {#v140-upgrade}

Notas completas: [documentación de v1.4](/1.4/deployment/releases-and-upgrades#v140-upgrade). Versión en GitHub: [v1.4.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.4.0).

### v1.3.0 — los comandos llegan a dispositivos HTTP y LoRaWAN, y las entregas dejan pruebas {#v130-upgrade}

<ReleaseNoteAnchor id="v130-token-audience" />

Notas completas: [documentación de v1.3](/1.3/deployment/releases-and-upgrades#v130-upgrade). Versión en GitHub: [v1.3.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.3.0).

### v1.2.0 — decodificadores de carga útil que escribe cada inquilino, y una revocación que cierra sesiones {#v120-upgrade}

Notas completas: [documentación de v1.2](/1.2/deployment/releases-and-upgrades#v120-upgrade). Versión en GitHub: [v1.2.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.2.0).

### v1.1.0 — la ingesta cuesta menos por evento, y los dispositivos fuera del clúster se conectan por MQTT {#v110-upgrade}

<ReleaseNoteAnchor id="v110-ingest" />

Notas completas: [documentación de v1.1](/1.1/deployment/releases-and-upgrades#v110-upgrade). Versión en GitHub: [v1.1.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.1.0).

### v1.0.0 — la primera versión estable: una caída de la base de datos retiene eventos, y Traefik es el acceso por defecto {#v100-upgrade}

Notas completas: [documentación de v1.0](/1.0/deployment/releases-and-upgrades#v100-upgrade). Versión en GitHub: [v1.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.0.0).

<ReleaseNoteAnchor id="v0270-upgrade" /><ReleaseNoteAnchor id="v0260-upgrade" /><ReleaseNoteAnchor id="v0252-upgrade" /><ReleaseNoteAnchor id="v0251-upgrade" /><ReleaseNoteAnchor id="v0250-upgrade" /><ReleaseNoteAnchor id="v0240-upgrade" /><ReleaseNoteAnchor id="v0230-upgrade" /><ReleaseNoteAnchor id="v0220-upgrade" /><ReleaseNoteAnchor id="v0220-packages" /><ReleaseNoteAnchor id="v0211-upgrade" /><ReleaseNoteAnchor id="v0210-upgrade" /><ReleaseNoteAnchor id="v0200-upgrade" /><ReleaseNoteAnchor id="v0190-upgrade" /><ReleaseNoteAnchor id="v0180-upgrade" /><ReleaseNoteAnchor id="v0170-upgrade" /><ReleaseNoteAnchor id="v0160-upgrade" /><ReleaseNoteAnchor id="v0150-upgrade" /><ReleaseNoteAnchor id="v0120-upgrade" />

Las versiones anteriores a `v1.0.0` no se incluyen aquí. Sus notas están en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) y en el repositorio, en la etiqueta de cada versión.

## Durabilidad de los datos {#data-durability}

La capa de base de datos es intencionalmente **independiente del ciclo de vida** de la aplicación. Ambas
bases de datos se aprovisionan como infraestructura separada con una protección contra destrucción, de modo
que actualizar, reinstalar o desinstalar la *aplicación* nunca las toca. Ese es el caso habitual y es seguro.

:::caution Quitar la base de datos de la configuración de infraestructura es un acto distinto
La protección resguarda cada base de datos mientras está *dentro* de la configuración de infraestructura. No
resguarda una que se haya sacado *fuera* de ella: un recurso eliminado de la configuración deja de estar
cubierto por las reglas que esa configuración declara, y el plan de eliminación se ejecutará con éxito. Los
clústeres de base de datos además son dueños de sus volúmenes, así que eliminar uno se lleva sus datos consigo
en lugar de dejar un volumen desasociado.

No edites la base de datos para sacarla de la configuración de infraestructura como forma de reemplazarla.

Actualizar una instancia creada antes de que las bases de datos pasaran al operador es el
único caso en que esto aparece, y se rechaza en tiempo de planificación en lugar de dejarse
al azar. Vuelca primero ambas bases de datos y vuelve a ejecutar `dcctl install` con
`--allow-legacy-db-removal` para la base de datos relacional, y el arranque con él para el
almacén de eventos, lo que afirma que te has ocupado de los datos y no verifica nada.
Para una instancia local, recrearla es más simple y descarta los datos de forma
deliberada: destrúyela, recrea el clúster y después instala y arranca, como se describe en
[Instancias creadas por la v0.16.0 y anteriores](#pre-declaration-recreate).
:::

Esto es durabilidad de los volúmenes en ejecución; no es un sustituto de las copias de seguridad programadas y la
recuperación a un punto en el tiempo, que se aprovisionan con la infraestructura de producción. Consulte
[Despliegue y operador](./kubernetes-operator.md) para saber cómo se separan las capas de infraestructura y aplicación.

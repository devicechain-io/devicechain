---
sidebar_position: 4
title: Versiones y actualizaciones
---

# Versiones y actualizaciones

DeviceChain se distribuye como un conjunto de imágenes de contenedor precompiladas y versionadas,
más un chart de Helm. **No** necesita compilar nada para ejecutarlo: descargue una versión publicada,
instale el chart y actualice in situ con una actualización progresiva.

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

- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)
- **[v1.16](#v1160-upgrade)**: [v1.16.0](#v1160-upgrade)
- **[v1.15](#v1150-upgrade)**: [v1.15.0](#v1150-upgrade)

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

## Instalación de una versión específica

Fije la etiqueta de imagen a la versión que desea:

`DC_ROOT_KEY`, más abajo, es la clave raíz del almacén de secretos de la instancia:
la requieren todos los perfiles, se genera una sola vez con `openssl rand -base64 32` y se
pasa sin cambios en cada instalación y actualización. Consulte
[Desplegando con Helm](./kubernetes-operator.md#desplegando-con-helm) para saber por qué.

Sustituya `<version>` por una etiqueta realmente publicada —la
[página de versiones](https://github.com/devicechain-io/devicechain/releases) las lista, y un
valor no publicado falla al descargar la imagen, no en el momento de la instalación—.

```bash
helm install dc deploy/helm/devicechain \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

El chart de Helm en sí también se publica como un artefacto OCI, por lo que puede instalarlo sin una
copia local del repositorio. La versión del chart es la versión publicada sin la `v` inicial
—`--version 0.16.0` instala la versión `v0.16.0`—, así que no hay un número aparte que buscar;
`helm show chart oci://ghcr.io/devicechain-io/charts/devicechain` imprime la última, y
`--version` rechaza cualquier valor que nunca se haya publicado:

```bash
helm install dc oci://ghcr.io/devicechain-io/charts/devicechain \
  --version <chart-version> \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

El chart también está publicado en
[Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain), que muestra
cada versión publicada junto con sus valores predeterminados y sus plantillas renderizadas.

### Actualizar una instalación hecha solo con el chart {#chart-only-upgrade}

Una instancia instalada con `helm install` en lugar de `dcctl bootstrap` se actualiza con
`helm upgrade`, y conserva una trampa que la ruta de `dcctl` no tiene.

`dcctl upgrade` no se aplica a ella. Ese comando vuelve a leer del clúster la declaración de
una instancia y su documento de configuración, y una instalación hecha solo con el chart no
tiene ninguno de los dos.

Antes de ejecutar `helm upgrade`, comprueba el presupuesto de conexiones de PostgreSQL
para el despliegue. A partir de v1.16, reserva una conexión adicional por pod de inferencia
de IA o de conectores de salida y por grupo de particiones de PostgreSQL para los comprobantes
de uso. Suma estas conexiones a la capacidad de los pools que atienden el tráfico de todos
los pods que puedan ejecutarse a la vez, incluidos los antiguos y los nuevos durante el
despliegue. Antes de iniciar la actualización, comprueba que tanto los límites de conexión
de los roles de inicio de sesión como `max_connections` del servidor admitan ese pico.

El release de abajo se llama `dc` porque ese es el nombre que eligió el `helm install` de más
arriba. Una instancia instalada con `dcctl bootstrap` lleva un release con el nombre de la
instancia —`devicechain` se instala como `dc-devicechain`—, así que cualquier comando `helm`
dirigido a una de esas necesita ese nombre en su lugar.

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
sealed-secrets— tiene ahora que cumplir cuatro condiciones, y `helm upgrade` **hace fallar el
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

Actualizar consiste en **dos comandos** —uno para el clúster y luego uno por cada instancia
que haya en él—, y el chart y los servicios están diseñados para avanzar pod por pod, de modo que un
área con más de una réplica sigue sirviendo mientras se actualiza. Hay cinco excepciones, todas documentadas más abajo: la transición a la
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
reemplace un pod: un área con una sola réplica y cada servidor del broker. Sin `--ha`, el único servidor del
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

### v1.16.0 — el almacenamiento de Instance pasa a v1 con un despliegue protegido {#v1160-upgrade}

#### Antes de actualizar a v1.16.0 {#v1160-before-upgrade}

- **Detén los procesos de versiones anteriores de `dcctl` antes de recuperar el bloqueo del clúster.** Un proceso anterior puede reanudar la eliminación del usuario de base de datos de un área, sustituir las credenciales creadas por el nuevo titular del bloqueo o sobrescribir el enrutamiento de alertas. La nueva versión comprueba el bloqueo antes de cada escritura, crea las credenciales del área solo si faltan y rechaza los cambios en conflicto al Secret de Alertmanager o a la anotación de enrutamiento de una Instance. Una solicitud ya en curso puede completarse.
- Si instalaste una compilación preliminar compatible con `facets.set`, actualiza `dcctl` y completa el despliegue de device-management antes de planificar o crear nuevos cambios masivos de facetas. Las versiones anteriores del servicio pueden redondear valores LONG y los clientes anteriores pueden recortar los espacios de las claves antes de enviarlas. Después de la actualización, puedes reintentar las solicitudes de creación existentes con sus tokens originales.
- **Censo de procesos de escritura en Helm.** El valor predeterminado de `claimReadinessCensus.enabled` es `false`. Si lo activa, Helm crea una ServiceAccount exclusiva para user-management, `dc-<instance.id>-claim-readiness`, y le concede permiso para listar los pods del espacio de nombres de la instancia. Si el chart también crea la ServiceAccount compartida, elija un `serviceAccount.name` distinto. Antes de activar el censo, elimine cualquier entrada `DC_CLAIM_READINESS_CONFIG_SECRET` de `functionalAreas.user-management.extraEnv`. Helm asigna a esa variable el nombre del Secret de configuración de la instancia y rechaza cualquier intento de sobrescribirla.
- **`dcctl upgrade` toma ahora el bloqueo del clúster antes de escribir nada, y `dcctl install` y `dcctl upgrade` se detienen si lo pierden.** Una actualización se niega a empezar cuando no puede tomar el bloqueo y avisa de que no se ha cambiado nada. Si otra ejecución de `dcctl` sigue activa, detenga primero ese proceso: una ejecución activa renueva el bloqueo y no se puede recuperar. Si una ejecución se interrumpió y dejó el bloqueo, ejecute `dcctl instances reclaim`: le pide que escriba de nuevo el titular, espera la duración de un arrendamiento para confirmar que el titular ya no lo renueva y después toma el bloqueo y lo libera de inmediato. A continuación, vuelva a ejecutar el comando que se interrumpió. Ambos comandos vuelven a confirmar que conservan el bloqueo antes de cada lote de escrituras en el clúster, de modo que una ejecución recuperada por otro operador se detiene antes de su siguiente escritura. Una escritura ya en curso no se cancela. Una simulación no toma el bloqueo.

- **`dcctl upgrade` vuelve a comprobar el registro de instalación y anota el resultado.** Tras adquirir el bloqueo del clúster, el comando vuelve a leer el registro de instalación. Si ha cambiado desde que se preparó el plan, el comando se detiene. Vuelva a ejecutar la actualización para preparar el plan con el registro nuevo. Si la ejecución falla después de marcar la Instance como `Upgrading`, `dcctl` intenta registrar el estado `Failed` mientras conserva el bloqueo. Si pierde el bloqueo antes de registrar el resultado final, `dcctl upgrade` termina con un código distinto de cero aunque el despliegue haya finalizado correctamente.
- **`helm upgrade` rechaza un `instance.configMountSecret` que nombra un Secret inexistente.** Cuando el chart puede leer del clúster el Secret de configuración de la instancia pero la copia nombrada por `instance.configMountSecret` no existe, la actualización ahora se detiene con un mensaje que nombra la copia, en lugar de desplegar pods que esperan un Secret que no está. Un renderizado sin conexión (`helm template`) no cambia. Antes de actualizar, cree la copia a partir del Secret indicado en `instance.existingSecret` o elimine el valor. La comprobación de la clave raíz en una configuración de ejecución ahora también reconoce las claves cuyos nombres coinciden tras aplicar las reglas de Unicode para comparar sin distinguir mayúsculas y minúsculas.
- **La copia de `instance.configMountSecret` se comprueba igual que el Secret de configuración de la instancia.** Cuando `instance.configMountSecret` nombra una copia del Secret de configuración de la instancia, `helm upgrade` ahora rechaza la copia salvo que su entrada `instance-runtime` omita la clave raíz y su entrada `instance` contenga la clave raíz desplegada, que son las comprobaciones que ya recibe el Secret canónico. Antes de actualizar, asegúrese de que la copia contiene las mismas dos entradas que el Secret indicado en `instance.existingSecret`.
- **Imágenes de versión multiplataforma.** En versiones con un manifiesto de esquema 2, `dcctl` fija las imágenes publicadas mediante los resúmenes de sus índices multiplataforma. La comprobación de transición de v1.18 exige esa fijación y acepta el resumen del índice o el de la imagen secundaria para la plataforma del nodo. Una actualización sin opciones conserva la fijación de la versión declarada de la instancia, aunque la ejecute un `dcctl` más reciente, de modo que una instancia puede repararse en su versión fijada después de que el operador compartido haya avanzado. La actualización se detiene en lugar de sustituir los resúmenes por etiquetas cuando la versión de Helm de la instancia fija imágenes de otra versión (una actualización que no terminó, incluida una que quedó como revisión fallida de Helm) o cuando el broker está fijado y falta la versión de Helm de la instancia, o cuando el broker sigue ejecutando el resumen de otra versión (después de una actualización con `--skip-infrastructure`). Para mantener la versión declarada, use su `dcctl`. Para cambiar de versión, use el `dcctl` de la versión de destino e indíquela con `--version`; `--version` debe coincidir con el `dcctl` que lo ejecuta.
- **`dcctl destroy` ahora requiere el bloqueo del clúster.** Si no se puede acceder al clúster o si otra operación mantiene el bloqueo, la eliminación se detiene. Restablece el acceso o espera a que termine la operación y vuelve a ejecutar `dcctl destroy`. Antes de recuperar un bloqueo abandonado, detén todos los procesos de versiones anteriores de `dcctl` que aún puedan escribir en el clúster.
- **El operador usa la API v1 de Instance.** En una actualización gestionada por `dcctl`, ejecuta el `dcctl install` de esta versión antes de actualizar las instancias. El operador ahora observa los objetos Instance y escribe su estado mediante `core.devicechain.io/v1`. Ambas versiones de la API siguen disponibles; ese mismo `dcctl install` cambia las nuevas escrituras de Instance al almacenamiento `v1`.
- **Cambios simultáneos en una Instance durante una actualización.** Si hay un conflicto, `dcctl upgrade` reintenta la escritura tras volver a leer la declaración de la Instance y conserva los cambios ajenos a la actualización. Si los conflictos persisten, la Instance se elimina o se reemplaza, o cambian su origen de imagen, su perfil o sus áreas adicionales, el comando se detiene. Vuelve a ejecutar la actualización para empezar con una nueva lectura.
- **`dcctl install` cambia las nuevas escrituras de Instance al almacenamiento `v1`.** La CRD de Instance sigue sirviendo `v1` y `v1beta1` con esquemas idénticos, por lo que los operadores y ejecutores de la versión anterior siguen funcionando a través de `v1beta1` mientras el despliegue se solapa. Las Instances existentes no se reescriben: cada una se almacena como `v1` la próxima vez que se escribe, y Kubernetes conserva `v1beta1` en `status.storedVersions` de la CRD en los clústeres actualizados.
- **`dcctl install` sobre un clúster existente y `dcctl upgrade` comprueban la CRD de Instance activa después de tomar el bloqueo del clúster y antes de aplicar la versión.** Se niegan, con la solución en el mensaje, cuando la CRD falta, no está establecida, se está eliminando, no usa la conversión `None` o no sirve exactamente `v1` y `v1beta1`; cuando no tiene exactamente una versión de almacenamiento; o cuando `status.storedVersions` no corresponde a esa versión (`v1beta1`, opcionalmente con `v1`, para el almacenamiento `v1beta1`; `v1`, opcionalmente con `v1beta1`, para el almacenamiento `v1`). Ninguno de los dos comandos pide los permisos de la reescritura del almacenamiento: ninguno escribe el estado de la CRD, una actualización no escribe ningún punto de control del almacenamiento y lo único que escribe una instalación es el registro de que una CRD que creó en un clúster nuevo almacena `v1` desde el principio. Una instalación también se niega, antes de aplicar nada, cuando la CRD de Instance que comprobó se eliminó o se reemplazó mientras se preparaba. Una simulación de `upgrade` comprueba la CRD sin tomar el bloqueo del clúster, una actualización que habilita o deshabilita un área no la comprueba, y una instalación sin registro de instalación completada acepta que falte la CRD.
- **Registre una copia verificada del plano de control antes de ejecutar `dcctl install`.** Si `dcctl install` encuentra una CRD de Instance que aún usa el almacenamiento `v1beta1`, se niega a cambiar el almacenamiento a `v1` hasta que exista un comprobante de copia verificada. Una instalación nueva, una simulación y una reinstalación sobre una CRD que ya almacena `v1` no lo necesitan. Pida al responsable de la copia que verifique que el plano de control del clúster se puede restaurar desde una copia guardada fuera del clúster y cree después el ConfigMap `dc-instance-storage-snapshot` en el espacio de nombres del operador, normalmente `dc-k8s-system`. Asigne a `snapshotRef` el identificador del artefacto de recuperación, a `restoreVerified` la cadena `true` y a `crdUID` la salida de `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'`.
- **`dcctl upgrade` comprueba el estado de la vista previa de MQTT 5 aunque esté desactivada.** Antes de aplicar cambios, comprueba los Secrets de acceso de la vista previa, la configuración del broker y el historial de revisiones del release de Helm. Comprueba los Jobs, Deployments y Pods cuando ni Helm ni el broker muestran que se haya activado. Si falla una lectura necesaria, la actualización se detiene con un mensaje que termina en "Nothing has been changed". Restablece el acceso o corrige el objeto indicado y vuelve a intentarlo.
- **Vinculación de cuentas de inicio de sesión único.** Si aún tienes una URL de vinculación generada antes de la v1.15, vuelve a iniciar la vinculación en el navegador donde la completarás. Las vinculaciones iniciadas en la v1.15 pueden completarse durante el despliegue de la v1.16 en ese mismo navegador, dentro del plazo habitual de diez minutos.
- **Canje de códigos de inicio de sesión único.** Se rechaza el código si solo está vinculado a uno de estos dos datos, el vínculo de la cuenta y la época de la sesión. Antes de emitir un token, user-management comprueba el estado actual de la identidad y sus roles de sistema. Si se ha retirado un rol de sistema, este queda fuera del nuevo token. Si la identidad ahora tiene un rol de sistema, no puede canjear el código mediante una conexión SSO del inquilino.
- **Las ediciones simultáneas de un recurso Instance pueden requerir un nuevo plan de actualización.** Si el registro o la etiqueta de la imagen, el perfil o las áreas funcionales adicionales de la declaración cambian mientras `dcctl upgrade`, `dcctl enable-area` o `dcctl disable-area` prepara la actualización, el comando se detiene antes de aplicar el plan. Revise la edición y vuelva a ejecutar el comando para que compruebe y aplique la declaración actualizada.
- **`dcctl upgrade` rechaza un release de Helm que quedó pendiente antes de cambiar nada.** Si una ejecución anterior se detuvo mientras Helm aplicaba el release de la instancia (`pending-upgrade`, `pending-install` o `pending-rollback`), la actualización ahora se niega al comenzar. Antes, Helm solo rechazaba la actualización al recibir el release, cuando la actualización ya había reescrito credenciales e infraestructura. El rechazo sugiere `helm rollback`, que solo es correcto en algunos casos. Primero asegúrese de que ninguna otra ejecución de `dcctl` esté aplicando el release. Después consulte `helm history <release> -n <namespace>`. Si hay una revisión anterior de la misma versión de DeviceChain que declara la instancia, vuelva a ella con `helm rollback <release> <revision> -n <namespace>` y repita la actualización. No vuelva nunca a una revisión de una versión anterior de DeviceChain: no hay retroceso de versión. Si no existe esa revisión, por ejemplo un `pending-install` en la revisión 1, no revierta; siga la [recuperación ante desastres](./disaster-recovery.md). **Desde v1.17 esta indicación queda sustituida:** no revierta, en ninguna versión; recupere hacia delante como se describe en [Antes de actualizar a v1.17.0](#v1170-before-upgrade).
- **Los cambios simultáneos en los ajustes de actualización requieren un plan nuevo.** Si la superposición de valores, los grupos de fragmentos, el permiso de salida para desarrollo, la opción de front-end o el registro de sobres cambian después de preparar el plan, `dcctl upgrade` se detiene antes de aplicarlo y pide que vuelva a ejecutar el comando.
- **El bloqueo del clúster se comprueba en más puntos durante una actualización.** Se comprueba antes de enviar el release a Helm, antes de cada reintento de escritura de una anotación de la declaración y en cuanto se obtiene el bloqueo de admisión de la base de datos.
- **`dcctl instances reclaim` solo toma el bloqueo del titular que usted confirmó.** Si el bloqueo cambió de titular después de que usted escribiera el titular, la recuperación se niega y le pide que la vuelva a ejecutar. Si después no se puede liberar el bloqueo recuperado, el comando ahora informa de un error en lugar de indicar que el bloqueo está libre.
- **Conexiones de PostgreSQL para comprobantes de uso.** Para la inferencia de IA y los conectores de salida, `dcctl` ahora calcula una conexión adicional de PostgreSQL por pod para los comprobantes de uso, incluidos los pods adicionales durante el despliegue. Cada pod abre su conexión de comprobantes de forma diferida, una por cada grupo de particiones de PostgreSQL en el que escribe comprobantes, con el rol de inicio de sesión de ese grupo, por lo que un despliegue con particiones necesita una por grupo. Si la comprobación previa a la actualización gestionada indica que la capacidad es insuficiente, amplía el presupuesto de conexiones del clúster con `dcctl install <provider> --max-connections <count>`, sobre el mismo clúster, antes de reintentar la actualización. En una instalación hecha solo con el chart, comprueba el margen con los límites de conexión de los roles de inicio de sesión y con `max_connections` del servidor antes de ejecutar `helm upgrade`. Consulta [actualizar una instalación hecha solo con el chart](#chart-only-upgrade) para saber qué conexiones contar.
- **Actualización progresiva del estado de los dispositivos y de las políticas de notificación.** Actualiza desde v1.15 sin reinstalar, mediante el procedimiento progresivo habitual. Las migraciones instalan la sincronización bidireccional y copian a columnas de reemplazo las marcas de tiempo de las alarmas de inactividad y los tokens de tipo de dispositivo de las políticas de notificación. El rellenado de las columnas del estado de los dispositivos toma los bloqueos en el mismo orden que las escrituras de v1.15 y reintenta los conflictos de bloqueo en hasta 12 pasadas, con cinco segundos entre pasadas. Si la contención persiste, deja que terminen las escrituras activas y vuelve a intentar la actualización. El estado de los dispositivos también instala condiciones en los disparadores para omitir la sincronización en las actualizaciones cuando ambas marcas de tiempo permanecen iguales. Durante el despliegue, ambas versiones ven las escrituras confirmadas, incluidos los valores que se borran. Los campos obsoletos `DeviceState.inactivityAlarmTime` y `NotificationPolicy.deviceTypeToken` y el filtro de búsqueda de políticas `deviceTypeToken` conservan su comportamiento. El esquema de políticas ahora describe los valores almacenados que puede devolver el campo. `DeviceState.inactivityTimeout` sigue devolviendo 600 segundos. Conserva las columnas antiguas y los disparadores de sincronización.
- **Lecturas de operaciones de flota durante el despliegue.** La migración de gestión de dispositivos añade columnas que admiten valores nulos para la planificación de instantáneas de flota. Un pod de gestión de dispositivos v1.15 puede devolver `cached plan must not change result type` cuando una conexión a la base de datos reutiliza por primera vez una consulta de lectura de operaciones de flota preparada antes de la migración. Reintenta la lectura o envíala a una réplica actualizada. A continuación, la misma migración añade contadores de flota, un índice y un relleno de datos. Mientras se ejecutan esos pasos, las lecturas de flota continúan pero las escrituras de operaciones masivas esperan, así que en una instalación con mucha actividad programa la actualización para un periodo con pocas operaciones masivas.
- **Prepare una instalación existente para una futura actualización a v2.0.** Antes de ejecutar `dcctl install` de v2.0 en el clúster, complete el despliegue aprobado de v1.18 para cada Instance de v1.x. El primer `dcctl upgrade` a v2.0 comprueba que la Instance de destino haya completado el despliegue aprobado de v1.18, incluidos los pods que aún están terminando. Ambos comandos exigen que la CRD de Instance almacene `v1` e indique `status.storedVersions: [v1]`, con un registro de reescritura completada o un registro válido de que la CRD se creó con almacenamiento `v1`. Si el clúster almacenaba `v1beta1`, ejecute `dcctl instances rewrite-storage --kube-context <context>` antes de actualizar. Las comprobaciones se ejecutan en las simulaciones y se repiten bajo el bloqueo del clúster en las ejecuciones reales. `--allow-skipped-minor` no permite omitirlas. Si se reintenta una actualización con un registro de entrada coincidente, se vuelve a comprobar la evidencia de almacenamiento y se aceptan pods con la imagen aprobada de v1.18 o la imagen de destino.
- **Conectores de salida.** Espera a que se actualicen todos los pods de conectores de salida antes de cambiar los destinos. Los pods anteriores aún pueden enviar una credencial al destino equivocado. Tras la actualización, publica cuanto antes los cambios de destino. Si el borrador y la versión publicada tienen destinos de credenciales distintos, se reintenta la entrega y el mensaje puede acabar en la cola de mensajes fallidos. Los pods anteriores que siguen activos durante la actualización pueden dejar una credencial que no corresponde a su destino. Si se editó un conector mientras la actualización estaba en curso, vuelve a guardarlo cuando termine.
- **Las notificaciones retenidas pueden llegar durante la actualización.** Si configuró `escalationSweepSeconds` con un valor negativo, los pods actualizados comprueban cada minuto si hay notificaciones retenidas durante horarios de silencio o ventanas de supresión y avisos pendientes de resolución de alarmas. Pueden enviar las notificaciones que quedaron en cola antes de la actualización si aún corresponde enviarlas. Los escalamientos por tiempo siguen desactivados.
- **Vuelva a comprobar las ediciones de membresías hechas mientras se desplegaba la actualización.** Mientras los pods de user-management antiguos y actualizados funcionan a la vez, la edición de un operador y la de un administrador del inquilino sobre la misma membresía no se serializan entre sí en ninguno de los dos sentidos:
  - Un operador restringe el alcance de un miembro en un pod antiguo mientras el administrador del inquilino vuelve a guardar el alcance anterior, más amplio, de ese miembro en un pod actualizado. El alcance más amplio puede mantenerse.
  - Un operador edita o elimina una membresía en un pod actualizado mientras el administrador del inquilino la modifica en un pod antiguo. La edición del operador puede evaluarse con la membresía tal como era antes del cambio del administrador.

  Cuando todos los pods ejecutan la nueva versión, ambos tipos de edición se serializan, y la edición de un operador se evalúa con la membresía que realmente modifica. Si cambió el alcance o los roles de un miembro mientras se desplegaba la actualización, confírmelos cuando termine.
- **Purgas de inquilinos durante la actualización desde v1.15.** Una purga de inquilino que se ejecute mientras las instancias pasan de v1.15 a v1.16 puede fallar una vez con un error de interbloqueo de la base de datos. La purga se completa o no cambia nada, y el reconciliador de purgas la reintenta automáticamente, por lo que no hace falta ninguna acción. Para evitar el error por completo, espere a que termine el despliegue antes de iniciar purgas de inquilinos.
- **Los sobres de eventos de otro inquilino se notifican sin su contenido cuando todos los pods de event-management están actualizados.** Un sobre de eventos cuyo inquilino no coincide con su asunto se rechaza para almacenamiento y se notifica en la lista de eventos fallidos del inquilino del asunto. Los pods actualizados notifican ahora el rechazo sin carga útil y con un error que no nombra a ningún inquilino. Los pods que siguen en la versión anterior conservan el contenido del sobre en el informe hasta que termina el despliegue. Un sobre así no debería producirse nunca. Si sus registros muestran un sobre rechazado por no coincidir el inquilino durante la actualización, revise los eventos fallidos de ese inquilino del periodo del despliegue.

#### Novedades de v1.16.0 {#v1160-whats-new}

- **Propuestas de agentes.** Cada respuesta de `agentProposals` obtiene el total y la página de la misma instantánea, incluso si llega otra propuesta durante la consulta. Durante una actualización gradual, los pods anteriores aún pueden devolver una página que no concuerde con el total.
- **Los cambios masivos de facetas rechazan las entradas no válidas antes de crear una operación.** Usa claves de faceta sin espacios en blanco al principio ni al final, y escribe los valores LONG grandes como enteros de 64 bits con signo. Se rechazan las claves o los valores que contienen un carácter NUL literal. Un cambio de facetas no cuenta para los límites de líneas con evidencias abiertas, porque el servidor resuelve cada línea al escribirla. Si la configuración activa de algún dispositivo de destino usa la faceta, se comprueban la compatibilidad de tipos y el tamaño de la configuración resultante, incluido el intervalo finito de doble precisión para los números JSON. Una faceta JSON usada solo como atributo conserva su texto original. Durante una actualización gradual, `dcctl bulk-change status` muestra el recuento de escrituras aplicadas por el servidor cuando está disponible e indica cuándo los recuentos de evidencias de facetas requieren un punto de conexión actualizado.
- **Los cambios masivos pueden establecer una faceta de dispositivo.** Usa `facets.set` para establecer una faceta compartida declarada en una lista explícita de dispositivos. Si el valor es idéntico, se omite. Cada escritura confirmada por el servidor registra `SERVER_APPLIED` de inmediato. El cambio masivo requiere la aplicación del protocolo de escritura y la verificación de que no quedan filas huérfanas. Durante una actualización gradual, consulta el progreso de las facetas en los puntos de conexión actualizados.
- **Disponibilidad de cambios masivos.** `bulkChangeReadiness` indica el protocolo del controlador del servicio que responde y si cada tipo conocido está disponible para una lista explícita de dispositivos. Los tipos ejecutables son `config.set` y `facets.set`.
- **Detección de capacidades para cambios masivos con instantáneas.** `bulkChangeSnapshotCapabilities` informa del protocolo de planificación de instantáneas, los tipos admitidos y los límites efectivos del servicio que responde. El inicio de cambios masivos con instantáneas sigue sin estar disponible.
- **Quitar una contraseña ahora requiere una conexión de inicio de sesión único utilizable.** Los pods actualizados rechazan `clearPassword` cuando la única conexión de inicio de sesión único válida para la identidad está deshabilitada o carece de un documento de descubrimiento aprobado. Durante una actualización gradual, los pods anteriores aún pueden quitar la contraseña si esa conexión está habilitada pero carece de aprobación, lo que deja a la identidad sin forma de iniciar sesión. Comprueba que la conexión vinculada puede iniciar una sesión antes de quitar la contraseña durante la actualización.
- **Las reducciones de acceso combinadas siguen la misma regla que los cambios de ámbito.** Si el conjunto de roles se mantiene, `setMemberAccess` puede conservar o reducir el ámbito del miembro con las mismas reglas que `setMemberScope`. Cambiar el conjunto de roles sigue requiriendo permiso para asignar los roles solicitados. Ampliar el ámbito mientras se conserva un permiso delegado de confirmación de alarmas sigue requiriendo `alarm:write` y `role:write`.
- **Métrica de la reautenticación con segundo factor.** Si una reautenticación se detiene porque la sesión terminó antes de comprobar el código, ahora cuenta en `credential_checks_total` con el resultado `error`. Antes contaba como `success`.
- Más escrituras de dcctl se detienen ahora cuando otro operador toma el bloqueo del clúster. Esto abarca la eliminación de la base de datos en `dcctl destroy`, la preparación de la base de datos de la barrera de despliegue y un arranque que esperó la admisión de otra instancia en la base de datos compartida. Si se pierde el bloqueo durante el registro final de una actualización fallida, ahora se informa junto con el error del despliegue. Una actualización de estado rutinaria del operador entre la lectura de la instancia y el registro del resultado ya no deja una actualización correcta marcada como en curso: el resultado se vuelve a leer y se registra. Cuando no se pudo eliminar un Secret de credenciales porque había cambiado, el aviso indica solo el comando de dcctl que hay que volver a ejecutar, nunca una eliminación por nombre.
- **Transferencias más seguras del bloqueo del clúster.** `dcctl install` y `dcctl upgrade` vuelven a comprobar el bloqueo del clúster al reintentar la configuración de la base de datos y antes de cada publicación de rutas de alertas. La limpieza verifica la identidad y la revisión de los objetos que elimina, y la finalización de la actualización respeta una eliminación de la instancia en curso. Si falla la limpieza del plan guardado, se muestra una advertencia y se conserva el resultado de la actualización.
- **Comprobantes de envío de comandos.** El servicio de entrega de comandos reintenta las escrituras de auditoría si hay contención por el bloqueo de capacidad del diario de un inquilino. Cada grupo de reintentos tiene su propio plazo y los reintentos se ejecutan cuando les toca, incluso si el tráfico de envío es continuo. Cada proceso mantiene hasta 64 grupos de reintentos pendientes. Un registro de auditoría que supera ese límite no se reintenta y se cuenta bajo `queue_full`; el comando en sí no se ve afectado.
- **Capacidad del diario de control.** Solo las filas nuevas del diario consumen capacidad adicional. Las filas que repiten una clave de comprobante existente no ocupan capacidad adicional. El diario puede hacer un último intento de escritura durante un breve período de gracia tras vencer el plazo de reintento del bloqueo de capacidad.
- **Acceso a los eventos cuando un dispositivo deja de pertenecer a un cliente o grupo.** La visibilidad de los eventos nuevos, en directo y en el historial, se basa en las asignaciones a clientes y las pertenencias a grupos de acceso vigentes. Una vez detenidos todos los pods de gestión de dispositivos de la versión anterior, eliminar una asignación o pertenencia surte efecto en el siguiente evento que se resuelva tras el cambio. Un evento que ya se estaba resolviendo cuando se confirma el cambio, y cuya consulta de dispositivo se hizo antes, puede conservar el acceso anterior. La consulta de dispositivo existente comprueba los datos de acceso en caché, sin añadir consultas de base de datos cuando la caché está al día. Los eventos ya registrados conservan su acceso original.
- **Ayuda de `dcctl`.** `dcctl --help` ahora explica cómo deben comprobar los scripts los estados HTTP o los códigos de error de GraphQL. La ayuda de actualización explica cómo actualizar instalaciones hechas solo con el chart y cómo funcionan las comprobaciones previas de la vista previa de MQTT 5. La ayuda de exportación de uso explica por qué se rechazan las exportaciones mientras se purga un inquilino.
- La gestión de dispositivos ya está conectada a la comprobación de permisos de la gestión de usuarios para las confirmaciones delegadas de alarmas. Cada propuesta se comprueba con la sesión de quien la presenta y se rechaza siempre que la gestión de usuarios no confirme los permisos vigentes. La gestión de usuarios añade también las consultas en vista previa `delegatedAlarmAckProposalAuthority` y `delegatedAlarmAckReviewAuthority`: la primera comprueba la pertenencia vigente de quien propone a un cliente, y la segunda comprueba la sesión propia de quien revisa, su segundo factor actual y ambas pertenencias vigentes. Se trata solo de trabajo preparatorio: ninguna API publicada envía todavía estas propuestas, y la comprobación sigue desactivada de forma predeterminada en la gestión de usuarios. Cuando se pueda presentar, una propuesta registrará un comprobante sin modificar ninguna alarma.
- **Una sugerencia más precisa al aprobar una versión del ejecutor.** `dcctl` sugiere ejecutar el `dcctl install` de esta versión cuando Kubernetes devuelve un error BadRequest con el diagnóstico `unknown field "spec.approvedReleases"`.
- **El ejecutor toma decisiones con datos actuales de Kubernetes.** Cuando una operación necesita la `Instance` de destino, el ejecutor la consulta directamente en el servidor de la API. Antes de registrar una decisión, también consulta allí la `InstanceOperation`. Si la operación consultada en la API ya tiene un resultado definitivo, el ejecutor conserva el estado registrado y no añade otra decisión a `dc_executor_decisions_total`.
- **FleetManager (Preview): un observador opcional en el operador.** El binario del operador incorpora un modo `--fleet-manager` y un tipo `FleetManager` de ámbito de clúster en `core.devicechain.io/v1alpha1`. En este modo el operador solo vigila los recursos `FleetManager` y registra cada uno que observa; no actúa sobre nada. El modo no se puede combinar con `--executor`. Los manifiestos predeterminados del operador no instalan ni la CRD ni el modo, por lo que una instancia que instale o actualice no se ve afectada salvo que los despliegue usted mismo.
- **Herramientas de compilación de la versión.** Las compilaciones de la versión usan Go 1.27.5 y `golang.org/x/net` v0.64.0.
- **Cambios de MFA y aceptación de invitaciones.** Antes de iniciar la configuración de MFA, sustituir los códigos de recuperación o desactivar MFA, user-management vuelve a comprobar la identidad y rechaza el cambio si la identidad ya no existe, está deshabilitada o ha cambiado la época de la sesión. La aceptación de invitaciones, la asignación de roles de sistema y la incorporación de miembros por parte de un operador comprueban el estado actual de la identidad bajo el mismo bloqueo antes de guardar los cambios. Si al aceptar una invitación en paralelo se establece primero la contraseña de la cuenta, se rechaza la asignación del rol o la incorporación del miembro. Las solicitudes simultáneas también se resuelven correctamente en más casos: quitar una contraseña y desvincular una conexión de inicio de sesión se comprueban una después de otra, así que no pueden tener éxito ambas y dejar la cuenta sin forma de iniciar sesión; quitar a un miembro y que ese miembro acepte una invitación ya no entran en conflicto; dos inquilinos que invitan a la vez a miembros del otro lo consiguen ambos; y la aceptación de una invitación ya no sustituye una contraseña que otra solicitud acaba de establecer.
- **`dcctl install` escribe la CRD de Instance solo tal como la comprobó.** La aplicación del operador ahora escribe la CRD de Instance solo si tiene el mismo UID y `resourceVersion` que en la última comprobación de almacenamiento. Si la comprobación no encontró ninguna CRD, la aplicación solo la crea. Si la CRD se reemplazó o se editó después de la comprobación, o si se creó una entretanto, la instalación se detiene antes de aplicar nada más y le pide que la vuelva a ejecutar, lo que comprueba la CRD de nuevo. La instalación también confirma que sigue manteniendo el arrendamiento del clúster antes de cada objeto de la aplicación del operador, no solo una vez antes de empezar.
- **`dcctl instances rewrite-storage --kube-context <context>` completa el traslado del almacenamiento de Instance.** Una vez que `dcctl install` ha cambiado las nuevas escrituras de Instance a `v1`, el comando reescribe a través del endpoint `v1` cada Instance almacenada antes del cambio, comprueba un listado nuevo de todas las Instances y solo entonces elimina `v1beta1` de `status.storedVersions` de la CRD de Instance. Necesita el mismo comprobante verificado `dc-instance-storage-snapshot` que exigió la instalación, mantiene el bloqueo del clúster mientras se ejecuta y espera un minuto desde que ve por primera vez el almacenamiento `v1` antes de reescribir, para dar tiempo a que todos los servidores de API adopten el cambio; Kubernetes no informa de la versión de almacenamiento de cada servidor, así que esta espera es un margen, no una prueba. Si cambia la generación de la CRD entre ejecuciones, la espera vuelve a empezar. Vuelva a ejecutarlo para reanudar una reescritura interrumpida, incluso una detenida después de retirar `v1beta1`. Una CRD que `dcctl install` creó en un clúster nuevo almacena `v1` desde el principio y queda registrada como sin necesidad de reescritura. Ambas versiones de la API de Instance siguen ofreciéndose. Mientras `v1beta1` siga en `status.storedVersions`, el comando comprueba los permisos de reescritura antes de realizar escrituras de migración, incluidos los permisos para actualizar Instance, acceder al ConfigMap de punto de control y actualizar el estado de la CRD. La página del bloqueo del clúster enumera estos permisos.
- **MQTT 5 Preview.** El servicio no se inicia si el broker deniega la suscripción para cerrar sesiones o la de control del servicio. Si la denegación ocurre más tarde, el servicio cierra las conexiones activas y deja de aceptar sesiones. Restablezca ambos permisos y reinicie el servicio. Preview sigue desactivado de forma predeterminada.
- **`tenantGovernance` de user-management añade el campo `incarnation`.** Es la hora de creación del tenant, así que cambia cuando se reutiliza un token de tenant. Device-management lo lee para marcar las sesiones de la vista previa de MQTT 5 a las que más adelante se podrían ofrecer envíos QoS 1. QoS 1 sigue desactivado en todos los perfiles publicados. Mientras sigan en ejecución pods de user-management de la versión anterior, el campo puede faltar; los dispositivos afectados se conectan solo con QoS 0. Lo mismo ocurre siempre que user-management no puede dar una respuesta completa: la sesión se admite con QoS 0, sin la marca, sujeta a las comprobaciones de autenticación habituales. Un tenant que user-management confirma que no existe o que se ha eliminado se rechaza.
- **Configuración de los procesos de la vista previa de MQTT 5.** El receptor `dc-mqtt5-frontend` lee `DC_MQTT5_PREVIEW_GENERATION` y `DC_MQTT5_LISTENER_PASSWORD` para QoS 1. El proceso de transferencia de event-sources lee la misma generación y sus propias contraseñas, `DC_MQTT5_WORKER_PASSWORD` y `DC_MQTT5_HANDOFF_APP_PASSWORD`. Si se configura alguna de las variables de un proceso, este solo arranca si están todas las que necesita y la generación es un entero positivo sin ceros a la izquierda. Deje estas variables sin configurar para que el receptor siga en QoS 0 y la transferencia permanezca desactivada.
- **Estado del despliegue de imágenes multiplataforma.** Cuando `dcctl` fija la imagen de un área a un índice, el operador reconoce la versión en ejecución tanto si el entorno de ejecución informa del resumen del índice como si informa del resumen del manifiesto que ese índice indica para el sistema operativo y la arquitectura del propio nodo. Un resumen ajeno, el manifiesto de otra plataforma o la ausencia del ID de imagen del entorno de ejecución mantienen la actualización en curso. Para leer la plataforma de cada nodo, el ClusterRole del operador obtiene `get` sobre `nodes`.
- **Actualizaciones de dispositivos.** Una vez actualizados todos los pods de update-management, una asignación retrasada ya no puede sustituir la asignación vigente del dispositivo de reemplazo. Si un error de base de datos interrumpe el envío al dispositivo de prueba, el envío queda pendiente hasta que se reintente y los grupos posteriores esperan.
- **Registros más silenciosos de fallos de comprobantes y recargas compartidas del acceso a eventos.** Cuando no se puede guardar un lote de comprobantes de uso, la inferencia de IA y los conectores de salida siguen contando en sus métricas de comprobantes cada comprobante que no se pudo guardar, pero registran el aviso como máximo una vez por minuto por proceso de cada servicio, en lugar de una vez por lote fallido. Además, la gestión de dispositivos comparte ahora una única carga de base de datos entre las recargas simultáneas de la caché de acceso a eventos para la misma clave y versión del grafo, lo que reduce la carga de la base de datos en ráfagas de recarga.
- **Validación de índices de imágenes de las versiones.** `dcctl` puede leer manifiestos de versión que verifican el digest del índice de imágenes publicado y sus entradas para Linux amd64 y arm64 sin contactar con el registro. Los manifiestos de versiones anteriores se pueden seguir leyendo.
- **Validación de la reproducción de eventos fallidos.** `dcctl replay preflight` informa de un bloqueo si una carga de trabajo que solo necesita `instance-runtime` puede leer `rootKey` del Secret dedicado `dci-<id>-root-key` mediante un volumen o una variable de entorno. Al verificar el manifiesto de reproducción, también se rechazan las declaraciones de aprobación firmadas que contienen claves JSON duplicadas, incluidas las que coinciden al aplicar las reglas de Unicode para comparar sin distinguir mayúsculas y minúsculas.
- **Límite de permisos de los tokens de servicio.** El límite ahora permite que `event-management` solicite `usage:read` en preparación para futuros informes de uso.
- **Métricas de emisión de tokens de área.** `devicechain_usermanagement_area_mint_requests_total` ahora incluye series con `area="fleet-manager"`. Se inicializan en cero y permanecen en cero en un despliegue de instancia.
- **Consulta de preparación de las reservas de control por inquilino (informativa).** `tenantControlAdmissionReadiness`, en la API GraphQL de administración y con `tenant:read`, informa por inquilino de los bloqueos que impedirían aplicar las reservas: procesos de escritura antiguos, observaciones ausentes, evidencias obsoletas de política o envío y protecciones de la base de datos. Es una consulta de solo lectura con carácter informativo. El censo de procesos de escritura del que depende está desactivado por defecto: con `claimReadinessCensus.enabled: false`, user-management no tiene credencial para enumerar los pods, por lo que cada inquilino informa `WRITER_INVENTORY_UNAVAILABLE` y `STORE_EVIDENCE_UNAVAILABLE` para device-management y command-delivery, y la consulta no puede identificar procesos de escritura antiguos. Al establecer `claimReadinessCensus.enabled: true` en el chart de Helm, solo user-management recibe una ServiceAccount dedicada que puede enumerar los pods del espacio de nombres de la instancia. La consulta sondea los procesos de escritura accesibles con credenciales de corta duración vinculadas al inquilino, al área y al pod, y utiliza como máximo una respuesta completa y verificada de evidencias del almacén por área. También considera los pods que aún no han terminado y que hacen referencia a Secrets conocidos con credenciales compartidas, independientemente de sus etiquetas, e informa como bloqueos de los procesos de escritura que no puede verificar. Ningún inquilino aparece como preparado en v1.16, porque la aplicación de las reservas necesita compatibilidad del registro que esta versión no incluye. No espere a que desaparezcan los bloqueos. Las reservas siguen en modo SHADOW durante toda la versión v1.16, incluso cuando un bloqueo habría rechazado un comando o una escritura de atributos compartidos.
- **Reintentos más seguros de `dcctl upgrade`.** La actualización solo publica la fecha de caducidad del certificado del bróker cuando todos los brókeres informan de la fecha que figura en el Secret. Si una ejecución anterior omitió el reinicio y los brókeres siguen sirviendo el certificado anterior, reinicie el StatefulSet del bróker y vuelva a iniciar la actualización. Si falla la aplicación del release de Helm, `dcctl` confirma que sigue manteniendo el arrendamiento del clúster antes de cada reinicio de recuperación de un Deployment de servicio.
- **Métricas de comprobantes de uso.** Cuando están desplegados, la inferencia de IA y los conectores de salida registran comprobantes de uso en segundo plano según los recursos disponibles. Cada servicio cuenta, por motivo, los comprobantes que no pudo guardar. El guardado de comprobantes tiene un tiempo limitado que se reparte entre los inquilinos. Los comprobantes puestos en cola antes de que terminara el borrado de un inquilino no se guardan y se cuentan bajo `tenant_purged`. `dcctl usage export` sigue informando del uso de eventos.
- **Capacidad de la cola de comprobantes de uso.** Los pods de inferencia y conectores salientes limitan a cada inquilino a la mitad de su cola de comprobantes pendientes y reservan las últimas 256 plazas para inquilinos sin comprobantes pendientes, para que el retraso de un inquilino deje espacio a los demás cuando se retrasen las escrituras. Los pods actualizados cuentan los comprobantes que no pudieron guardar por `tenant` y `reason` en los nuevos contadores `ai_inference_usage_receipts_lost_by_tenant_total` y `connector_usage_receipts_lost_by_tenant_total`. Los primeros 256 inquilinos con esos comprobantes tienen su propia etiqueta `tenant`; los siguientes comparten `tenant="__overflow__"`. Los contadores por motivo siguen informando los totales de todos los inquilinos.
- **Reutilización de tokens de paneles.** Si se elimina un panel y se reutiliza su token, una consulta pendiente del visor ya no puede mostrar una versión histórica del nuevo panel y una eliminación pendiente deja intacto el nuevo panel. La eliminación también espera a que termine la publicación que mantiene bloqueado el panel. Durante una actualización gradual, estas protecciones se aplican a las consultas y eliminaciones que procesan los pods actualizados.
- **Procesamiento de eventos.** Las publicaciones tardías de reglas bloqueadas durante la eliminación de un inquilino ya no reactivan la detección. Si una reparación guarda las reglas pero no puede volver a cargar la versión activa del perfil, la siguiente conciliación reintenta la instalación sin reiniciar el servicio.
- **Recuentos de configuración de automatización.** Los recuentos de los demás inquilinos siguen actualizándose cuando un inquilino inactivo tiene muchas solicitudes pendientes o no se puede leer una intención publicada.
- **Proveedores de IA.** Si un cambio de destino falla por una edición simultánea o un error de escritura en la base de datos, el proveedor conserva su clave de API original. La inferencia ahora comprueba la asignación del modelo y los permisos de acceso en la misma instantánea de la base de datos.
- **`dcctl destroy` se detiene si la instancia cambió después de tu confirmación.** Destroy pide confirmación antes de tomar el bloqueo del clúster. Si otro operador destruye o reconstruye la instancia entretanto, destroy ahora se detiene antes de eliminar nada y te pide que lo vuelvas a ejecutar. Un destroy que se detiene porque otra operación mantiene el bloqueo ya no deja el marcador local que hacía que `dcctl bootstrap` y `dcctl upgrade` rechazaran la instancia.

### v1.15.0 — las comprobaciones de permisos siguen al inicio de sesión y las bases de la API de Instance llegan como Preview {#v1150-upgrade}

#### Antes de actualizar a v1.15.0 {#v1150-before-upgrade}

- **Actualiza primero el clúster, con el dcctl de esta versión.** En una instancia gestionada con `dcctl`, ejecuta `dcctl install` con la configuración de tu clúster usando el `dcctl` de v1.15.0 y después `dcctl upgrade` para cada instancia, como se describe en [actualizaciones progresivas](#rolling-upgrades). En una instalación hecha solo con el chart, sigue [actualizar una instalación hecha solo con el chart](#chart-only-upgrade).
- **Mensajes de error de dcctl más seguros.** Al iniciar sesión o realizar solicitudes GraphQL, dcctl ya no repite el texto de error que envía el servidor, que podía reproducir el contenido de la solicitud, como las credenciales. Un fallo HTTP indica el endpoint y el estado HTTP. Un rechazo de GraphQL indica los códigos de error que sirve DeviceChain, con una descripción fija para los que dcctl reconoce, y un rechazo genérico para un código desconocido o ausente. Un script que buscaba el mensaje del servidor en la salida de dcctl debe buscar el código de error o el estado HTTP.
- **Ejecutor (Preview): versiones aprobadas y protocolo de ejecutor 2.** El ejecutor en el clúster ahora rechaza una solicitud Bootstrap o Upgrade como `ReleaseNotAllowed` salvo que la solicitud nombre su versión en el nuevo campo `spec.release` y esa versión esté aprobada en el registro. `dcctl executor releases allow` aprueba la versión del `dcctl` con el que lo ejecutas. Registra los digests del chart y de las imágenes de la versión en el nuevo campo `spec.approvedReleases` de `ExecutorEnrollment/cluster`. Una aprobación no se puede editar ni eliminar. Un `dcctl` publicado ahora muestra el digest de la lista de artefactos de su versión en una nueva línea `manifest:` de `dcctl version`. El `dcctl executor enroll` de esta versión declara el protocolo de ejecutor 2, así que registra con él la imagen de ejecutor de esta versión: una imagen de ejecutor de una versión anterior marca el registro como `ProtocolUnsupported` y no decide ninguna solicitud. El protocolo de un registro nunca baja, y una aprobación requiere el protocolo 2, así que el clúster rechaza el `dcctl executor enroll` de una versión anterior. Normalmente ese comando se detiene antes de cambiar nada, porque el operador del clúster no es el que espera; si el operador no lleva identidad, puede apuntar el ejecutor a su propia imagen antes de que el clúster rechace el registro, y volver a ejecutar el `dcctl executor enroll` de esta versión lo restaura. El ejecutor sigue sin ejecutar ninguna operación en esta Preview.
- **Una instancia que usa `instance.existingSecret`: `dcctl upgrade` no prepara por usted una copia de montaje del Secret de configuración.** Esta versión añade el valor opcional del chart `instance.configMountSecret` (véase más abajo), pero `dcctl upgrade` solo lee el Secret externo `dci-<id>-config`, y lo rechaza si la entrada `instance` no se puede analizar o la entrada `instance-runtime` no es válida; no crea una copia de montaje versionada de él y nunca establece ese valor. Mantenga el Secret al día como hasta ahora: necesita las entradas `instance` e `instance-runtime`, y `instance.existingSecretChecksum` debe ser el sha256 de `instance-runtime`, con 64 caracteres hexadecimales en minúsculas. Deje `instance.configMountSecret` vacío salvo que haya creado usted mismo una copia.
- **Antes de configurar `spec.recovery`.** Instala la CRD de Instance actualizada y usa el `dcctl` de esta versión de DeviceChain. Para preservar la política, la versión anterior de `dcctl` rechaza las escrituras de declaraciones que contienen el campo de recuperación, incluidas las que se realizan durante la inicialización y la actualización.

- **Estado de dispositivos y políticas de notificación durante la actualización.** Una réplica de device-state o de notification-management de v1.14 puede informar `cached plan must not change result type` en una lectura del estado de dispositivos o de las políticas de notificación que reutilice una instrucción preparada antes de la migración; cada una de esas instrucciones falla una vez en cada conexión a la base de datos y después se prepara de nuevo. Repite la solicitud o envíala a una réplica ya actualizada.
- **Preparación para actualizar a v2.0.** Si ingress-nginx sirve tu instancia, sigue la [guía de transición a Gateway](./ingress-cutover.md) y comprueba los nombres de host actuales a través del Gateway antes de retirar el controlador. Si una solicitud de credenciales de cliente envía `resource`, actualiza el cliente para que envíe un `scope` explícito con los permisos que utiliza. Para las copias de seguridad, traslada las credenciales de `endpointUrl` a la configuración de credenciales del proveedor y usa una URL sin información de usuario, consulta ni fragmento. Prueba la copia de seguridad y la restauración con la configuración actualizada antes de pasar a v2.0.
- **Una primera instalación con más de una réplica de device-management ya no se bloquea al arrancar.** En v1.14 y versiones anteriores, dos pods de un servicio que arrancaban a la vez podían quedarse esperando el uno al otro para siempre: un pod tiene el bloqueo de migración del esquema y construye un índice sin bloquear escrituras, lo que espera a toda sentencia abierta más antigua de la base de datos, incluida la espera del otro pod por ese mismo bloqueo. Los pods se reiniciaban entonces una y otra vez por su sonda de arranque, y una instalación nueva de alta disponibilidad de v1.14 podía mostrar los pods de device-management en un bucle de reinicios. Ahora un pod espera el bloqueo de migración reintentando sin mantener ninguna sentencia abierta, así que la construcción del índice no lo espera más que un breve intento de tomar el bloqueo. Un pod de esta versión que tiene el bloqueo también cancela a un pod de una versión anterior que esté frenando así la construcción de un índice; ese pod antiguo se reinicia, quizá más de una vez mientras duran las construcciones, y arranca con normalidad en cuanto la migración termina. Un pod de esta versión que aún espera el bloqueo hace lo mismo. Cancelar otra sesión depende de los permisos del rol de base de datos con el que se conecta el servicio: PostgreSQL permite a un superusuario cancelar cualquier sesión, y a cualquier otro rol solo las sesiones de roles que no son superusuario de los que es miembro (o mediante el rol `pg_signal_backend`). Si el rol no tiene ese permiso, el pod registra que no pudo cancelar al que espera y continúa, y una actualización iniciada mientras dos pods de v1.14 están atascados de esta forma no se resuelve sola: use la solución de una sola réplica que se indica más abajo. Si la sesión de base de datos que tiene el bloqueo de migración termina mientras la migración se ejecuta, por ejemplo en una conmutación por error de la base de datos, el pod cancela ahora la migración en pocos segundos, falla su arranque y lo reintenta, en lugar de continuar junto al pod que toma el bloqueo a continuación. **En v1.14**, si los pods de device-management entran en un bucle de reinicios en una primera instalación, escala device-management a 1 réplica hasta que su migración termine y el pod esté listo, y después vuelve a escalarlo.
- **Los hashes de acceso al broker de MQTT 5 Preview deben usar un coste de bcrypt entre 04 y 31, ambos incluidos.** El listener MQTT 5 es código de vista previa que esta versión no despliega, y el valor del chart `brokerAdmin.mqtt5Preview`, que solo prepara la topología del broker, está desactivado por defecto; una instalación o actualización que lo deja desactivado no se ve afectada. Los dispositivos siguen usando el endpoint del broker de la plataforma. Si establece usted mismo la entrada de OpenTofu `nats_mqtt5_preview`, la ejecución se detiene si uno de sus hashes de acceso usa un coste fuera de ese intervalo. Los hashes generados por dcctl ya cumplen este requisito. Si proporcionó un hash con un coste no admitido, vuelva a calcular el hash de la contraseña de acceso existente con un coste de 04 a 31 antes de volver a establecer esa entrada. Sustituir solo el hash por el de otra contraseña bloquea a los pods que aún usan la contraseña actual.
- **Los hashes de acceso al broker mal formados se rechazan al instalar o actualizar.** Los hashes de acceso al broker de cada área ahora se validan como hashes bcrypt completos (`$2a$`, `$2b$` o `$2y$`, un coste de 04 a 31 y 53 caracteres más) y no solo por el prefijo `$2`, porque el broker no puede autenticar un acceso cuyo hash almacenado no es un hash bcrypt utilizable. Los hashes escritos por `dcctl` ya lo cumplen, así que una instancia válida no requiere ninguna acción; un valor de `nats_login_password_bcrypts` suministrado a mano que no sea un hash bcrypt completo ahora detiene la ejecución con un error de validación. Reemplácelo por la salida de `dcctl`.
- **Dos nombres de variables de entorno los establece ahora solo el chart.** El `extraEnv` de un área funcional ya no puede establecer `DC_POD_UID`, en ninguna área, ni `DC_REPLAY_WRITER_ROLLOUT`, en `event-management`. El chart establece ambas por sí mismo, a partir del UID del propio pod y de la estrategia de actualización del Deployment, y una entrada posterior con el mismo nombre las sustituiría. Una versión que establezca cualquiera de las dos no se renderiza y nombra la entrada: elimínela antes de actualizar. Ninguna versión anterior establecía `DC_POD_UID`, así que `dcctl upgrade` descarta una entrada con ese nombre de los valores de `lwm2m-ingest` y `sparkplug-ingest` que traslada, e imprime la entrada que descartó. En cambio, la rechaza antes de cambiar nada cuando el `pskEnv` de una identidad LwM2M, el `passwordEnv` de una fuente Sparkplug u otra entrada de `extraEnv` (mediante `$(DC_POD_UID)`) lee `DC_POD_UID`, porque la identidad o la fuente recibirían entonces el UID del pod en lugar de su credencial. Un archivo de `--sparkplug-source` cuyo `broker.passwordSecretRef` lea la clave raíz de la instancia (el Secret de la clave raíz, o la entrada `instance` del Secret de configuración de la instancia o de un Secret con el nombre de una de sus copias) también se rechaza antes de cambiar nada, incluso con `--dry-run`: haga que apunte al Secret que contiene la contraseña del broker. Para actualizar, vuelva a suministrar las identidades con `--lwm2m-identities` o las fuentes con `--sparkplug-source`, o retírelas con `--withdraw-lwm2m-identities` o `--withdraw-sparkplug-sources`. Una entrada de `extraSecrets` con un nombre como el de una copia de montaje versionada (`dci-<id>-config-mount-` seguido de 16 caracteres hexadecimales en minúsculas) se sigue aceptando, salvo que el Secret con ese nombre sea una copia que preparó `dcctl` o la que selecciona `instance.configMountSecret`. Una referencia de `extraEnv` a la entrada `instance` de un Secret con un nombre así se rechaza en todo renderizado, porque un renderizado sin acceso al clúster, como `helm template` o Argo CD, no puede distinguir ese Secret de una copia preparada, que contiene la clave raíz de la instancia. En `dcctl upgrade`, cuando la referencia se traslada en `lwm2m-ingest` o `sparkplug-ingest`, vuelva a suministrar las identidades o las fuentes (o retírelas): `dcctl` escribe entonces el `extraEnv` de esa área por sí mismo.
- **Una aprobación de una revisión de automatización queda ligada a la cuenta que la dio.** Cuando alguien aprueba una revisión de automatización, DeviceChain registra qué cuenta la aprobó, y una publicación protegida comprueba que esa misma cuenta sigue cumpliendo los requisitos. La aprobación sigue contando después de que quien aprobó cierre la sesión. Deja de contar cuando se terminan todas las sesiones de esa cuenta: se elimina el correo y se vuelve a crear, se establece o restablece la contraseña o el segundo factor, se deshabilita la cuenta o un administrador cierra todas sus sesiones. Si eso ocurre mientras una revisión que aprobó todavía espera otras aprobaciones, la persona puede volver a aprobarla y la nueva aprobación sustituye a la anterior. Las aprobaciones dadas antes de la actualización se comprueban como antes. Durante la actualización, aprobar una revisión puede rechazarse como no disponible hasta que todos los pods de user-management ejecuten la nueva versión; vuelva a aprobar cuando termine el despliegue. Por la misma razón, publicar un perfil protegido con una aprobación dada en esta versión puede rechazarse con `REVIEW_UNAVAILABLE` mientras un device-management ya actualizado siga alcanzando un pod de user-management de v1.14; no se publica nada y la revisión no se consume, así que repita la publicación cuando todos los pods de user-management ejecuten la nueva versión.
- **La vinculación de una cuenta de inicio de sesión único queda ligada al navegador que la inició, y una contraseña de invitación debe volver a iniciar sesión antes.** `beginSsoLink` establece ahora en su respuesta una cookie HttpOnly de corta duración, y el retorno del proveedor de identidad vincula la cuenta solo en el navegador que tiene esa cookie: una dirección iniciada en un navegador y abierta en otro se rechaza con `error=link_browser_mismatch` y no vincula nada. Llame a `beginSsoLink` desde el navegador que visitará la dirección que devuelve; un cliente que la llama desde otro lugar y entrega la dirección a un navegador ya no puede completar una vinculación. Una cuenta cuya contraseña se estableció al aceptar una invitación también debe volver a dar su contraseña para vincular, y un código de su autenticador, o un código de recuperación, cuando tiene un segundo factor: `beginSsoLink` acepta los nuevos argumentos opcionales `password` y `mfaCode`, y sin ellos rechaza con `SSO_LINK_STEP_UP_REQUIRED` o `SSO_LINK_MFA_REQUIRED` (`SSO_LINK_STEP_UP_FAILED` si la contraseña o el código no son correctos). La consola pide ambos cuando el servidor los pide. Un navegador mantiene una sola vinculación en curso: iniciar una segunda reemplaza la cookie de la primera, que entonces vuelve con `error=link_browser_mismatch`. **Durante la actualización progresiva:** un pod de la versión anterior no liga la vinculación al navegador ni pide la nueva verificación, así que una vinculación iniciada y devuelta en esos pods se completa como antes, también para una cuenta cuya contraseña provenga de una invitación: la nueva verificación rige cuando ningún pod de la versión anterior atiende la API, y la vinculación al navegador hasta 10 minutos después, como se explica a continuación. Una vinculación iniciada en un pod de la versión anterior cuyo retorno llega a un pod actualizado se completa sin la vinculación al navegador, salvo que la contraseña de la cuenta provenga de una invitación, en cuyo caso se rechaza con `error=link_step_up_required` y hay que iniciarla de nuevo; esto dura hasta 10 minutos después de que se detenga el último pod de la versión anterior. Una vinculación iniciada en un pod actualizado cuyo retorno llega a un pod de la versión anterior no vincula nada: ese pod no la reconoce, y hay que iniciarla de nuevo. Cuando su solicitud para iniciar una vinculación con la contraseña llega a un pod de la versión anterior, la consola muestra «El servicio se está actualizando. Vuelve a intentar la vinculación en un momento.». Una vinculación devuelta en el navegador equivocado a un pod de la versión anterior todavía consume la vinculación, en cualquier dirección, mientras que un pod actualizado la deja para el navegador correcto; hay que iniciarla de nuevo. Está previsto que la siguiente versión menor rechace cualquier vinculación que no esté ligada al navegador.
- **Inicio de sesión único durante la actualización progresiva.** Un pod de la versión anterior comparte con los pods actualizados el almacén de códigos de inicio de sesión, pero no escribe ni comprueba los nuevos campos de vínculo y de época de sesión. Por tanto, un código de inicio de sesión escrito o canjeado por ese pod no queda ligado al vínculo de identidad exacto por el que se resolvió, y no lo termina una revocación de sesiones ocurrida en el minuto anterior a su canje. La ventana se cierra 60 segundos, más 10 de margen, después de que se detenga el último pod de la versión anterior; después no puede canjearse ningún código sin esos campos. La administración de conexiones sigue disponible durante todo el despliegue, así que si elimina una conexión o cambia su lista de inquilinos mientras se ejecutan pods de ambas versiones, revise las membresías gestionadas de esa conexión cuando el despliegue termine y corrija las que sean incorrectas. Confirmar el alta de un segundo factor también puede provocar un interbloqueo entre un pod de la versión anterior y uno actualizado; PostgreSQL aborta uno de los dos lados y la persona ve un fallo. Confirme de nuevo; si vuelve a fallar, confirme cuando termine el despliegue.

#### Novedades de v1.15.0 {#v1150-whats-new}

- **Exporta el uso diario de eventos por inquilino con `dcctl usage export`.** Elige un intervalo de hasta 366 días en UTC y exporta en CSV o JSON para todos los inquilinos registrados o para un token de inquilino exacto. Si la purga de un inquilino seleccionado ha comenzado, antes o durante la exportación, la exportación falla y no escribe nada. La exportación incluye el nivel actual de cada inquilino. Una fila con `complete=true` tiene sus 24 acumulados por hora finalizados; un evento almacenado después de que se finalizara su hora no se cuenta, así que la cifra es definitiva para el acumulado pero no garantiza que se incluya cada evento almacenado. Exporta el historial de facturación antes de purgar un inquilino.
- **Una descarga de evidencias de un cambio masivo queda ligada al inicio de sesión del que procede.** Antes de enviar nada, la descarga comprueba ahora que el inicio de sesión del que procede el token del llamante sigue abierto, además de su membresía y sus permisos. En cuanto una persona cierra la sesión, o se terminan las sesiones de su cuenta, se rechaza toda descarga de evidencias o comprobación de exportación hecha con un token de ese inicio de sesión, aunque el token aún no haya caducado. Volver a iniciar sesión restablece el acceso.
- **Ejecutor (Preview): una solicitud Bootstrap declara lo que instalaría.** Una `InstanceOperation` de Bootstrap ahora lleva un bloque cerrado `spec.bootstrap`: un perfil, un tamaño y áreas funcionales adicionales opcionales, y nada más. Superada la comprobación de la versión, el ejecutor rechaza como `BootstrapInputInvalid` un Bootstrap sin bloque o con una opción que no conoce, rechaza como `BootstrapInputInvalid` un bloque cuyo perfil y áreas adicionales resuelven a un área sin imagen en la versión aprobada en el registro, registra el digest de las opciones aceptadas en el nuevo `status.inputDigest`, que queda fijado junto con el veredicto y no puede cambiar después, y rechaza como `BootstrapDigestMismatch` una solicitud cuyo `spec.bootstrapDigest` opcional es el digest de otras opciones. El bloque requiere el protocolo de ejecutor 2 y no se puede cambiar una vez creada la solicitud. El ejecutor sigue sin ejecutar ninguna operación en esta Preview.
- **La reproducción de eventos fallidos sigue bloqueada en esta versión.** La versión publica los artefactos del manifiesto de reproducción que usará una versión posterior para activarla, pero publicarlos no activa la reproducción. Sigue sin estar disponible: `dcctl` y el chart se niegan a habilitarla, los servicios ignoran el ajuste `infrastructure.messaging.failedEventReplay` de la configuración de la instancia (`dcctl` rechaza un valor `true` en la instalación y en la actualización, y el valor del chart `failedEventReplayEnabled` está reservado y debe seguir en `false`), y la mutación GraphQL `replayFailedEvents` se rechaza; la consulta `failedEventReplay` sigue leyendo el estado de los trabajos de reproducción existentes. Deje ambos ajustes desactivados o sin definir; no hace falta ninguna acción. La procedencia de los eventos fallidos (`dcctl events failed --provenance`) no se ve afectada.
- **Vigencia del inicio de sesión para el proveedor (vista previa).** La API de administración de la instancia añade `identitySessionStanding`, que indica si el inicio de sesión de un token de identidad todavía se puede usar: no se ha cerrado ni ha caducado, y desde entonces la identidad no se ha eliminado, deshabilitado ni se han cerrado todas sus sesiones. Solo puede llamarla el propio token de servicio del gestor de flota, y solo con la consulta exacta que se le proporciona. Ese token no puede llamar a ninguna otra operación de administración. Se rechaza a cualquier otro llamante, incluido un superusuario.
- **Un valor del chart para un montaje versionado de un Secret de configuración de instancia suministrado externamente.** El chart tiene un nuevo valor opcional, `instance.configMountSecret`, que solo se usa junto a `instance.existingSecret`. Nombra una copia versionada del Secret `dci-<id>-config`, `dci-<id>-config-mount-` seguido de 16 caracteres hexadecimales en minúsculas, que los pods montan en lugar del original. Usted crea la copia y establece el valor; `dcctl upgrade` no la prepara en esta versión. El Secret original conserva su nombre, ambas entradas y la clave raíz original, y `dcctl` lo sigue leyendo para encontrar la instancia. Si se deja vacío, nada cambia.
- **Vista previa de la API Instance.** Ambas versiones de la API Instance admiten referencias opcionales y versionadas a políticas de copia de seguridad y custodia en `spec.recovery`. La vista previa del proveedor permite consultar el inventario y revisar un plan de adopción en modo de solo observación. Se ejecuta como el comando independiente `fleet-provider`, que no forma parte de los artefactos de esta versión y todavía no está empaquetado para su instalación; para probarlo, compílelo desde el árbol de código fuente y siga el README que lo acompaña. Cada elemento indica si su observación de disponibilidad corresponde a la declaración actual y, una vez observado, cuándo se obtuvo la observación y su antigüedad. La vista previa no ofrece acciones ejecutables. Los planes de adopción resuelven las instancias registradas en esta versión o en v1.14.0. Una solicitud al proveedor debe llevar un token de identidad que nombre su inicio de sesión (la reclamación `sid`) además de la encarnación de la identidad; un token sin identificador de inicio de sesión se rechaza con HTTP 401, igual que el actor de un verificador personalizado que lo omita. Todo token de identidad que emite user-management lo lleva, así que ningún token emitido por él se rechaza de nuevo. Un permiso del proveedor indica la encarnación actual de la identidad además de su nombre de inicio de sesión, por lo que deja de aplicarse a los tokens emitidos después de que la identidad se elimine y se vuelva a crear, se deshabilite, se cierren todas sus sesiones o se establezca o restablezca su contraseña o su segundo factor. Un token emitido antes del cambio sigue funcionando hasta que caduca. Vuelve a concederlo después de cualquiera de estos casos.
- **Un cierre de sesión surte efecto de inmediato con mensajería replicada.** Cuando la capa de mensajería se ejecuta con más de una réplica, un cierre de sesión surte efecto en la siguiente renovación de token, selección de inquilino o comprobación de sesión, sin esperar a que todas las réplicas lo apliquen. Antes, una de esas comprobaciones podía responderla una réplica que aún no había aplicado el cierre de sesión, de modo que una credencial de la sesión terminada podía aceptarse durante un breve periodo. Las comprobaciones de sesión se leen ahora de la réplica que lidera el almacén de sesiones. Cada comprobación hace una pequeña lectura en esa réplica; no hay nada que configurar.
- **Un código de recuperación usado para volver a autenticarse queda registrado, y una vinculación rechazada en el navegador equivocado nombra su cuenta.** Un código de recuperación aceptado cuando una persona vuelve a dar su contraseña y un código dentro de una sesión (para vincular una cuenta de inicio de sesión único, reemplazar sus códigos de recuperación o quitar su autenticador) escribe ahora una fila de auditoría `mfa_recovery_code_used` con la etiqueta `reauth`, como ya lo hacía un código usado para iniciar sesión (sin etiqueta). La fila `sso_refused` que se escribe cuando el retorno de una vinculación de inicio de sesión único llega a un navegador que no la inició nombra ahora la cuenta para la que se inició. En un pod actualizado, el retorno de una vinculación que llega al navegador equivocado ya no consume la vinculación en ninguna dirección, y un retorno que no puede leer su conexión de la base de datos responde con un 503 y deja el inicio de sesión o la vinculación para reintentarlo, en lugar de consumirlo como no válido.
- **Volver a vincular una cuenta de inicio de sesión único ya no reactiva las sesiones que una desvinculación terminó.** Quitar el vínculo de una persona con un proveedor de identidad siempre ha terminado los inicios de sesión hechos a través de él. Hasta ahora, vincular de nuevo a la persona en la misma conexión, con la misma cuenta externa o con otra, permitía que un inicio de sesión anterior a la desvinculación se renovara y volviera a contar como sesión abierta mientras su token no hubiera caducado. Ahora un inicio de sesión único queda ligado al vínculo concreto por el que se hizo, así que después de una desvinculación la persona debe iniciar sesión de nuevo a través del nuevo vínculo. Los inicios de sesión hechos antes de la actualización también terminan con una nueva vinculación. Cuando todos los pods están actualizados se producen otros dos efectos. Un inicio de sesión único cuyo vínculo se elimina, o cuya conexión se borra o deja de ser utilizable, mientras actualiza las membresías gestionadas de la persona se rechaza como vínculo requerido o conexión no utilizable; la actualización del inquilino en curso se revierte, pero los inquilinos que ya había actualizado conservan el cambio; la persona inicia sesión de nuevo cuando la conexión vuelve a ser utilizable. Y un inicio de sesión que ya terminó no puede confirmar el alta de un segundo factor; la persona debe iniciar sesión de nuevo antes.
- **El uso de eventos de un inquilino se lee como una instantánea coherente.** Los totales de uso y el indicador que marca un día como completo se leen ahora juntos, de modo que una solicitud que coincida con el último cálculo horario del día ya no puede mostrar totales anteriores marcados como completos. No cambia ningún ajuste y no hay que hacer nada al actualizar.

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, mientras el sitio siga publicando esa versión; el sitio conserva las cuatro versiones más recientes, y un enlace a una versión anterior abre en su lugar la entrada de esa versión en esta página. Cada entrada enlaza también con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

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

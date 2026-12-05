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

- **[v1.12](#v1120-upgrade)**: [v1.12.0](#v1120-upgrade)
- **[v1.11](#v1110-upgrade)**: [v1.11.0](#v1110-upgrade)
- **[v1.10](#v1100-upgrade)**: [v1.10.1](#v1101-upgrade) · [v1.10.0](#v1100-upgrade)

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

Un `--version` explícito se rige por la misma regla, en ambos sentidos, en `dcctl upgrade` y en `dcctl install`. Se rechaza una versión **anterior** a la del `dcctl` que se ejecuta, porque su chart y su configuración de infraestructura son los de su propia versión y se planificarían alrededor de imágenes que nunca los han visto; para retroceder, cuando las notas de esa versión lo permitan, usa el `dcctl` de la versión anterior. También se rechaza una versión **más nueva** que la del `dcctl` que se ejecuta, y instalarla con este `dcctl` no ayudaría: el registro de instalación nombra el `dcctl` que ejecutó la instalación, no el `--version` que recibió. Obtén el `dcctl` de la versión más nueva, ejecuta `dcctl install` con él y después actualiza. No se ven afectados `--version` igual a la versión del `dcctl` en ejecución, ni una etiqueta de un registro propio (`--registry`). Una actualización sin `--version` solo se rechaza cuando la instancia está declarada en una versión más nueva que la del `dcctl` en ejecución. Ninguno de los dos rechazos tiene una forma de omitirse.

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
  el chart rechaza `Recreate` con más de una réplica.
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

### v1.12.0 — las intenciones publicadas se evalúan en modo sombra y las escrituras de estado de los dispositivos son más estables bajo carga sostenida {#v1120-upgrade}

#### Antes de actualizar a v1.12.0 {#v1120-before-upgrade}

- **La clave raíz de la instancia tiene un Secret de Kubernetes dedicado.** `dcctl upgrade` copia la clave existente a `dci-<id>-root-key` antes de actualizar las cargas de trabajo. En v1.12, las áreas que usan la clave montan tanto el Secret dedicado como el documento completo `instance` para que los pods de v1.11 puedan reiniciarse durante la actualización gradual. Los binarios de v1.12 dan prioridad al Secret dedicado. Las áreas que usan la configuración compartida sin la clave montan `instance-runtime`. Una versión posterior hará que las áreas que usan la clave monten el documento sin ella cuando todas las versiones de origen admitidas puedan leer el Secret dedicado. Si gestionas tus propios Secrets, guarda la clave original codificada en base64 en la entrada `rootKey` de `dci-<id>-root-key`, en el espacio de nombres `dci-<id>`, y establece `instance.existingRootKeySecret=dci-<id>-root-key`. Conserva la misma clave en `instance`. Si también gestionas `dci-<id>-config`, proporciona en `instance-runtime` una copia del JSON de instancia sin `infrastructure.secrets.rootKey` y establece `instance.existingSecretChecksum` al SHA-256 de esa copia.
- **Conserva la clave raíz desplegada de la instancia.** El chart necesita conectarse al clúster para comparar las copias desplegadas. Argo CD, `helm template | kubectl apply` y `--dry-run` del lado del cliente omiten esa comprobación. El chart y dcctl crean el Secret dedicado como inmutable, por lo que Kubernetes rechaza los cambios de su clave incluso al aplicar manifiestos generados sin conexión. Usa dcctl o Helm con conexión al clúster para pasar de una clave en línea a un Secret de clave raíz externo. Un cambio sin conexión puede eliminar la copia anterior que necesitan los pods de v1.11. Si Helm aún administra la configuración de la instancia, conserva el valor en línea original. Omite `infrastructure.secrets.rootKey` en los documentos `instance-runtime` administrados por tu cuenta y elimina de `extraEnv` las referencias a la clave dedicada o a la entrada anterior `instance` en las áreas que no usan la clave raíz. La verificación de custodia rechaza certificar la recuperación si las copias desplegadas difieren.
- **Reutilización de un token de dispositivo eliminado.** Al crear o registrar automáticamente un dispositivo con un token eliminado recientemente, la operación puede devolver `TOKEN_QUARANTINED`. Vuelva a intentarlo en el momento indicado o, con la entrega MQTT estricta, después de que se vacíe la cola y termine el período de retención. Para volver a inscribir un certificado de forma habitual, restablezca los certificados del dispositivo existente. Los operadores con permiso de escritura de dispositivos pueden solicitar una recuperación anticipada y auditada del token eliminado.
  - Para recuperar un token antes de tiempo, indique la generación de eliminación devuelta por `deviceTokenQuarantine`. En dcctl, use `--deletion-generation`.
  - Después de una recuperación anticipada del token, se rechaza la telemetría pendiente del dispositivo eliminado y su reemplazo puede sincronizar la configuración en la primera conexión. El restablecimiento de certificados conserva las credenciales de token y contraseña y sigue bloqueando los certificados retirados cuando se desactiva la renovación.
- **Confirma que el broker rechaza a los clientes anónimos antes de actualizar una instancia que ejecuta el área de automatización.** El área no tiene credenciales de broker propias, por lo que depende de que el broker autentique a todos los clientes, y en v1.12 la evaluación de intenciones también depende de ello: un pod que no puede demostrar que el broker rechaza una conexión sin credenciales no reclama ninguna intención y no evalúa nada. `dcctl install` y `dcctl upgrade` ya se niegan a desplegar la automatización sobre un broker sin autenticación. Ejecuta primero `dcctl doctor --instance ID` y comprueba que `broker-anonymous` pasa; después del despliegue, confirma que `devicechain_automation_broker_probe_total{result="open"}` no ha aumentado. Un `dcctl bootstrap` nuevo con automatización y un archivo de valores `--values` o un almacén de objetos en el sistema de archivos ya supera su renderización inicial del chart, así que un rechazo ahí indica un problema real de autenticación del broker.
- **Los escritores de proyección predeterminados de `device-state` bajan de diez a cuatro por réplica.** Una instancia que nunca configuró `projection.writers` en la configuración de `device-state` ejecuta cuatro escritores por réplica tras la actualización, sin ningún otro cambio. Antes de actualizar, comprueba si tu configuración lo define: un valor explícito se conserva tal cual. Si dimensionaste la instancia en torno a diez escritores, cada réplica mantendrá menos conexiones de base de datos para la proyección. Después de actualizar, observa `devicechain_devicestate_state_handoff_depth` y la antigüedad del estado en vivo con tu carga pico habitual. Sube `projection.writers` solo después de medir el rendimiento y la latencia sostenidos: en pruebas de carga sostenida, diez escritores se bloqueaban esperando las mismas filas de dispositivos y el rendimiento se desplomaba, mientras que cuatro mantuvieron 20 000 eventos por segundo entre dos réplicas. El valor debe seguir siendo menor que `rdbConfiguration.maxOpenConnections`.
- **Elimina `infrastructure.messaging.failedEventReplay` de los Secrets de configuración que administra el operador.** Antes de actualizar a v1.12, elimina la clave de `instance` e `instance-runtime`, independientemente de cómo se combinen mayúsculas y minúsculas. Un pod de v1.11 que se reinicie durante la actualización gradual rechaza la clave aunque su valor sea false.
- **Concede `intent:read` a los roles y agentes que leen intenciones.** Ningún rol integrado incluye `intent:read`, ni tampoco la base de solo lectura que recibe cada miembro; los administradores del tenant con `*` ya lo cumplen. En v1.12 también es necesario para leer `Intent.status`, incluso en la respuesta de una mutación de intención, de modo que un rol que solo tiene `intent:write` puede publicar una intención pero no puede seleccionar `status` en el resultado. Antes de actualizar o justo después, añade `intent:read` a los roles personalizados de las personas y herramientas que leen intenciones, como los paneles y `dcctl intent list`. Para los asistentes de IA a través de MCP, las herramientas de intenciones necesitan dos cosas: el consentimiento del cliente debe incluir el nuevo ámbito `intents`, distinto de `read-only`, y el usuario autenticado debe tener `intent:read` en todo el tenant. Los clientes MCP existentes conservan sus ámbitos actuales y no obtienen `intents` por sí solos, por lo que deben autorizarse de nuevo para usar estas herramientas. Los pods de user-management de v1.11 ya conocen la autoridad, así que concederla no tiene que esperar a que termine el despliegue.
- **Cuánto tiempo queda en cuarentena un token eliminado.** La espera depende de la retención de los flujos de ingesta y puede durar hasta unos 21 días con los valores predeterminados. El rechazo `TOKEN_QUARANTINED` puede llegar sin una hora de reintento mientras se verifica la retención.
- **Limitación conocida.** Tras una recuperación explícita del token, un informe de inventario que el dispositivo eliminado envió antes de su eliminación aún puede actualizar el inventario OTA del dispositivo nuevo. Recupera el token solo cuando el dispositivo anterior haya dejado de enviar informes.
- Si usa un broker externo, aplique los permisos vigentes de cada servicio antes de actualizar device-management. La cuarentena de tokens necesita permiso para consultar la configuración de retención del flujo de captura y, con la entrega MQTT estricta, para confirmar el vaciado de la cola de mensajes. Sin estos permisos, los tokens eliminados permanecen en cuarentena indefinidamente.

#### Novedades de v1.12.0 {#v1120-whats-new}

- **Arranque inicial con automatización.** Al habilitar el área de automatización en un nuevo `dcctl bootstrap`, la renderización inicial del chart se completa aunque se use un archivo de valores con `--values` o un almacén de objetos basado en el sistema de archivos.
- **Menor latencia al encolar comandos para inquilinos que nunca han tenido una reclamación de control.** La entrega de comandos limita las actualizaciones en segundo plano y puede reutilizar la evidencia durante un máximo de dos segundos desde que se solicitó. Tras el vencimiento, si queda tiempo al encolar un comando, se solicita evidencia actual a la gestión de dispositivos. Si no llega una respuesta dentro de ese plazo, los campos de evidencia quedan vacíos. Los operadores pueden supervisar los intentos de actualización, sus resultados, las solicitudes en curso y el vencimiento de la caché.
- **El panel de plataforma tiene una fila Database pools.** Muestra el grupo de conexiones de cada servicio: conexiones en uso frente al límite, saturación, con qué frecuencia y durante cuánto tiempo esperan los llamantes una conexión, y conexiones cerradas al alcanzar su vida máxima. Consulte [Paneles de Grafana](./grafana-boards.md).
- **Renovación de certificados en el mismo dispositivo.** Habilita la renovación en un perfil de aprovisionamiento por certificado con la mutación GraphQL en vista previa `setProvisioningProfileRenewal`. El dispositivo vuelve a conectarse por MQTT con un certificado de caducidad posterior que conserva el mismo nombre común, clave pública y ancla de confianza. El perfil puede conceder un margen para renovar o retirar el certificado anterior tras la primera conexión autorizada. Consulta las credenciales y el historial de renovaciones con GraphQL o `dcctl device credentials`. Si se compromete una clave, revocar la credencial original también retira sus renovaciones. Un certificado con fecha de caducidad posterior puede sustituir a un reemplazo que nunca se haya conectado. Solo un operador puede volver a inscribir una credencial eliminada. Durante una actualización, la credencial pendiente se rechaza hasta que un servicio actualizado confirme su admisión con el bróker. La retirada anticipada cierra las sesiones identificadas con la generación anterior de la credencial. Las sesiones abiertas por versiones anteriores caducan en el plazo previsto.
- **Fusión opcional entre lotes para el estado en vivo de los dispositivos.** Establece `projection.coalesceWindowMillis` de `device-state` en un valor positivo para fusionar eventos de un dispositivo entre lotes de una réplica y reducir las escrituras en la base de datos. El valor por defecto es `0` (desactivado).
- **El valor por defecto de `device-state` baja de diez a cuatro escritores de proyección por réplica.** Con tasas de eventos altas y sostenidas, más escritores competían por las mismas filas y el rendimiento se desplomó. Las instancias que configuran explícitamente `projection.writers` conservan ese valor. En instancias grandes, mide el rendimiento y la latencia con carga sostenida antes de subir el ajuste por encima de cuatro.
- **Los eventos fallidos ahora registran el tipo de identidad, el dispositivo de destino y la fase de procesamiento.** Consulta la procedencia con `dcctl events failed --provenance`. Los fallos registrados antes o durante la actualización gradual pueden carecer de procedencia. Esos registros muestran `unknown` (desconocido).
- **La vista previa de la reproducción de eventos fallidos está prevista para una versión posterior.** Esta versión solo incluye trabajo preparatorio; la reproducción no está disponible. Puedes seguir listando e inspeccionando los eventos fallidos en la consola o con `dcctl events failed`.
- **Resúmenes de estado de flota (Preview).** `fleetStateSummary` y `dcctl bulk-change state`
  cuentan los dispositivos de una instantánea de destino de flota o de un grupo de dispositivos por
  tipo de dispositivo o por sincronización de configuración: `IN_SYNC`, `PENDING`, `REJECTED`,
  `NEVER_REPORTED` o `NOT_CONFIGURED`. La sincronización de configuración compara la notificación
  de cada dispositivo con la revisión deseada actualmente para él, de modo que un dispositivo que
  aplicó una revisión anterior cuenta como `PENDING`. Los valores que superan el límite de grupos
  se suman en `otherCount` en lugar de descartarse, y a un miembro con ámbito limitado solo se le
  cuentan los dispositivos que puede leer. Consulta
  [Resúmenes de estado de flota](../reference/graphql-api.md#fleet-state-summaries).
- **Estado del despliegue de la instancia.** Usa `kubectl get dci` para ver si el despliegue está avanzando. Si falta un Deployment habilitado, la instancia no queda lista y la actualización no se completa. El resultado sigue las revisiones que cambian, incluso cuando un nuevo destino sustituye a una actualización en curso. Las áreas fijadas pueden conservar su versión y una nueva revisión puede reintentar un destino fallido. Una pérdida de disponibilidad tras el despliegue se refleja como degradación. Una solicitud literal de la etiqueta `mixed` solo coincide si todas las cargas ejecutan esa etiqueta. Los mensajes de condición usan texto genérico para las etiquetas ajenas al catálogo de versiones. El estado estructurado sigue mostrando las etiquetas observadas.
- **El área de automatización evalúa las intenciones publicadas (vista previa).** Cada 15 segundos, cada pod de automatización reclama las intenciones publicadas que toca evaluar y evalúa cada una, como máximo dos a la vez por pod. Una evaluación solo lee de device-management (los miembros del grupo de destino y lo que tienen, si el propietario de la intención sigue cumpliendo los requisitos y si podría iniciarse un cambio masivo en el inquilino) y registra en la propia base de datos del área de automatización lo que haría la intención. Ninguna intención actúa sobre un dispositivo en esta versión.
  - **Un pod que no mantiene el límite del broker no evalúa nada.** Mientras no puede demostrar que el broker rechaza a un cliente anónimo, cada pasada se omite: no reclama ninguna intención y no pide nada a device-management. La evaluación se reanuda por sí sola.
  - **Durante una actualización desde v1.11**, los pods de automatización de v1.11 no evalúan nada: la evaluación empieza en cuanto se ejecuta un pod de esta versión. Una intención publicada con v1.11 se evalúa a partir de entonces y no hace falta volver a publicarla.
  - **Métricas nuevas.** `devicechain_automation_intent_evaluations_total{outcome,code}` cuenta cada evaluación según cómo terminó, y `devicechain_automation_intent_reconciler_passes_total{outcome}` cuenta las pasadas (`skipped` es una pasada en un pod que no mantiene el límite). `devicechain_automation_intent_seam_calls_total` cuenta ahora también las llamadas que hacen las evaluaciones, bajo las operaciones `page`, `preview`, `standing` y `readiness`. Todas figuran en la referencia de métricas, en Automatización.
  - **Cuatro alertas, que solo se incluyen cuando el área de automatización forma parte de la instancia:** `AutomationBrokerAcceptedAnonymousClient` (crítica: el broker dejó entrar, en los últimos quince minutos, una conexión que no presentó ninguna credencial), `IntentReconcilerBoundaryNotHeld` (un pod ha omitido todas las pasadas durante diez minutos), `IntentEvaluationClaimsLost` (las evaluaciones siguen perdiendo su reclamación antes de completarse) e `IntentEvaluationsStalled` (durante la última hora las evaluaciones han fallado más veces de las que se han completado). La guía de alertas tiene una entrada para cada una.
  - **Un pod de automatización que al arrancar encuentra que el broker acepta a un cliente anónimo se niega a arrancar**, como antes, pero primero sirve su puerto de métricas, sin estar listo, durante 90 segundos, de modo que la admisión se recoge y se activa `AutomationBrokerAcceptedAnonymousClient`. Después termina, con el motivo en su registro, y se reinicia una y otra vez hasta que el broker rechaza a los clientes anónimos.
  - La base de datos del área de automatización gana una columna al actualizarse (`intent_runtime.status_epoch`); la migración solo la añade. Las dos tablas que guardan las evaluaciones, `intent_runtime` e `intent_plans`, se añadieron vacías en v1.11 y se escriben a partir de esta versión.
- **Se ofrecen los planes registrados de una intención y su informe de sombra (vista previa).** Dos consultas de la API GraphQL de automatización leen lo que registraron las evaluaciones de una intención. Ambas requieren `intent:read`, no escriben nada y no preguntan nada a device-management.
  - `intentPlans(token, criteria)` enumera los planes registrados de la intención, del más reciente al más antiguo, de todas sus versiones publicadas: los dispositivos del destino según el resultado, el tamaño del cambio masivo que habría creado la intención y los dispositivos que entraron en el destino o salieron de él. Solo se registra un plan cuando una evaluación observa algo distinto de la anterior.
  - `intentShadowReport(token, from, to)` resume una ventana indicada con marcas de tiempo RFC 3339, con `from` incluido y `to` excluido (por defecto, ahora): los planes registrados, los cambios masivos que habría creado la intención y los dispositivos que habrían incluido, cada vez que su estado pasó a `BLOCKED` por código, el tiempo que mantuvo cada estado (los tiempos suman la ventana), cada cambio en la situación de su propietario y cuánto tiempo lleva en `SHADOW`. Una ventana que no se puede interpretar o que no termina después de empezar se rechaza con `INVALID_WINDOW`, y una que contiene más de 20 000 cambios de estado y de ciclo de vida registrados de la intención se rechaza con `WINDOW_TOO_LARGE`.
  - Todos los recuentos proceden del registro deseado: la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado. Nada de lo que figura en un informe se hizo en un dispositivo.
  - **En dcctl (vista previa)**, `intent status TOKEN` muestra el estado actual de la evaluación y la época, `intent plans TOKEN --page-number N --page-size N` lee una página de planes registrados e `intent shadow-report TOKEN --from TIME [--to TIME]` muestra el informe. Los tres admiten salida en tabla y en JSON.
  - **Durante una actualización desde v1.11**, un pod de automatización de v1.11 no ofrece `Intent.status`, `intentPlans` ni `intentShadowReport`, y responde a una consulta que los nombra con un error que indica que el campo no está definido. Vuelve a consultar cuando la actualización haya terminado.
- **Se ofrece el estado de una intención (vista previa).** `Intent.status`, en la API GraphQL de automatización, informa de lo que sería una intención publicada si actuara: un estado (`SATISFIED`, `CONVERGING`, `PARTIAL` o `BLOCKED`), un código que indica el motivo cuando lo hay, si la última evaluación pudo leer lo que necesitaba, si el propietario de la intención sigue cumpliendo los requisitos y la evaluación en la que se basa (`plan`, nulo hasta que se haya registrado una): el número de dispositivos del destino, cuántos tienen el valor previsto, cuántos no, cuántos no pueden tomarlo, cuántos incluiría un cambio masivo y cuántos entraron en el destino o salieron de él. Requiere `intent:read`. En esta versión no se cambia nada en ningún dispositivo.
  - **Todos los recuentos proceden del registro deseado:** la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado. Un recuento de desviados igual a 0 significa que el registro coincide con la intención, no que los dispositivos la hayan aplicado.
  - **`status` es nulo cuando no hay nada de lo que informar,** y nulo nunca significa satisfecha. Una intención no tiene estado mientras es un borrador, está suspendida o retirada, ni desde el momento en que se publica, se revierte o se reanuda hasta que se ha completado la primera evaluación posterior.
  - **Una primera evaluación que no puede leer el destino se comunica, no se oculta.** Si no se puede contactar con device-management cuando una intención se evalúa por primera vez tras publicarse, revertirse o reanudarse, el estado es `BLOCKED` con el código `DEPENDENCY_UNAVAILABLE` y `plan` es nulo, porque todavía no se ha registrado ninguna evaluación. `plan` también es nulo en los demás estados que se conocen antes de registrar nada: `OBSERVATION_UNSTABLE`, `NOT_ACTIVATED`, `OWNER_NOT_QUALIFIED` y `OWNER_STANDING_UNKNOWN`.
  - **Las evaluaciones registradas se purgan.** Una vez por hora, cada pod de automatización elimina las evaluaciones registradas de una intención que quedan más allá de las 5000 más recientes y las que tienen más de 90 días. La evaluación en la que se basa el estado de una intención nunca se elimina, de modo que una intención que no ha cambiado en más tiempo conserva su estado. `devicechain_automation_intent_plans_pruned_total` cuenta las eliminaciones.
  - **Un recuento es nulo cuando no se ha medido.** Cuando el destino fue rechazado, o tenía más dispositivos que el límite de la intención, no se leyó ningún dispositivo: los recuentos por resultado son nulos, nunca 0.
  - Un destino rechazado se comunica únicamente con su código. `effectiveIntervalSeconds` se establece cuando una intención lenta se está evaluando con menos frecuencia de la que pidió.
- **Compatibilidad con intenciones de mayor alcance (vista previa).** La versión 1.12 prepara las áreas de automatización y gestión de dispositivos para leer intenciones de mayor alcance. El límite de admisión de la versión 1.12 sigue siendo de 10 000 dispositivos por intención, incluso después de una actualización gradual desde la versión 1.11. `automationInfo.limits.maxDevicesPerIntent` indica el límite de admisión. Una versión posterior podrá elevarlo una vez que todos los pods de ambas áreas puedan leer intenciones de mayor alcance. Cuando la instancia almacene una intención de mayor alcance, use versiones que puedan leerla. `dcctl` impide pasar a versiones anteriores.
- **Consulta de intenciones de automatización mediante MCP (vista previa).** Los asistentes pueden listar intenciones por estado del ciclo de vida, consultar una intención y el número de su versión publicada actual, leer su historial de versiones y solicitar un informe en sombra para un intervalo con `get_intent_shadow_report`. El informe resume lo que la intención habría hecho según el registro de configuración deseada. Habilita el área de automatización y autoriza al cliente MCP para `read-only intents`. El solicitante necesita el permiso `intent:read`.
- **Estimación de brechas en la captura MQTT.** El panel Ingest muestra una estimación de la brecha en las secuencias cuando cambia el líder del stream de captura en modo fail-open. `MqttCaptureGapSuspected` avisa cuando aumenta la estimación.
- **Aplicación opcional del techo en la emisión interna de tokens de servicio.** `functionalAreas.user-management.serviceTokenCeilingMode` tiene el valor predeterminado `observe`, que mantiene la emisión de tokens y el recuento de veredictos. Antes de cambiar a `enforce`, vigila `devicechain_usermanagement_service_token_checks_total{caller,verdict}` en cada réplica de user-management durante el tráfico en GKE y el simulacro de actualización de v1.11 a v1.12. Verifica un aumento de `within_ceiling` para cada llamante e investiga cualquier aumento de `over_ceiling`, `wildcard` o `unknown_caller`. Activa la aplicación del techo cuando las pruebas confirmen que los llamantes legítimos respetan sus techos y todas las réplicas que emiten tokens ejecuten v1.12. El modo obligatorio rechaza esas solicitudes con HTTP 403 y `SERVICE_TOKEN_CEILING_VIOLATION`.
- **Evaluación de intenciones en modo sombra (vista previa).** Para consultar el estado de una intención se requiere `intent:read`, también en las respuestas a mutaciones. Los informes del modo sombra cuentan solo los cambios masivos que la evaluación determinó que podían ejecutarse e indican desde cuándo se conserva el historial. Un retraso persistente en las evaluaciones activa la alerta `IntentReconcilerBacklogged`. Durante una actualización gradual, `dcctl` pide reintentar si los pods consultados ofrecen la API de intenciones sin los campos de vista previa de estado, planes o informes del modo sombra.
- **Programación de intenciones en modo sombra (vista previa).** En PostgreSQL, las intenciones suspendidas y retiradas dejan de ocupar los cupos de evaluación que necesitan las intenciones en modo sombra.
- **Las comprobaciones de los cambios masivos se mantienen acotadas a medida que crecen los datos, también en PostgreSQL 17.** Los cambios masivos usan consultas de PostgreSQL más selectivas para comprobar la disponibilidad, la admisión y los reintentos. Estas comprobaciones requieren menos trabajo a medida que crecen los datos de otros inquilinos y el historial de operaciones liquidadas.

### v1.11.0 — las intenciones se pueden declarar y previsualizar, y las retenciones de control registran lo que rechazarían {#v1110-upgrade}

#### Antes de actualizar a v1.11.0 {#v1110-before-upgrade}

- **`analytics.measurement_events` incorpora una columna: revise cualquier consumidor de `SELECT *`.** La vista termina ahora con una columna `text_value`. Una herramienta de BI, un trabajo de exportación o un script que lea la vista con `SELECT *`, o que asigne las columnas por posición, verá una columna más en cuanto arranque el primer pod actualizado; el que nombra sus columnas no se ve afectado, y los pods que aún ejecutan la versión anterior dejan intacta la vista ampliada durante la actualización progresiva. Antes de actualizar, cambie esas consultas para que nombren las columnas que necesitan, o confirme que el consumidor tolera una columna adicional al final.
- **Emisión de tokens tras deshabilitar un área.** Cuando user-management no tiene configurado ningún montaje de credenciales por área, su endpoint interno de tokens por área devuelve ahora 401 y cuenta la solicitud como `area="other",result="bad_credential"`. Por ello, los clientes con credenciales antiguas de un área deshabilitada pueden activar `AreaMintBadCredentialsSustained`. Un montaje configurado cuya credencial falta, no se puede leer o no es válida sigue devolviendo 503 sin incrementar el contador. Los clientes siguen reintentando y se recuperan al volver a habilitar el área; los pods antiguos mantienen la respuesta 503 durante una actualización gradual.
- **Una conexión que se inició con un valor predeterminado del protocolo de escritura ya no puede escribir atributos compartidos de dispositivos.** PostgreSQL aplica los valores predeterminados de base de datos o de rol cuando se inicia una conexión, por lo que una conexión abierta mientras `devicechain.attr_protocol` tenía un valor predeterminado lo conservaba después de eliminarlo, y aún podía escribir atributos compartidos de un dispositivo fuera del protocolo de escritura, aunque la disponibilidad y el inicio de cambios masivos ya informaran de que la base de datos volvía a ser segura. La actualización añade una segunda protección en la base de datos que rechaza esas escrituras (SQLSTATE `DCAP2`) desde cualquier conexión que se inició con el marcador establecido por un valor predeterminado (de base de datos, de rol, de opciones de inicio del cliente o de la configuración del servidor), hasta que esa conexión se reconecte. Ninguna configuración admitida establece este valor predeterminado, así que una actualización normal no nota ningún cambio. Si lo estableció: elimínelo y reinicie device-management y user-management, o espere hasta una hora a que sus grupos de conexiones sustituyan las conexiones antiguas. Si los servicios llegan a PostgreSQL a través de un agrupador de conexiones como PgBouncer, reiniciarlos no sustituye las conexiones del propio agrupador con el servidor: recíclelas también (en PgBouncer, `RECONNECT <database>`). Hasta entonces, las escrituras de atributos compartidos de dispositivos en esas conexiones antiguas fallan con `DCAP2` en lugar de eludir la protección. La disponibilidad y el inicio de un cambio masivo también requieren la nueva protección.
- **La actualización crea dos índices en la tabla de atributos. Las escrituras de atributos esperan durante cada creación.** El primer pod de device-management actualizado crea un índice de eliminación lógica para la comprobación de atributos huérfanos y después un índice de resumen de valores para las búsquedas de atributos por igualdad, y actualiza las estadísticas de la tabla. Las lecturas pueden continuar durante la creación. El índice de eliminación lógica tardó menos de dos segundos sobre una tabla en memoria de 8,7 millones de atributos. Reserva tiempo adicional para el índice de resumen y para las lecturas desde almacenamiento frío. El índice sobre el valor sin procesar se mantiene en v1.11, por lo que su límite actual para valores grandes sigue vigente.
- **El perfil `full` ahora despliega el área de automatización (vista previa).** Es la base de la capa de intenciones, cuyo recurso y operaciones se describen en la nota de intenciones declaradas. Además ofrece `automationInfo` (los límites que se aplican a las intenciones, la compilación del compilador y que las intenciones no pueden actuar sobre los dispositivos) a quien tenga `intent:read`. Ningún rol integrado se crea con `intent:read` como autoridad explícita. El rol con autoridad comodín del administrador del inquilino la incluye; los demás roles necesitan que se les conceda. No tiene credencial de broker; su único contacto con el broker es una comprobación anónima, descrita en la nota sobre la frontera del broker. Los perfiles `default`, `telemetry` e `ingest-only` no la despliegan; `dcctl enable-area <provider> <instance> automation` la añade a cualquier instancia.
  - **Una instancia `full` la recibe al actualizarse**, y con ella un grupo de conexiones más en el almacén relacional compartido. La actualización comprueba esa necesidad antes de cambiar nada: en un almacén sin espacio para las conexiones adicionales, `dcctl upgrade` de una instancia `full` se rechaza nombrando el área entre las conexiones que necesita, y no se cambia nada. En una instancia gestionada con `dcctl`, aumente el presupuesto de conexiones de la base de datos del clúster volviendo a ejecutar su comando `dcctl install` original con un `--max-connections` mayor, y reintente `dcctl upgrade`. En una instancia que solo usa el chart, puede en su lugar vaciar `profile`, indicar una lista `enabledFunctionalAreas` explícita sin `automation` y ejecutar `helm upgrade`.
  - **Su pod obtiene tokens de servicio con una credencial propia**, en el Secret `dci-<id>-mint-automation` (clave `credential`, de al menos 32 caracteres). `dcctl` lo escribe. Una instalación que gestiona sus propios Secrets debe crearlo, o nombrar otro en `instance.areaMintSecrets`, o dejar `automation` fuera de `enabledFunctionalAreas`; de lo contrario el pod de automatización no puede arrancar y `helm upgrade --wait` agota el tiempo de espera. El Deployment de user-management se reinicia una vez para montarlo.
  - El área rechaza todas las solicitudes mientras no puede confirmar con user-management que el inquilino está activo. Durante la actualización, hasta que user-management se haya renovado, responde `DEPENDENCY_UNAVAILABLE`.
  - El área no tiene credencial de broker, por lo que se rechaza en una instancia cuyo broker de mensajes no autentique a sus clientes; la nota de configuración reducida describe el rechazo.
- **El área de automatización inicia sesión en el almacén relacional con un usuario propio, y un Job de migración aplica su esquema.** Sus pods inician sesión como `<id>_automation`, que no es propietario de nada y solo puede leer y escribir las filas que usa el área; nunca usan el usuario de base de datos de la instancia y no realizan cambios de esquema. Al arrancar comprueban los privilegios de la base de datos y se niegan a atender si el usuario puede hacer más que eso. El esquema lo aplica `<id>-automation-migrate`, un Job de tipo hook de preinstalación y preactualización que inicia sesión con el usuario de la instancia y concede al usuario del área exactamente lo que puede hacer. Nada cambia para una instancia que no ejecuta el área.
  - **`dcctl` crea el usuario y su Secret, `dci-<id>-rdb-automation`** (claves `username` y `password`), antes de la publicación. El pod de automatización no arranca sin él. Una instalación que gestiona sus propios Secrets debe crear el usuario y el Secret y nombrarlo en `instance.areaDatabaseSecrets.automation`; defina `instance.areaDatabaseLoginGenerations.automation` con un valor nuevo cada vez que cambie la contraseña, para que los pods del área se reinicien con ella.
  - **Una instancia que se actualiza solo con Helm necesita el usuario antes de la actualización.** Con automatización habilitada, el chart se niega a renderizar hasta que `instance.areaDatabaseSecrets.automation` nombre el Secret del usuario, y el Job de migración se niega a ejecutarse mientras el usuario no exista. Actualizar con `dcctl upgrade` crea ambos y define el valor. Sin dcctl, cree el usuario `<id>_automation` (solo puede iniciar sesión; el Job le concede sus privilegios) y un Secret con su `username` y `password` en el espacio de nombres de la instancia, defina el valor y luego actualice; o deje `automation` fuera de `enabledFunctionalAreas`.
  - **La actualización espera al Job.** Si falla, la publicación falla, no se renueva nada y `dcctl` muestra el registro del Job. Corrija lo que indica y vuelva a ejecutar la actualización: el Job solo vuelve a aplicar lo que aún no está aplicado. Su límite de tiempo y sus reintentos son `areaMigration.activeDeadlineSeconds` y `areaMigration.backoffLimit`.
  - **El grupo de conexiones del área lo mantiene su propio usuario**, no el de la instancia, y el usuario de la instancia necesita dos conexiones más para el Job. La comprobación de presupuesto de la actualización cuenta ambos usuarios y, en un almacén sin espacio para ellos, se rechaza antes de cambiar nada.
- **Los pods del área de automatización se niegan a arrancar con la configuración completa de la instancia.** Un pod de automatización carga solo el documento reducido de `dci-<id>-config-automation`, y solo con su propia credencial de base de datos. Si ese Secret contiene el documento completo de la instancia, o cualquier clave fuera del conjunto reducido (una credencial compartida, una contraseña de base de datos, una credencial del broker), el pod termina al arrancar nombrando las claves rechazadas, nunca sus valores. No recurre a la configuración de la instancia ni a la credencial de base de datos de la instancia. Una instalación gestionada por `dcctl` escribe el documento correcto; una que gestiona su propio Secret de configuración (`instance.existingSecret`) debe poner allí el documento reducido, no una copia de `dci-<id>-config`.
- **El área de automatización monta una copia reducida de la configuración de la instancia, sin ninguna credencial compartida.** Las demás áreas siguen montando `dci-<id>-config`. Automatización monta en su lugar `dci-<id>-config-automation` en la misma ruta: el documento de la instancia reducido a los puntos de conexión y ajustes que el área necesita, sin el secreto de autenticación de servicios, la clave raíz del almacén de secretos, contraseñas de base de datos ni credenciales del broker. `dcctl` lo escribe, junto con un segundo Secret, `dci-<id>-config-automation-migrate`: el documento de la instancia reducido a la configuración de la base de datos, que el Job de migración del área monta en lugar del documento de la instancia. Los pods de automatización nunca montan ese, y el Job se niega a arrancar con el documento completo de la instancia. Los pods de las demás áreas no cambian.
  - **Un área sin credencial de broker necesita un broker que autentique.** `dcctl` se niega a desplegar automatización en una instancia cuyo broker funciona sin autenticación, y el chart rechaza lo mismo con configuración en línea. La raíz `instance` de OpenTofu tiene una nueva variable, `area_bound_areas_enabled`, con una precondición que exige `nats_enable_auth` cuando nombra un área. `dcctl` la pasa; una raíz aplicada a mano solo aplica la comprobación si usted la define.
  - **Una instalación que gestiona su propio Secret de configuración** (`instance.existingSecret`) y habilita automatización también debe crear `dci-<id>-config-automation` (el documento reducido bajo la clave `instance`) y definir `instance.areaConfigChecksums.automation` con su SHA-256; de lo contrario el renderizado falla y nombra el valor. También debe crear `dci-<id>-config-automation-migrate` (el documento de la instancia reducido a `persistence.rdb`, bajo la clave `instance`) antes de la actualización, y definir `instance.areaMigrateConfigChecksums.automation` con su SHA-256: el Job de migración lo monta y, sin ese valor, el chart se niega a renderizar y nombra el Secret. Un Secret ausente o sin la clave `instance` hace fallar el Job de inmediato con un mensaje que lo nombra.
  - Con `networkPolicy.enabled`, automatización obtiene su propia política de salida: el DNS del clúster, user-management, device-management y el almacén relacional, y nada más (ningún broker). La política ya no exige que outbound-connectors esté habilitado; exige outbound-connectors o automatización.
  - Para automatización, el chart rechaza una entrada de `functionalAreas.automation.extraEnv` con `valueFrom` y rechaza `automation` en `blobStorage.mountAreas`, de modo que ninguna de las dos pueda devolver una credencial compartida a su pod.
  - En todas las áreas, el chart rechaza una entrada de `functionalAreas.<area>.extraEnv` cuyo nombre empiece por `DC_RDB_`. Esas variables llevan la credencial de base de datos propia del área, que el chart proyecta desde el Secret de esa área, y una entrada con el mismo nombre la reemplazaría.
- **Las llamadas internas entre servicios y el cliente de inicio de sesión de usuario ya no siguen redirecciones con una credencial.** Las llamadas que un área hace a otra, que llevan un token de servicio, y la llamada que obtiene ese token, ahora informan una redirección como una llamada fallida en lugar de seguirla. El cliente de inicio de sesión de usuario que usan `dcctl` y los simuladores sigue aceptando una redirección que permanece en el mismo nombre de host (por ejemplo de `http` a `https`), pero rechaza una hacia otro host en lugar de enviar allí el inicio de sesión o el token de acceso. Ningún endpoint dentro del clúster redirige estas llamadas, así que no hay que cambiar nada salvo que una dirección de instancia que indiques a `dcctl` responda con una redirección a otro host; en ese caso, usa directamente la dirección final.
- **Un panel con la paleta de operador se guarda en un formato de definición más reciente.** Un panel cuya paleta es **Operador** se almacena con `schemaVersion` 4; todos los demás siguen en 3. El software anterior a esta versión rechaza un panel de versión 4 con el mensaje «guardado con una versión más reciente» en lugar de abrirlo: una pestaña de la consola o una página de `/dash` cargada antes de la actualización y no recargada desde entonces, y una aplicación que embebe un `@devicechain/dashboards` anterior. Es deliberado, porque de otro modo un editor anterior abriría el panel, descartaría la paleta y guardaría la pérdida. Recarga las pestañas de la consola y de `/dash` después de la actualización, y actualiza los paquetes de paneles de una aplicación que los embebe antes de poner en **Operador** un panel que muestre. Al volver a poner la paleta en **Estándar**, el panel se almacena de nuevo con la versión 3. El parámetro `?palette=operator` y la propiedad `palette` no cambian nada de lo almacenado.
- **Si viene de `v1.10.0`: el registro de la última resolución de cada regla ya sobrevive a la actualización.** Se admite actualizar desde cualquier `v1.10.x`. Desde `v1.10.1`, event-processing escribe en su punto de control de detección la hora de la última resolución de cada regla y la conserva sin caducidad; un pod de `v1.10.0` no conserva ese registro, y si recupera el liderazgo de un pod ya actualizado durante la actualización progresiva escribe un punto de control sin él. Hasta esta versión, eso hacía perder el registro de toda resolución anterior a unos diez minutos de tiempo de evento, y una lectura tardía con marca anterior a una de esas resoluciones podía tomarse como un nuevo incumplimiento: la regla se consideraba activada mientras su alarma seguía resuelta, e ignoraba los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse. A partir de esta versión, event-processing guarda además el registro junto al punto de control, en un lugar donde un pod de `v1.10.0` no escribe, y al reiniciar conserva el más reciente de los dos para cada dispositivo. Por tanto, el registro que un pod actualizado ha guardado ya no se pierde cuando un pod de `v1.10.0` recupera el liderazgo, y una regla que ese pod haya dejado activada sobre una resolución que el registro contiene se corrige cuando un pod actualizado vuelve a liderar. La actualización añade una columna anulable a la tabla de puntos de control de detección; no hay que hacer nada antes ni después. Dos casos no cambian, porque el registro nunca existió para ellos: las resoluciones ocurridas bajo `v1.10.0` antes de empezar la actualización, y las que un pod de `v1.10.0` emite por sí mismo mientras lidera durante el despliegue, que recuerda durante unos diez minutos de tiempo de evento. Si un dispositivo sigue en incumplimiento después de la actualización y su alarma no está activa, publique una nueva versión de su perfil de dispositivo: las reglas de la nueva versión empiezan sin estado heredado, y el siguiente incumplimiento activa la alarma. Una instancia que ya está en `v1.10.1` no se ve afectada. Consulte [Antes de actualizar a v1.10.1](#v1101-before-upgrade) para la descripción completa.
- **Un dispositivo ya no puede agotar todo el límite de ingesta de su inquilino.** En el broker MQTT y NATS de la plataforma, cada dispositivo queda ahora limitado a una parte del límite de su inquilino, la mitad por defecto, de modo que un dispositivo que envía mucho más rápido que los demás ya no provoca que se descarte el tráfico de los otros dispositivos del inquilino. El tráfico que supera la parte de un dispositivo se descarta y se cuenta en `total_msg_device_share_limited`. Una flota de dispositivos normales no se ve afectada. Un inquilino cuyo tráfico procede sobre todo de uno o dos dispositivos puede ver descartes antes. Para conservar el comportamiento anterior, configura `ingestRateLimit.deviceShare: 1` en la configuración de `event-sources`. Configura la clave solo cuando todos los pods de `event-sources` ejecuten esta versión, porque una versión anterior no la reconoce y se niega a arrancar. Consulta [La parte de un dispositivo en el límite](../concepts/governance.md#device-share).
- **El cliente de API de la sesión de tenant ya no sigue una redirección que abandona TLS.** El cliente HTTP que entrega una sesión de inicio de sesión de usuario para las llamadas al endpoint GraphQL de un tenant ya no sigue una redirección de una dirección `https` a una dirección `http` del mismo host, por lo que su token de acceso no se envía a la dirección `http`; en su lugar, la llamada falla e indica la redirección. Una redirección de `http` a `https` se sigue aceptando. Esto se aplica al cliente que usan `dcctl` y los simuladores; en el servidor no cambia nada. Si un endpoint que les indicas responde con una redirección así, usa directamente la dirección `https` final.
- **El cliente de inicio de sesión de usuario ya no sigue una redirección que abandona TLS.** Un inicio de sesión o una renovación de token enviados a una dirección `https` ya no se reenvían a una dirección `http` del mismo host cuando el servidor responde con una redirección; en su lugar, la llamada falla e indica la redirección. Una redirección de `http` a `https` se sigue aceptando. Esto se aplica al cliente de inicio de sesión que usan `dcctl` y los simuladores; en el servidor no cambia nada. Si una dirección de instancia que indicas a `dcctl` responde con una redirección así, usa directamente la dirección `https` final.
- **`mcp`, `sparkplug-ingest` y `lwm2m-ingest` rechazan un despliegue que crea pods adicionales.** Estas áreas solo pueden ejecutar un pod que atienda tráfico, y cada una se distribuye con `strategy: Recreate`. Cambiar una a `strategy: RollingUpdate` mientras el valor global `rollingUpdate.maxSurge` era mayor que 0 (el predeterminado es 1) se renderizaba, y cada despliegue iniciaba el pod nuevo antes de detener el antiguo, así que dos pods atendían a la vez: en `mcp`, los clientes fallaban a mitad de camino con "session not found". El chart ahora rechaza esa combinación con el motivo propio del área. Si estableció `functionalAreas.<area>.strategy: RollingUpdate` en alguna de estas tres, quite la sustitución (vuelve a `Recreate`) antes de actualizar, o establezca `rollingUpdate.maxSurge: 0` y `rollingUpdate.maxUnavailable: 1`; tenga en cuenta que esos dos valores se aplican a todas las áreas. Las instalaciones que conservan la estrategia distribuida no se ven afectadas.
- **Las suscripciones GraphQL abiertas de un inquilino ahora están limitadas entre conexiones.** Hasta ahora el único límite era de 1000 suscripciones en una conexión WebSocket, de modo que un cliente que abría otra conexión obtenía otras 1000. Un inquilino puede tener ahora como máximo 20 000 suscripciones abiertas a la vez, contadas entre todas sus conexiones, los tres servicios que ofrecen suscripciones (device-management, event-management y event-processing) y todas las réplicas de cada uno. La consola, el visor de paneles y los SDK no se acercan a ese número: lo más grande que abren es una suscripción por dispositivo en una página de panel de 500 dispositivos. Si ejecutas un cliente propio que mantiene más de 20 000 suscripciones abiertas para un inquilino, las que superen el límite se rechazan tras esta actualización con un mensaje `error` que lleva `extensions.code` `LIMIT_EXCEEDED` y el texto `subscriptions per tenant`; la conexión y sus demás suscripciones no se ven afectadas. Para subir o bajar el número de la instancia, espera a que todos los pods estén en v1.11 o posterior, porque un pod de la versión anterior no arranca con una configuración de instancia que contenga la clave; el chart no la genera por defecto. Entonces, una instalación que solo usa el chart puede definir `instance.config.infrastructure.graphql.maxSubscriptionsPerTenant` en los valores de Helm, o definir `infrastructure.graphql.maxSubscriptionsPerTenant` en su documento de configuración de instancia gestionado externamente. `dcctl --values` rechaza esta clave. Un valor ausente, cero o negativo significa 20 000, y ningún valor desactiva el límite. El recuento se guarda en un nuevo bucket clave-valor, `dc_subscription_occupancy`, que la actualización crea antes de que arranquen los pods nuevos y que reserva 16 MiB de almacenamiento de JetStream. Un pod que se detiene sin cerrar sus suscripciones deja de contarlas en unos 35 segundos. Si no se puede alcanzar el bucket, las suscripciones se siguen admitiendo y cada réplica aplica el número del inquilino a las suscripciones que ella misma mantiene; `devicechain_graphql_subscription_admissions_total{result="admitted_unshared"}` cuenta esas admisiones, y `result="refused"` cuenta los rechazos. Consulta [Suscripciones por WebSocket](../reference/graphql-api.md#subscriptions-over-websocket).

#### Novedades de v1.11.0 {#v1110-whats-new}

- **La vista analítica de las mediciones ahora expone `text_value`.** `analytics.measurement_events` incorpora la columna `text_value`, que contiene el valor de una lectura `STRING`; es `NULL` en las lecturas numéricas, cuyo valor sigue en `value`. Esto sustituye la nota anterior según la cual la vista no expone la columna de texto. La columna se añade cuando arranca el primer pod actualizado, y los pods que aún ejecutan la versión anterior dejan intacta la vista ampliada durante una actualización progresiva, de modo que las consultas de BI que nombran sus columnas siguen funcionando.
- **El área de automatización recupera por sí sola su token de servicio durante una actualización progresiva.** Cuando el área pedía su token de servicio a un pod de user-management de la versión anterior y este lo rechazaba, reutilizaba la misma conexión en cada reintento, de modo que podía seguir llegando a ese pod, y seguir recibiendo el rechazo, mientras el pod siguiera en ejecución, incluso cuando ya había pods actualizados atendiendo a su lado. Ahora cada solicitud de token abre su propia conexión, así que un reintento puede llegar a un pod actualizado en cuanto haya uno atendiendo.
- **Menos trabajo durante la limpieza periódica de dispositivos.** Los atributos huérfanos de dispositivos se seleccionan ahora por separado entre las filas activas y eliminadas mediante índices por tenant. Un tenant sin atributos huérfanos ya no recorre los atributos de otros tenants en cada pasada de limpieza.
- Las búsquedas de atributos por igualdad usan un índice de resúmenes con una comparación exacta del valor. El índice anterior de valores sin resumir, que rechaza valores incompresibles de más de unos 2,7 KB, se conserva en esta versión para las actualizaciones graduales. Se eliminará en una versión menor posterior, lo que suprime ese rechazo.
- **El área de automatización comprueba por sí misma que el broker de mensajes rechaza a un cliente anónimo.** No tiene credencial de broker, así que su seguridad depende de que el broker autentique a todos los clientes. Al arrancar y cada 60 segundos abre una conexión con el broker que no presenta ninguna credencial, y la cierra en cuanto el broker responde.
  - **Si el broker acepta esa conexión, el área no arranca**, con un mensaje en el registro que indica activar la autenticación del broker.
  - **Si el broker empieza a aceptarla más tarde**, el pod de automatización sale de los endpoints de su Service (`/readyz` responde 503) y toda mutación de intenciones salvo `suspendIntent` y `retireIntent` se rechaza con el nuevo código `BOUNDARY_NOT_HELD`. El pod no se reinicia. Ambas cosas se levantan cuando una comprobación posterior vuelve a ser rechazada. Lo mismo ocurre cuando una comprobación no puede decidir (por ejemplo, una discrepancia de TLS) o cuando ninguna comprobación se ha completado en tres minutos.
  - Una conexión que la red rechaza antes de que el broker responda, como hace una política de salida, cuenta como rechazada.
  - Cada comprobación se cuenta en `devicechain_automation_broker_probe_total`, con la etiqueta `result` (`open`, `refused`, `unreachable` o `inconclusive`). Cualquier aumento de `result="open"` significa que el broker admitió a un cliente que no presentó nada.
- **Recuentos de automatización (Preview).** La descripción del total de búsqueda en GraphQL ahora identifica el registro deseado como su base: la configuración que conserva DeviceChain, en lugar de los informes de los dispositivos.
- **`dcctl bootstrap --ui=tui` muestra los indicadores con URL con sus credenciales enmascaradas.** El comando equivalente de la pantalla de revisión, y el comando que se imprime al salir de la interfaz de terminal, muestran `--registry`, `--restore-tsdb-from` y `--object-store-s3-endpoint` con cualquier nombre de usuario, contraseña, consulta o fragmento de la URL enmascarado, igual que `dcctl install` ya muestra sus indicadores con URL. Una URL sin credenciales se muestra tal como se indicó, y el propio bootstrap se sigue ejecutando con el valor que escribió.
- **Actualizaciones de dependencias en las imágenes del bróker y del operador.** La imagen del bróker se compila ahora con `github.com/gorilla/websocket` en la misma revisión que el resto de la plataforma, y el operador con `github.com/google/cel-go` v0.30.0; ambas versiones incluyen correcciones de avisos de seguridad publicados. Ninguna cambia el comportamiento ni la configuración.
- **`bulk_change_reconciler_lag_measurable`.** Un nuevo indicador de device-management: 1 cuando un pod puede medir el retraso del reconciliador de los cambios masivos y 0 cuando el particionado de inquilinos está activado, donde esa medición no se toma. Mientras todos los pods leen 0, `BulkChangesSettlementLagging` vigila solo el plazo de liquidación en lugar de dispararse mientras siga activado el particionado. La supresión solo se aplica a una serie de retraso cuya serie de medición correspondiente sea explícitamente 0; los pods antiguos sin el nuevo indicador mantienen la cobertura del reconciliador durante las actualizaciones graduales. En una instancia sin particionado no cambia nada.
- **Las retenciones de control registran evidencia de comandos (vista previa).** La entrega de comandos registra lo que habría respondido `controlAdmission` de device-management para los comandos individuales, los lotes y sus reintentos, los ciclos de campaña y los comandos de propuestas de agente aprobadas. La evidencia incluye `ADMITTED`, `MANUAL_OVER_HOLD` o el código de rechazo que daría una versión posterior (`CONTROL_HOLD`, `CONTROL_CLAIM`), junto con la generación de reclamaciones usada para evaluar el comando. Consulta [retenciones de control](../guides/control-holds.md#command-evidence).
  - **Nada actúa en función de ello.** Un comando cuya respuesta registrada es un código de rechazo se encola, se despacha y se entrega exactamente igual que cualquier otro. En esta versión ninguna retención detiene, retrasa ni cancela un comando.
  - Cuando la pregunta no se puede responder, el comando se crea como siempre y no guarda nada. Eso incluye un servidor de device-management de la versión anterior durante la actualización gradual, que no ofrece la consulta. Una pregunta sin respuesta nunca se registra como admitida. La lectura espera como máximo un segundo por pregunta y cinco segundos para un lote entero.
  - El registro todavía no es un campo de la API de GraphQL. `control_evidence_devices_total{path,outcome}` cuenta los dispositivos por los que se preguntó, por vía (`single`, `batch`, `retry`, `campaign`, `proposal`) y resultado (`recorded`, `unavailable`, `not_found`, `shortcircuit`).
  - Cuando una respuesta muestra que un inquilino nunca ha tenido una reclamación (generación `0`), cada servidor de entrega de comandos registra `ADMITTED` con generación `0` para sus dispositivos validados durante dos segundos sin preguntar (`shortcircuit`). Por eso la primera reclamación del inquilino puede faltar en el registro de los comandos creados en los dos segundos siguientes. Los recuentos del registro son aproximados en ese intervalo.
  - Con una retención activa, un comando individual suele hacer una solicitud de evidencia y un lote hace una por cada bloque de hasta 500 dispositivos distintos. Cada solicitud añadió unos milisegundos en la prueba de rendimiento de encolado. Para los inquilinos que nunca han tenido una reclamación, la prueba admite hasta 1 ms de latencia adicional en el p99 de los comandos individuales y hasta un 5 % en el p50 de los lotes. El p99 de los lotes y los resultados separados para inquilinos con retenciones activas son informativos.
  - Los comandos creados antes de la actualización, o por un servidor de entrega de comandos de la versión anterior mientras se despliega la actualización, no guardan nada.
- **Los comandos y los lotes de comandos registran cómo llegaron (vista previa).** Un nuevo campo
  `originClass` en `Command` y `CommandBatch` indica cómo clasificó la plataforma su llegada:
  `MANUAL` para una persona que actúa con su propio inicio de sesión, `SCHEDULE` para una regla que
  reacciona a una detección o una campaña que se dispara según su programación, y `OPTIMIZATION`
  para un agente, una propuesta de agente aprobada, una cuenta de servicio o cualquier origen que no
  pueda demostrarse que sea uno de los anteriores. Se deriva del token que la plataforma verificó y
  ningún llamador puede establecerlo. Solo se registra: nada en esta versión actúa en función de él.
  Los comandos y lotes creados antes de la actualización, o por un servidor de la versión anterior
  mientras se despliega la actualización, muestran `null`. El campo es una vista previa y puede
  cambiar en una versión menor.
- **Un explorador de API en la consola.** **Conectar → Explorador de API** ejecuta una consulta o mutación GraphQL contra un área con tu propia sesión, y un área de operador con la del operador. Las sugerencias y comprobaciones provienen del esquema publicado con cada versión de la consola, así que el explorador funciona con la introspección desactivada: nunca pide su esquema a un servidor, y un documento que no sea una única consulta o mutación válida para el área elegida no se envía. Consulta el capítulo [Explorador de API](../user-guide/api-explorer.md).
- **`@devicechain/client` alcanza la API de administración de event-management.** `AREAS` y el tipo `Area` ahora incluyen `event-management/admin`, así que `gql('event-management/admin', …)` la llama con el token de identidad.
- **Historial de eventos con búsqueda en la consola.** La pestaña **Eventos** de un dispositivo ahora pagina todo su historial almacenado en lugar de mostrar sus 10 eventos más recientes, y puede acotarse por intervalo de tiempo (predefinido o personalizado), por tipo de evento y por el activo, área, cliente o grupo en el que se registraron los eventos. **Supervisión → Historial de eventos** ofrece la misma búsqueda en todos los dispositivos que el miembro puede leer, con un filtro por dispositivo. Las páginas se leen sin contar todas las coincidencias, de modo que los historiales largos siguen siendo rápidos. Un miembro limitado a algunos clientes solo ve los eventos de sus clientes, igual que en la página de un dispositivo.
- **Consola y visor de paneles en alemán (vista previa).** El alemán está disponible como traducción de vista previa, pendiente de revisión por un hablante nativo, por lo que la redacción puede mejorar. La consola y el visor `/dash` ofrecen ahora Deutsch en el selector de idioma, y el ajuste de idioma predeterminado del inquilino acepta `de`. Todas las pantallas de la consola están traducidas (trato formal, «Sie»); los widgets compartidos de los paneles seguirán mostrando texto en inglés hasta que lleguen sus propias cadenas en alemán. No cambia nada para quien no haya elegido alemán.
- **Retenciones de control: ahora se cuenta lo que una retención habría rechazado.** Después de confirmarse un cambio en la configuración deseada de un dispositivo (un atributo compartido establecido o eliminado, una restauración o copia de configuración, una importación de facetas, una línea de cambio masivo), device-management calcula qué habría dicho la admisión de control y cuenta la respuesta. Esto no rechaza, retrasa ni modifica nada: el cambio ya se ha confirmado y devuelto antes de evaluarse.
  - `dc_control_admission_total{path,class,outcome}` cuenta los cambios por ruta (`set`, `unset`, `restore`, `copy`, `import`, `fleet`), clase de origen y resultado (`admitted`, `manual_over_hold`, `would_refuse`, `unavailable`). `dc_control_admission_dropped_total{reason}` cuenta las observaciones descartadas cuando la cola o el búfer acotados estaban llenos.
  - Para un inquilino que ha tenido una reclamación, los mismos recuentos se guardan por retención y por hora, y se escriben cada 30 segundos. Son aproximados: los recuentos aún no escritos se pierden si un pod se detiene bruscamente, una escritura que se reintenta tras un fallo incierto puede sumarse dos veces, y un pod de la versión anterior no cuenta nada durante la actualización gradual.
  - `unavailable` significa que no se pudo calcular la respuesta, por ejemplo mientras falta la pertenencia resuelta de una versión de grupo retenida. Nunca significa admitido.
- **Retenciones de control: pregunta qué diría la admisión (vista previa).** device-management ofrece una nueva consulta de solo lectura, `controlAdmission`, que responde qué diría la admisión de control sobre un efecto (una clase de origen, directo o masivo, sobre una clave de atributo o de comando) en cada uno de hasta 500 dispositivos. Requiere `device:read`. Consulta [retenciones de control](../guides/control-holds.md#admission).
  - **Es solo evidencia: en esta versión no se rechaza nada.** Ninguna respuesta detiene, retrasa ni redirige nada, `enforced` es siempre `false`, y `WOULD_REFUSE` no debe tratarse como un rechazo. La consulta no toma ningún bloqueo y no cambia nada.
  - Cada entrada responde `EVALUATED` con el `outcome` sin procesar (`ADMITTED`, `MANUAL_OVER_HOLD`, `WOULD_REFUSE`), o bien `DEVICE_NOT_FOUND`, `UNRESOLVED_SCOPE` o `UNAVAILABLE`, que no son evidencia en ningún sentido. `claimGeneration` es una cadena decimal, y es null para un miembro con acceso limitado que no tiene `control:hold`. Cuando la evidencia no se puede leer en absoluto, la solicitud falla con el código de error `CONTROL_ADMISSION_UNAVAILABLE` y sin datos.
  - Un servicio de la plataforma puede describir cualquier efecto. Cualquier otro llamante se evalúa como él mismo: indicar otro escritor, o una clase de origen superior a la suya, se rechaza con `INVALID_VALUE`.
  - El token de la reclamación decisiva solo se comunica a quien podría leer esa reclamación: no sin `control:hold`, y no a un miembro con acceso limitado cuando la reclamación queda fuera de él. A ese miembro se le responde `DEVICE_NOT_FOUND` para un dispositivo fuera de su acceso, exactamente igual que para uno que no existe, y sin `control:hold` solo se le responde a partir de las reclamaciones dentro de su acceso.
  - `ControlClaim` incorpora `scopeState` (`RESOLVED` o `UNRESOLVED`): si el ámbito de la reclamación se puede resolver a dispositivos en este momento. Para un miembro con acceso limitado, un dispositivo o grupo que ya no está dentro de su acceso responde `UNRESOLVED`.
- **Retenciones de control (vista previa).** device-management ofrece ahora la retención de control: la reclamación registrada de una persona sobre los puntos de control de un dispositivo, o de una versión publicada de un grupo dinámico de dispositivos, con un motivo obligatorio y un vencimiento de siete días como máximo. Las mutaciones `placeControlHold`, `renewControlHold` y `releaseControlHold` y las consultas `controlClaim` y `controlClaims` requieren la nueva autoridad `control:hold`. Consulta [retenciones de control](../guides/control-holds.md).
  - **Una retención registra y no rechaza nada en esta versión.** Ninguna escritura de atributos, comando, cambio masivo ni programación se detiene, se retrasa ni se cancela porque exista una retención; cada reclamación responde `enforced: false` y ningún ajuste activa la aplicación. No confíes en una retención para proteger equipos.
  - Solo una persona que ha iniciado sesión directamente coloca, renueva o libera una retención; un agente, una cuenta de servicio y un servicio se rechazan. Un miembro limitado a un cliente o a un grupo actúa solo sobre las retenciones dentro de ese ámbito. Cualquiera con `control:hold` que pueda ver una retención puede liberarla, la haya colocado quien la haya colocado.
  - `control:hold` no forma parte de ningún rol integrado; `*` la satisface. Concédela a roles personalizados solo cuando todos los pods de user-management ejecuten v1.11, y retira las concesiones antes de volver a una versión anterior: un pod antiguo rechaza cualquier edición de un rol que contenga una autoridad que no conoce.
  - Una retención cuyo vencimiento ha pasado se marca como `EXPIRED` mediante una pasada que se ejecuta cada minuto (`devicechain_devicemanagement_control_claim_sweep_passes_total`). La retención dejó de estar activa en su vencimiento; la marca solo lo registra. Durante la actualización gradual, la misma pasada restaura la pertenencia resuelta de una versión de grupo retenida si un pod de la versión anterior la eliminó. `device_control_claims_swept_total{result}` cuenta lo que marcó (`expired`) y lo que restauró (`membership_restored`).
- **Una paleta de operador para los paneles.** Un panel puede dibujarse ahora con un tema de operador de alto rendimiento que sigue los principios de ISA-101: grises para todo lo que está en estado normal, el color reservado a las severidades de alarma (cada una con un tono propio), etiquetas legibles y un contorno de foco de teclado grueso y visible, aplicado por igual al texto, las tarjetas y los gráficos. Elígela en el editor de paneles (**Paleta**: **Operador**) o para una sola visualización con `/dash/?palette=operator`; las aplicaciones que embeben paneles pasan `palette="operator"` a `DashboardRenderer`. La paleta se limita al panel, así que la página que lo rodea conserva sus propios colores, y sigue el tema claro u oscuro de la página. Es una ayuda de diseño que sigue esos principios, no una certificación de cumplimiento de la norma.
- **Los grupos de conexiones a la base de datos son visibles.** Todo servicio con base de datos relacional exporta ahora las estadísticas de su propio grupo de conexiones, leídas en cada recogida: conexiones abiertas, en uso, libres y máximas, y contadores de cuántas veces y durante cuánto tiempo los llamantes esperaron una conexión. La etiqueta `pool` distingue la base de datos propia del servicio de una conexión de fragmento o de invitado. Una tasa creciente de `db_pool_wait_duration_seconds_total` mientras las conexiones en uso están en el máximo significa que el grupo es demasiado pequeño para el trabajo. Consulte [Grupos de conexiones a la base de datos](./metrics-reference.md#database-pools).
- **`dcctl` restablece el inicio de sesión en un login de base de datos de la instancia que fue deshabilitado.** Cuando `dcctl bootstrap` se vuelve a ejecutar sobre una instancia, o `dcctl upgrade` hace converger el login de base de datos propio de un área, ahora también vuelve a habilitar el inicio de sesión (`LOGIN`) en ese login si se cambió a `NOLOGIN` fuera de `dcctl`. Antes, la ejecución fijaba la contraseña y el límite de conexiones, informaba éxito y dejaba a los servicios con un login con el que no podían iniciar sesión. No hay que cambiar nada; un login que nunca se modificó no se ve afectado.
- **`dcctl disable-area` quita un área de una instancia en marcha y conserva sus datos.** En esta versión funciona con un área ligada a su propio inicio de sesión de base de datos y a su propia credencial de emisión, que es `automation` (una Preview); cualquier otra área se sigue rechazando, con el motivo de que sacar un área del despliegue dejaría sus datos sin nada que los sirva. Es `dcctl upgrade` con el área quitada de las áreas registradas de la instancia, en la versión que la instancia ya ejecuta, de modo que la siguiente actualización normal no la devuelve. Cuando el área sale de la release, el comando quita lo que la release nunca poseyó: los Jobs y pods de migración fallidos del área, su inicio de sesión de base de datos y los cuatro Secrets que `dcctl` escribió para ella. El inicio de sesión se elimina solo si no posee nada; si posee algún objeto, el comando nombra los objetos, no elimina nada y termina con un error. En caso contrario revoca cada privilegio que se le concedió en la base de datos de la instancia y después lo elimina; nada de lo que hace el comando puede eliminar una tabla. Solo se eliminan los Secrets escritos por el `dcctl` de esta instancia. El esquema y las filas del área nunca se tocan, una purga de tenant sigue borrándolas, y `dcctl enable-area` devuelve el área sobre los mismos datos con un inicio de sesión y credenciales nuevos. `--dry-run` indica qué se quitaría, una ejecución interrumpida o rechazada a medias se termina volviendo a ejecutar el comando, y ejecutarlo para un área que ya está apagada no cambia nada (primero comprueba que el clúster de verdad ya no ejecuta el área). Tras una restauración de la base de datos, `dcctl upgrade` vuelve a crear el inicio de sesión y los Secrets del área. El texto de `dcctl enable-area --help` ya no dice que no existe un comando que deshabilite un área.
- **`dcctl upgrade` vuelve a admitir un login de base de datos de área deshabilitado antes de rehabilitarlo.** El login de base de datos propio de un área que se cambió a `NOLOGIN` fuera de `dcctl` cuenta en el presupuesto de conexiones del almacén relacional solo por las sesiones que aún tiene abiertas, ya que `NOLOGIN` impide nuevas conexiones pero no cierra ninguna; cuando se cierran, otra instancia puede recibir sus conexiones. Al admitir otra instancia se cuentan esas sesiones abiertas, en lugar de tratar el login deshabilitado como si no ocupara nada mientras las conexiones agrupadas de sus pods siguen en uso. Una actualización que lo rehabilita ahora comprueba primero el presupuesto y, si el almacén no tiene espacio, lo rechaza antes de cambiar nada, en lugar de restaurar el login por encima del presupuesto. Por otra parte, un login que `dcctl` rechaza (por ejemplo, uno al que se le dio una pertenencia a un rol que nunca concede) ahora se rechaza antes de modificarlo: conserva su contraseña y sigue deshabilitado, en lugar de rehabilitarse y recibir la contraseña de su Secret antes del rechazo.

El comando exige pruebas de que la instancia seleccionada existe; una instancia ausente o cuya existencia no se puede verificar produce un error. Ignora los pods en terminación o completados y exige al menos un pod de servicio Ready. La comprobación de referencias a Secrets incluye los contenedores init y efímeros y sigue la referencia al Secret de base de datos del Deployment, incluidos los nombres personalizados. `config-wiring` y `runtime-load` leen todos los pods que siguen en ejecución, incluidos los que están en terminación, además de la plantilla del pod, de modo que durante una actualización gradual ninguna de las dos pasa hasta que desaparecen los pods de la versión anterior.

- **`dcctl doctor` (vista previa) comprueba el límite del área de automatización en una instancia.** `dcctl doctor --instance ID` lee el clúster e informa, comprobación por comprobación, de si el área entra en la base de datos con un login propio (`db-secret`), si su Job de migración se completó (`migration`), si sus pods de servicio están Ready y usan ese login (`serving-pods`), si montan el documento de configuración reducido del área y nunca el de la instancia (`config-wiring`), si ese documento pasa la lista de claves permitidas del área y coincide con el resumen de la plantilla del pod (`config-document`), y si el broker rechaza a un cliente que no presenta ninguna credencial (`broker-anonymous`). No abre ninguna conexión con la base de datos ni presenta credenciales.
  - Cada comprobación es `pass`, `fail` o `unknown`. `privileges` es siempre `unknown`, con el detalle «privileges not re-verified since pod start»: un pod Ready, un Job de migración completado y el informe de permisos que el servicio obtiene al arrancar describen el momento en que arrancó el pod, y ver los permisos ahora exigiría iniciar sesión en la base de datos, cosa que el comando nunca hace. Un Job de migración correcto se elimina al completarse, así que la ausencia del Job se informa como `not-retained` y nunca es un fallo.
  - `runtime-load` informa de si todos los pods en ejecución leen su configuración mediante el cargador reducido del área. Solo pasa cuando cada pod muestra todo lo siguiente: la imagen que ejecuta su contenedor es, por su resumen (digest), la imagen de automatización de la versión que compiló este `dcctl` (`dcctl version` imprime ese resumen en su línea `automation`); el contenedor arranca como el área con el punto de entrada propio de la imagen, sin ningún volumen montado sobre el directorio desde el que se ejecuta su binario; su montaje en la ruta de configuración es el documento del área, completo y sin nada montado encima; y el documento pasa la lista de claves permitidas, lleva el resumen con el que se marcó el propio pod y no se ha escrito desde que arrancó el pod. Cualquier otra cosa es `unknown`, nunca `fail` ni `pass`: pods de dos versiones a la vez, un pod de otra versión, una imagen sustituida, otro registro, una imagen compilada localmente, un pod que aún no ha arrancado o pruebas que no se pudieron leer. Use el `dcctl` de la versión que ejecuta la instancia. Que pase demuestra el cargador y el documento conectado a él; no es un registro de los bytes que leyó un proceso.
  - El código de salida es 0 cuando todas las comprobaciones pasan, 1 cuando alguna falla y 2 cuando ninguna falla y alguna es `unknown`. Como `privileges` es siempre `unknown`, una instancia sana sale con 2, y se enumeran las incógnitas. Una instancia existente que no declara el área imprime una línea y sale con 0. `--json` imprime el informe como lo único en stdout.
  - `--expect-fail CHECK` es el control negativo: sale con 0 solo cuando la ejecución sale con 1, esa comprobación es la que falló y todas las demás conservan su estado sano. Por ejemplo, `dcctl doctor --instance default --expect-fail broker-anonymous` tras abrir el broker a clientes anónimos. Un código de salida 2 nunca lo satisface.
- **Las comprobaciones de clúster del instalador ya no acumulan cargas del kubeconfig.** Si la lectura del kubeconfig, o de un archivo que nombra, se bloquea (por ejemplo en un recurso de red no disponible), cada pulsación de Recheck iniciaba otra lectura bloqueada. Ahora solo se ejecuta una carga a la vez: mientras una anterior sigue en curso, las comprobaciones de clúster informan UNKNOWN de inmediato con "a previous kubeconfig load is still running", y vuelven a cargar en el primer Recheck después de que termine.
- **`dcctl upgrade` rehabilita un login de base de datos de instancia deshabilitado tras comprobar el presupuesto.** Si el login de base de datos propio de una instancia se había cambiado a `NOLOGIN` fuera de `dcctl`, una actualización que no cambiaba su límite de conexiones lo dejaba deshabilitado y continuaba con el despliegue: las conexiones agrupadas que ya tenían los pods seguían funcionando, pero se rechazaba toda conexión nueva, empezando por las de los pods nuevos. Ahora la actualización trata un login deshabilitado como uno que va a crear. Antes de cambiar nada, comprueba que el almacén relacional tiene espacio para las conexiones del login y, si no lo tiene, lo rechaza con un mensaje que nombra el login deshabilitado. Si hay espacio, vuelve a habilitar el inicio de sesión (`LOGIN`) antes del despliegue y mantiene la contraseña del login. Un login que nunca se modificó no se ve afectado.
- **`dcctl destroy` ya no espera a que el autovacuum de PostgreSQL abandone la base de datos de la instancia.** Cuando un proceso de autovacuum trabajaba en ese momento sobre la base de datos de la instancia, su eliminación se rechazaba con "permission denied to terminate process" y el destroy reintentaba hasta que terminaba el vacuum, lo que en una base de datos grande podía tardar lo suficiente como para agotar la espera del destroy. Ahora el destroy finaliza ese proceso como parte de la eliminación y continúa. Una sesión que no puede finalizar, como la de un superusuario, se sigue esperando como antes.
- **La detección de reglas ya no omite su espera de traspaso tras una liberación obsoleta.** Una réplica que asume la detección de reglas solo omite su espera de traspaso cuando el propietario anterior liberó la partición de forma explícita. Esa comprobación se leía antes de escribir la toma de control, de modo que una réplica que tomara la partición entretanto y luego perdiera el contacto con el broker sin liberarla podía confundirse con una liberación limpia, y el nuevo propietario podía empezar a leer el estado que esa réplica aún estaba escribiendo. Ahora la liberación se comprueba como parte de la propia toma de control: solo cuenta como limpia si sustituye exactamente esa liberación, y cualquier cambio intermedio hace esperar al nuevo propietario. Nada cambia durante una actualización progresiva: las réplicas de la versión anterior escriben y leen las mismas entradas de propiedad. La etiqueta de traspaso de `lease_acquisitions_total` sigue el mismo veredicto.

- **Una réplica de detección de reglas que se detiene en mitad de su espera de traspaso ya no la omite para su sucesor.** Si una réplica asumió la detección tras un traspaso no limpio y se detiene antes de terminar de esperar al propietario anterior, ya no libera la partición: deja que su entrada de propiedad expire, de modo que el siguiente propietario también espera en lugar de recibir un traspaso limpio sobre un propietario que quizá siga escribiendo. Esto solo afecta a una réplica detenida en los primeros 20 segundos tras un traspaso no limpio; su sucesor tarda hasta un TTL del lease más en tomar el relevo. `lease_releases_total` cuenta estos casos como `result="withheld"`. Las réplicas de la versión anterior tratan la entrada expirada como un traspaso no limpio y también esperan.
- **El motor de detección informa a qué inquilinos pertenecen las horas de última resolución que conserva.** El motor conserva, sin caducidad, la hora de la última resolución de cada regla y dispositivo que se resolvió, y hasta ahora solo las informaba como un total de toda la instancia (`devicechain_eventprocessing_detect_fall_floors`), de modo que un inquilino cuyas alarmas se habían resuelto todas conservaba un estado que ninguna cifra por inquilino mostraba. El nuevo indicador `devicechain_eventprocessing_detect_tenants_over_keyed_state_budget` cuenta los inquilinos cuyas claves vivas más las horas de última resolución conservadas superan el umbral de claves vivas por inquilino, y el registro de `event-processing` nombra a cada uno de ellos con ambas cifras. Vale cero hasta que un inquilino cruza el umbral y nunca es menor que `devicechain_eventprocessing_detect_tenants_over_live_key_budget`, cuyo significado no cambia. Es solo un informe: no se suprime nada, no se descarta ninguna hora conservada y no cambia ningún ajuste, regla de alerta ni dato almacenado.
- **Las escrituras en los atributos compartidos de un dispositivo registran su procedencia (Preview).** Toda escritura en los atributos `SHARED` de un dispositivo (establecer, eliminar, restaurar, copiar, importar facetas y una línea de operación de flota) registra ahora su origen junto a la generación del atributo: la clase (`MANUAL`, `SCHEDULE` u `OPTIMIZATION`), una referencia al autor y la generación para la que se escribió el registro. Una línea de operación de flota se clasifica según el tipo de aprobación de la versión del contrato bajo la que se ejecuta. El origen solo se registra: nada en esta versión actúa a partir de él, no se sirve por GraphQL y se elimina junto con el dispositivo y con el tenant. La actualización añade tres columnas anulables a la tabla de generaciones de atributos y no reescribe ninguna fila existente. Una escritura hecha por un servidor de la versión anterior, también mientras la actualización se despliega, mueve la generación y deja el origen vacío, de modo que ese valor figura sin origen registrado. Un origen solo cuenta mientras se haya escrito para la generación actual del atributo, así que un origen obsoleto nunca describe un valor más reciente. No hace falta ninguna acción antes de actualizar.
- **dcctl avisa de un archivo de frase de paso de custodia con permisos amplios y restringe el artefacto de custodia en Windows.** Cuando `--escrow-passphrase-file` apunta a un archivo que pueden leer usuarios distintos de su propietario (Linux y macOS), `dcctl bootstrap` y `dcctl upgrade` lo siguen usando, pero muestran un aviso con el `chmod 600` que lo corrige. En Windows, el artefacto de custodia que escribe `dcctl`, incluido uno en una ruta `--escrow-file` personalizada, recibe ahora una lista de acceso que solo concede acceso al usuario actual, en lugar de heredar la de su directorio. En un recurso compartido de red, ese usuario es la cuenta que el servidor del recurso asignó como propietaria del archivo, es decir, la cuenta con la que se conectó el recurso. Si el recurso asigna en cambio a otra cuenta como propietaria de los archivos nuevos, una lista para ese propietario te dejaría sin acceso, así que `dcctl` recurre a la lista de acceso del directorio, tal como describe la nota sobre el artefacto de custodia que recurre a una alternativa allí donde no se puede aplicar su lista de acceso. En una unidad que no guarda listas de acceso por archivo (FAT, exFAT y algunas unidades de red), el artefacto se escribe como antes, con un aviso de que cualquiera que pueda leer la unidad puede leerlo. Si la lista de acceso no se puede establecer en una ruta `--escrow-file` personalizada, el artefacto se escribe igualmente y `dcctl` avisa de que conserva la lista de acceso de su directorio; en la ruta predeterminada, `dcctl bootstrap` se detiene antes de escribir nada.
- **El artefacto de custodia en Windows recurre a la misma alternativa allí donde no se puede aplicar su lista de acceso.** Cuando un `--escrow-file` personalizado está en una unidad de red que rechaza la lista de acceso exclusiva del propietario al crear el archivo, o en un recurso compartido que asigna otra cuenta como propietaria de los archivos nuevos (por ejemplo, un recurso Samba configurado para heredar el propietario de su directorio, donde una lista exclusiva del propietario te dejaría sin acceso al artefacto), `dcctl` escribe ahora el artefacto con la lista de acceso de su directorio y muestra un aviso que lo indica, en lugar de fallar. En la ruta de custodia predeterminada, esos mismos casos detienen la escritura antes de conservar nada, y el mensaje indica `--escrow-file` como forma de escribirlo en otro lugar. Si la lista de acceso solo se pudo establecer después de crear el archivo, `dcctl` también avisa, porque otra cuenta podría haber abierto el archivo entretanto. Una copia temporal del artefacto que no se puede eliminar, porque otro programa la mantiene abierta, se indica ahora por su nombre en un aviso (o, en la ruta predeterminada, en un error) para que puedas borrarla. Si ves uno de estos avisos, restringe el directorio en el servidor o mueve el artefacto a un directorio dentro de tu perfil de usuario.
- **Cursores de búsqueda de eventos.** La consulta GraphQL `events` ahora devuelve un `endCursor` opcional. Páselo como `after` con los mismos filtros para continuar sin repetir eventos cuando lleguen eventos retrasados antes del límite de la página anterior. Se rechazan los cursores no válidos y los de otro inquilino. La paginación existente por número de página y OFFSET se mantiene sin cambios.
- **Un evento que no se puede codificar para su almacenamiento ahora se registra en el flujo de fallos de decodificación.** Antes, el raro evento que se decodificaba pero no podía convertirse a su forma almacenada se contaba y se registraba en el log, y luego se descartaba sin dejar nada que inspeccionar. Ahora se registra en el flujo de fallos de decodificación de su propio inquilino, conservando el evento decodificado para el diagnóstico y con las credenciales censuradas, antes de confirmar su mensaje de origen. Si ese flujo no está disponible, el mensaje no se confirma: un mensaje capturado se vuelve a entregar y un emisor HTTP recibe un `503` reintentable en lugar de un `500` terminal. El contador de descartes `marshal_failed` no cambia.
- **Instantáneas de destino de flota (Preview).** `createFleetTargetSnapshot` congela los
  dispositivos de un grupo de dispositivos en una lista que `fleetTargetSnapshotMembers` recorre por
  páginas. La instantánea conserva las identidades de los dispositivos que capturó aunque el grupo de origen
  cambie después. Un lector de todo el inquilino ve la lista almacenada. Un lector con ámbito ve solo los
  dispositivos de esa lista que siguen existiendo y que puede leer actualmente dentro de su ámbito. Cada dispositivo se
  guarda con su id, su encarnación y su token. Un grupo con más de 100.000 dispositivos se rechaza
  en lugar de recortarse, y una instantánea caduca a las 24 horas. Consulta
  [Instantáneas de destino de flota](../reference/graphql-api.md#fleet-target-snapshots).
- **Miembros de grupo sin duplicados.** El campo GraphQL `members` de un grupo estático ahora devuelve cada miembro no eliminado una sola vez, aunque existan relaciones de pertenencia duplicadas. La paginación y `totalRecords` cuentan miembros distintos. Esta corrección restaura el comportamiento documentado del campo y no supone un cambio semántico. Durante una actualización gradual, un cliente que pagina un grupo con relaciones duplicadas puede recibir páginas de cada versión; vuelva a paginar cuando termine la actualización.
- **Un dispositivo de un grupo estático es destino de comandos una sola vez.**
  `resolveDeviceGroupTargets` devolvía un dispositivo una vez por cada relación de pertenencia que
  lo nombraba, de modo que un dispositivo añadido dos veces al mismo grupo estático, con dos tokens
  de relación, aparecía dos veces entre los destinos del grupo. Ahora aparece una sola vez, con el
  token propio del dispositivo. Los grupos dinámicos no estaban afectados.
- **Lectura acotada de credenciales de kubeconfig.** Las instalaciones ahora rechazan archivos kubeconfig que no sean regulares y dejan de esperar tras 15 segundos o al cancelar si la lectura de credenciales se bloquea. Una lectura sin resolver detiene la instalación e indica que se debe configurar `KUBECONFIG` con un archivo regular legible en un sistema de archivos que responda. Los archivos kubeconfig vacíos o ausentes conservan su comportamiento anterior.
- **`dcctl install` y `dcctl bootstrap` sugieren la interfaz de terminal.** `--ui` sigue teniendo `plain` como valor predeterminado, así que cada ejecución imprime, pregunta y sale exactamente igual que antes. Cuando ejecutas cualquiera de los dos comandos en un terminal interactivo sin `--ui`, ahora imprime una línea de sugerencia en stderr que propone `--ui=auto` para la interfaz de terminal a pantalla completa. La sugerencia nunca se imprime cuando se da `--ui` (con cualquier valor), con `--yes`, `--dev`, `--dry-run` o `--output json`, cuando stdin, stdout o stderr están redirigidos, bajo CI, o con `TERM` vacía o `dumb`, de modo que la salida de los scripts no cambia. Pasa `--ui=plain` para conservar la salida de texto y silenciar la sugerencia. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md).
- **Consulta de disponibilidad de cambios masivos para intenciones (Preview, uso interno).** device-management sirve `intentBulkChangeReadiness`, una sexta consulta de observación de intenciones junto a las otras cinco: si un cambio masivo `config.set` podría iniciarse ahora en el tenant del llamante, según las condiciones que comprueban el inicio y la reanudación (esta compilación ejecuta `config.set`, la base de datos aplica el protocolo de escritura de atributos de dispositivo y el tenant no tiene filas huérfanas de atributos de dispositivo). Como las demás, responde solo a un token de servicio cuyo sujeto es el servicio de automatización de la plataforma, no escribe nada y se rechaza con `SEAM_TIMEOUT` o `SEAM_BUSY` en lugar de responderse en parte; `ready` es nulo cuando no se pudieron leer los hechos. Es Preview y puede cambiar en una versión menor; en esta versión todavía no la llama nada.
- **Alerta de seguridad de intents.** Device-management ahora exporta `devicechain_devicemanagement_bulk_change_intent_initiated`, que cuenta los cambios masivos almacenados con un iniciador `intent:` en todos los tenants y estados de ejecución. La alerta crítica `BulkChangesIntentInitiated` se activa inmediatamente si existe alguno: en esta versión los intents son declaraciones y nada se ejecuta a partir de ellos, por lo que un intent nunca debe crear un cambio masivo y, si existe alguno, algo va mal. Siga la [guía de respuesta a alertas](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated) para identificar el intent e investigar.
- **Cambiar intenciones desde dcctl (Preview).** `dcctl intent create -f FILE`, `edit TOKEN -f FILE`, `publish TOKEN`, `rollback TOKEN --version N`, `suspend TOKEN [--note]`, `resume TOKEN` y `retire TOKEN` cambian las intenciones del tenant con `intent:write`; `publish` y `rollback` requieren además `device:read`. El archivo de intención (`apiVersion: automation.devicechain.io/v1alpha1`, `kind: Intent`) se lee de forma estricta: una clave desconocida u otro tipo se rechazan antes de enviar nada. `edit` indica el resumen del borrador que leyó, de modo que un borrador modificado entretanto se rechaza con `CONFLICT`, que se imprime y nunca se reintenta. Todos los códigos de rechazo del servidor se imprimen sin cambios. Las intenciones se gestionan mediante GraphQL y `dcctl`, solo por línea de comandos.
- **Consultar intenciones desde dcctl (Preview).** `dcctl intent list [--lifecycle]`, `get TOKEN` y `versions TOKEN` consultan las intenciones del tenant y todas las páginas de sus versiones publicadas con `intent:read`. Usa `-o table` o `-o json`. Los listados identifican sus recuentos como registro deseado; estos totales cuentan registros de intenciones o versiones, no informes de dispositivos. Se indican explícitamente las instancias sin soporte y el soporte mixto durante una actualización; se conservan los códigos de rechazo del servidor.
- **Una intención abarca como máximo 10 000 dispositivos (vista previa).** En esta versión, el `ceiling.maxDevices` de una intención puede ser como máximo 10 000, y se publica como `maxDevicesPerIntent` en los límites que informa `automationInfo`. Una especificación con un techo mayor se rechaza con `INVALID_SPEC`, y publicar una intención cuyo grupo tiene más de 10 000 miembros se rechaza con `TARGET_REJECTED` y la extensión `targetCode` `TARGET_TOO_LARGE`. Para cubrir una flota mayor, publica varias intenciones sobre grupos de 10 000 dispositivos como máximo cada uno. Una versión posterior elevará este límite.
- **Consultas de observación de intenciones (Preview, uso interno).** device-management sirve `configurationKeyStateDigest`, `configurationKeyState`, `groupTargetsIntersect`, `previewIntentBulkChange` y `bulkChangeGranteeStanding`: preguntas de solo lectura sobre los miembros de una versión publicada de un grupo de dispositivos y una clave de configuración, para el servicio de automatización de la plataforma. Cada una responde solo a un token de servicio cuyo sujeto es ese servicio; se rechazan las personas, los miembros con ámbito limitado y los agentes. No escriben nada, y una sentencia que supera su presupuesto de tiempo, o que el límite de concurrencia del servicio no puede admitir, se rechaza en lugar de responderse en parte. Son Preview y pueden cambiar en una versión menor. Publicar una intención llama a `configurationKeyStateDigest` y `groupTargetsIntersect`; en esta versión todavía nada llama a las demás.
- **Tamaño del solapamiento de intenciones (Preview).** El rechazo de publicación `OVERLAPPING_INTENT` ahora identifica la otra intención e indica cuántos dispositivos pertenecen a ambos destinos congelados, contados a partir del registro deseado. El recuento se limita a 1.000 dispositivos e indica **al menos 1.000** al alcanzar ese límite. Durante una actualización gradual, un pod antiguo de device-management puede dejar el tamaño **desconocido**; el solapamiento sigue impidiendo la publicación. Estos recuentos describen la pertenencia según el registro deseado, no el estado informado por los dispositivos.
- **Previsualizar una intención (vista previa).** La nueva consulta `previewIntent` del área de automatización recibe un documento de intención y responde qué contiene su destino en este momento: cuántos dispositivos tiene, esos dispositivos según el tipo de valor que su perfil declara para la clave (los dispositivos cuyo perfil no declara la clave se cuentan en una fila con tipo nulo) y cuántos tienen un valor. También responde `eligibility`: `ELIGIBLE`, o el código de rechazo que daría `publishIntent` sobre el destino, las declaraciones o un solapamiento con otra intención. Cada recuento procede del registro deseado: la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado.
  - **Elegible no significa que se vaya a publicar.** La respuesta es una instantánea y cubre solo el destino, las declaraciones y el solapamiento. La publicación comprueba además la cuota de dispositivos observados del inquilino, que una previsualización no lee, así que `publishIntent` aún puede rechazarla (`QUOTA_EXCEEDED`).
  - Una previsualización no almacena nada. Requiere `intent:write` y `device:read` a la vez, y se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`) y a un miembro limitado a una parte del inquilino. Se ejecuta una previsualización por inquilino en cada pod de automatización a la vez; una segunda en el mismo pod se rechaza con `CONFLICT` y puede reintentarse. Con N réplicas, pueden ejecutarse hasta N previsualizaciones para un mismo inquilino. Sus llamadas a device-management se cuentan en `devicechain_automation_intent_seam_calls_total`.
  - `dcctl intent preview -f FILE [--token TOKEN]` (vista previa) ejecuta la consulta desde la línea de comandos. Lee el archivo de intención de forma estricta, como `create`, e imprime los miembros del destino por tipo de valor declarado con una fila `not declared`, en tabla o con `-o json`. El recuento de un destino que no se pudo observar se imprime como `unknown` (`null` en JSON), nunca 0, y el veredicto se imprime como elegibilidad para publicar, no como una promesa de que la publicación tendrá éxito. `--token` indica la intención de la que el archivo es un borrador, de modo que su propia versión publicada no se cuente como solapamiento.
- **Intenciones declaradas (vista previa).** El área de automatización ofrece ahora el recurso de intenciones: una intención declara un valor de configuración que debe tener un grupo dinámico de dispositivos publicado. Las consultas `intent`, `intents` e `intentVersions` requieren `intent:read`; las mutaciones `createIntent`, `replaceIntentDraft`, `publishIntent`, `rollbackIntent`, `suspendIntent`, `resumeIntent` y `retireIntent` requieren `intent:write`, y `publishIntent` y `rollbackIntent` requieren además `device:read`. `suspendIntent` también se permite con `alarm:write`.
  - **Una intención no escribe en los dispositivos en esta versión.** Una intención publicada está en `SHADOW`: está pensada para observarse y para informar sobre ella, y nunca actúa; el trabajador de observación aún no forma parte de esta compilación, y ninguna intención puede llegar a `ACTIVE`. La evaluación en `SHADOW` de una intención publicada, y su informe, llegarán en una versión posterior.
  - **La publicación se rechaza mientras no se puede comprobar.** Necesita la respuesta de device-management sobre el destino y sobre cada otra intención activa con la misma clave y clase, y rechaza un solapamiento (`OVERLAPPING_INTENT`) y cualquier respuesta que falte (`DEPENDENCY_UNAVAILABLE`). Durante una actualización desde v1.10, una publicación que llega a un pod de device-management de la versión anterior se rechaza con `DEPENDENCY_UNAVAILABLE`; vuelva a publicar cuando la actualización haya terminado. La métrica `devicechain_automation_intent_seam_calls_total{op,result}` cuenta cada llamada que la publicación hace a device-management, incluido cada reintento, según su resultado. Los fallos al emitir el token de servicio no son llamadas al punto de observación y se excluyen; `deadline` indica que venció el plazo de publicación, mientras que la cancelación del solicitante se cuenta como `error`.
  - Solo una persona cambia una intención: cada mutación se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`). Un inquilino tiene como máximo 50 intenciones que no estén retiradas. No hay borrado: el token de una intención retirada nunca se reutiliza.
  - La base de datos del área de automatización gana cinco tablas al actualizarse, añadidas por dos migraciones que solo añaden: `intents`, `intent_versions` e `intent_events` contienen el recurso de intenciones, e `intent_runtime` e `intent_plans` son la base de almacenamiento para el trabajador de observación (planificación y control de reclamaciones por intención, y registros de evaluación de solo anexado). **Ningún trabajador escribe en las dos últimas en esta compilación**, así que permanecen vacías: una intención publicada se guarda y se comprueba al publicar, pero nada la evalúa todavía frente a los dispositivos ni informa sobre ella.
- **La consulta de disponibilidad de cambios masivos para intenciones ahora responde `false` mientras hay un valor predeterminado del protocolo de escritura.** `intentBulkChangeReadiness` comprueba los mismos ajustes a nivel de base de datos y de rol que comprueba el inicio de un cambio masivo. Un valor predeterminado de `devicechain.attr_protocol` en la base de datos, o en un rol dentro de ella, hace que todo escritor parezca un escritor del protocolo, por lo que un cambio masivo se niega a iniciarse mientras exista. La consulta ahora responde `ready: false` en ese caso, donde antes podía responder `true`, y vuelve a responder `true` cuando se elimina el valor predeterminado.
- **Preparación para lecturas STRING actuales más ligeras.** El estado del dispositivo puede leer textos largos desde una tabla aparte vinculada por resumen. En esta versión, las escrituras conservan el texto completo solo en la fila principal y evitan una segunda escritura del texto largo. La tabla aparte y el lector preparan el escritor de una versión posterior, que guardará los textos largos fuera de la fila principal y eliminará la copia en ella. GraphQL, MCP y los paneles devuelven el mismo texto completo, hasta 4096 bytes.
- **Los traspasos de leases son visibles.** El trabajo que corre en un solo pod a la vez (cada grupo de DETECT, los adaptadores de Sparkplug y LwM2M, cada fuente MQTT externa) ahora informa quién tiene su lease y cómo cambió de manos: `lease_held`, `lease_acquisitions_total` por traspaso limpio o no limpio, `lease_standby_refusals_total`, `lease_acquire_errors_total`, `lease_renew_failures_total`, `lease_ownership_lost_total` y `lease_releases_total`, cada una bajo cada servicio que toma un lease. Una nueva fila *Partition leases and handovers* en el tablero de mensajería separa los pods en espera de su turno de los fallos reales. Consulta [Leases de partición y traspasos](./observability.md#lease-handovers).
- **`propose_alarm_action` ahora rechaza un resultado incompleto en lugar de informar éxito.** Cuando la respuesta de la plataforma a una propuesta de alarma falta, no incluye estado o veredicto, o indica una propuesta almacenada (pendiente de aprobación o ya existente) sin devolver esa propuesta, la herramienta MCP rechaza la llamada, como ya hacía `propose_command`, y no registra ninguna decisión de la plataforma. Antes informaba éxito y registraba una aprobación. Los agentes no necesitan cambios; una respuesta completa se comporta exactamente igual que antes.
- **Cobertura del panel de concesiones.** Los paneles “Leases nobody holds” y “Leases held” del dashboard de mensajería muestran **Unknown** mientras no todos los pods comuniquen las métricas de concesiones, incluso durante una actualización gradual desde una versión anterior. Para indicar que no hay propietarios, todos los pods deben informar y el número de réplicas del despliegue debe estar disponible.
- **Una alerta antes de que se llene el bucket de sesiones MQTT.** El bucket clave-valor `dc_mqtt_session_discriminators` registra los client ids con sufijo que ha usado cada dispositivo, y sus entradas no caducan. Cuando está lleno, se rechaza a todo dispositivo que se conecte con un client id que no había usado antes, en todos los tenants. device-management informa ahora de cuánto está lleno el bucket en `devicechain_devicemanagement_callout_session_index_fill_ratio` (de 0 a 1, respecto a su límite de bytes), y cuenta las muestras que no pudieron leerlo en `devicechain_devicemanagement_callout_session_index_sample_failures_total`. La nueva alerta `DeviceMqttSessionIndexNearFull` se dispara cuando el bucket lleva 15 minutos por encima del 80 % de su capacidad. Para hacer sitio, aumente `instance.config.infrastructure.nats.kvStateMaxBytes`.
- **Inicio de NATS.** Los errores de inicio ya no incluyen las URL del bróker con credenciales incorporadas. La conexión de identidad siempre usa sus propias credenciales.
- **Comprobaciones de contextos del instalador con espera limitada.** Un kubeconfig en un montaje no disponible ahora deja visible una comprobación obligatoria sin resolver, en lugar de mantener las comprobaciones previas en ejecución indefinidamente. Salir cancela la espera de inmediato, y Recheck no inicia otra carga mientras la lectura original siga bloqueada. Cuando el montaje se recupera, Recheck puede volver a cargar los contextos. Hasta entonces, Continue sigue desactivado también en una instalación local, y elegir otro contexto espera a la misma carga con límite en lugar de congelar la pantalla.
- **En Linux, las comprobaciones orientativas de la verificación previa de la instalación limpian lo que un plugin de credenciales deja en ejecución.** Cuando las comprobaciones de clúster existente de la interfaz de terminal ejecutan un plugin de credenciales exec del kubeconfig, un proceso iniciado por el plugin que abandonaba su sesión y vaciaba su entorno seguía en ejecución después de la comprobación. Ahora esos procesos se terminan junto con el resto de los procesos del plugin cuando el plugin sale, cuando se detiene la comprobación y cuando se termina el propio `dcctl`. La limpieza tiene un límite de tiempo de aproximadamente un segundo. Si no puede confirmar que todo ha terminado, porque se agotó ese tiempo o porque el propio proceso que hace la limpieza fue terminado, la comprobación informa de que el plugin falló en lugar de darlo por una ejecución limpia, y un proceso restante puede seguir en ejecución. En macOS no hay esta limpieza: un proceso que un plugin inicia en una sesión propia puede sobrevivir a la comprobación, como hasta ahora.
- **Las consultas lentas entre servicios respetan el tiempo de espera configurado.** La inferencia de reglas y las llamadas de automatización ahora pueden completarse cuando las cabeceras de respuesta llegan después de 30 segundos, dentro del tiempo de espera de la consulta. La emisión de tokens conserva sus límites de tiempo de espera actuales.
- **La ingesta Sparkplug indica por qué descartó un mensaje.** Un contador nuevo, `ingest_drops_total{reason}`, desglosa `ingest_failures_total` por causa: `backpressure`, `retry_exhausted`, `queue_full`, `shutdown`, `no_publisher` y `unplaced` (el tenant no tiene una ubicación válida de grupo de shards, lo que no es contrapresión y no alimenta la nueva alerta). `ingest_failures_total` no cambia y sigue contando cada descarte. Una nueva alerta de advertencia, `SparkplugIngestBackpressureDropping`, se activa cuando se descartan mensajes por contrapresión durante 15 minutos, lo que indica que un lector del stream inbound-events va retrasado mientras todo lo demás está sano. Las series por motivo se exportan en cero desde el inicio, por lo que ningún panel ni regla necesita cambios.
- **Un endpoint de arranque que ignora las retenciones de disponibilidad.** Cada servicio sirve ahora `/startupz` en el puerto de operaciones (8083). Responde igual que `/readyz`, salvo que un servicio puede sacar su pod de los endpoints de su Service durante un tiempo sin que falle `/startupz`. Una sonda de arranque fallida reinicia el contenedor, así que una sonda de arranque que leyera esa retención la convertiría en un bucle de reinicios. El chart dirige la sonda de arranque a `/startupz` solo para un área que use estas retenciones, que hoy es el área de automatización (vista previa). La sonda de arranque de las demás áreas sigue en `/readyz`, así que sus especificaciones de pod no cambian, y no cambia ningún valor.
- **Rango de rendimiento para lecturas de texto.** Las cifras de rendimiento publicadas suponen valores de texto (`STRING`) de hasta 1 KiB (1024 bytes) por lectura. Los textos más largos dentro del límite por valor, que no cambia, siguen aceptándose y almacenándose. El tráfico sostenido con textos más grandes reduce el rendimiento que puede sostener una implementación; dimensiona para esa carga o evita los textos largos en las lecturas de alta frecuencia.
- **La interfaz de terminal confirma cada aprobación con `y`.** En `dcctl install --ui=tui`, `dcctl bootstrap --ui=tui` y `dcctl setup local`, **Approve and install** y **Approve and create the instance** ahora preguntan una vez más antes de ejecutar nada: solo `y` responde que sí, cuando la pregunta lleva un momento en pantalla, y `n`, Esc o Enter vuelven a la revisión. `y` no es una acción en ninguna pantalla anterior, así que una tecla pulsada mientras el terminal aún mostraba una pantalla anterior, como un Enter de más en un terminal lento o detenido, ya no puede aprobar una instalación. No cambió ninguna opción ni ningún comando; las ejecuciones con `--yes` siguen siendo desatendidas.
- **Salida de texto cuando la interfaz de terminal no está disponible.** Si pasas `--ui=tui` a
  `dcctl install` o `dcctl bootstrap` y la interfaz de terminal no puede iniciarse, dcctl escribe
  una línea en stderr que explica por qué continúa con la salida de texto.
- **`dcctl upgrade` informa de que una instancia se actualizó solo cuando la credencial recreada del área de automatización ya está en uso.** Cuando faltaba el Secret con la credencial de token de servicio del área de automatización y `dcctl upgrade` (o `dcctl bootstrap`) creaba uno nuevo, user-management seguía comprobando el valor anterior hasta que Kubernetes actualizaba el Secret montado, lo que podía tardar un par de minutos, mientras dcctl ya había informado de que la instancia estaba lista. Durante ese intervalo el área de automatización no podía obtener un token de servicio y rechazaba el trabajo de los tenants. Los pods de user-management y del área de automatización llevan ahora una marca de ese Secret, de modo que una credencial nueva reinicia ambos como parte de la publicación, y el comando informa del éxito solo cuando están listos. Una ejecución que deja el Secret como estaba no reinicia nada. La primera actualización a esta versión añade la marca, lo que reinicia esos dos Deployments junto con el resto de la actualización.
- **Diagnóstico del acceso a la base de datos.** Cuando un servicio de solo verificación no puede autenticarse en PostgreSQL, el error de inicio ahora identifica el usuario rechazado e indica que `dcctl upgrade` lo vuelve a crear. Después de una restauración, ejecute `dcctl upgrade` para reparar el usuario y las credenciales del área.

### v1.10.1 — las reglas de detección se mantienen al paso de sus alarmas {#v1101-upgrade}

`v1.10.1` es una versión de parche de la línea v1.10 y una actualización in situ desde `v1.10.0`: `dcctl install` para el clúster y después un `dcctl upgrade` para cada instancia, como se describe en [Actualizaciones graduales](#rolling-upgrades), usando **el `dcctl` de v1.10.1 para ambos comandos** con los mismos ajustes del clúster que para v1.10.0. Si vienes de `v1.9.x`, actualiza directamente a `v1.10.1` y sigue las [notas de `v1.10.0`](#v1100-upgrade) además de estas. La versión solo cambia el motor de detección de `event-processing`. No añade migraciones ni claves de configuración ni campos de GraphQL. Un punto de control de detección escrito por `v1.10.1` puede llevar una sección adicional que los pods de `v1.10.0` ignoran, así que ambas versiones conviven mientras avanza la actualización. La actualización es solo hacia adelante.

#### Antes de actualizar a v1.10.1 {#v1101-before-upgrade}

- **La acción de una regla puede ejecutarse dos veces por un mismo incumplimiento si un pod de v1.9 o anterior se detiene de forma abrupta durante la actualización.** Desde v1.10.0, cuando una regla se resuelve y vuelve a incumplirse en el mismo instante, el nuevo incumplimiento se marca un microsegundo después de la resolución (véase «An alarm that clears and breaches again at the same instant stays active» en v1.10.0). Un pod de v1.9 o anterior marca ese incumplimiento en el mismo instante que la resolución. Si un pod así publica el incumplimiento y se detiene antes de completar su siguiente punto de control (un pod terminado a la fuerza o el fallo de un nodo, no un reinicio progresivo normal), el pod que toma el relevo lee el punto de control anterior y vuelve a evaluar la misma lectura. Publica el incumplimiento de nuevo, un microsegundo más tarde, de modo que la plataforma no lo reconoce como el ya publicado. La alarma sigue terminando activa y no se pierde ni se duplica ninguna alarma, pero una acción `send-command` o de conector de esa regla se ejecuta una segunda vez para ese único incumplimiento. Los pods de v1.9 y v1.10 leen sin error los puntos de control de los otros, así que nada deja de arrancar. Solo afecta a lecturas que comparten una misma marca de tiempo, con una resolución y un incumplimiento en ese orden. Dejar que los pods DETECT de event-processing se vacíen y se detengan con normalidad durante el despliegue evita esta repetición. Si se pierde un pod durante la actualización, compruebe en los comandos y llamadas de conector de esa regla si hay una repetición. Una parada ordenada no evita la repetición distinta y deliberada que se describe en «Una regla que v1.9 o v1.10 dejó activada sobre una alarma resuelta se repara al reiniciar»: esa procede del punto de control, no de una nueva evaluación.
- **Una regla que v1.9 o v1.10 dejó activada sobre una alarma resuelta se repara al reiniciar si su punto de control aún registra la resolución. Si no la registra, publique una nueva versión del perfil.** v1.9 y v1.10 podían registrar una regla como activada mientras su alarma estaba resuelta, y la regla ignoraba entonces todos los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse. Ocurría de tres maneras:
  - v1.9 marcaba un incumplimiento en el mismo instante que la resolución anterior, en cualquier tipo de regla.
  - v1.9 y v1.10 tomaban como nuevo incumplimiento una lectura atrasada de umbral o de delta, anterior a una resolución.
  - v1.9 y v1.10 marcaban la desconexión de una regla de conectividad con su propio reloj, aunque ese reloj fuera anterior a la conexión a la que seguía. La desconexión seguía procediendo de una sesión de conexión más reciente.

  Qué ocurre con una regla así tras la actualización:
  - **Cuando el punto de control aún registra la resolución,** event-processing repara la regla al arrancar desde ese punto de control. Un punto de control registra una resolución durante unos diez minutos de tiempo de evento después de ella, y la reparación funciona sin importar cuánto tiempo hace que se escribió el punto de control.
    - Un incumplimiento en el mismo instante se publica de nuevo un microsegundo después de la resolución, de modo que la alarma pasa a estar activa. Lo mismo ocurre con una desconexión de conectividad, salvo que el punto de control registre el dispositivo como conectado de nuevo. Si el punto de control no contiene ningún registro de conexión del dispositivo, la desconexión también se publica de nuevo, y la siguiente conexión del dispositivo la resuelve.
    - Una lectura atrasada se descarta, de modo que el siguiente incumplimiento levanta la alarma.
  - **Un incumplimiento reparado puede volver a ejecutar su acción.** Una acción `send-command` o de conector de esa regla puede ejecutarse una vez más por el incumplimiento publicado de nuevo. Ocurre aunque todos los pods se hayan detenido de forma ordenada, porque la reparación procede del propio punto de control. También se aplica a un punto de control de v1.10.0 que aún conserve un incumplimiento que activó un pod de v1.9.
  - **Cuando el punto de control ya no registra la resolución,** la regla no se puede distinguir de una que está activada correctamente, y permanece en silencio hasta que su condición se resuelve y vuelve a cumplirse.
  - **Durante la actualización progresiva,** un pod de v1.9 o v1.10 todavía puede crear esta situación hasta que se sustituya. Una secuencia no se puede reparar después: un pod antiguo restaura un punto de control escrito por esta versión, no conserva el registro de la última resolución que contiene y luego toma como nuevo incumplimiento una lectura anterior a esa resolución. El punto de control que escribe ya no contiene ninguna prueba de la resolución. Deje que los pods DETECT de event-processing terminen el despliegue antes de buscar alarmas silenciosas.
  - **Remedio para cualquier regla que permanezca en silencio:** si un dispositivo sigue incumpliendo tras la actualización y su alarma no está activa, publique una nueva versión de su perfil de dispositivo. Las reglas de la nueva versión empiezan sin estado heredado, y el siguiente incumplimiento levanta la alarma.

#### Novedades de v1.10.1 {#v1101-whats-new}

- **Una regla ya no se cuenta como activada por un incumplimiento que su alarma ignora.** Una alarma conserva la resolución más reciente que recibió e ignora un incumplimiento marcado antes de ella, o en el mismo instante. Dos casos hacían que una regla contara un incumplimiento así como activación mientras su alarma seguía resuelta, de modo que la regla ignoraba después todos los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse:
  - una regla de delta o de tasa tomaba como nuevo incumplimiento una lectura atrasada que cumplía la condición y era anterior a la lectura que la resolvió;
  - una regla de umbral tomaba como nuevo incumplimiento una lectura atrasada que incumplía el umbral y era anterior a su última resolución, una vez pasados unos diez minutos de tiempo de evento desde esa resolución.

  Ahora un incumplimiento anterior a la última resolución de la regla se descarta y se cuenta como muestra atrasada. Un incumplimiento en el mismo instante que la resolución se marca un microsegundo después de ella. Ambas cosas se cumplen sin importar cuánto tiempo hace de la resolución. Para ello, cada regla conserva la hora de su última resolución para cada dispositivo.

  Una regla de conectividad ordena sus transiciones por sesión de conexión y no por reloj, así que una desconexión de una sesión más reciente nunca se descarta, aunque su reloj sea anterior a la conexión que la precede. En su lugar se marca un microsegundo después de la resolución, y la caída queda alarmada. Antes de esta versión, una desconexión así también dejaba la regla activada sobre una alarma resuelta.

  Las horas de las últimas resoluciones que se conservan se informan en el nuevo indicador `devicechain_eventprocessing_detect_fall_floors`, uno por cada regla y dispositivo que se resolvió. Un dispositivo que sale del alcance de una regla conserva su entrada, salvo con una regla de ausencia. El indicador es de toda la instancia, y en esta versión ningún presupuesto de estado por inquilino cuenta estas entradas.
- **Una lectura atrasada que incumple el umbral y es anterior a una resolución ya no oculta los
  incumplimientos posteriores.** Cuando una alarma de umbral se resolvía con una lectura y después
  llegaba, dentro del margen de retraso, una lectura anterior del mismo dispositivo que incumplía
  el umbral, la regla volvía a contarse como levantada mientras la alarma seguía resuelta, porque
  esa activación era anterior a la resolución. Todos los incumplimientos posteriores quedaban
  absorbidos hasta que el dispositivo se recuperaba. Ahora esa lectura anterior se rechaza y se
  cuenta como muestra atrasada, como ya ocurría con la alarma levantada, así que el siguiente
  incumplimiento levanta la alarma.

### v1.10.0 — los dispositivos reciben cambios masivos, las métricas llevan texto y la instalación puede ser guiada {#v1100-upgrade}

`v1.10.0` es una actualización in situ desde `v1.9.x`: `dcctl install` para el clúster y después un `dcctl upgrade` para cada instancia, como se describe en [Actualizaciones graduales](#rolling-upgrades). Usa **el `dcctl` de v1.10.0 para ambos comandos** con OpenTofu o Terraform 1.10 o posterior, y proporciona a `dcctl install` los ajustes del clúster, como `--cluster`, `--kube-context`, `--ha`, `--compact` y `--database-node-selector`, además de `--version`. Se añaden quince migraciones, que se ejecutan en el primer arranque de cada servicio: diez en `device-management`, dos en `update-management` y una en cada uno de `device-state`, `event-management` y `user-management`. Cada una puede volver a ejecutarse tras un fallo. Crean tablas, índices, dos funciones y un disparador, y añaden columnas que admiten valores nulos o tienen un valor predeterminado; la de `user-management` además marca las cuentas existentes, como se describe en [Antes de actualizar a v1.10.0](#v1100-before-upgrade). Las claves de configuración que añade esta versión son opcionales y no existen salvo que las establezcas, de modo que los pods de `v1.9.x` siguen funcionando junto a los de `v1.10.0` mientras avanza la actualización. La actualización solo avanza: no hay vuelta atrás a `v1.9.x`. `dcctl upgrade` se niega a saltarse una versión menor. Si vienes de `v1.8.x` o anterior, actualiza antes a través de cada versión menor intermedia, siguiendo las notas de cada versión con su propio `dcctl` y `--version` (consulta [Rutas de actualización admitidas](./versioning-policy.md#upgrade-paths)). Para `v1.9.0`, son las [notas de `v1.9.0`](#v190-upgrade).

```bash
dcctl install local --version v1.10.0
dcctl upgrade local devicechain --version v1.10.0 --dry-run
dcctl upgrade local devicechain --version v1.10.0
```

Se aplica la [política de versiones y actualizaciones](./versioning-policy.md). Esta versión añade interfaces cubiertas y no elimina ninguna. Declara obsoletos `fleetOperationReadiness` con sus tipos `FleetOperationReadiness` y `FleetOperationEnforcement`, `dcctl fleet-op readiness`, el campo `deviceTypeToken` de las políticas de notificación y las credenciales incluidas en un `endpointUrl` de copia de seguridad. Todos siguen funcionando hasta que se rechacen en una versión mayor posterior, una vez transcurrido el período de obsolescencia. Las reglas que envían comandos cuentan ahora contra la tasa de salida del tenant, y las reproducciones tienen un límite por proceso; revisa ambas cosas en [Antes de actualizar a v1.10.0](#v1100-before-upgrade). Los nuevos límites de seguridad sobre tokens de acceso de dispositivo, sesiones y conexiones MQTT, operaciones GraphQL y contraseñas de invitación rechazan algunas solicitudes que la versión anterior aceptaba; también se enumeran allí. Los valores de Helm y la configuración de instancia quedan fuera de la compatibilidad cubierta.

Lo más destacado: los cambios masivos de dispositivos establecen una clave de configuración compartida declarada en hasta 10.000 dispositivos y solo dan por terminado un dispositivo con su propio informe (Preview). Una métrica puede declararse `STRING`, y su texto llega a la página del dispositivo, a los paneles y a los agentes de IA sin graficarse nunca como número. `dcctl install` y `dcctl bootstrap` tienen una interfaz de terminal opcional con una revisión que apruebas antes de instalar nada, y `dcctl setup local` (Preview) continúa hasta una primera instancia. `dcctl install --output json` informa de una instalación como un flujo de eventos, y dcctl oculta las credenciales escritas en URL. El servidor MCP ofrece tres skills que guían a un asistente en tareas habituales de varios pasos con las herramientas existentes (Preview). El recurso `Instance` también se sirve como `core.devicechain.io/v1` (Preview), los artefactos de actualización de más de 64 MiB pueden almacenarse en S3 y los rollups horarios antiguos se completan en segundo plano. Los límites de seguridad son más estrictos: un nuevo token de acceso de dispositivo debe tener al menos 22 caracteres, cada dispositivo tiene límites de sesiones MQTT y de tasa de conexión, las operaciones GraphQL tienen límites de coste y de alias, y una contraseña establecida al aceptar una invitación solo inicia sesión en los inquilinos que respondieron por ella.

Novedades:

- [Antes de actualizar a v1.10.0](#v1100-before-upgrade)
- [Novedades de v1.10.0](#v1100-whats-new)

#### Antes de actualizar a v1.10.0 {#v1100-before-upgrade}

- **La base de datos ahora rechaza las escrituras de atributos de dispositivo que omiten el protocolo de escritura.** La base de datos de device-management lleva un disparador en su tabla de atributos que rechaza, con SQLSTATE `DCAP1`, cualquier escritura de un atributo `SHARED` de un dispositivo que no se haga dentro de una transacción que haya establecido `devicechain.attr_protocol` en `1`. Todos los pods de v1.9 ya lo hacen, por lo que una actualización normal desde v1.9 no se ve afectada. Al saltarse una versión menor (una actualización desde v1.8 o anterior directamente a esta versión, que no está admitida), un pod que aún no se ha actualizado ve fallar con `DCAP1` sus escrituras de atributos `SHARED` de dispositivo hasta que termina la actualización progresiva, y vuelve a funcionar cuando todos los pods ejecutan esta versión; entretanto no se escribe nada incorrecto. Los demás ámbitos de atributos y los demás propietarios (activos, áreas, clientes) no se ven afectados. El SQL ejecutado a mano sobre los atributos compartidos de un dispositivo debe pasar por la API, o bien establecer el marcador para su propia transacción con `SELECT set_config('devicechain.attr_protocol', '1', true)`. `bulkChangeReadiness` (y el obsoleto `fleetOperationReadiness`) ahora informa `enforcement: ENFORCED` en una instancia actualizada.
- **Las credenciales incluidas en los endpoints de copia de seguridad están obsoletas.** `dcctl install` sigue aceptando un `endpointUrl` con información de usuario, una consulta o un fragmento, pero ahora muestra una advertencia sin revelar la credencial. Estos valores se rechazarán en una versión mayor posterior, una vez transcurrido el período de obsolescencia. Use un `endpointUrl` sin credenciales y los campos `accessKeyId` y `secretAccessKey` de `--backup-credentials-file`. El endpoint sigue almacenándose sin cambios en el ConfigMap `dc-infra/dc-install` porque las operaciones posteriores de bootstrap y destroy lo necesitan.
- **Cambios masivos de dispositivos (Preview).** En v1.10, las “operaciones de flota” de dispositivos pasan a llamarse “cambios masivos”. Utiliza GraphQL `bulkChangeReadiness` (`BulkChangeReadiness`, `BulkChangeEnforcement`) y `dcctl bulk-change readiness`. La consulta obsoleta `fleetOperationReadiness`, sus tipos `FleetOperationReadiness` / `FleetOperationEnforcement` y `dcctl fleet-op readiness` siguen funcionando, incluidos los clientes v1.9. El comando antiguo escribe un aviso de obsolescencia de una línea en stderr. El permiso `fleet:operate` no cambia. El plazo de vista previa sigue comenzando en v1.9.
- **Los cambios masivos solo aplican líneas en pods actualizados.** Mientras device-management pasa de la v1.9 a la v1.10, un pod que sigue en la v1.9 responde a una llamada de cambios masivos como un campo desconocido, y `dcctl bulk-change` informa **still upgrading; retry**. Los dispositivos siguen aceptando escrituras de atributos ordinarias de ambas versiones durante todo el proceso. No hay nada que hacer: cuando termina la actualización, `dcctl bulk-change readiness` incluye `config.set` si la aplicación indica `ENFORCED` y el tenant no tiene filas de atributos huérfanas.
- **Rote una credencial que haya pasado a dcctl en una URL y lea dos salidas de OpenTofu de otra forma.** Si indicó a dcctl un origen de restauración, un registro de imágenes, un endpoint de copias de seguridad, un endpoint de almacén de objetos o una URL del broker con un nombre de usuario, una contraseña o un token, considere que los registros y la salida de CI de ejecuciones anteriores la recogieron, y rótela. Además, las salidas `backup_endpoint_url` y `database_restored_from` de las raíces de OpenTofu, y el origen de restauración en un plan, ahora son sensibles y se muestran como `(sensitive value)`. dcctl las lee igual que antes; un script que lea `tofu output` sin más debe usar `tofu output -raw <nombre>` o `tofu output -json`.
- **El recurso `Instance` ahora también se sirve como `core.devicechain.io/v1` (versión preliminar).** `dcctl install` aplica un CRD que sirve `v1` junto a `v1beta1` con un esquema idéntico, y la forma almacenada sigue siendo `v1beta1`, por lo que no se reescribe ningún objeto y no hay nada que convertir. `dcctl` y el operador siguen leyendo y escribiendo `v1beta1`, y los manifiestos existentes se siguen aplicando sin cambios. Lo que sí cambia es el descubrimiento: Kubernetes prefiere la versión más nueva, así que un `kubectl get dci` sin calificar, y cualquier cliente genérico que pida al servidor de API la versión preferida, ahora habla `v1`. La salida que imprime el `apiVersion` (por ejemplo `kubectl get dci -o yaml`) muestra `core.devicechain.io/v1`. Solo `Instance` gana `v1`: los demás tipos del grupo (`InstanceOperation`, `ExecutorEnrollment`, `InstanceConfiguration`) siguen sirviéndose solo como `v1beta1`, por lo que una herramienta que aplique la versión preferida del grupo a todos sus tipos debe consultarla por tipo. Fije una versión con `kubectl get instances.v1beta1.core.devicechain.io` si un script depende de la anterior. Ambas versiones se mantienen estructuralmente idénticas mientras se sirvan las dos: un campo se añade a ambas o a ninguna.
- **Política de compatibilidad de Instance y del ejecutor.** La política de versiones se compromete ahora a cubrir `core.devicechain.io/v1 Instance` desde v2.0; v1 está en vista previa en v1.10. Instance `v1beta1` sigue ofreciéndose durante toda la serie v2.x. v2.0 no eliminará `spec.grafanaSSO`, `spec.compact` ni `InstanceConfiguration`. `ExecutorEnrollment` e `InstanceOperation` siguen en v1beta1 hasta v2.0 inclusive; su promoción desde vista previa se activa al habilitar la ejecución de acciones en una versión publicada, una vez publicadas las comprobaciones que rechazan las acciones inseguras sobre instancias y establecidos privilegios explícitos del proveedor, en lugar del límite habitual de dos versiones menores. La migración de almacenamiento y las acciones ejecutables aún no se han publicado. Consulta [Política de versiones y actualizaciones](./versioning-policy.md#instance-api-compatibility).
- **`deviceTypeToken` de las políticas de notificación está obsoleto desde v1.10.** El acotamiento por tipo de dispositivo nunca se aplicó. El campo sigue disponible en la entrada de creación, la salida de la política y los criterios de búsqueda, funcionando exactamente como antes hasta que se rechace en una versión mayor posterior, una vez transcurrido el período de obsolescencia: las escrituras no en blanco se rechazan, las políticas aceptadas se leen con null y cualquier valor del filtro no encuentra ninguna política creada mediante la API. Deja el campo y el filtro sin establecer para las políticas de todo el inquilino. Se prevé acotar por ancla o grupo, sin prometer una versión de lanzamiento.
- **Las reproducciones ahora tienen un límite por defecto.** Cada proceso de event-processing ejecuta como máximo 8 previsualizaciones de reglas, comparaciones de versiones y evaluaciones de `dcctl test` a la vez (`preview.maxConcurrent`), sin necesidad de ningún ajuste. Por ello, una instancia ocupada puede ver rechazos BUSY o respuestas de previsualización degradadas tras la actualización donde antes no veía ninguno; el autor reintenta. Aumente `preview.maxConcurrent` cuando todos los pods ejecuten esta versión si sus inquilinos necesitan más.
- **Condiciones de promoción de la vista previa.** La regla de vista previa ahora usa condiciones de promoción por superficie, con dos versiones menores después de entrar como condición predeterminada. Las pruebas de reglas y el producto como código están cubiertos desde v1.10. Las acciones de agentes y la revisión de automatizaciones están cubiertas desde v2.0, cuando las aprobaciones pasen a un modelo común de aprobación. Las superficies recién enumeradas son las operaciones de propuestas de command-delivery, incluida `proposeCommand`; `propose_alarm_action`, `propose_command`, `get_proposal` y `list_my_proposals` de MCP; las operaciones de revisión de automatizaciones de device-management; y `compareRuleVersions` de event-processing (solo para servicios). Consulta la condición de cada superficie en la política de versiones antes de actualizar.
- **Los comandos que envían las reglas cuentan ahora contra la tasa de salida del inquilino.** Una acción `sendCommand` tiene ahora un presupuesto separado del mismo tamaño que el de las llamadas a conectores (`httpCall` y `publish`), con la misma configuración de salida y los mismos límites propios del inquilino: 100 acciones por segundo con una ráfaga de 200, salvo que el inquilino tenga su propio límite. A un inquilino cuyas reglas envíen más comandos que eso se le rechazará el exceso que la versión anterior enviaba. Antes de actualizar, compare solo el pico de sendCommand de cada inquilino con su límite. `react_actions_dispatched_total` filtrado a `sendCommand` puede ayudar. No tiene etiqueta de inquilino, así que es una cota superior de la tasa de cualquier inquilino. Donde un inquilino pueda superar su límite, suba el límite propio de ese inquilino o el valor predeterminado de la plataforma (`outboundCallsPerSecond` y `outboundBurst` en la configuración del motor de detección, iguales a los valores de outbound-connectors). Además, una regla puede enviar como máximo 120 comandos al mismo dispositivo en un minuto, lo que corta una regla que se vuelve a disparar a sí misma a través del dispositivo al que envía comandos; ese límite es fijo. Esa protección contra bucles registra como máximo 16.384 pares de regla y dispositivo por inquilino en un minuto, y 65.536 entre todos los inquilinos de una réplica. Un comando que añadiría un par por encima de cualquiera de los dos límites se rechaza con `command_guard_full`, y un inquilino que agota su parte no provoca el rechazo de los comandos de otro inquilino. Cada réplica mantiene ambos límites en memoria y vuelven a empezar tras un reinicio o un cambio de réplica. Los comandos que el motor de detección vuelve a derivar tras un reinicio, a partir de eventos que ya había recibido antes del reinicio, se siguen enviando, una sola vez aguas abajo, y no consumen ninguno de los dos límites. Los eventos que llegaron mientras el motor de detección no estaba en marcha son nuevos, y sus comandos cuentan contra ambos límites. Un comando rechazado no se envía. Se registra como mensaje no entregado con motivo `shed` y detalle `command_rate_limited`, `command_loop` o `command_guard_full` (consulte `dcctl dead-letters`) y se cuenta en `react_command_refused_total` con `result="unwanted"`. Las admisiones de comandos que usan el valor predeterminado de la plataforma porque no se pudo resolver el límite del inquilino se cuentan por separado en `react_command_governance_unresolved_admissions_total`, por `cause`. Ninguna alerta lee ese contador: `TenantsMeteredAtPlatformDefault` solo vigila las series `<area>_governance_unresolved_admissions_total`, así que vigílelo directamente. Los rechazos que superan el presupuesto de mensajes no entregados se cuentan y se resumen en un mensaje no entregado por inquilino y por minuto.
- **Las definiciones de métrica `STRING` que ya existen empiezan a guardar lecturas al actualizar.** Antes se rechazaba declararlas, así que una definición solo puede existir si se creó de otra manera; cuando termine la actualización, sus lecturas se guardan como texto en lugar de descartarse.
- **Durante una actualización progresiva**, los pods de la versión anterior tratan una métrica `STRING` de otra manera, así que declara las métricas `STRING` cuando la actualización haya terminado. Un pod de device-management sin actualizar descarta un valor `STRING` declarado como `declared_not_storable`; si un mensaje se reentrega entre un pod antiguo y uno nuevo de device-management, sus lecturas numéricas pueden almacenarse dos veces y duplicar la suma y el recuento del agregado horario de ese mensaje. Un pod de device-state sin actualizar guarda un valor `STRING` que parece un número (`"12"`) como el número 12 y deja el texto anterior a su lado hasta que una lectura más reciente reemplace la fila. Un pod de event-processing sin actualizar permite que una regla lea ese valor como número.
- **Un clúster local nuevo solo es accesible desde esta máquina, y la salida de texto que no es un terminal ya no imprime la contraseña del superusuario.** El clúster de kind que crea `dcctl install local` publica ahora los puertos 80, 443 y 1883-1885 en `127.0.0.1` en lugar de en todas las interfaces. Si accede a una instalación local desde otra máquina (un dispositivo de su red, un teléfono, otro ordenador), cree el clúster con la nueva opción `--expose-lan` de `dcctl install local` o `dcctl setup local`. Un clúster que ya existe conserva los puertos con los que se creó hasta que lo elimine y lo vuelva a crear. Además, `dcctl bootstrap` con salida de texto solo muestra la contraseña generada del superusuario cuando su salida es un terminal. La salida canalizada o redirigida, como un registro de CI, nombra en su lugar el Secret que la guarda; léala con el comando `kubectl ... get secret` que imprime el informe. Un script que tomaba la contraseña de la salida de bootstrap debe leer ese Secret.
- **Las descargas de actualizaciones se sirven siempre como adjuntos.** El endpoint de descarga de artefactos responde ahora a todas las solicitudes, incluidas las de rango y las `HEAD`, con `Content-Type: application/octet-stream`, `Content-Disposition: attachment` y una `Content-Security-Policy` restrictiva, sea cual sea el tipo de medio con el que se declaró el artefacto. El tipo de medio declarado no cambia en el catálogo ni en la API, y la descarga también lo incluye en la cabecera de respuesta `X-DeviceChain-Artifact-Media-Type`. Un cliente de dispositivo que leía el `Content-Type` de la descarga para conocer el tipo del artefacto debe leer esa cabecera; los clientes que solo guardan los bytes y comprueban el resumen no necesitan cambios.
- **Un nuevo token de acceso de dispositivo debe tener al menos 22 caracteres.** Crear o actualizar una credencial `ACCESS_TOKEN`, y reemplazar un dispositivo con un token proporcionado ahora rechazan un `credentialId` de menos de 22 bytes con `INVALID_VALUE`. La importación de dispositivos con credenciales de fábrica no se ve afectada: son tokens que los dispositivos ya llevan, así que uno más corto se sigue importando, y volver a ejecutar un archivo de importación anterior sigue informando `EXISTS`. Eso equivale a 128 bits para un valor base64url aleatorio; un UUID aleatorio, como el que genera la consola, cumple el requisito. Los tokens ya almacenados, y los cortos importados, siguen funcionando, por lo que nada se rompe al actualizar, pero cada autenticación con uno más corto que el mínimo incrementa `device_credential_short_access_token_authentications_total` y registra una advertencia con el tenant y la credencial. Antes de actualizar, revise los scripts de aprovisionamiento que asignen tokens de acceso cortos; después, rote cualquier credencial que señalen la métrica o la advertencia.
- **Volver a ejecutar bootstrap requiere la contraseña del depósito existente.** Si ya existe un archivo de custodia de la clave raíz, `dcctl bootstrap` solicita una sola vez la contraseña con la que se escribió y lo abre antes de los pasos del clúster. Proporciona esa contraseña original mediante la solicitud, `--escrow-passphrase-file` o `DCCTL_ESCROW_PASSPHRASE`; una contraseña distinta o un archivo dañado detiene la ejecución al principio. Para comprobar la recuperación frente a una instancia activa, usa `dcctl secrets escrow verify <path> --instance <instance> --open` con el archivo de contraseña o la variable de entorno. Sin `--open`, la verificación sigue comparando solo la huella de la cabecera en texto claro. La ocultación de datos de kubeconfig también cubre contraseñas de URL, JWT y contraseñas opacas bajo nombres de configuración ordinarios de complementos, y conserva los nombres ordinarios de perfiles, regiones y espacios de nombres.
- **Las operaciones GraphQL tienen un límite de coste.** Cada servicio asigna ahora un coste a cada
  operación antes de ejecutarla: cada campo seleccionado cuesta 1, y todo lo que está bajo una página
  de resultados cuesta tantas veces como filas tenga la página. Se rechaza una operación que supere
  100.000, y también una que seleccione un mismo campo con más de 20 nombres (alias) en un mismo
  nivel. Las solicitudes de la consola, la aplicación de paneles, los SDK, `dcctl` y el servidor MCP
  quedan muy por debajo de ambos límites. Una solicitud rechazada recibe HTTP 200 con un solo error
  cuyo `extensions.code` es `QUERY_TOO_COSTLY` o `TOO_MANY_ALIASES`, y cada servicio cuenta los
  rechazos en la métrica `devicechain_graphql_work_refused_total`. Si se rechaza una integración
  propia, haz que pida páginas más pequeñas o sube el límite de ese servicio con
  `DC_GRAPHQL_MAX_QUERY_COST` o `DC_GRAPHQL_MAX_FIELD_ALIASES`. Consulta
  [Coste de la consulta](../reference/graphql-api.md#query-cost).
- **Una contraseña establecida al aceptar una invitación ahora solo inicia sesión en los inquilinos que respondieron por ella.** Cuando una persona nueva acepta la invitación de un inquilino con una contraseña, esa contraseña abre ese inquilino y cualquier otro cuya invitación la persona acepte después iniciando sesión con ella. Ya no abre una membresía que otro inquilino haya asociado a la misma dirección de otra forma, como una invitación revocada antes de que el miembro se habilitara a mano. Esas membresías no aparecen en la lista de inquilinos del inicio de sesión y se rechazan al seleccionarlas. El inicio de sesión único no se ve afectado. Mientras una cuenta tenga una contraseña así, `addMembership` y `setSystemRoles` (con cualquier rol) del operador la rechazan con el código de error `INVITATION_PASSWORD`. Establecer la contraseña con `setPassword`, o eliminarla con `clearPassword`, levanta la restricción y deja pasar ambas.
- **La actualización marca las cuentas existentes.** La actualización no puede distinguir una contraseña de invitación de una que estableció el operador, así que marca toda cuenta que tenga contraseña, no tenga rol de sistema y tenga una invitación o ninguna membresía. Esa cuenta conserva todos los inquilinos cuya invitación aceptó y todas las membresías que el operador añadió antes de la actualización, y solo pierde las membresías habilitadas sin una invitación aceptada. Una contraseña aceptada mediante una invitación en un pod de la versión anterior durante la actualización progresiva no queda marcada. Si hace falta, puede restablecer esa cuenta con `setPassword` cuando termine la actualización.
- **El servidor MCP ya no envía sus llamadas GraphQL internas a través de un proxy del entorno ni sigue redirecciones.** Las llamadas del servidor MCP a los endpoints GraphQL de las demás áreas, que llevan el token de acceso del usuario que llama, ahora ignoran `HTTP_PROXY`, `HTTPS_PROXY` y `NO_PROXY` y van directamente al servicio dentro del clúster, como ya hacen los demás clientes internos de la plataforma. Una redirección respondida por uno de esos endpoints se informa como una llamada fallida en lugar de seguirse. Si configuraste un proxy en el entorno del servidor MCP, ya no se aplica a este tráfico; no es necesario cambiar nada más.
- **Los dispositivos tienen ahora límites de sesiones MQTT por dispositivo.** Un dispositivo sigue conectándose con su client id simple (`{instance}:{tenant}:{device}`) y con ids que añaden un sufijo propio (`{instance}:{tenant}:{device}:{suffix}`). Ningún dispositivo se rechaza por la cantidad de ids que usa. En su lugar, cada dispositivo mantiene sesiones para como máximo 16 ids distintos con sufijo. Cuando se conecta con uno nuevo por encima de esa cifra, primero se elimina del broker la sesión guardada del id que usó hace más tiempo, y después se admite el id nuevo. El id eliminado puede volver a conectarse; el broker puede rechazar una vez su primera reconexión tras la eliminación, y el reintento normal del dispositivo abre entonces una sesión nueva. Además, un dispositivo puede conectarse como máximo 20 veces seguidas, con una recarga de 60 por minuto, en cada réplica de device-management. Una conexión que supera ese ritmo se rechaza como no autorizada. Los límites son `callout.maxSessionsPerDevice`, `callout.connectBurstPerDevice` y `callout.connectsPerMinutePerDevice` en la configuración de device-management. Configúrelos solo cuando todos los pods de device-management ejecuten esta versión, porque un pod anterior rechaza una clave de configuración que no conoce. Las sesiones que los dispositivos guardaron antes de esta actualización no se cuentan ni se eliminan; el recuento propio del broker de sesiones guardadas es `nats_stream_total_messages{stream_name="$MQTT_sess"}`. La actualización crea un nuevo bucket clave-valor, `dc_mqtt_session_discriminators`, que solo contiene resúmenes con clave. Las sesiones eliminadas se cuentan en `devicechain_devicemanagement_callout_sessions_evicted_total`, y los rechazos en `devicechain_devicemanagement_callout_session_limited_total{reason}`. Las nuevas alertas son `DeviceMqttConnectRateLimited` y `DeviceMqttSessionStoreUnavailable`.

#### Novedades de v1.10.0 {#v1100-whats-new}

- **Las vistas analíticas sobreviven a una actualización progresiva.** Un pod de event-management de una versión anterior que encuentra las vistas analíticas (SQL/BI) ya en una generación más reciente las deja como están en lugar de reconstruirlas, registra la omisión con nivel informativo y la cuenta en `devicechain_eventmanagement_analytics_reconcile_newer_surface_skips_total`.
- **Las propuestas de comando muestran sus motivos en la bandeja de aprobaciones.** En la pestaña Commands, cada fila muestra ahora los dos primeros motivos de la propuesta, con un contador "+N más" cuando hay más; la página de detalle sigue listándolos todos. Las filas de alarmas no cambian.
- **Los cambios masivos terminan, se reanudan e informan de sus errores de forma fiable.** Un cambio masivo cuyas líneas se han aplicado todas llega ahora siempre a `DISPATCHED`, aunque las últimas líneas alcancen su límite de fallos o de ambigüedad y se haya interrumpido la pasada que las aplicó; antes podía quedar en pausa para siempre. Un cambio masivo reanudado dispone ahora siempre de sus propias 24 horas antes de pausarse como `DEPENDENCY_UNAVAILABLE`, de modo que una espera anterior a la pausa ya no puede volver a pausarlo al instante, y una reanudación que surtió efecto se informa como hecha. `lastErrorCode` informa ahora del último error reintentable que encontró cualquier línea, como estaba documentado. `bulkChangeLines` acepta un nuevo criterio `afterOrdinal` y `dcctl bulk-change lines` pagina con él, así que filtrar por `--posting` o `--settlement` en un cambio masivo en ejecución ya no omite líneas. Los filtros `posting` y `settlement` de `bulkChangeLines` y los filtros `dispatch` y `evidence` de `bulkChanges` rechazan ahora con `INVALID_REQUEST` un valor que no es un estado del cambio masivo (por ejemplo `ambiguous` en minúsculas), en lugar de responder sin líneas.
- **Los cambios masivos en dispositivos están disponibles como Preview.** Un cambio masivo establece o elimina una clave de configuración declarada con ámbito SHARED (`config.set`) en hasta 10.000 dispositivos: se planifica, se crea, se revisa su contrato, se inicia y se sigue la línea de cada dispositivo hasta que el propio dispositivo responde por ella. La API GraphQL de device-management sirve `planBulkChange`, `createBulkChange`, `startBulkChange`, `pauseBulkChange`, `resumeBulkChange`, `abortBulkChange`, `reverseBulkChange`, `resolveAmbiguousBulkChangeLines`, `previewBulkChangeResume`, `previewBulkChangeReversal`, `bulkChange`, `bulkChanges` y `bulkChangeLines`, y `dcctl bulk-change` añade `plan`, `create`, `start`, `status`, `lines`, `pause`, `resume`, `abort`, `reverse` y `resolve`. Una línea solo cuenta como confirmada con el informe del propio dispositivo; una línea que ningún informe decide antes de su plazo termina ambigua, y una persona puede registrar un veredicto sobre ella con un segundo factor reciente. Planificar, crear, iniciar, reanudar, revertir y resolver, así como previsualizar una reanudación o una reversión, requieren `device:write` y el permiso `fleet:operate`, que ningún rol integrado concede (un rol con todos los permisos, `*`, lo tiene; en otro caso concédelo en un rol personalizado); pausar y abortar solo requieren `device:write`, y las lecturas requieren `device:read`. Un inicio o una reanudación se rechaza con `BULK_CHANGES_NOT_ACTIVATED` mientras queden filas huérfanas de atributos de dispositivo, y con `ACTIVATION_CHECK_UNAVAILABLE`, que puede reintentarse, cuando no se pudo completar la comprobación de esas filas. Se rechazan las identidades de agente y de servicio y los miembros con ámbito limitado. Todo ello es Preview y puede cambiar en una versión menor. Consulta [Cambios masivos en dispositivos](../guides/bulk-changes.md).
- **Alertas y métricas para los cambios masivos.** Con `metrics.alerts` activado, el chart añade una PrometheusRule `bulk-changes` con siete alertas —`BulkChangesNotAdvancing`, `BulkChangesStalled`, `BulkChangesDriverSilent`, `BulkChangesAuthorityUnavailable`, `BulkChangesSettlementLagging`, `BulkChangesFencePending` y `BulkChangesNotActivated`—, cada una con su entrada en el runbook de alertas. Leen las series `devicechain_devicemanagement_bulk_change_*`, que no llevan etiqueta de tenant, de operación ni de dispositivo. Un pod de device-management que sigue en v1.9 no exporta esas series, así que mientras device-management se actualiza las alertas solo leen los pods ya actualizados; no hay nada que hacer. `BulkChangesSettlementLagging` también lee el indicador `devicechain_devicemanagement_bulk_change_reconciler_lag_seconds`, que cada pod mide una vez por minuto y que vale `NaN` mientras un pod no tiene ninguna medición correcta propia, y la alerta salta cuando ningún pod puede medirlo.
- **La aplicación de visualización `/dash` puede comprobar sus solicitudes con el esquema que sirve su instancia.** Igual que la consola, el visor pide a cada endpoint GraphQL el esquema que sirve, mediante una solicitud `OPTIONS` autenticada, y rechaza antes de enviarla una solicitud que la instancia no puede atender, con un error que indica qué falta. Solo está activa donde el visor puede ser una versión distinta de su instancia: con `vite dev` o en una compilación hecha con `VITE_SCHEMA_NEGOTIATION=on`, que es el ajuste para un visor que usted aloja aparte de la instancia a la que llega. Un visor servido por su propia instancia la mantiene desactivada, de modo que un proxy que responda a `OPTIONS` no puede romperlo; use `VITE_SCHEMA_NEGOTIATION=off` para desactivarla también en desarrollo. No se comprueban el inicio de sesión, la renovación de tokens ni el cierre de sesión. Una instancia anterior a v1.9.0 no ofrece el descubrimiento, por lo que un visor con la negociación activada rechaza las solicitudes dirigidas a ella con un error que menciona v1.9.0. Si un proxy CORS o un firewall de aplicaciones web responde a `OPTIONS` por sí mismo, el descubrimiento falla y se rechazan todas las solicitudes, así que deje que `OPTIONS` llegue a los endpoints GraphQL.
- **Vistas previas de ancho del panel.** Previsualice los diseños a 390, 768, 960, 1366, 1920 o 3840 píxeles y consulte los problemas de diseño para ese ancho. Vuelva a Contenedor para seguir editando; las opciones de vista previa nunca cambian el panel guardado ni los enlaces de dispositivos en vivo.
- **Un enlace a un comando se abre en ese comando.** Un enlace de dispositivo con la forma `/devices/<token>?tab=commands#command-<token>`, como el que genera la bandeja de aprobaciones, ahora se desplaza a la fila del comando y la resalta brevemente, en cualquier página del historial del dispositivo. Un comando que no está en la página cargada se lee por su token y se fija sobre el historial, sin botón Cancel. Un comando que ya no existe, que pertenece a otro dispositivo o que no se puede leer muestra una nota.
- **Diagnóstico de CPU de Docker.** Cuando no se puede leer el número de CPU de Docker, `dcctl preflight` y la comprobación previa de instalación muestran ahora una fila explícita `UNKNOWN` con indicaciones para revisar `docker info`. El resultado sigue siendo informativo para las instalaciones Compact y Standard, no bloquea la instalación y ya no indica que todas las comprobaciones se hayan superado.
- **La escena 3D del puerto dibuja todos los dispositivos de su escenario.** `demos/harborpulse-unity` muestra ahora los seis dispositivos que el simulador `harborpulse` aprovisiona junto a su distrito: dos cargadores que se conectan por MQTT con un token de dispositivo, dos que se conectan con un certificado de cliente y dos farolas que recogen sus comandos por HTTP. Los cargadores continúan la fila de carga del Muelle Norte y las farolas están en un embarcadero junto al muro. Cada clase tiene un aspecto distinto y muestra solo lo que informa: el piloto de un cargador se enciende mientras informa y pasa a violeta cuando ha quedado en silencio, y el poste de una farola muestra en cuatro puntos el nivel de atenuación que informó. El rótulo inicial cuenta ahora 43 dispositivos. El archivo de trazado de la escena cambió con esto, así que use la escena y el simulador de la misma versión: una escena compilada antes de esta versión desactiva su recorrido guiado cuando encuentra un simulador más nuevo. Un reproductor en vivo o en vista previa acepta además `-hp-eye x/y/z/lookX/lookY/lookZ/fov`, que mantiene la cámara en un mismo lugar durante toda la ejecución.
- **El recorrido guiado de la escena 3D del puerto se detiene en los seis dispositivos que mantienen su propia sesión.** Un día en vivo de `demos/harborpulse-unity` gana una página en el Muelle Norte, que se muestra cuando el cargador que perdió su sesión MQTT a las 12:00 se reconecta a las 13:00. Dice que la plataforma levantó una alarma por la sesión perdida y la cerró por sí sola, que el comando de atenuación esperó a las dos farolas que recogen sus comandos y que ambas informan ahora el nuevo nivel, que dos cargadores se conectan con sus propios certificados y recibieron un límite de potencia menor como configuración y, tras la página del conector caliente, que se deshabilitó un certificado y solo ese cargador queda bloqueado. Las dos primeras solo se muestran cuando la alarma y las lecturas de la propia plataforma las respaldan. Los cortes grabados de 90 segundos y de cinco minutos no cambian.
- **Resúmenes horarios históricos.** La gestión de eventos ahora completa los resúmenes horarios antiguos en segundo plano, empezando por los más recientes, con un máximo de cuatro ventanas horarias y un presupuesto de ejecución de 30 segundos por pasada. Las consultas siguen usando los resúmenes por minuto hasta que cada hora esté completa. El proceso comparte el bloqueo existente de relleno histórico y su requisito de conexiones libres. Los operadores pueden seguir el progreso con las métricas `devicechain_eventmanagement_rollup_hour_backfill_complete_from_timestamp_seconds`, `devicechain_eventmanagement_rollup_hour_backfill_remaining_windows` y `devicechain_eventmanagement_rollup_hour_backfill_windows_total`, además de las métricas estándar de tareas periódicas. El relleno horario conserva los resúmenes por minuto cuando caducan los fragmentos de datos originales. Los conflictos de bloqueo con la política de actualización se reintentan en la siguiente pasada.
- **`dcctl install --output json`.** `dcctl install` admite un nuevo indicador `-o, --output`. `--output json` informa de la instalación como un flujo de eventos para la automatización: un objeto JSON por línea en stdout y nada más allí, que cubre cada etapa cuando empieza, avanza, termina o falla, el informe de comprobaciones previas, la salida de la propia instalación como líneas de registro y una línea final de resumen con el veredicto. El flujo nunca lee stdin: `--yes` da la única confirmación que pide una instalación y, sin él, una ejecución que necesita esa confirmación se rechaza antes de cambiar nada. Nunca se escriben valores secretos en él. El código de salida y el mensaje de error en stderr no cambian. El valor predeterminado, `--output text`, imprime exactamente lo mismo que antes. Los eventos se describen en la [referencia del flujo de eventos de la instalación](../reference/install-events.md).
- **`dcctl install --output json` mantiene sus garantías en los casos límite.** El código de salida siempre coincide con el veredicto final del flujo, `0` o `1`, incluso cuando se mató una herramienta que ejecutó la instalación o el propio dcctl falló de forma inesperada, y en ese caso el flujo también termina con su línea de resumen; la salida de texto vuelve a salir solo con `0` o `1`. `--help` con `--output json` imprime la ayuda en stderr y deja stdout vacío. Nada de lo que ejecuta la instalación puede leer stdin, así que un plugin de credenciales exec del kubeconfig se ejecuta de forma no interactiva. Un kubeconfig que dcctl no puede analizar se informa ahora por su ruta, sin el motivo del analizador, que podía citar los tokens y contraseñas del archivo, en ambos formatos de salida, y las credenciales del kubeconfig también se eliminan de las líneas de registro del flujo. Con `--output json`, el error que se imprime en stderr y todo lo demás que llega a la stdout y la stderr de dcctl durante la ejecución, incluida la stderr de un plugin de credenciales exec del kubeconfig, también se redactan; con `--output text`, se redacta el error que imprime dcctl. Un kubeconfig que no puede leerse o con el que no puede crearse un cliente se informa por el tipo de problema, el archivo y el nombre del contexto. Una credencial del kubeconfig se redacta solo como palabra completa y nunca cambia lo que hace la ejecución, y un valor demasiado corto para redactarse (menos de 4 bytes) se advierte en lugar de dejarse sin más. La [referencia del flujo de eventos de la instalación](../reference/install-events.md) enumera ahora todos los campos de cada evento y describe cómo se agrupa el progreso y cuándo una orden de OpenTofu interrumpida puede sobrevivir a la ejecución.
- **Cierre acotado en modo JSON.** `dcctl install --output json` ya no se bloquea al vaciar la salida del proceso cuando el consumidor original de stderr deja de leer. Los diagnósticos recibidos por el lector se conservan hasta el límite de tiempo de vaciado; los diagnósticos pendientes pueden descartarse después de ese límite.
- **dcctl ya no imprime las credenciales incluidas en una URL que se le pasa.** Un origen de
  restauración (`--restore-rdb-from`, `--restore-tsdb-from`), un registro de imágenes
  (`--registry`), un endpoint de copias de seguridad, un endpoint de almacén de objetos y una URL
  del broker (`--nats-url`) se imprimían completos, de modo que un nombre de usuario, una
  contraseña, una consulta firmada o un token en el fragmento escritos en ellos llegaban a la
  terminal, al flujo de eventos de `--output json` y a la interfaz de terminal. Allí donde dcctl
  muestra uno de estos valores, ahora sustituye la información de usuario, la consulta y el
  fragmento por `REDACTED` (`s3://user:pass@bucket/archive` se muestra como
  `s3://REDACTED@bucket/archive`), también cuando están codificados con porcentajes o el valor no
  es una URL bien formada. La salida de las herramientas que dcctl ejecuta (OpenTofu, ko, docker),
  que repite esos valores, se filtra de la misma forma. Los valores sin credenciales se muestran
  exactamente igual que antes.
- **Permisos reservados para intenciones.** Los nuevos permisos de inquilino `intent:read` e `intent:write` quedan reservados para una próxima funcionalidad, las intenciones declaradas; nada los comprueba todavía, así que concederlos no da ningún acceso a un rol en esta versión. No se añaden a ningún rol integrado ni al acceso que recibe cada miembro (los administradores de inquilino que tienen `*` ya satisfacen ambos). Concédalos a un rol personalizado solo **después de que haya finalizado el despliegue de la actualización**: un pod de user-management que aún no se haya actualizado rechaza cualquier edición de un rol cuyo conjunto de permisos contenga un nombre que no reconoce, incluso una edición no relacionada de un rol que ya tenga uno de ellos.
- **Auditoría de propuestas MCP.** El esquema de auditoría 3 añade `proposal` y `verdict` al registro de llamadas: las herramientas de propuestas en Preview registran el token guardado y la decisión de la plataforma con códigos de rechazo permitidos. Las lecturas dejan ambos campos vacíos; los campos existentes conservan su significado.
- **Las previsualizaciones de reglas, las comparaciones de versiones y las evaluaciones de `dcctl test` quedan ahora limitadas por proceso de event-processing.** Cada inquilino ya estaba limitado a dos a la vez, pero nada acotaba su suma, así que en una instancia cuyo flujo de eventos resueltos no está fragmentado por inquilino, N inquilinos ocupados podían ejecutar 2N reproducciones del flujo completo a la vez y ralentizar la detección de todos. Ahora un proceso de event-processing ejecuta como máximo 8 a la vez entre todos los inquilinos (`preview.maxConcurrent`, de 1 a 256); las tres comparten una sola cuota y cada réplica tiene la suya, así que N réplicas ejecutan hasta N × el valor. Una solicitud que no encuentra un hueco libre se rechaza al instante como ocupada, como un resultado de previsualización degradado o un rechazo en una comparación o evaluación, nunca como un éxito vacío, y el autor reintenta. Los huecos se reparten de forma justa: el segundo hueco simultáneo de un inquilino solo se concede mientras se use menos de la mitad de los huecos, de modo que los inquilinos que ejecutan dos a la vez no puedan dejar fuera a uno que no ejecuta ninguno. La clave está ausente por defecto. Indíquela solo cuando todos los pods de la instancia ejecuten una versión que la conozca, porque un pod anterior rechaza un documento de configuración con una clave desconocida.
- **Procedencia de la autoría de reglas.** Las versiones publicadas de los perfiles de dispositivo ahora registran el identificador estable de quien publica y el conjunto de vías usadas para guardar sus reglas en borrador: Formulario, Lienzo, Describir, producto como código o API. Una edición posterior en el formulario conserva el origen asistido por IA de Describir. Los registros existentes se leen como UNKNOWN; el nombre de quien publica y el grafo del lienzo se mantienen. Los clientes pueden indicar opcionalmente la vía de guardado; si la omiten, se registra API.
- **Una métrica puede tener el tipo de dato `STRING`.** Un dispositivo puede notificar un estado o un modo como texto, por ejemplo `"heating"`, bajo una métrica declarada `STRING` en su perfil. Se declara en el formulario de métricas de la consola, mediante la API o con `dcctl`. La lectura se guarda en el historial del dispositivo, se conserva como su último valor conocido (`textValue` en `latestMeasurements` y en las consultas de eventos) y aparece en la lista de lecturas de la consola. Nunca se promedia, se suma ni se grafica como número: un agregado sobre ella se rechaza, y una regla de detección no la ve como un número, ni siquiera cuando el texto lo parece (`"12"`). Una regla que nombre una métrica `STRING` nunca se dispara, y la creación de reglas de la consola y el asistente de IA no la ofrecen. Un valor ocupa como máximo 4.096 bytes de UTF-8 válido sin bytes NUL; un valor más largo o no válido se descarta por sí solo, se cuenta como `declared_not_storable` y aparece en la página del dispositivo como cualquier otra lectura descartada, y el resto del mensaje se conserva. El texto de una clave que el perfil no declara se sigue descartando. Una métrica `STRING` no puede tener fórmula. La vista analítica de las mediciones todavía no expone la columna de texto.
- **La última lectura de un dispositivo puede contener texto.** La proyección de última lectura que sirve `latestMeasurements` incorpora un campo `textValue`, que admite nulos, junto a `value`: una lectura de una métrica STRING guarda ahí su texto y deja `value` en nulo, y una lectura numérica no cambia. La página del dispositivo muestra el texto. Toda lectura guardada antes de la actualización conserva su `value` y tiene un `textValue` nulo. El cambio añade una columna que admite nulos al almacén de device-state, sin relleno de datos ni valor por defecto.
- **Una muestra de panel puede llevar una lectura de texto.** `MeasurementSample` en `@devicechain/dashboards` incorpora un `textValue` opcional, y el flujo de mediciones en vivo ahora lo selecciona, de modo que una lectura de una métrica `STRING` llega al widget como texto en lugar de un valor vacío sin explicación. Está ausente en una lectura numérica y en un servidor anterior a las métricas `STRING`. Los widgets integrados siguen graficando y agregando solo números y omiten una muestra cuyo `value` es nulo, así que una lectura de texto nunca se dibuja como un hueco ni como un cero.
- **`get_latest_measurements` y `query_measurements` devuelven el texto de una métrica `STRING`.** Hasta ahora, un asistente que leía los últimos valores o el historial de un dispositivo veía una métrica `STRING` como un valor vacío. Ahora el texto se devuelve como `text` dentro del miembro `untrusted` del resultado, marcado como notificado por el dispositivo, de modo que el asistente lo trata como datos y nunca como instrucciones. Una lectura numérica no cambia, y un texto vacío llega como ausencia de texto.
- **El editor de reglas avisa cuando una regla nombra una métrica `STRING`.** Una regla de detección nunca lee una lectura de texto, así que una regla que nombra una métrica declarada `STRING` en su perfil no puede dispararse. El formulario de reglas de la consola ahora lo indica mientras se escribe la regla, con el nombre de la métrica; la regla se sigue aceptando y guardando. La comprobación también está disponible para los clientes de la API: `validateDetectionRules` admite una lista opcional `metrics` (cada entrada con `key` y `dataType`, como máximo 1.000) y responde con una advertencia `namesStringMetric` por cada una de esas métricas que nombre una regla. Si se omite la lista, no se emite esa advertencia. Un `dataType` desconocido, o una clave repetida con tipos distintos, se rechaza. La consola envía la lista solo para un perfil que tenga una métrica `STRING`, así que durante una actualización progresiva un pod antiguo de event-processing simplemente no ofrece la comprobación en línea para ese perfil hasta que la actualización termine.
- **Los artefactos de actualización de más de 64 MiB pueden guardarse en un almacén de objetos S3.** Las subidas al backend S3 ahora se envían al almacén por partes en lugar de mantenerse en memoria, por lo que desaparece el límite de 64 MiB que solo se aplicaba a S3. Un artefacto queda limitado por `updates.maxArtifactBytes` (512 MiB por defecto) en todos los backends, el tamaño y el digest se siguen verificando mientras la subida avanza, y una subida rechazada no deja ningún objeto parcial. Subir `updates.maxArtifactBytes` por encima de 64 MiB ahora surte efecto en S3; antes se mantenía en 64 MiB sin avisar. El rechazo `ARTIFACT_TOO_LARGE_FOR_BACKEND` ya no se devuelve.
- **Cambios masivos de configuración (Preview).** Los valores booleanos y numéricos ahora usan el mismo formato canónico de almacenamiento que las escrituras individuales de atributos, para que los selectores coincidan correctamente tras aplicar un cambio masivo. Los valores no válidos para su tipo se rechazan durante la vista previa y la creación. Las aplicaciones y reversiones correctas también actualizan de inmediato los datos de los umbrales dinámicos.
- **dcctl: redacción de URL, escritura del depósito de claves y secretos elegidos.** Tres correcciones en `dcctl install`, `dcctl bootstrap` y `dcctl setup`:
  - Una URL con usuario y contraseña ahora se redacta siempre en la consola, en la salida `--output json` y en la interfaz de terminal, también cuando la contraseña empieza por `/` o por dígitos (`s3://user:/secret@bucket`, `s3://admin:2024/secret@bucket`). Antes, una URL así podía mostrarse completa. Las URL sin credenciales se muestran exactamente igual que antes.
  - Dos ejecuciones que escriben al mismo tiempo el artefacto de depósito de la clave raíz para el mismo nombre de instancia ya no pueden reemplazar el artefacto de la otra. Una ejecución lo escribe; la otra se detiene con el mismo mensaje de «ya existe, no se sobrescribirá» que recibe una ejecución posterior.
  - Una frase de contraseña del depósito, una contraseña SMTP u otro valor elegido por usted que forme parte del nombre de un paso de dcctl, como `install`, `bootstrap` o `escrow`, ya no hace que una ejecución correcta termine con el estado 1, y una frase de contraseña así escrita en la solicitud ya no se rechaza. El valor se sigue eliminando de todas las líneas que muestra dcctl.
- **La consola y MCP siguen funcionando mientras una actualización aún está en curso.** Mientras algunos pods ejecutan todavía la versión anterior, guardar una regla de detección, validar una regla en un perfil con una métrica STRING y leer las últimas lecturas de un dispositivo ya no fallan cuando la solicitud llega a un pod antiguo. La consola envía en su lugar la solicitud antigua y muestra una lectura de texto que el pod antiguo no puede servir como «La lectura de texto se mostrará cuando termine la actualización». Un pod antiguo no guarda una regla redactada con Describir, porque no puede registrar que la regla se redactó con Describir. La consola le pide que la guarde de nuevo cuando termine la actualización. La herramienta MCP `get_latest_measurements` devuelve las lecturas numéricas de un pod antiguo de device-state y establece `textUnavailable` cuando no se pudieron leer las lecturas de texto.
- **Salida de dcctl.** La salida JSON y la interfaz de terminal conservan los ajustes habituales de los complementos de kubeconfig, como `AWS_PROFILE=default` y `AWS_REGION=us-east-1`. Los valores identificados como secretos por sus nombres o por su contenido similar a credenciales siguen ocultándose.
- **Versión y uso de habilidades de MCP.** MCP ahora informa de la versión de compilación y exporta `devicechain_mcp_skill_reads_total{skill,kind}` para las lecturas correctas de prompts y recursos de habilidades. Las etiquetas se limitan a los nombres de las habilidades incluidas y a `prompt` o `resource`; no se requiere ninguna acción al actualizar.
- **Skills de MCP (vista previa).** El servidor MCP ofrece ahora tres skills, procedimientos escritos que guían a un asistente en tareas habituales de varios pasos con las herramientas existentes: `alarm-storm-triage`, `device-anomaly-investigation` y `propose-change-for-approval`. Se sirven como prompts, como recursos `skill://` y desde las instrucciones del servidor, son las mismas para todos los usuarios y no conceden nada: cada paso es una llamada a herramienta normal. La página de MCP indica además que el autorregistro de clientes está planeado mediante Client ID Metadata Documents en lugar del registro dinámico de clientes.
- **Interrumpir una instalación ya no hace que dcctl falle.** Si se interrumpía `dcctl install`, `bootstrap`, `upgrade` o `destroy` justo cuando un comando de OpenTofu estaba empezando, dcctl podía detenerse con un error interno en lugar de informar de la detención. Ahora informa del paso como cancelado, marca la infraestructura como posiblemente modificada e indica que vuelvas a ejecutar el mismo comando.
- **La consola vuelve a poder promover una cohorte de un despliegue de actualización.** La acción Promover de la consola para un despliegue de actualización por etapas enviaba una solicitud que la API de gestión de actualizaciones rechazaba en la validación, de modo que promover una cohorte desde la consola fallaba siempre. Ahora la solicitud se valida y promueve la cohorte, y aceptar resultados fallidos o UNKNOWN sigue requiriendo la anulación explícita. La API `promoteUpdateRollout` no cambia.
- **Recuperación de puntos de control de DETECT.** Las alarmas de duración restauradas sin un intervalo guardado ahora usan el instante original de la decisión de activación, evitando un episodio de alarma adicional tras una interrupción cuando la activación emitida se había desplazado un microsegundo. La limpieza del estado de dispositivos antiguos también usa ese instante. Se siguen admitiendo los puntos de control antiguos sin un instante de decisión registrado.
- **Una alarma que se resuelve y vuelve a dispararse en el mismo instante queda activa.** Cuando
  dos lecturas de un dispositivo compartían marca de tiempo, la primera resolviendo una regla y la
  segunda volviendo a incumplirla, la regla levantaba una alarma nueva en el mismo instante en que
  resolvía la anterior. La alarma podía quedar resuelta mientras la regla la seguía contando como
  levantada, y los incumplimientos posteriores no levantaban nada hasta que el dispositivo se
  recuperaba. Ahora la nueva alarma se marca un microsegundo después de la resolución, así que
  queda activa, y una caída posterior la resuelve como siempre.
- **Los tipos de medio de los artefactos de actualización son ASCII imprimible.** Al declarar un artefacto de actualización ahora se rechaza un `mediaType` que contenga cualquier carácter fuera del ASCII imprimible. Un artefacto ya almacenado con un tipo de medio así se sigue descargando; su cabecera de tipo de medio indica `application/octet-stream`. El nombre de archivo sugerido de una descarga ya no termina en punto y nunca nombra un dispositivo reservado de Windows (`CON`, `NUL`, `COM1` y similares), y el logotipo de un inquilino se sirve ahora como archivo adjunto bajo una política de seguridad de contenido restrictiva. La consola muestra los logotipos exactamente igual que antes.
- **Un informe final de actualización reenviado ya no revierte la versión instalada de un
  dispositivo.** Cuando el informe que completó una actualización se entregaba de nuevo, su
  reparación de la versión instalada se marcaba con la hora en que el servicio lo recibía en lugar
  de la hora registrada por el broker, de modo que en una réplica con el reloj adelantado podía
  imponerse a un informe más reciente y mostrar como instalada una versión anterior. La reparación
  usa ahora la hora del broker del propio informe que completó la actualización. La actualización
  añade una columna que admite nulos a la tabla de intentos de actualización; no hay que hacer nada.
- **Una puerta de presencia desactivada por falta de configuración ahora sigue siendo visible.** Cuando command-delivery arranca sin el secreto de servicio o sin el endpoint de device-state, sigue despachando todos los comandos sin comprobar la presencia, como antes, pero su aviso de arranque ahora nombra cada clave que falta (`infrastructure.serviceAuth.secret`, `infrastructure.deviceState.hostname`, `infrastructure.deviceState.port`), el aviso se repite como máximo una vez por hora mientras los comandos sigan saliendo sin comprobación, y el nuevo contador `command_delivery_presence_gate_off_dispatches_total` registra cuántos salieron. Nada cambia en una instancia cuya configuración tiene ambos: el contador se queda en cero. Si la alerta `SafetyGateDisabled` está activa para la puerta de presencia, configure las claves que nombra el aviso y reinicie command-delivery.
- **Una acumulación de comandos de reglas se compara con el límite de bucle por dispositivo según el momento en que ocurrió.** Cuando el motor de detección se pone al día tras una interrupción, los comandos que envían sus reglas se cuentan ahora contra el límite de 120 comandos por regla y dispositivo en un minuto, y contra la parte de la protección contra bucles de cada inquilino, según el momento en que los eventos que los dispararon llegaron a la plataforma y no según el momento en que se envía la acumulación. Varios minutos de tráfico normal enviados en pocos segundos ya no se rechazan con `command_loop` ni con `command_guard_full`, y una regla que de verdad entra en bucle a través de su dispositivo se sigue cortando. Mientras se envían juntos una acumulación y tráfico en vivo, la acumulación se cuenta en la hora actual, como antes.
- **`dcctl restore` puede restaurar el almacén de objetos.** `dcctl restore <instancia> --from <copia> --apply --only object-store` escribe los artefactos de actualización y las imágenes de marca de una copia de seguridad en el volumen de la instancia instalada (`--blob-directory`, un montaje con escritura de su raíz) o en su bucket S3. Verifica la copia antes de leer el destino y vuelve a comprobar el SHA-256 de cada objeto al escribirlo. Rechaza un destino que contenga algún objeto que difiera de la copia o que no esté en ella, salvo con `--overwrite-target`, y nunca elimina nada. Los objetos ya idénticos no se tocan, así que ejecutar de nuevo el mismo comando completa una restauración interrumpida. El sistema de archivos de destino debe admitir enlaces duros, y en S3 un objeto de más de 5 GiB se rechaza antes de escribir nada. La restauración de streams aún no está implementada y se rechaza `--apply` sin `--only object-store`. `--plan` funciona como antes. Consulte [Restaurar el almacén de objetos](disaster-recovery.md#restore-object-store).
- **El relleno histórico de agregados horarios avanza bajo carga.** En una instancia con mucha carga, una hora cuya actualización tardaba más de 30 segundos se cancelaba en cada pasada, de modo que el relleno dejaba de avanzar y faltaban los agregados horarios de esa hora. Una hora ya iniciada puede terminar aunque supere el presupuesto de admisión de 30 segundos; después, el proceso cede antes de iniciar otra hora. Las horas completadas quedan registradas entre reinicios y el apagado sigue cancelando el trabajo activo. Una hora lenta puede retener la conexión y el bloqueo compartidos durante más de 30 segundos. Las nuevas métricas `rollup_hour_backfill_slow_windows_total` y `rollup_hour_backfill_timeouts_total`, junto con registros de cada ventana, permiten detectar actualizaciones lentas y tiempos de espera agotados repetidamente.
- **Orientación sobre el tamaño de las lecturas de texto.** La guía de dispositivos indica ahora el tamaño de texto que sostiene una instancia con mucha carga, aparte del límite de 4.096 bytes de lo que se acepta. A 12.000 eventos por segundo, con una lectura de texto en aproximadamente uno de cada diez eventos, 1 KiB de texto por lectura se mantuvo dentro de los objetivos de latencia; 4 KiB por lectura elevaron la latencia de confirmación, retrasaron varios segundos la escritura de los últimos valores conocidos e hicieron crecer un almacenamiento que no se reduce por sí solo. No se perdió nada. Si tus dispositivos notifican texto largo a menudo, consulta [lecturas de texto](../guides/connecting-a-device.md#text-readings).

#### Una interfaz de terminal para la instalación y la configuración (opcional) {#v1100-install-terminal-ui}

`dcctl install local --ui=tui` ejecuta toda la instalación del clúster en una interfaz de terminal a pantalla completa, y el nuevo `dcctl setup local` (Preview) continúa desde ella hasta una primera instancia. Ambas son opcionales: sin `--ui`, o con `--ui=plain`, que también es la opción para lectores de pantalla, `dcctl install` imprime, pregunta y sale exactamente igual que antes. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md).

- **Cómo elegirla.** `--ui=tui` vuelve a la salida de texto siempre que stdin, stdout o stderr no sea un terminal interactivo, en CI, con `TERM=dumb` y con `--dry-run`. `--ui=auto` elige la interfaz de terminal solo en un terminal interactivo, y nunca con `--yes` ni `--dev`; con `--yes` o `--dev`, `--ui=tui` solo muestra el progreso y sale cuando termina la instalación. El logotipo inicial se anima durante un máximo de 1,2 segundos en un terminal local que lo admite, y en los demás casos es una marca estática o una cabecera de una línea; `--no-splash` lo omite. Todas las pantallas se leen con `NO_COLOR` y en un terminal de 16 colores o solo ASCII, y funciona en la consola de Windows (Windows Terminal, PowerShell o `cmd`), que se restaura al salir.
- **Bienvenida y comprobación previa.** La instalación muestra primero lo que hará (el destino, el tamaño, la topología y el origen de las imágenes, con "No changes have been made") y después ejecuta en pantalla las comprobaciones previas de solo lectura. Cada comprobación se lee como una palabra, PASS, WARN, FAIL, UNKNOWN, NOT NEEDED, NOT CHECKED o INFO, y la comprobación seleccionada muestra su solución. Recheck vuelve a ejecutar las comprobaciones después de corregir algo, y el tamaño puede cambiarse entre Standard y Compact, tras un resumen de lo que eso cambia, volviendo a ejecutar todas las comprobaciones para el nuevo tamaño. Mientras alguna comprobación falla, Continue no está disponible y no hay forma de saltárselo; `--skip-preflight` sigue siendo la única forma de omitir las comprobaciones.
- **Opciones del clúster.** Tras la comprobación previa, la instalación muestra el destino (un clúster kind local gestionado, al que se puede cambiar el nombre, o un contexto existente elegido entre los nombres de su kubeconfig), el tamaño (Standard o Compact, con lo que Compact deja fuera explicado debajo) y la topología (Single o HA), cada uno marcado con la opción de línea de comandos que lo estableció. Choose another context también está en la pantalla de comprobación previa. Advanced abre un panel con editores para la pila de monitorización, el operador CloudNativePG incluido y, con Compact, TLS, e indica si se harán copias de seguridad de la base de datos, tal como lo decide el plan; cualquier otra opción indicada en la línea de comandos aparece ahí por su nombre y se aplica a la instalación sin cambios, y las credenciales solo se muestran como "configured (hidden)". Cada cambio se valida igual que lo haría la línea de comandos, de modo que una combinación que la línea de comandos rechaza también se rechaza en pantalla, y las comprobaciones de solo lectura vuelven a ejecutarse para el plan modificado: Continue no está disponible hasta que pasan.
- **También se revisa un clúster existente, a modo de consejo.** Con `--kube-context`, un grupo "Existing cluster (advisory)" sigue a las comprobaciones previas: si el nombre del servidor de la API se resuelve, si responde con un certificado TLS en el que confía el contexto, si se aceptan las credenciales del contexto, si pueden crear lo que crea la instalación (preguntado con revisiones de acceso, que no cambian nada) y si esta máquina puede llegar a los registros de proveedores, charts e imágenes que usa la instalación. Nunca pasan por un proxy: cuando hay uno configurado, para el contexto o en el entorno (`HTTPS_PROXY` y similares), las filas que pasarían por él se leen como NOT CHECKED. Estas comprobaciones solo leen, no siguen redirecciones, se rinden tras 5 segundos para conectar y 15 segundos para responder, y nunca bloquean Continue: un problema se lee como WARN, y lo que no pueden decidir se lee como UNKNOWN o NOT CHECKED, nunca como PASS. En Windows, una conexión rechazada se lee como WARN ("refused the connection"). Las comprobaciones de registros siguen el plan: un componente que el plan deja fuera (la monitorización con Compact o `--no-monitoring`, el operador CloudNativePG con `--no-cnpg`, cert-manager con Compact sin TLS) no se comprueba y no puede avisar, y los charts de los controladores de ingress siguen las IngressClasses del clúster: siempre el de Traefik, y el de ingress-nginx solo cuando el clúster ejecuta ingress-nginx y la instalación lo conserva. La salida sin formato, `dcctl preflight` y la comprobación previa propia de la instalación no cambian.
- **Plugins de credenciales.** Un contexto que obtiene sus credenciales de un plugin exec, como suelen hacerlo los contextos de GKE, EKS y AKS, también se comprueba en autenticación y permisos: las comprobaciones de consejo ejecutan el plugin ellas mismas, nunca de forma interactiva (sin terminal y sin nada en su entrada), durante 10 segundos como máximo, y lo detienen junto con todo lo que haya iniciado cuando se agota ese tiempo o sales de la pantalla. La credencial que imprime solo se usa para el servidor de la API del contexto, por la misma conexión de solo lectura, sin redirecciones y sin proxy que cualquier otra credencial, nunca después de que caduque, y nunca se muestra. Un plugin cuya entrada dice `interactiveMode: Always` no se ejecuta (NOT CHECKED), un plugin que no está instalado se lee como WARN, y uno que falla o no imprime una credencial utilizable se lee como UNKNOWN; lo que el plugin imprime como error nunca se muestra, porque puede contener un token o una clave. Las entradas heredadas `auth-provider` nunca se ejecutan.
- **No se instala nada sin su aprobación.** Continue en las opciones del clúster abre una revisión del plan tal como lo resolvería la línea de comandos: el destino y si se crea o se reutiliza, la versión y el registro de imágenes, el tamaño y la topología, TLS, la monitorización, las copias de seguridad, las advertencias y dónde se guardará el estado del clúster. También muestra el comando `dcctl install` equivalente no interactivo, que reproduce el mismo plan con `--yes`; una credencial como un webhook de alertas solo aparece como un marcador, y el comando se marca entonces como plantilla. La revisión se abre con Back seleccionado, y las teclas pulsadas antes de que se haya estabilizado se ignoran, de modo que un segundo Enter nunca puede aprobarla. La instalación solo empieza cuando elige Approve and install, y esa aprobación también responde a la pregunta de crear el clúster kind local, solo para ese clúster. Volver atrás y cambiar cualquier cosa crea un plan nuevo: sus comprobaciones se ejecutan de nuevo y necesita su propia revisión. Hasta que la apruebe, Exit, Ctrl+C, una señal de interrupción o que la interfaz de terminal se detenga terminan el comando sin haber cambiado nada.
- **Progreso y resultado.** La pantalla de progreso muestra las etapas de la instalación con su estado. El primer Ctrl+C detiene la instalación de forma segura y la pantalla permanece hasta que se ha detenido; un segundo Ctrl+C sale de inmediato. Una instalación fallida indica la etapa, la causa, lo que puede haber cambiado, si se liberó el bloqueo del clúster, un comando para inspeccionar el clúster y el comando para volver a ejecutarla una vez corregida la causa; no se deshace nada, y dcctl sigue saliendo con 1. Una instalación correcta muestra el comando `dcctl bootstrap … --ui=tui` que se debe ejecutar a continuación.
- **Ayuda en todas las pantallas.** `?` o F1 abren la ayuda en todas las pantallas de la instalación y de `dcctl setup local`, incluida la de progreso. La ayuda enumera exactamente las teclas que muestra el pie de la pantalla, explica lo que hace la pantalla, se desplaza en un terminal pequeño y no cambia nada: nunca responde a una pregunta, nunca pausa la instalación y, en una pantalla cuya aprobación pone algo en marcha, la pantalla espera a que el teclado vuelva a estar en calma después de cerrar la ayuda. Donde se puede escribir `?`, en un nombre o en una frase de paso, F1 abre la ayuda.
- **`dcctl setup local` (Preview): una instalación guiada seguida del bootstrap, con dos aprobaciones.** Una sola sesión de terminal prepara un clúster y crea en él una primera instancia. La etapa del clúster son las pantallas y la revisión propias de la instalación; una vez instalado el clúster, una pantalla de traspaso lleva a las opciones de la instancia y del depósito de la clave raíz y a la revisión propia de la instancia. Nada de la instancia se ejecuta sin su propia aprobación, y ninguna tecla escrita antes de que una revisión se haya asentado la aprueba. La frase de paso del depósito se pide en pantalla y nunca se muestra. Si sales, o la instancia falla, después de la etapa del clúster, el clúster sigue instalado y setup imprime el comando `dcctl bootstrap … --ui=tui` exacto que crea la instancia en las mismas pantallas. Es solo guiado: sin un terminal interactivo no cambia nada y sale con 2, y no tiene `--yes`. Su código de salida indica lo que deja: 0 ambas cosas hechas, 1 la etapa del clúster falló, 2 no se cambió nada, 3 el clúster instalado y ninguna instancia creada, 4 el clúster instalado y la instancia falló. `dcctl install` y `dcctl bootstrap` no cambian. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md#setup-local).

- **`dcctl bootstrap --ui=tui`: la instancia en la interfaz de terminal.** `dcctl bootstrap local <instance> --ui=tui` crea la instancia en una interfaz de terminal a pantalla completa: las opciones de la instancia y del depósito de la clave raíz, rellenadas a partir de la línea de comandos; una revisión del bootstrap exacto con su comando equivalente, que solo inicia **Aprobar y crear la instancia**; las etapas del bootstrap mientras se ejecutan, con la frase de paso del depósito pedida en pantalla y nunca mostrada; y después el comprobante del depósito, la contraseña de primer inicio de sesión de un solo uso y el resumen de la instancia. Toda opción que las pantallas no eligen, y toda opción que eligen y que se deja como estaba, se lleva a la ejecución exactamente como se dio, incluidos los valores vacíos, y una ruta de depósito dentro del directorio de estado de la instancia se rechaza antes de la aprobación. Con `--yes` o `--dev` solo muestra el progreso. `--ui` en `dcctl bootstrap` tiene los mismos valores, el mismo valor predeterminado (`plain`) y las mismas alternativas que en `dcctl install`: sin ella, fuera de un terminal interactivo, en CI, con `TERM=dumb` y con `--dry-run`, `dcctl bootstrap` imprime, pregunta y sale exactamente igual que antes, y la frase de paso del depósito sigue saliendo de `--escrow-passphrase-file`, después de `DCCTL_ESCROW_PASSPHRASE` y después de una persona. Dentro de `dcctl setup local`, la bienvenida del clúster indica ahora que después viene la instancia. Consulta [Interfaz de terminal de la instalación](./install-terminal-ui.md#bootstrap-ui).

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, y con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v1.9.0 — las actualizaciones se despliegan por cohortes y las herramientas comprueban lo que sirve una instancia {#v190-upgrade}

<a id="v190-before-upgrade"></a><a id="v190-whats-new"></a>

Notas completas: [documentación de v1.9](/1.9/deployment/releases-and-upgrades#v190-upgrade). Versión en GitHub: [v1.9.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.9.0).

### v1.8.0 — las ventanas de mantenimiento retienen los avisos de alarma y las entregas resisten las interrupciones {#v180-upgrade}

<a id="v180-before-upgrade"></a><a id="v180-whats-new"></a>

Notas completas: [documentación de v1.8](/1.8/deployment/releases-and-upgrades#v180-upgrade). Versión en GitHub: [v1.8.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.8.0).

### v1.7.0 — las eliminaciones llegan a todos los servicios y las sesiones resisten las interrupciones {#v170-upgrade}

<a id="v171-upgrade"></a><a id="v171-before-upgrade"></a><a id="v171-whats-new"></a><a id="v171-rollout-identity"></a><a id="v170-before-upgrade"></a><a id="v170-whats-new"></a><a id="v170-deletion-announcements"></a><a id="v170-deleted-anchor-shares"></a><a id="v170-deleted-device-alarms"></a><a id="v170-deleted-device-commands"></a><a id="v170-deleted-device-state"></a><a id="v170-deleted-device-updates"></a><a id="v170-deleted-entity-anchors"></a><a id="v170-shard-groups"></a>

Notas completas: [documentación de v1.7](/1.7/deployment/releases-and-upgrades#v170-upgrade). Versión en GitHub: [v1.7.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.1), [v1.7.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.0).

### v1.6.0 — permisos más estrictos y dispositivos conectados durante recargas del broker {#v160-upgrade}

<a id="v160-before-upgrade"></a><a id="v160-values-commands"></a><a id="v160-broker-reload"></a><a id="v160-detection-stream-location"></a><a id="v160-solar-campaign-position"></a><a id="v160-action-authorities"></a><a id="v160-rule-ceiling"></a><a id="v160-review-deleters"></a><a id="v160-no-escalation"></a><a id="v160-device-relationship-refused"></a><a id="v160-new-relationship-event"></a><a id="v160-device-uplink-guessing"></a><a id="v160-http-credentials"></a><a id="v160-credential-resupply"></a><a id="v160-signing-key-follow"></a><a id="v160-nginx-snippets-off"></a><a id="v160-ops-port"></a><a id="v160-destroy-instance-name"></a><a id="v160-mcp-memory"></a><a id="v160-mcp-discovery"></a><a id="v160-api-checks"></a><a id="v160-command-holds"></a><a id="v160-campaign-planning"></a><a id="v160-tenant-fairness"></a><a id="v160-escalation-clock"></a><a id="v160-sparkplug-limits"></a><a id="v160-entity-attributes"></a><a id="v160-nats-shard-groups"></a><a id="v160-backup"></a><a id="v160-console-dashboards"></a><a id="v160-console-tab-session"></a><a id="v160-authoring-tools"></a><a id="v160-npm-deprecations"></a><a id="v160-decoder-redelivery-budget"></a><a id="v160-invalid-failures-name-the-device"></a><a id="v160-agent-metrics"></a><a id="v160-other-changes"></a><a id="v160-going-back"></a>

Notas completas: [documentación de v1.6](/1.6/deployment/releases-and-upgrades#v160-upgrade). Versión en GitHub: [v1.6.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.6.0).

### v1.5.0 — cambios de automatización revisados y aprobaciones de agentes vinculadas al inicio de sesión {#v150-upgrade}

<a id="v150-before-you-upgrade"></a><a id="v150-dcctl"></a><a id="v150-configuration"></a><a id="v150-input-limits"></a><a id="v150-tightenings"></a><a id="v150-automation-review"></a><a id="v150-agent-actions"></a><a id="v150-lorawan"></a><a id="v150-observability"></a><a id="v150-concurrent-edits"></a><a id="v150-other-changes"></a><a id="v150-going-back"></a><a id="v150-known-issues"></a>

Notas completas: [documentación de v1.5](/1.5/deployment/releases-and-upgrades#v150-upgrade). Versión en GitHub: [v1.5.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.5.0).

### v1.4.0 — downlinks LoRaWAN confirmados, la carga útil propia de un dispositivo por MQTT y notificaciones que nombran el dispositivo {#v140-upgrade}

Notas completas: [documentación de v1.4](/1.4/deployment/releases-and-upgrades#v140-upgrade). Versión en GitHub: [v1.4.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.4.0).

### v1.3.0 — los comandos llegan a dispositivos HTTP y LoRaWAN, y las entregas dejan pruebas {#v130-upgrade}

<a id="v130-token-audience"></a>

Notas completas: [documentación de v1.3](/1.3/deployment/releases-and-upgrades#v130-upgrade). Versión en GitHub: [v1.3.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.3.0).

### v1.2.0 — decodificadores de carga útil que escribe cada inquilino, y una revocación que cierra sesiones {#v120-upgrade}

Notas completas: [documentación de v1.2](/1.2/deployment/releases-and-upgrades#v120-upgrade). Versión en GitHub: [v1.2.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.2.0).

### v1.1.0 — la ingesta cuesta menos por evento, y los dispositivos fuera del clúster se conectan por MQTT {#v110-upgrade}

<a id="v110-ingest"></a>

Notas completas: [documentación de v1.1](/1.1/deployment/releases-and-upgrades#v110-upgrade). Versión en GitHub: [v1.1.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.1.0).

### v1.0.0 — la primera versión estable: una caída de la base de datos retiene eventos, y Traefik es el acceso por defecto {#v100-upgrade}

Notas completas: [documentación de v1.0](/1.0/deployment/releases-and-upgrades#v100-upgrade). Versión en GitHub: [v1.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.0.0).

<a id="v0270-upgrade"></a><a id="v0260-upgrade"></a><a id="v0252-upgrade"></a><a id="v0251-upgrade"></a><a id="v0250-upgrade"></a><a id="v0240-upgrade"></a><a id="v0230-upgrade"></a><a id="v0220-upgrade"></a><a id="v0220-packages"></a><a id="v0211-upgrade"></a><a id="v0210-upgrade"></a><a id="v0200-upgrade"></a><a id="v0190-upgrade"></a><a id="v0180-upgrade"></a><a id="v0170-upgrade"></a><a id="v0160-upgrade"></a><a id="v0150-upgrade"></a><a id="v0120-upgrade"></a>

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

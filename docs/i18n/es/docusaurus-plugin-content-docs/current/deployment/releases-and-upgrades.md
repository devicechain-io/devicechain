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

- **[v1.15](#v1150-upgrade)**: [v1.15.0](#v1150-upgrade)
- **[v1.14](#v1140-upgrade)**: [v1.14.0](#v1140-upgrade)
- **[v1.13](#v1130-upgrade)**: [v1.13.0](#v1130-upgrade)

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

### v1.14.0 — la evidencia de los cambios masivos se firma para los auditores y los paneles se pueden compartir mediante enlace {#v1140-upgrade}

#### Antes de actualizar a v1.14.0 {#v1140-before-upgrade}

- **La evidencia firmada de cambios masivos necesita un disco de preparación y un emisor inicializado.** Las rutas de evidencia y un volumen de preparación respaldado en disco se instalan por defecto, pero las descargas se rechazan hasta que el operador de la instancia haya inicializado el emisor de evidencia, y esa llamada es una API con token de identidad a la que `dcctl` solo llega por HTTPS. Antes del primer uso, compruebe que el clúster puede dar ese disco a los pods de device-management: el chart monta un emptyDir de `320Mi` solo en device-management (el sistema de archivos raíz sigue siendo de solo lectura), y `functionalAreas.device-management.evidenceSpoolMiB` fija su tamaño entre 288 y 65.536 MiB. El mínimo de 288 MiB cubre dos descargas de 128 MiB más 32 MiB para la sobrecarga del sistema de archivos. Tanto `dcctl bootstrap --values` como `dcctl upgrade --values` aceptan esta clave. Después inicialice el emisor, conceda `device:read` y `fleet:export-evidence` a los miembros que los necesiten y entregue a los auditores el documento de confianza y el ID del emisor.
- **device-management y event-management ahora escuchan siempre en el puerto TCP 8082.** El puerto atiende los enlaces compartidos de paneles y se abre siempre que esos servicios están desplegados, con los enlaces compartidos activados o no. Sus Services incorporan un puerto `internal-share` equivalente. Con `networkPolicy.enabled`, el chart solo lo admite desde pods del namespace de la instancia, pero una entrada de `extraPorts` para el puerto TCP 8082 lo abriría a cualquier origen, así que compruebe si existe. Si usa sus propias políticas de red, una malla de servicios o un inventario de puertos, permita que dashboard-management llegue al puerto 8082 de ambos servicios antes de activar los enlaces compartidos; una política que lo bloquee hace fallar los enlaces compartidos.
- **Los lectores de enlaces compartidos quedan limitados al namespace de la instancia.** Con
  `networkPolicy.enabled`, el chart ahora también genera una NetworkPolicy para device-management y
  event-management que solo admite su puerto de lectura de enlaces compartidos (8082) desde pods
  del namespace de la instancia, como ya hacía con el puerto interno de user-management. Sus
  puertos públicos, de operaciones y de `extraPorts` siguen abiertos como antes; una entrada
  `extraPorts` personalizada para el puerto TCP 8082 admite cualquier origen en ese puerto.
- **Active los enlaces públicos de paneles después de la actualización, para tenants concretos.**
  Los enlaces están desactivados por defecto. Actívelos solo cuando la actualización a v1.14 haya
  terminado en todos los pods, no en la misma actualización, porque un pod v1.13 de
  dashboard-management que vuelva a guardar la audiencia de un panel puede terminar sus enlaces
  sin avisar. Después actívelos para tenants concretos: con `dcctl`, defina
  `functionalAreas.dashboard-management.shareLinks.tenants` como una lista YAML de tokens de
  tenant en un archivo que pase a `dcctl upgrade --values`; con Helm directamente, defina el mismo
  valor o siga configurando `DC_DASHBOARD_SHARE_LINK_TENANTS` (una lista de tokens de tenant
  separados por comas) en `functionalAreas.dashboard-management.extraEnv`, que tiene prioridad si
  se definen ambos. En `dcctl upgrade`, `--values` reemplaza el overlay registrado en la
  instancia, así que incluya en el archivo todos los ajustes existentes que quiera conservar.
  Activar los enlaces también requiere proxies de confianza y alcanza device-management y
  event-management por el puerto TCP 8082; consulte las notas aparte sobre ambos. Tras restaurar
  una copia de seguridad, asigne a `DC_DASHBOARD_SHARE_LINK_EPOCH` un valor nuevo (por ejemplo `2`)
  antes de volver a abrir los enlaces, para terminar todos los enlaces que existían en la copia.
  Con Helm se define mediante `functionalAreas.dashboard-management.extraEnv`; el overlay de
  `dcctl --values` no acepta `extraEnv`.
- **dashboard-management ahora monta la clave raíz de la instancia.** Deriva de ella la clave con la que firma los enlaces compartidos, así que, como las demás áreas que usan la clave, sus pods montan el Secret dedicado `dci-<id>-root-key` y el documento `instance` completo, estén activados o no los enlaces compartidos. Si mantiene un inventario de las cargas de trabajo que pueden leer la clave raíz, añada dashboard-management. Si gestiona usted mismo `dci-<id>-config`, conserve su entrada `instance`, que dashboard-management ahora lee.
- **Los enlaces públicos de paneles requieren proxies de confianza.** Cuando
  `DC_DASHBOARD_SHARE_LINK_TENANTS` nombra algún tenant, dashboard-management se niega a arrancar
  si `infrastructure.http.trustedProxies` no está definido, porque sin él la cuota de peticiones por
  origen del visor público en cada réplica se asigna a la dirección del proxy de ingress, y todos
  los espectadores que llegan por el mismo proxy comparten una única cuota. La lista debe cubrir el controlador
  de ingress y cualquier proxy situado delante que reenvíe la dirección del cliente. `dcctl` usa
  primero un `--trusted-proxies` explícito y conserva esa lista en las siguientes actualizaciones;
  si no se indica, define la lista a partir del rango de pods del clúster y, cuando no puede
  leerlo, recurre a la lista ya registrada para la instancia o, si no existe, necesita
  `--trusted-proxies`. Si usa Helm directamente, defina
  `instance.config.infrastructure.http.trustedProxies` con los rangos CIDR de su controlador de
  ingress antes de activar los enlaces. Las instancias que no activan los enlaces no se ven
  afectadas.
- **dcctl rechaza un documento de configuración de instancia ambiguo.** `dcctl bootstrap` y `dcctl upgrade` ahora leen clave por clave la entrada `instance` del Secret de configuración de la instancia, y su entrada `instance-runtime` cuando existe, antes de cambiar la configuración de la instancia, y se detienen cuando alguna de ellas repite una clave dentro de un mismo objeto, escribe `infrastructure.messaging.failedEventReplay` de más de una forma (los servicios comparan las claves sin distinguir mayúsculas y minúsculas) o da a ese ajuste un valor que no es un booleano JSON. Un valor `true` también se rechaza: la repetición de eventos fallidos sigue bloqueada en esta versión. `dcctl upgrade --dry-run` hace la misma comprobación. `dcctl bootstrap --dry-run` no la hace, porque solo lee un Secret existente cuando puede; un `dcctl bootstrap` real hace la comprobación después de tomar su reclamación del clúster y quizá de construir imágenes locales, así que el rechazo no llega de inmediato. `dcctl backup` hace la misma comprobación; el asistente de HA decodifica directamente la entrada `instance` y no la hace. Un documento escrito por dcctl nunca tiene ninguno de estos casos; solo puede tenerlos un Secret editado a mano o suministrado externamente. Quite la clave repetida o la grafía sobrante, quite un ajuste de repetición que no sea booleano o póngalo en `false` de JSON, y vuelva a ejecutar el comando.

#### Novedades de v1.14.0 {#v1140-whats-new}

- **`dcctl backup` soporta la elección de líder de un consumidor en un bróker en clúster.** En un bróker en clúster, el bróker atiende la exportación de un stream pidiendo su estado a cada uno de los consumidores del stream, y desiste a los dos segundos si un consumidor no tiene un líder alcanzable, por ejemplo mientras se vuelve a elegir su líder durante el reinicio escalonado de los pods del bróker. Antes `dcctl backup` fallaba directamente con `snapshot status: 500 failed to get consumer state`. Ahora lo vuelve a pedir durante un máximo de diez segundos, y solo mientras no se haya escrito nada del archivo de ese stream. El mismo reintento cubre el rechazo `stream assignment not present in clustered mode` del bróker en clúster, que un stream restaurado puede dar un momento antes de que se asocie su asignación. Cualquier otro rechazo, o uno que llegue después de escribir bytes del archivo, sigue haciendo fallar la copia de seguridad, y un intento de instantánea que ya está en curso puede durar más de diez segundos.
- **`dcctl bulk-change evidence` exporta y verifica evidencia firmada (Preview).** `export TOKEN --out FILE --tenant TENANT` descarga la evidencia firmada de un cambio masivo por HTTPS (rechaza HTTP sin cifrar; indique `--tls` o use `--instance` para tomar el ajuste de la declaración de la instancia) y escribe `--out` solo cuando el archivo ha llegado completo y nombra su tenant y ese cambio. `verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` comprueba un archivo sin conexión, leyendo solo archivos locales, e imprime lo que verificó solo después de superar todas las comprobaciones. Para el operador de la instancia, `initialize` crea el emisor de evidencia y `trust --out FILE` escribe el documento de confianza público que se entrega a los auditores; ambos inician sesión con un token de identidad, no seleccionan ningún tenant y también exigen HTTPS. Consulte [evidencia firmada](../guides/bulk-changes.md#signed-evidence).
- **Las descargas de evidencia rechazan un cuerpo de solicitud y vuelven a comprobar el permiso antes de enviar.** Un `GET` a `/api/device-management/bulk-change-evidence` que declara un cuerpo se rechaza con HTTP 400 y, en HTTP/1, se cierra la conexión. `dcctl` y los clientes HTTP habituales no envían cuerpo y no se ven afectados. Un miembro que pierde `device:read` o `fleet:export-evidence` mientras se prepara su archivo recibe ahora `forbidden` en lugar del archivo. Un token de cambio mal formado se rechaza antes de hacer ninguna comprobación de membresía, y también una descarga que la réplica ya ve que rechazaría por estar ocupada (porque ya hay una en curso para el tenant en esa réplica, o dos en curso en ella). Esa comprobación previa no reserva nada: una descarga que la supera aún puede rechazarse por ocupación después de su comprobación de membresía, si otra descarga ocupó el puesto entretanto. Las comprobaciones de membresía de cada tenant se limitan a dos a la vez por réplica de device-management. `dcctl bulk-change evidence verify` también rechaza un archivo cuya hora de firma es anterior a su hora de captura.
- **La evidencia firmada de un cambio masivo se puede descargar (Preview).** Una persona con membresía en todo el tenant que tenga `device:read` y `fleet:export-evidence` puede descargar la evidencia de un cambio masivo como un único archivo firmado, para que un auditor la verifique sin conexión. La consulta `bulkChangeEvidenceExport(token)` de device-management comprueba la situación de quien consulta y el estado de la evidencia del cambio. Devuelve null para un token que no nombra ningún cambio masivo de su tenant; para un cambio que no se puede exportar, `ready` es false, `code` indica el motivo y no hay ruta de descarga; en otro caso devuelve la ruta de descarga, `/api/device-management/bulk-change-evidence?token=…`. Su indicador `ready` es orientativo, porque la descarga comprueba por separado que el emisor esté inicializado y que el disco de preparación esté disponible y no ocupado. El archivo se captura de una vista coherente de la base de datos, y se firma y se prepara completo antes de enviar su primer byte, de modo que una descarga interrumpida nunca parece completa. Se rechazan los agentes, los servicios y los miembros con alcance, y también un miembro al que se le quitó el permiso después de emitirse su token. `fleet:export-evidence` quedó reservado en la versión anterior y ahora se comprueba. Un rol que tiene todas las autoridades (`*`), como el administrador de tenant integrado, ya lo tiene; asígnelo a cualquier otra persona que lo necesite.
- **El operador de la instancia es el dueño del emisor de evidencia.** device-management sirve ahora una API de administración en `/api/device-management/admin/graphql`, que solo acepta tokens de identidad. `initializeBulkChangeEvidenceIssuer` (requiere `settings:write`) crea el emisor de evidencia de la instancia y su clave de firma, y las descargas se rechazan hasta que se haya ejecutado. `bulkChangeEvidenceTrust` (requiere `settings:read`) devuelve el ID del emisor y el documento de confianza público con el que un verificador comprueba los archivos. Entregue ambos a los auditores por un canal propio y vuelva a obtener el documento de confianza después de cualquier cambio de clave o restauración. `@devicechain/client` añade `device-management/admin` a `AREAS` y lo llama con el token de identidad.
- **Enlaces públicos de paneles (Preview).** Un administrador del tenant puede dar a cualquiera
  un enlace de solo lectura a una versión publicada de un panel, que muestra las lecturas de los
  dispositivos de un cliente con el que el panel ya está compartido, sin iniciar sesión. Los
  enlaces se crean, listan y revocan mediante la API GraphQL (la consola aún no los muestra) y se
  abren en un navegador en `/dash/share.html`; consulte la nota del visor público de paneles. Un
  enlace muestra solo los últimos valores y un historial acotado (la última hora, seis horas o un
  día) de los dispositivos y medidas que la versión nombra de forma explícita, y solo desde
  aproximadamente el momento en que el cliente pasó a ser propietario de cada dispositivo: el
  límite es el inicio de la propiedad actual del dispositivo más el margen
  `maxEventFutureSkewSeconds` de la instancia, de modo que un historial acumulado que suba tras un
  traspaso un dispositivo con el reloj adelantado aún puede aparecer, y reducir ese ajuste adelanta
  el límite. Un enlace caduca como máximo a los siete días (un día por defecto). Se rechaza en la
  siguiente petición tras revocarlo, tras eliminar el panel o dejar de compartirlo con el cliente,
  y cuando quien lo creó pierde las autoridades necesarias. Se rechazan las versiones que usan
  alarmas, comandos, mapas, tablas, grupos, relaciones o ranuras sin un dispositivo fijo. Las
  operaciones GraphQL son `createDashboardShareLink`, `dashboardShareLinks`,
  `revokeDashboardShareLink` y `revokeDashboardShareLinks`; requieren `dashboard:write` y
  `member:write` en un miembro sin alcance limitado. La credencial se devuelve una sola vez y solo
  se guarda como un resumen con clave; los visitantes llaman a
  `POST /api/dashboard-management/public/graphql` con ella como token bearer. Los enlaces están
  **desactivados por defecto**; la sección Antes de actualizar explica cómo activarlos.
- **Un enlace compartido que agotó su cuota responde HTTP 429.** El punto de acceso público del
  visor limita la cuota de peticiones de cada enlace y el número de peticiones que atiende a la
  vez entre todos los enlaces. Una petición que supere cualquiera de los dos límites se rechaza
  con el estado `429` y `request limit exceeded`, así que un cliente que lo reciba debe esperar
  antes de reintentar.
- **Visor público de paneles (versión preliminar).** Quien tenga un enlace compartido puede abrir
  un panel publicado en el navegador sin iniciar sesión. Crea el enlace con la API de paneles y
  envía al destinatario la dirección de tu instancia seguida de `/dash/share.html#` y la credencial
  del enlace. La página es de solo lectura, no se puede insertar en otro sitio y quita la
  credencial de la barra de direcciones después de leerla, así que para recargar la página hace
  falta el enlace original. **Actualizar** lee los valores más recientes y vuelve a comprobar el
  enlace: un enlace revocado o caducado aparece como no disponible. Un enlace sigue mostrando la
  versión para la que se creó, así que, para dejar de compartir un widget después de volver a
  publicar, revoca el enlace.
- **device-state se detiene limpiamente al apagarse.** Si el apagado comenzaba mientras aún se ejecutaba un barrido de inactividad, un barrido que ya estaba en cola podía empezar después de la señal de apagado. El monitor de inactividad ahora comprueba primero el apagado y no inicia otro barrido.
- **Historial de versiones de la documentación.** El menú de versiones muestra las versiones recientes y la próxima versión. Los enlaces a versiones archivadas, que ya no están en el menú, abren la página correspondiente de la última versión o, si la página se ha eliminado, la página de inicio de la documentación en ese idioma.
- **Las alertas de pérdida de captura MQTT toleran lecturas aisladas dentro del límite.** Un incidente estabilizado que cumple esta condición se registra ahora con el motivo `deficit_grew` y cuenta para `MqttCaptureGapUnestimated` (el motivo figura en la métrica del incidente; la alerta lee el contador agregado) si la última lectura y al menos dos tercios de las lecturas de una ventana de al menos 10 segundos sitúan el déficit por encima del límite superior de recuperación más la tolerancia. Una lectura dentro del límite impide confirmar el incidente en esa muestra, y el mismo incidente aún puede cumplir la condición en una lectura posterior; un aumento que se drena sigue cubierto por la estimación.
- **La imagen base fijada y la imagen predeterminada de MinIO en el clúster pasaron a compilaciones más recientes.** La imagen base de las imágenes de servicio de DeviceChain (las que se construyen con `ko`; la imagen del frontend tiene su propia base) y la imagen predeterminada del almacén de objetos del clúster que se usa para las copias de seguridad están fijadas por digest, y ambas apuntan ahora a compilaciones más recientes. El almacén de objetos del clúster toma la nueva imagen cuando `dcctl install` de v1.14.0 aplica los requisitos previos del clúster, lo que la actualización ya exige antes de `dcctl upgrade`; la raíz del clúster no ofrece ninguna opción para sustituirla.
- **Una retención que caduca mientras se reclama un comando se sigue registrando como rechazo.** Si un veredicto de retención de control aplicable caduca entre el momento en que el dispositivo reclama un comando y el registro de la reclamación, el diario en modo `SHADOW` ahora registra `WOULD_REFUSE` / `CONTROL_HOLD`.
- **Un comando recogido por el dispositivo bajo una retención vigente se registra como rechazo aunque cambie otra evidencia de control.** Cuando un dispositivo recogía un comando mientras una retención estaba vigente y la entrega de comandos recibía evidencia de control más reciente durante esa reclamación, el despacho a veces se registraba como `WOULD_DEFER` / `FLOOR_STALE`. Ahora se registra como `WOULD_REFUSE` / `CONTROL_HOLD` cuando la evidencia que la entrega de comandos ya tiene sigue demostrando la retención en el momento de la reclamación. Esta alternativa solo se aplica cuando la revisión de la evidencia de control cambió durante la reclamación; una reclamación sin retención, o con evidencia desactualizada, se sigue registrando como `WOULD_DEFER` / `FLOOR_STALE`, y otros casos pueden registrarse como `FLOOR_UNINITIALIZED` o `VERDICT_EXPIRED` o tomar la decisión vigente. No se lee evidencia adicional.
- **Hasta dos comprobaciones de token por inquilino a la vez.** Antes de resolver un evento,
  device-management confirma que el dispositivo emisor aún posee su token. Cada pod ejecutaba como
  máximo una de esas lecturas de base de datos por inquilino a la vez, de modo que, bajo carga, los
  eventos de un inquilino activo esperaban en cola detrás de esa lectura. Ahora un pod ejecuta hasta
  dos por inquilino, y sus lecturas en total, entre todos los inquilinos, quedan limitadas por su
  número de resolvedores y por el margen libre de su pool de conexiones a la base de datos. La
  garantía no cambia: cada comprobación se responde con una lectura que empezó después de hacerse la
  comprobación, por lo que un evento de un dispositivo eliminado o con un token nuevo se sigue
  rechazando, y una lectura que falla o agota su tiempo nunca confirma un token. No hay ningún ajuste
  que cambiar.

### v1.13.0 — las decisiones de control se registran en modo sombra y las intenciones se pueden seguir a medida que cambian {#v1130-upgrade}

#### Antes de actualizar a v1.13.0 {#v1130-before-upgrade}

- **Las emisiones internas de tokens de servicio ahora se aplican por defecto.** `functionalAreas.user-management.serviceTokenCeilingMode` tiene ahora el valor predeterminado `enforce`: user-management rechaza una solicitud de token de servicio con el secreto compartido que supera el techo de autoridades de su llamante, que pide la autoridad comodín o que procede de un llamante desconocido, con HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` y sin token. Todos los servicios de DeviceChain, incluidos los de v1.12, se mantienen dentro de su techo, así que una instancia estándar no necesita nada para la actualización. Si otra cosa emite tokens con el secreto compartido de la instancia (un servicio modificado o un área duplicada con otro nombre), revise antes `devicechain_usermanagement_service_token_checks_total{caller,verdict}` en v1.12: cualquier aumento de `over_ceiling`, `wildcard` o `unknown_caller` es una emisión que v1.13 rechaza. Para conservar el comportamiento de v1.12, configure el valor como `observe` en su overlay de valores. Una instancia que ya configura el valor explícitamente lo conserva.
  - El modo (`observe` o `enforce`) es ahora un valor ajustable por el operador, de modo que `dcctl bootstrap` y `dcctl upgrade` lo aceptan en un overlay de `--values` en lugar de rechazar el archivo.
  - Si un archivo de valores de dcctl incluye `functionalAreas.user-management.serviceTokenCeilingMode`, configúrelo explícitamente como `observe` o `enforce`. Un valor vacío o `null` ahora detiene el comando antes de que pueda modificar la instancia.
- **Presupuesto de conexiones de PostgreSQL compartido.** Reserva tres conexiones adicionales por instancia al actualizar con `dcctl`. La barrera de despliegue reserva dos para comandos simultáneos del operador y una para el usuario de registro.
- **Añadir device-state durante una actualización.** Mantén `projection.deviceAffinity` en `off` al añadir device-state a una instancia existente, incluidas las instancias del perfil `ingest-only`. Durante una actualización, el trabajo de inicialización de afinidad requiere que device-state ya esté aprovisionado para que los pods de una versión anterior de user-management puedan seguir purgando inquilinos durante el despliegue.
- **El límite de suscripciones GraphQL ahora se puede configurar por nivel de inquilino.** Una vez actualizados todos los pods, configura un entero positivo en `subscriptionsPerTenant` dentro de la configuración del nivel mediante la API de administración de GraphQL. La opción de instancia `infrastructure.graphql.maxSubscriptionsPerTenant` está obsoleta y sigue siendo el valor de respaldo si el nivel no tiene un límite configurado o si falla la consulta. El valor de respaldo predeterminado es 20 000. Los fallos de consulta se registran y se cuentan en `devicechain_graphql_subscription_allowance_failures_total`. Si las alertas del chart están activadas, `GraphQLSubscriptionAdmissionUnshared` avisa cuando las réplicas admiten suscripciones con recuentos locales porque el almacén compartido de ocupación no está disponible.
- **Lotes de comandos durante el despliegue.** Durante una actualización gradual, una réplica de distribución de comandos de la versión 1.12 puede devolver `cached plan must not change result type` en la primera solicitud de lote de comandos que reutilice una sentencia de base de datos preparada antes de la migración. Reintenta el lote con el mismo token o envíalo a una réplica actualizada. El token conserva la idempotencia.
- **Problema conocido: aún no se ha verificado una ingesta sostenida por encima de unos 14 000 eventos por segundo por despliegue de device-management.** En la versión 1.12.0, cada evento ingerido se comprobaba contra el token vigente del dispositivo con su propia consulta a la base de datos, lo que limitaba un único despliegue de device-management a unos 14 000 eventos por segundo en nuestras mediciones. En la versión 1.13.0, las comprobaciones que esperan al mismo tiempo comparten una sola lectura (consulte [Novedades](#v1130-whats-new)), lo que elimina la mayor parte de ese trabajo de base de datos, pero aún no se ha verificado en un despliegue que se sostengan 20 000 eventos por segundo. Hasta entonces, dimensione la capacidad para tasas sostenidas superiores a 14 000 eventos por segundo igual que para la versión 1.12.0.
- **Problema conocido: `dcctl backup` puede fallar en un broker en clúster mientras un consumidor cambia de líder.** En un broker en clúster, `dcctl backup` puede fallar con `snapshot status: 500 failed to get consumer state` si un consumidor está cambiando de líder en ese momento, por ejemplo mientras se reinicia un pod del broker. No se pierde nada; vuelve a ejecutar la copia de seguridad. La próxima versión lo reintenta automáticamente.

#### Novedades de v1.13.0 {#v1130-whats-new}

- **Las decisiones de control se registran en modo sombra.** La puesta en cola de comandos, el envío, el disparo de campañas y las escrituras de atributos confirmadas registran la decisión de admisión de control junto con el resultado real. El registro está activado de forma predeterminada y todos los inquilinos siguen en modo sombra, por lo que no se rechaza nada. La evidencia de envío se actualiza antes del envío cuando está disponible. La alerta identifica los grupos de base de datos con evidencia ausente o desactualizada. Las escrituras de atributos registran una decisión desconocida cuando no se puede verificar la vigencia de la evidencia en el momento de la escritura.
  - El lote y el reintento de quien colocó una retención ahora registran `WOULD_REFUSE` cuando esa retención cubre el comando.
  - Los administradores de la plataforma pueden consultar y actualizar el modo predeterminado de admisión de control de la instancia en la API GraphQL de administración. El modo predeterminado es `SHADOW`. Las escrituras de configuración de dispositivos y el envío de comandos siguen funcionando mientras la plataforma registra las decisiones sobre las reservas de control para su revisión. La API GraphQL de administración devuelve un error si la política de la instancia contiene un modo no compatible.
  - Los registros se conservan hasta siete días y, al alcanzar el límite de almacenamiento, se dejan de registrar las nuevas evidencias. Cada inquilino de un fragmento de base de datos compartido tiene su propio límite de 100.000 registros en modo sombra. Al alcanzar ese límite, el diario busca registros caducados en el historial del inquilino antes de decidir si descarta los nuevos.
  - Las solicitudes con un plazo reservan parte de ese tiempo para poner los comandos en cola. Si el tiempo se agota antes de poder leer evidencia nueva, el diario registra `BUDGET_EXHAUSTED`. La recuperación de campañas conserva la decisión y el autor registrados al crear el lote.
  - La entrega de comandos renueva el veredicto de despacho de cada comando en cola antes de que caduque, de modo que una retención vigente se registra como rechazo y no como `WOULD_DEFER` / `VERDICT_EXPIRED`. Si un veredicto no se puede renovar a tiempo, por ejemplo con una cola muy grande de comandos o una gestión de dispositivos lenta, el despacho se sigue registrando como aplazamiento, que es el resultado seguro. Para un inquilino que ha tenido una retención, cada réplica de la entrega de comandos consulta la evidencia de reclamación en la gestión de dispositivos aproximadamente una vez por segundo por cada comando en cola.
- **Feed de eventos de intención (Vista previa).** Consulta cambios en el ciclo de vida, el estado de evaluación y la habilitación del propietario mediante GraphQL o la herramienta MCP `list_intent_events`. Usa `dcctl intent status TOKEN --watch` para seguir una intención. El feed ofrece hasta siete días de historial y permite reanudar durante 24 horas.
  - `dcctl` aprovisiona la clave de los cursores y la reemplaza al restaurar la base de datos relacional. Inicia una nueva lectura del feed después de restaurarla. Para usar el feed en una instalación directa de Helm, crea un Secret llamado `dci-<instancia>-automation-intent-events` en el espacio de nombres de la instancia. Guarda una clave aleatoria de 32 bytes en formato hexadecimal en `intent-event-keys` y conserva el Secret durante las actualizaciones.
- **Recuentos de configuración de intenciones (vista previa).** Compara los registros deseados con los últimos informes de configuración aceptados para el grupo o el perfil actual de una intención publicada mediante GraphQL, `dcctl intent counts` o MCP. Los recuentos caducan a los diez minutos. Si la observación no está disponible, se puede mostrar la última instantánea válida con una etiqueta propia.
- **Planes de intenciones y skills de intenciones para asistentes (vista previa).** El servidor MCP añade `list_intent_plans`, que lee por páginas las evaluaciones en sombra registradas de una intención, con el token del propio usuario y con el mismo ámbito `intents` y el mismo permiso `intent:read` que las demás herramientas de intenciones. Los recuentos proceden del registro de configuración deseada, y un recuento que no se leyó se devuelve como nulo, nunca como cero. Dos skills nuevas usan las herramientas de intenciones: `intent-shadow-review` explica qué cambiaría una intención publicada y qué la bloqueó, y `draft-intent-spec` escribe un archivo de intención para que una persona lo previsualice, lo cree y lo publique con `dcctl intent`. Ninguna de las dos puede cambiar una intención.
- **Barrera de despliegue (vista previa, inactiva).** Usa `dcctl rollout-fence status --instance ID` para consultar los niveles mínimos de protocolo, las pruebas de los procesos y los bloqueos del siguiente nivel de cada área. Usa `--output json` o `-o json` para obtener códigos de motivo estables y mensajes separados en formato JSON. El comando devuelve 0 si tiene éxito, 1 si hay un fallo operativo y 2 si los argumentos no son válidos. Ninguna función lee todavía un nivel mínimo de protocolo y el comando que lo eleva está oculto. Las instancias siguen funcionando exactamente igual y los pods de la versión anterior se ejecutan sin cambios junto a ella: `dcctl bootstrap` y `dcctl upgrade` crean los usuarios de la barrera, pero nada en la base de datos de la instancia. La primera elevación crea las tablas y las rutinas de base de datos de la barrera, cuando ya no queda ningún pod de la versión anterior. Hasta entonces, el estado indica que la barrera no está activada.
  - El estado reconoce las salidas confirmadas de contenedores tras un reinicio dentro del mismo Pod y los Pods finalizados que deja cualquier controlador. Comprueba la señal de actividad del reemplazo y evalúa su vigencia en el momento de la instantánea de la base de datos.
  - El estado muestra la época pendiente y el nivel objetivo mientras se eleva el nivel mínimo del protocolo. El comando oculto de elevación reanuda la misma época al reintentarlo y devuelve el código de salida 6 si las protecciones de escritura de la base de datos aún no la han confirmado.
- **Menos trabajo de base de datos en la comprobación de token por evento.** En la versión 1.12, device-management comprobaba en cada evento entrante que el dispositivo seguía teniendo su token, con una lectura propia de la base de datos por evento. A 20 000 eventos por segundo, esta comprobación consumía aproximadamente la mitad de la CPU de device-management y duplicaba la carga de la base de datos relacional, lo que limitaba el rendimiento sostenido a unos 14 000 eventos por segundo en la configuración de rendimiento de referencia. Cada evento se sigue comprobando, contra una lectura que empieza después de que el evento llegara, pero las comprobaciones que esperan al mismo tiempo comparten ahora una sola lectura, de modo que bajo carga device-management emite una fracción de las sentencias. Los eventos de un dispositivo eliminado se rechazan exactamente igual que antes; no se almacena nada en caché.
- **Consulte la cuarentena de un token de dispositivo desde dcctl.** Use `dcctl device token-quarantine <token>` para consultar la generación de eliminación que requiere `recover-token` y, si se conoce, la primera hora en que se permite la reutilización normal. Los errores GraphQL `TOKEN_QUARANTINED` también incluyen la generación de eliminación cuando está disponible, además de la marca de tiempo de reintento `availableAt`.
- **La retirada de un certificado persiste tras eliminar el dispositivo.** Un certificado de dispositivo retirado sigue bloqueado para el registro en el mismo tenant cuando se elimina el dispositivo y termina la cuarentena de su token. Usa otro certificado para volver a registrar el dispositivo.
- **El estado del dispositivo guarda las lecturas STRING largas en una tabla aparte.** El texto de las últimas lecturas que superan los 1024 bytes se guarda ahora en una tabla aparte. Así se evita reescribir datos TOAST de PostgreSQL en la tabla principal cuando los dispositivos envían repetidamente textos que cambian, hasta el límite de 4096 bytes. Si se repite el mismo valor largo, el texto almacenado se conserva y la marca de tiempo de la última lectura puede avanzar. Un texto que cambia en cada informe se sigue escribiendo cada vez, ahora en la tabla aparte, así que planifique su almacenamiento como hasta ahora. GraphQL, MCP y los paneles siguen devolviendo el texto completo. Los pods de estado del dispositivo que ejecutan la versión v1.12 pueden leer el nuevo formato durante una actualización progresiva. En la versión v1.13, las consultas devuelven un error si falta el texto referenciado o si su huella digital difiere de la registrada en la lectura.
- **La agrupación entre lotes de device-state sigue desactivada de forma predeterminada.** `projection.coalesceWindowMillis` sigue teniendo el valor predeterminado `0`. En mediciones con carga sostenida, una ventana de agrupación no redujo las escrituras en la base de datos por evento y admitió menos eventos, así que el valor predeterminado no cambia.
- **El barrido de inactividad ya no entra en interbloqueo con los escritores de device-state.** Con mucha carga de eventos, el barrido periódico que marca como desconectados los dispositivos silenciosos podía, en raras ocasiones, formar un ciclo de bloqueos con un lote de escrituras de device-state, y PostgreSQL abortaba uno de los dos tras una espera de un segundo (`deadlock detected` en el registro de device-state). Ahora el barrido toma sus filas en el mismo orden que los escritores, así que el ciclo no puede formarse. No hay que hacer nada: mientras los pods antiguos de device-state sigan en marcha durante la actualización, sus barridos conservan el comportamiento anterior hasta que se reemplacen.
- **Afinidad de device-state: base preparada, desactivada de forma predeterminada.** Esta versión incluye las primeras piezas de la afinidad de escritor único por dispositivo en device-state, detrás de `projection.deviceAffinity`, que sigue en `off`. Con la afinidad desactivada no cambia nada: device-state funciona exactamente igual que antes, sus nuevas tablas se crean vacías y no se usan, y no se añaden permisos de bróker, cuentas de base de datos, Secrets ni trabajo de inicialización. Mantenla en `off` en v1.13: activarla (`on`) no permite dar servicio. Un pod de device-state en `on` verifica sus cuentas de base de datos y los flujos del bróker, y después se niega a dar servicio, porque los escritores por partición no están en esta versión. Tampoco está disponible todavía la migración de una instancia existente a la afinidad. Lo que ya está preparado para cuando se active: `dcctl` (o el operador) crea las cuentas de base de datos y los Secrets separados para el servicio y para el propietario del esquema, que los pods de device-state no aprovisionan por sí mismos, y Helm ejecuta el trabajo de inicialización del propietario antes de iniciar device-state; el retransmisor envía cada evento resuelto a uno de 16 flujos de partición en el orden de origen y detiene un origen con `ProjectionRelaySourceDataLoss` si un registro desaparece antes de guardar su avance (solo un borrado de inquilino registrado permite superar el hueco); la eliminación de un inquilino bloquea y borra los datos de device-state mediante la cuenta de base de datos de la instancia; y la comprobación de capacidad de JetStream cuenta los flujos de partición. Para un bróker administrado por ti, `dcctl broker permissions --instance-id <id> --device-state-affinity` muestra los permisos de afinidad, y ese bróker necesita un `max_payload` al menos 1 KiB mayor que el tamaño máximo de mensaje de los flujos de eventos resueltos. Consulta [Antes de actualizar](#v1130-before-upgrade) si añades device-state a una instancia existente.
- **La comprobación de disponibilidad para cambios masivos es varias veces más rápida en inquilinos grandes.** Antes de que las intenciones de un inquilino puedan modificar dispositivos de forma masiva, device-management comprueba que no quede ningún atributo de dispositivo procedente de un dispositivo eliminado. Esa comprobación compara ahora los atributos del inquilino con sus dispositivos en una sola pasada, en lugar de buscar un dispositivo por cada fila de atributo, de modo que un inquilino con 500 000 dispositivos obtiene la respuesta en menos de un segundo en nuestras mediciones, en vez de tardar varios segundos y agotar el tiempo límite de la comprobación. La actualización añade un índice a la tabla de dispositivos, que se construye sin bloquear las escrituras.
- **Un grupo estático grande puede usarse como destino justo después de importarlo.** Las instantáneas de destino de la flota y las páginas de destino de un comando de grupo leen los miembros de un grupo estático en dos pasos sencillos (los identificadores de los miembros del grupo y, después, esos dispositivos) en lugar de una única consulta combinada. Antes, un grupo de decenas de miles de dispositivos importado de forma masiva y usado como destino antes de que la base de datos actualizara las estadísticas de sus tablas podía recibir un plan de consulta que comparaba cada dispositivo con cada vínculo de pertenencia, de modo que la instantánea o el comando no terminaban nunca. Las páginas, su orden y los cursores no cambian.
- **Roles de capacidad en perfiles de dispositivo (vista previa).** Vincula capacidades de iluminación con claves de configuración y métricas declaradas en el borrador de un perfil. Al publicarlo, se fijan los vínculos en una versión, y al revertirlo, se restauran los vínculos de la versión seleccionada. GraphQL permite consultar los vínculos de la versión del perfil activa para un dispositivo. Una vez actualizadas todas las réplicas de gestión de dispositivos, activa `profileCapabilitiesEnabled` en la configuración del servicio y habilita el paquete de iluminación de DeviceChain en el contexto semántico del inquilino.
- **La contabilidad de captura MQTT sigue los cambios de líder observados, y un incidente que no puede acotar lo indica.** En modo fail-open, la brecha de captura en torno a un cambio de líder de captura que observa el muestreador se sigue ahora como un incidente de principio a fin, y se informan las interrupciones, con una estimación cuando los puntos de control la permiten. Un incidente cuya pérdida la estimación no puede acotar termina sin estimación y dispara `MqttCaptureGapUnestimated`. La contabilidad mide la pérdida solo alrededor de un cambio de líder de la captura: si la captura deja de almacenar sin cambio de líder, o más de 30 segundos después de uno, no se estima. Con `infrastructure.nats.mqttFailClosed` activado, la ingesta QoS 1 evita esta brecha de captura.
  - Un muestreador por cuenta del broker conserva el punto de control anterior a la elección aunque fallen las lecturas y reanuda los incidentes abiertos tras un traspaso de arrendamiento. El contador `devicechain_eventsources_mqtt_capture_gap_estimated_total` sigue contando el límite inferior conservador. Ingest usa la serie independiente `devicechain_eventsources_mqtt_capture_gap_incident_sequences` para mostrar el límite inferior, el punto medio y el límite superior del último incidente registrado. `MqttCaptureAccountingUncovered` avisa cuando event-sources presta servicio con un broker en clúster y la contabilidad fail-open lleva cinco minutos sin cobertura.
  - Un cambio de líder de captura cuya recuperación nunca se estabiliza, lo más habitual con un broker sobrecargado, terminaba sin estimación y sin alerta. Ahora dispara la nueva alerta `MqttCaptureGapUnestimated`, aparece en el panel Ingest como un incidente sin estimación y exporta `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds` y, cuando alguna lectura posterior al cambio era utilizable, el déficit observado en `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences`. Cada incidente así incrementa además `devicechain_eventsources_mqtt_capture_gap_unestimated_total` cuando se registra, y la alerta lee ese contador, así que un incidente que termina mucho después de empezar sigue avisando. La recuperación también tolera que el retardo de captura oscile tanto como antes del cambio, así que menos incidentes terminan así.
  - Un incidente estabilizado sigue afinándose durante 30 segundos mientras un líder recién elegido aplica las escrituras que tenía en curso; `devicechain_eventsources_mqtt_capture_gap_estimated_total` y `MqttCaptureGapSuspected` siguen ahora su límite inferior final, unos 30 segundos después del cambio.
  - Una desconexión del broker o un relevo del muestreador que oculta las elecciones del líder de captura se trata también como un incidente: se estima cuando un punto de control lo delimita, se cierra en cero cuando el almacén MQTT no guardó nada en él y se informa como `advisory_interrupted` en los demás casos. Una elección sin punto de control previo en un broker sin tráfico, como en los primeros minutos tras una actualización, se cierra en cero en lugar de avisar.
  - Un incidente estabilizado cuyo déficit supera su propio límite superior y no ha vuelto a bajar 10 segundos después, porque la captura dejó de almacenar después de las lecturas que lo estabilizaron o se retrasó más de 10 segundos y no se había puesto al día, termina sin estimación con el motivo `deficit_grew`, en lugar de contarse por su límite inferior. El límite superior informado nunca queda por debajo de un déficit que el muestreador haya leído.
  - Un incidente cuya evidencia de recuperación no es utilizable se informa como no estimado en lugar de cerrarse en cero. Con el broker sobrecargado, la captura puede ir muy retrasada cuando se lee el punto de control anterior a un cambio de líder, y las lecturas posteriores al cambio sitúan entonces el déficit por debajo de ese punto de control, como si la captura hubiera almacenado más de lo que aceptó el almacén MQTT. Una lectura que sitúa el déficit por debajo del punto de control en más de lo que había oscilado antes el retraso de la captura no es utilizable. Cuando todas las lecturas de la recuperación no son utilizables, o lo es una mientras la estimación se acota, el incidente termina sin estimación, con el motivo `recovery_unusable` y sin déficit observado, y dispara `MqttCaptureGapUnestimated`.
  - Una estimación ya estabilizada que todavía se afina cuando el muestreador cambia de manos sigue afinándose y se cuenta. El intervalo del relevo se sigue informando como `advisory_interrupted` cuando no se puede acotar.
  - Durante la actualización gradual de v1.12 a v1.13, `MqttCaptureGapSuspected` se activa con los incrementos del contador por pod o con el límite inferior registrado. Limita las consultas al namespace de una instancia. Usa `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` como señal conservadora durante la actualización. Varios pods pueden informar del mismo incidente, por lo que no hay un total acumulado sin duplicados durante un intervalo con versiones mixtas. Para intervalos íntegramente posteriores a la actualización, usa `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` para incluir los incrementos de los sucesivos titulares del arrendamiento.
- **Pruebas de carga MQTT en ráfagas.** El simulador informa cuántas ráfagas se completaron y cuántas quedaron incompletas, y aplica `--min-offered-ratio` tanto a la proporción de ráfagas completas como a la carga total. Rechaza los parámetros de ráfaga no válidos antes de aprovisionar dispositivos. La relación de proyección opcional no se muestra si algún destino de recopilación de device-state tiene menos de dos muestras de cualquiera de los dos contadores en el intervalo de medición.
- **El agente de borde espera hasta 30 segundos a su broker embebido al arrancar.** La primera creación de stream en el broker embebido sincroniza a disco y, en un disco lento u ocupado, como una tarjeta SD lenta, podía superar el límite anterior de 5 segundos y hacer que el agente terminara al arrancar con `bootstrap capture stream: context deadline exceeded` y se reiniciara en bucle. Las llamadas JetStream del broker embebido ahora admiten 30 segundos. No se necesita ningún cambio de configuración. Un dispositivo con un disco aún más lento sigue sin arrancar, con el mismo error.
- **La repetición de eventos fallidos sigue bloqueada.** Esta versión incluye las bases de una repetición de eventos fallidos rediseñada: un presupuesto de lecturas por inquilino, compartido entre la ingesta en vivo y la repetición y guardado en la base de datos de event-management, y una conexión autenticada por separado que los servicios de ingesta usan para consumirlo. Está inactiva. Nada en esta versión puede activarla: se rechaza toda solicitud de activación, la ingesta mantiene sus límites de tasa actuales y la repetición de eventos fallidos sigue sin estar disponible, igual que en v1.12. La actualización añade tablas vacías de event-management para el presupuesto; no se necesita ningún cambio de configuración.
  - La versión incluye también una alerta para las denegaciones persistentes de permisos del broker en la conexión dedicada al resolutor de repetición. No tiene nada que notificar mientras la repetición siga bloqueada.
- **`fleet:export-evidence` queda reservada.** La autoridad de inquilino `fleet:export-evidence` ya forma parte del vocabulario de autoridades, por lo que un rol puede incluirla. Está reservada para la exportación firmada de evidencias de cambios masivos, una función en vista previa de una versión posterior, y no concede nada en esta versión. Se añade ahora para que todas las réplicas acepten los roles que la incluyan durante la actualización que active la función.
- **Restauración de streams de mensajería: experimental, no compatible en esta versión.** `dcctl` incluye las primeras piezas de una restauración de los streams de mensajería de la instancia, protegidas tras `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1`. Sin esa variable no cambia nada: la restauración no toca los streams y la opción oculta `dcctl backup --checkpoint` se rechaza. La ruta experimental no está documentada como procedimiento de recuperación, no ha superado su ensayo de recuperación ante desastres y aún se niega a reanudar una instancia tras restaurar streams porque falta una salvaguarda que necesita. No la use en una instancia de la que dependa. Siga restaurando la base de datos y el depósito de la clave raíz como indica la documentación de copias de seguridad.

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, mientras el sitio siga publicando esa versión; el sitio conserva las cuatro versiones más recientes, y un enlace a una versión anterior abre en su lugar la entrada de esa versión en esta página. Cada entrada enlaza también con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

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

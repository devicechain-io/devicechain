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

- **[v1.13](#v1130-upgrade)**: [v1.13.0](#v1130-upgrade)
- **[v1.12](#v1120-upgrade)**: [v1.12.0](#v1120-upgrade)
- **[v1.11](#v1110-upgrade)**: [v1.11.0](#v1110-upgrade)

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

### v1.12.0 — las intenciones publicadas se evalúan en modo sombra y las escrituras de estado de los dispositivos son más estables bajo carga sostenida {#v1120-upgrade}

#### Antes de actualizar a v1.12.0 {#v1120-before-upgrade}

- **La clave raíz de la instancia tiene un Secret de Kubernetes dedicado.** `dcctl upgrade` copia la clave existente a `dci-<id>-root-key` antes de actualizar las cargas de trabajo. En v1.12, las áreas que usan la clave montan tanto el Secret dedicado como el documento completo `instance` para que los pods de v1.11 puedan reiniciarse durante la actualización gradual. Los binarios de v1.12 dan prioridad al Secret dedicado. Las áreas que usan la configuración compartida sin la clave montan `instance-runtime`. Una versión posterior hará que las áreas que usan la clave monten el documento sin ella cuando todas las versiones de origen admitidas puedan leer el Secret dedicado. Si gestionas tus propios Secrets, guarda la clave original codificada en base64 en la entrada `rootKey` de `dci-<id>-root-key`, en el espacio de nombres `dci-<id>`, y establece `instance.existingRootKeySecret=dci-<id>-root-key`. Conserva la misma clave en `instance`. Si también gestionas `dci-<id>-config`, proporciona en `instance-runtime` una copia del JSON de instancia sin `infrastructure.secrets.rootKey` y establece `instance.existingSecretChecksum` al SHA-256 de esa copia.
- **Conserva la clave raíz desplegada de la instancia.** El chart necesita conectarse al clúster para comparar las copias desplegadas. Argo CD, `helm template | kubectl apply` y `--dry-run` del lado del cliente omiten esa comprobación. El chart y dcctl crean el Secret dedicado como inmutable, por lo que Kubernetes rechaza los cambios de su clave incluso al aplicar manifiestos generados sin conexión. Usa dcctl o Helm con conexión al clúster para pasar de una clave en línea a un Secret de clave raíz externo. Un cambio sin conexión puede eliminar la copia anterior que necesitan los pods de v1.11. Si Helm aún administra la configuración de la instancia, conserva el valor en línea original. Omite `infrastructure.secrets.rootKey` en los documentos `instance-runtime` administrados por tu cuenta y elimina de `extraEnv` las referencias a la clave dedicada o a la entrada anterior `instance` en las áreas que no usan la clave raíz. La verificación de custodia rechaza certificar la recuperación si las copias desplegadas difieren.
- **Reutilización de un token de dispositivo eliminado.** Al crear o registrar automáticamente un dispositivo con un token eliminado recientemente, la operación puede devolver `TOKEN_QUARANTINED`. La reutilización habitual es posible cuando una pasada de limpieza elimina el registro de eliminación tras verificar la retención vigente. Con la entrega MQTT estricta, el plazo de retención empieza cuando se vacía la cola de mensajes. Para volver a inscribir un certificado de forma habitual, restablezca los certificados del dispositivo existente. Los operadores con permiso de escritura de dispositivos pueden solicitar una recuperación anticipada y auditada del token eliminado.
  - Para recuperar un token antes de tiempo, indique la generación de eliminación devuelta por `deviceTokenQuarantine`. En dcctl, use `--deletion-generation`. La recuperación espera a que terminen las sesiones y, si la entrega MQTT estricta lo exige, a que se vacíe la cola.
  - Después de una recuperación anticipada del token, se rechaza la telemetría pendiente del dispositivo eliminado y su reemplazo puede sincronizar la configuración en la primera conexión. El restablecimiento de certificados conserva las credenciales de token y contraseña y sigue bloqueando los certificados retirados cuando se desactiva la renovación.
- **Confirma que el broker rechaza a los clientes anónimos antes de actualizar una instancia que ejecuta el área de automatización.** El área no tiene credenciales de broker propias, por lo que depende de que el broker autentique a todos los clientes, y en v1.12 la evaluación de intenciones también depende de ello: un pod que no puede demostrar que el broker rechaza una conexión sin credenciales no reclama ninguna intención y no evalúa nada. `dcctl install` y `dcctl upgrade` ya se niegan a desplegar la automatización sobre un broker sin autenticación. Ejecuta primero `dcctl doctor --instance ID` y comprueba que `broker-anonymous` pasa. Después del despliegue, confirma que los pods de automatización están en estado Ready y comprueba el máximo de 15 minutos de cada pod de la instancia con `max_over_time(devicechain_automation_broker_probe_total{result="open"}[15m])`. Cualquier valor superior a cero cumple la condición que activa [`AutomationBrokerAcceptedAnonymousClient`](./alert-runbook.md#automationbrokeracceptedanonymousclient). Un `dcctl bootstrap` nuevo con automatización y un archivo de valores `--values` o un almacén de objetos en el sistema de archivos ya supera su renderización inicial del chart, así que un rechazo ahí indica un problema real de autenticación del broker.
- **Los escritores de proyección predeterminados de `device-state` bajan de diez a cuatro por réplica.** Una instancia que nunca configuró `projection.writers` en la configuración de `device-state` ejecuta cuatro escritores por réplica tras la actualización, sin ningún otro cambio. Antes de actualizar, comprueba si tu configuración lo define: un valor explícito se conserva tal cual. Si dimensionaste la instancia en torno a diez escritores, cada réplica mantendrá menos conexiones de base de datos para la proyección. Después de actualizar, observa `devicechain_devicestate_state_handoff_depth` y la antigüedad del estado en vivo con tu carga pico habitual. Sube `projection.writers` solo después de medir el rendimiento y la latencia sostenidos: en pruebas de carga sostenida, diez escritores se bloqueaban esperando las mismas filas de dispositivos y el rendimiento se desplomaba, mientras que cuatro mantuvieron 20 000 eventos por segundo entre dos réplicas. El valor debe seguir siendo menor que `rdbConfiguration.maxOpenConnections`.
- **Elimina `infrastructure.messaging.failedEventReplay` de los Secrets de configuración que administra el operador.** Antes de actualizar a v1.12, elimina la clave de `instance` e `instance-runtime`, independientemente de cómo se combinen mayúsculas y minúsculas. Un pod de v1.11 que se reinicie durante la actualización gradual rechaza la clave aunque su valor sea false.
- **Concede `intent:read` a los roles y agentes que leen intenciones.** Ningún rol integrado incluye `intent:read`, ni tampoco la base de solo lectura que recibe cada miembro; los administradores del tenant con `*` ya lo cumplen. En v1.12 también es necesario para leer `Intent.status`, incluso en la respuesta de una mutación de intención, de modo que un rol que solo tiene `intent:write` puede publicar una intención pero no puede seleccionar `status` en el resultado. Antes de actualizar o justo después, añade `intent:read` a los roles personalizados de las personas y herramientas que leen intenciones, como los paneles y `dcctl intent list`. Para los asistentes de IA a través de MCP, las herramientas de intenciones necesitan dos cosas: el consentimiento del cliente debe incluir el nuevo ámbito `intents`, distinto de `read-only`, y el usuario autenticado debe tener `intent:read` en todo el tenant. Los clientes MCP existentes conservan sus ámbitos actuales y no obtienen `intents` por sí solos, por lo que deben autorizarse de nuevo para usar estas herramientas. Los pods de user-management de v1.11 ya conocen la autoridad, así que concederla no tiene que esperar a que termine el despliegue.
- **Cuánto tiempo queda en cuarentena un token eliminado.** La espera depende de la retención de los flujos de ingesta y puede durar hasta unos 21 días con los valores predeterminados. La hora de reintento que muestre `TOKEN_QUARANTINED` es una estimación a partir de la retención en caché. El rechazo puede omitir esa estimación.
- **Limitación conocida.** Tras una recuperación explícita del token, un informe de inventario que el dispositivo eliminado envió antes de su eliminación aún puede actualizar el inventario OTA del dispositivo nuevo. Recupera el token solo cuando el dispositivo anterior haya dejado de enviar informes.
- Si usa un broker externo, aplique los permisos vigentes de cada servicio antes de actualizar device-management. La cuarentena de tokens necesita permiso para consultar la configuración de retención del flujo de captura y, con la entrega MQTT estricta, para confirmar el vaciado de la cola de mensajes. Sin estos permisos, los tokens eliminados permanecen en cuarentena indefinidamente.

#### Novedades de v1.12.0 {#v1120-whats-new}

- **Arranque inicial con automatización.** Al habilitar el área de automatización en un nuevo `dcctl bootstrap`, la renderización inicial del chart se completa aunque se use un archivo de valores con `--values` o un almacén de objetos basado en el sistema de archivos.
- **Menor latencia al encolar comandos para inquilinos que nunca han tenido una reclamación de control.** La entrega de comandos limita las actualizaciones en segundo plano y puede reutilizar la evidencia durante un máximo de dos segundos desde que se solicitó. Tras el vencimiento, si queda tiempo al encolar un comando, se solicita evidencia actual a la gestión de dispositivos. Si no llega una respuesta dentro de ese plazo, los campos de evidencia quedan vacíos. Los operadores pueden supervisar los intentos de actualización, sus resultados, las solicitudes en curso y el vencimiento de la caché. En v1.12, DeviceChain registra las reclamaciones de control únicamente para observarlas. Su aplicación está desactivada.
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
  - **Se incluyen cinco alertas cuando están habilitadas el área de automatización y las alertas del chart.** `AutomationBrokerAcceptedAnonymousClient` es crítica cuando Prometheus ha obtenido un valor distinto de cero en el contador de admisiones anónimas durante los últimos 15 minutos. `IntentReconcilerBoundaryNotHeld` detecta pods que siguen omitiendo ciclos de evaluación. `IntentEvaluationClaimsLost` detecta pérdidas reiteradas de las reservas de evaluación. `IntentEvaluationsStalled` detecta evaluaciones que fallan más veces de las que se completan. [`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged) detecta una acumulación persistente de evaluaciones atrasadas. Las cinco se describen en la [guía de alertas](./alert-runbook.md).
  - **Un pod de automatización que al arrancar encuentra que el broker acepta a un cliente anónimo se niega a arrancar**, como antes, pero primero sirve su puerto de métricas, sin estar listo, durante 90 segundos, de modo que la admisión se recoge y se activa `AutomationBrokerAcceptedAnonymousClient`. Después registra el motivo y termina. Los reinicios continúan mientras el broker siga admitiendo la sonda de arranque.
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
- **Evaluación de intenciones en modo sombra (vista previa).** Para consultar el estado de una intención se requiere `intent:read`, también en las respuestas a mutaciones. Los informes del modo sombra cuentan solo los cambios masivos que la evaluación determinó que podían ejecutarse e indican desde cuándo se conserva el historial. Durante una actualización gradual, `dcctl` pide reintentar si los pods consultados ofrecen la API de intenciones sin los campos de vista previa de estado, planes o informes del modo sombra.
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
- **Si viene de `v1.10.0`: el registro de la última resolución de cada regla ya sobrevive a la actualización.** Se admite actualizar desde cualquier `v1.10.x`. Desde `v1.10.1`, event-processing escribe en su punto de control de detección la hora de la última resolución de cada regla y la conserva sin caducidad; un pod de `v1.10.0` no conserva ese registro, y si recupera el liderazgo de un pod ya actualizado durante la actualización progresiva escribe un punto de control sin él. Hasta esta versión, eso hacía perder el registro de toda resolución anterior a unos diez minutos de tiempo de evento, y una lectura tardía con marca anterior a una de esas resoluciones podía tomarse como un nuevo incumplimiento: la regla se consideraba activada mientras su alarma seguía resuelta, e ignoraba los incumplimientos posteriores hasta que su condición se resolvía y volvía a cumplirse. A partir de esta versión, event-processing guarda además el registro junto al punto de control, en un lugar donde un pod de `v1.10.0` no escribe, y al reiniciar conserva el más reciente de los dos para cada dispositivo. Por tanto, el registro que un pod actualizado ha guardado ya no se pierde cuando un pod de `v1.10.0` recupera el liderazgo, y una regla que ese pod haya dejado activada sobre una resolución que el registro contiene se corrige cuando un pod actualizado vuelve a liderar. La actualización añade una columna anulable a la tabla de puntos de control de detección; no hay que hacer nada antes ni después. Dos casos no cambian, porque el registro nunca existió para ellos: las resoluciones ocurridas bajo `v1.10.0` antes de empezar la actualización, y las que un pod de `v1.10.0` emite por sí mismo mientras lidera durante el despliegue, que recuerda durante unos diez minutos de tiempo de evento. Si un dispositivo sigue en incumplimiento después de la actualización y su alarma no está activa, publique una nueva versión de su perfil de dispositivo: las reglas de la nueva versión empiezan sin estado heredado, y el siguiente incumplimiento activa la alarma. Una instancia que ya está en `v1.10.1` no se ve afectada. Consulte [Antes de actualizar a v1.10.1](/1.12/deployment/releases-and-upgrades#v1101-before-upgrade) para la descripción completa.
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

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, y con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v1.10.0 — los dispositivos reciben cambios masivos, las métricas llevan texto y la instalación puede ser guiada {#v1100-upgrade}

<a id="v1101-upgrade"></a><a id="v1101-before-upgrade"></a><a id="v1101-whats-new"></a><a id="v1100-before-upgrade"></a><a id="v1100-whats-new"></a><a id="v1100-install-terminal-ui"></a>

Notas completas: [documentación de v1.10](/1.10/deployment/releases-and-upgrades#v1100-upgrade). Versión en GitHub: [v1.10.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.1), [v1.10.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.0).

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

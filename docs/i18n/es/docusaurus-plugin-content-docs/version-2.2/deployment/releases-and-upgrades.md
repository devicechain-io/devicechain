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

- **[v2.2](#v220-upgrade)**: [v2.2.0](#v220-upgrade)
- **[v2.1](#v210-upgrade)**: [v2.1.0](#v210-upgrade)
- **[v2.0](#v200-upgrade)**: [v2.0.0](#v200-upgrade)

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
multiarquitectura (`linux/amd64` y `linux/arm64`). Los servicios usan una base distroless sin privilegios de root,
sin shell y con una superficie de ataque mínima. La consola ejecuta nginx sin privilegios en Alpine.

Debido a que el registro es público, no se requieren credenciales para descargar las imágenes publicadas.

<a id="instalación-de-una-versión-específica"></a>

## Instalación de una versión específica {#installing-a-specific-version}

Descarga el binario de `dcctl` de la versión que quieras en la
[página de versiones](https://github.com/devicechain-io/devicechain/releases). Usa la misma
etiqueta en ambos comandos. Este ejemplo crea una instancia local.

```bash
dcctl install local --compact --version "<version>"
dcctl bootstrap local devicechain --host localhost --no-tls --version "<version>"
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
  --set-string image.tag="<new-version>"

rm dc-values.yaml   # este archivo contiene los secretos de su instancia
```

:::warning Traslade los valores: `--set image.tag=…` por sí solo no funcionará
La regla de Helm es la trampa. Una actualización que **no** pasa ningún valor reutiliza los que
ya están en la versión desplegada. Pero en cuanto pasa *cualquier* valor —incluido el único
`--set` que cambia la versión, que es justamente el objetivo de una actualización— Helm parte
de los valores predeterminados del chart y todo lo que fijaste al instalar desaparece. Eso
incluye la clave raíz de la instancia, sin la cual los secretos almacenados de una instancia en
funcionamiento no se pueden leer.

Si Helm escribe el Secret de configuración, el chart rechaza el renderizado cuando falta la clave raíz. Este es el mensaje de v1.18.

```
instance.config.infrastructure.secrets.rootKey is required when Helm writes Secret dci-devicechain-config entry instance. Supply a base64-encoded 256-bit key there so v1.11 pods can start, and keep the deployed key unchanged on upgrade.
```

`--reuse-values` también funciona, pero conserva en silencio entradas obsoletas cuando los
valores predeterminados del chart cambian entre versiones, así que es preferible volcar los
valores y pasarlos con `-f`, donde puedes verlos.
:::

:::caution Si la configuración de instancia procede de un Secret que gestionas
Una instalación que monta su configuración de instancia desde un Secret que el chart no
escribe —fijado con `instance.existingSecret`, el patrón que producen External Secrets y
sealed-secrets— debe pasar las comprobaciones del chart de destino. Si alguna falla, `helm upgrade` **rechaza el renderizado** y la versión desplegada queda intacta.

- **El Secret debe llamarse `dci-<instance.id>-config`**, en el namespace de la instancia.
  Cualquier otro nombre se rechaza, porque `dcctl` vuelve a leer la configuración exactamente
  por ese nombre para decidir si una instancia ya existe, y trata un Secret ausente como una
  instalación nueva: una nueva ejecución acuñaría una nueva clave raíz y nuevas credenciales de
  base de datos y de broker sobre una instancia en funcionamiento. Si tu Secret tiene otro
  nombre, vuelve a crearlo con este (el `target.name` de External Secrets, el `metadata.name`
  de un sealed secret) antes de actualizar.
- **`instance.existingSecretChecksum` es obligatorio**: el sha256 del documento bajo la clave
  `instance-runtime` del Secret, con 64 caracteres hexadecimales en minúsculas. Durante la actualización, Helm consulta ambos Secrets para comprobar la clave raíz. Solo comprueba el formato de la suma. Cambiarla reinicia los pods para que lean la nueva configuración. Con una suma desactualizada, el cambio de credencial puede completarse con éxito y los pods pueden seguir usando la anterior. Vuelve a calcularla cada vez que cambie el documento:

  ```bash
  kubectl get secret "dci-<instance.id>-config" -n "dci-<instance.id>" \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.externalConfigPorts` es obligatorio mientras `networkPolicy.enabled` esté
  activado**, con las claves `nats` y `rdb` repitiendo los puertos del broker y de la base de
  datos que nombra tu documento. De lo contrario el chart los tomaría de sus propios valores
  predeterminados, y un puerto que no coincida bloquea en silencio la salida de los propios
  servicios, lo que se presenta como una caída del broker o de la base de datos.
- **`metrics.natsBrokerHost` es obligatorio mientras estén activados `metrics.enabled` y `metrics.natsPodMonitor`**:
  el nombre de host del broker tal como lo nombra tu documento (el nombre corto del Service
  para un broker en el namespace de esta instancia, `<service>.<namespace>` para uno en otro
  lugar). Decide qué namespace vigila el PodMonitor; un valor predeterminado que no coincida no
  monitoriza nada. También puedes fijar `metrics.natsPodMonitor=false`.
- **`instance.existingRootKeySecret` es obligatorio**: configúralo como `dci-<instance.id>-root-key`,
  un Secret en el namespace de la instancia cuya entrada `rootKey` contiene la clave original de
  la instancia (256 bits en base64). Conserva esa misma clave original también en la entrada
  `instance` del Secret `dci-<instance.id>-config`; el renderizado se rechaza si difieren o si
  falta alguna. No cambies nunca la clave en una actualización.

- **Omite `infrastructure.secrets.rootKey` en el JSON de `instance-runtime`.** Conserva la entrada `instance` original para que los pods de v1.11 puedan arrancar.
- **Proporciona el Secret de migración de device-management.** `dci-<instance.id>-config-device-management-migrate` debe existir antes de actualizar y contener, en la clave `instance`, el documento de la instancia reducido a `persistence.rdb`. Asigna el SHA-256 de esa entrada a `instance.areaMigrateConfigChecksums.device-management`. Los charts de v1.18 y anteriores no lo piden.
- **Si habilitas `automation`**, crea su usuario de base de datos e indica el nombre del Secret de sus credenciales en `instance.areaDatabaseSecrets.automation`. Guarda la configuración reducida de ejecución en `dci-<instance.id>-config-automation` y solo la de base de datos en `dci-<instance.id>-config-automation-migrate`. Asigna el SHA-256 de la entrada `instance` de cada Secret a `instance.areaConfigChecksums.automation` y `instance.areaMigrateConfigChecksums.automation`, respectivamente.

Reproduce la configuración del chart de destino. Incluye `infrastructure.shutdown` y las audiencias que el chart calcula en `infrastructure.tokenAudience`. Quita `infrastructure.aiInference` si no despliegas esa área, el bloque de trazas si están desactivadas y `infrastructure.egress.devAllowedDestinations` si está vacío.
:::

<a id="zero-downtime-upgrades"></a>

:::caution Dos cosas más para una instalación solo con el chart
- **Con `instance.existingSecret`, crea tú mismo cualquier copia de `instance.configMountSecret`.** El chart no la prepara, y `dcctl upgrade` no se aplica a una instalación solo con el chart. Deja el valor vacío salvo que hayas creado una copia versionada llamada `dci-<instance.id>-config-mount-` seguida de 16 caracteres hexadecimales en minúscula.
- **Elimina `DC_POD_UID`, `DC_REPLAY_WRITER_ROLLOUT` de event-management y `DC_NOTIFICATION_ROLLOUT` de notification-management de `extraEnv` antes de actualizar.** El chart establece estas variables por sí mismo, y, si las defines, rechaza el renderizado e indica la entrada.
:::

## Actualizaciones progresivas {#rolling-upgrades}

En cada versión, ejecuta `dcctl install` una vez para el clúster y `dcctl upgrade` para cada instancia. Avanza de una versión menor a la siguiente. Saltarte una con `--allow-skipped-minor` no tiene soporte.

**Para [pasar de v1.18 a v2.0](#v200-before-upgrade), programa una pausa del servicio.**

1. Usa la versión aprobada de v1.18 en todas las instancias. Completa los siguientes pasos en v1.18 y pasa por v2.0 antes de instalar una versión posterior de v2.
2. Si el almacenamiento cambió de `v1beta1` a `v1`, ejecuta `dcctl instances rewrite-storage --kube-context "<context>"` con el `dcctl` de v1.18. Comprueba que haya constancia de la reescritura completa o de que se usó `v1` desde el principio.
3. Con el `dcctl` de v1.18, fija `functionalAreas.user-management.unscopedClientCredentials` en `enforce`. Espera a que se actualicen todas las réplicas de user-management y los demás servicios de todas las instancias antes de ejecutar el `dcctl install` de v2.0.
4. Revisa la pausa de cada instancia. Acéptala cuando se te pregunte o pasa `--accept-major-pause`.

:::warning Pausa programada del servicio
La API y la consola no estarán disponibles. Comprueba las escrituras interrumpidas antes de reintentarlas.
Solo se pueden conservar las publicaciones que lleguen al almacenamiento limitado de captura del bróker. Si el búfer se llena o cambia el líder, se pueden perder mensajes ya confirmados. MQTT QoS 0 hace lo posible por entregarlos sin garantía. Las conexiones nuevas y las reconexiones pueden fallar.
Durante la pausa no se aceptan ni se almacenan los datos de entrada HTTP ni los webhooks de LoRaWAN. Tampoco se almacenan en búfer los mensajes de LwM2M, MQTT externo ni Sparkplug.
:::

En una actualización progresiva dentro de una misma versión mayor, prevé estas interrupciones.
Un área con varias réplicas puede seguir atendiendo solicitudes si sus pods se actualizan uno a uno.
El servicio de notificaciones detiene todos los pods antiguos antes de iniciar sus reemplazos.
Durante ese intervalo se interrumpen las entregas y la API de notificaciones, incluso con varias réplicas.

Más abajo se describen otras cinco excepciones: la transición a la
ingesta duradera, que sigue siendo una actualización corriente pero tiene un efecto secundario
visible; la **`v0.9.0`, la `v0.10.0` y cualquier instancia creada por la `v0.16.0` o una
versión anterior, a las que no se puede actualizar en absoluto**; y la **`v0.19.0` para una
instancia cuyo almacén de eventos guarda más de 4 000 000 de filas aún sin comprimir**, o una
tabla de más de 500 fragmentos cuyos eventos más antiguos no se pueden eliminar
([Comprueba el número de filas](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/i18n/es/docusaurus-plugin-content-docs/current/deployment/releases-and-upgrades.md#v0190-row-count)). Consulta las notas de la
versión a la que va a migrar antes de ejecutarlo:

```bash
dcctl install local --compact --version "<new-version>"
dcctl upgrade local devicechain --version "<new-version>"
```

Usa el `dcctl` de destino para ambos comandos. Una instalación anterior del clúster bloquea `dcctl upgrade`. Repite los ajustes de la instalación original, como `--ha` o `--compact`. Mientras haya instancias en ejecución, rechaza los cambios de modalidad pero permite recargar `max_wal_size`; consulta [Volver a ejecutar install](./bootstrap.md#re-running-install).

En un clúster existente, ambos comandos comprueban el CRD de Instance activo, incluso con `dcctl upgrade --dry-run`. Antes de cambiar el almacenamiento de `v1beta1` a `v1`, el instalador de v1 exige un recibo verificado de una instantánea del plano de control para el UID de ese CRD. Si el registro de imágenes, la versión de la imagen, el perfil o las áreas adicionales de la declaración cambian después de planificar, revisa el cambio y vuelve a ejecutar la actualización a partir de la declaración actual.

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
ensayos son manuales. La prueba automática de la versión inicia un cambio masivo antes de actualizar y comprueba que termine después.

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

**`dcctl upgrade` actualiza una instancia.** Si cambias las rutas de las alertas, también las publica en todas las instancias del clúster. En la instancia que actualizas, modifica lo siguiente:

1. **la infraestructura de la instancia**: su bróker de mensajería (NATS) y su almacén de
   eventos, aplicados desde la configuración de OpenTofu que trae esta versión, de modo que un
   cambio en cualquiera de los dos llega a las instancias existentes y no solo a las nuevas.
   Consulta [Qué aplica una actualización a la infraestructura](#upgrade-infrastructure);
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
`dcctl install` antes de seguir. La comprobación de la instalación se hace por separado. Una instalación interrumpida puede dejar un registro que indica que sigue en curso. Termina `dcctl install` antes de actualizar.

**La actualización también comprueba la última instalación completa.** Las definiciones de un operador pueden seguir iguales entre versiones mientras su controlador cambia, así que la comprobación del operador por sí sola no detecta que se omitió `dcctl install`. Por eso `dcctl upgrade` lee además el registro de instalación del clúster, que nombra el `dcctl` que terminó por última vez `dcctl install`, y **se niega** cuando ese es anterior al `dcctl` que hace la actualización, cuando una instalación empezó y no terminó, o cuando el clúster no tiene un registro utilizable. El rechazo indica el comando de instalación que hay que ejecutar antes y no cambia nada. Repetir la actualización con la versión que se instaló no se rechaza, ni tampoco un clúster instalado por un `dcctl` más nuevo. Las compilaciones de desarrollo sin versión publicada omiten esta comparación. Desde esta versión, un `dcctl upgrade` normal con una versión de parche más nueva de `dcctl` también necesita `dcctl install` antes.

Usa el `dcctl` de la versión de destino para ambos comandos. Ambos rechazan otra versión en `--version`, incluso en un registro espejo, porque usan el chart y la configuración de infraestructura que acompañan al binario. El registro de instalación identifica el binario que ejecutaste. **No puedes volver a una versión anterior**, ni siquiera con un binario antiguo. Avanza a una versión corregida o restaura una copia con el `dcctl` actual. Sin `--version`, la actualización usa la versión declarada. Rechaza una declaración más nueva y, desde v1.16, sustituir por etiquetas las imágenes fijadas de la versión (consulta [v1.16.0](#v1160-before-upgrade)). Ninguno de los dos rechazos admite excepciones. En v2, la versión y el registro de destino deben coincidir con el manifiesto de la versión que lleva `dcctl`, incluso si omites `--version`.

Ejecuta primero cualquiera de los dos con `--dry-run` para ver qué cambiaría. Comprueba el contexto que indica `dcctl upgrade`. Rechaza un `--kube-context` que contradiga el registro de la instancia. Si no puede leer el registro, indica el contexto explícitamente. Si faltan ambos, supone que es `kind-<instance>`.

:::warning Actualice la plataforma antes que los agentes de borde
Un agente de borde en el [enlace ascendente de pasarela](./edge-services.md#gateway-identity) publica en el espacio de nombres de pasarela. Una plataforma cuyo `event-sources` no conoce ese espacio de nombres, con `infrastructure.nats.mqttFailClosed` activado, confirma esos mensajes en el broker y los descarta, y nada en el agente lo muestra. Termine de actualizar el clúster y cada instancia (todas las réplicas de `event-sources` y de `device-management`, y las concesiones del broker) antes de reiniciar cualquier agente en una versión que lo use. Un agente cuyo broker no se ha actualizado no puede suscribirse a sus avisos y no informa de su enlace ascendente como conectado.
:::

:::tip Credenciales que se reutilizan al actualizar
`dcctl upgrade` conserva las credenciales que usa la instancia, incluidas las contraseñas
propietarias de las bases de datos, la autoridad y los inicios de sesión del bróker, el secreto
entre servicios, la clave raíz del almacén de secretos y —cuando el clúster los ejecuta— la
contraseña de administrador del panel de monitoreo y la credencial del almacén de objetos de
respaldo interno del clúster. También puede crear usuarios de base de datos, credenciales del bróker y claves, y retirar la credencial compartida del bróker.

Esto está verificado, no solo afirmado. Se comprobó la actualización de una instancia en
funcionamiento comparando un resumen criptográfico (digest) de cada una de esas credenciales
antes y después, y lo único que había cambiado era la etiqueta de imagen: en todos los
servicios, en la consola y en el operador.
:::

:::warning Una actualización no sirve para rotar credenciales
La actualización conserva la clave raíz. Puedes sustituir las claves de LwM2M y las contraseñas de Sparkplug con archivos nuevos. Para varias credenciales sigue sin haber un procedimiento de rotación admitido.
:::

:::note Mueve una versión, no la forma de una instancia
El perfil, la topología y las áreas funcionales habilitadas provienen de la propia declaración
de la instancia —lo que `dcctl bootstrap` registró en el clúster—, no de flags escritos aquí.
Cambiar lo que una instancia *es* es una pregunta distinta con respuestas distintas: subir el
número de réplicas, por ejemplo, no vuelve a replicar los streams de mensajería que se crearon
con el número anterior. Para añadir un área funcional a una instancia en marcha, usa
[`dcctl enable-area`](./bootstrap.md#enable-area), que la registra en esa declaración.

Los servicios ejecutan sus propias migraciones. La actualización puede crear roles de base de datos y ajustar los límites de conexiones. Conserva el tamaño de los volúmenes de JetStream y del almacén de eventos.
:::

### El ajuste del operador se conserva {#upgrade-tuning}

Una actualización no cambia la forma de una instancia, pero sí conserva el ajuste que le diste. Un archivo de valores pasado a `dcctl bootstrap --values` o a `dcctl upgrade --values` se registra en la instancia y lo aplica de nuevo cada actualización posterior hasta que lo sustituyas por otro con `--values`; `--reset-values` lo elimina. Consulta [Ajustar una instancia](./tuning-an-instance.md).

La confirmación MQTT a prueba de fallos se conserva del mismo modo: `--mqtt-fail-closed` en `dcctl bootstrap` o `dcctl upgrade` se registra en la instancia, y una actualización que omite el indicador conserva lo registrado, activado o desactivado. Consulta [MQTT con fail-closed](./observability.md#mqtt-fail-closed).

### Las credenciales aprovisionadas se conservan {#upgrade-provisioned-credentials}

Las credenciales que diste a `dcctl` con un archivo, las [claves precompartidas de LwM2M](./edge-services.md#lwm2m-identities) y las [contraseñas del broker de Sparkplug](./edge-services.md#sparkplug-sources), se guardan en Secrets que `dcctl` escribe él mismo, fuera de la versión de Helm. La actualización las reutiliza salvo que las sustituyas o retires. Puede leer las claves antiguas de los valores de Helm. La primera actualización de una instancia aprovisionada con claves LwM2M por una versión anterior las traslada a su propio Secret antes de que cambie la versión; las revisiones anteriores del historial de Helm siguen teniendo los valores antiguos, así que rota las claves después si eso te importa. Para `lwm2m-ingest`, `dcctl` conserva `config.security.identities`. Para `sparkplug-ingest`, conserva `config.sources`. En ambos casos conserva las entradas permitidas de `extraEnv`. Pon los demás ajustes en un [archivo de valores](./tuning-an-instance.md) indicado con `--values`. Quitar una clave, o todo el Secret en una retirada, espera a que la release haya terminado bien, así que una actualización fallida nunca deja un pod que sigue en ejecución sin una clave que lee cuando su contenedor se reinicia; si la release termina bien y solo falla esa limpieza, `dcctl` avisa con el comando que la termina.

### Qué aplica una actualización a la infraestructura {#upgrade-infrastructure}

Antes de mover los servicios, `dcctl upgrade` aplica la configuración de OpenTofu de la
instancia, la misma que aplicó `dcctl bootstrap` al crearla. Esa configuración contiene los
servidores NATS de la instancia y su almacén de eventos: la imagen, los ajustes y la ubicación
de la base de datos, y su configuración de respaldo y archivado. La actualización planifica
primero y muestra lo que va a cambiar; con `--dry-run` muestra el plan y se detiene. Necesita
`tofu` en el `PATH`, como un bootstrap, y preparar la configuración consulta el registro de
proveedores (o su réplica) por sus proveedores; una ejecución en seco también lo hace, en el
directorio de trabajo local en el que planifica.

Reutiliza las credenciales con las excepciones indicadas arriba. El volumen de JetStream y el del almacén de eventos conservan su tamaño. Si esta
versión crea otro tamaño para las instancias nuevas, la actualización lo dice, y
[Volumen del almacén de eventos](./bootstrap.md#event-store-volume) te explica cómo ampliarlo.
El almacén de eventos conserva la ruta bajo la que archiva, y un almacén restaurado
conserva el archivo desde el que se restauró.

Estas comprobaciones impiden aplicar el plan de infraestructura. Al prepararlo, `dcctl` puede haber actualizado archivos locales.

- **El plan volvería a crear la versión de Helm del bróker o del almacén de eventos porque falta su estado.** El estado se guarda en
  `~/.devicechain/instances/<instancia>/` en la máquina que la creó. Ejecuta allí la
  actualización, o copia antes ese directorio. Contiene credenciales, así que mantenlo privado
  (modo `0700`).
- **El plan eliminaría o sustituiría un recurso gestionado**, como el bróker o el
  almacén de eventos. Al sustituir `terraform_data` solo se repite una comprobación. El rechazo indica el recurso. Las notas de la versión explican cómo pasar a
  ella. Esto juzga los recursos que gestiona la configuración; un objeto que desaparece dentro de
  uno de ellos se muestra como un cambio de ese recurso.
- **El plan acortaría la ventana de recuperación del almacén de eventos o dejaría de declarar un
  lector de analítica** que nada de lo que lee esta actualización declara. Son valores puestos a
  mano, y aplicar sin ellos podaría respaldos o dejaría sin gestionar la contraseña de un lector.
  Decláralos como se describe abajo y vuelve a ejecutar la actualización.
- **El plan desactivaría los respaldos del almacén de eventos.** Ninguna declaración lo deja
  pasar: `dcctl` decide si los respaldos están activos según cómo se instaló el clúster.
  omite la aplicación de cambios al almacén de eventos, con las restricciones siguientes.
- **El bróker o el almacén de eventos no está sano antes de empezar**, por ejemplo un servidor
  que no está listo o un almacén en plena conmutación por error. Recupéralo primero. Si el bróker quedó a medio actualizar entre dos revisiones, solo una aplicación puede cambiar los ajustes de destino. La actualización lo indica en el plan, aplica la configuración y espera a que termine el despliegue. Si todos usan la misma revisión y falta un servidor, la actualización se rechaza. Si quitaste el StatefulSet para ampliar el almacenamiento, la actualización puede volver a crearlo tras comprobar los servidores y volúmenes restantes.
- **El plan cambia la imagen del almacén de eventos y sus ajustes a la vez** en un almacén de más
  de una instancia, algo que rechaza el operador de la base de datos. El rechazo indica el orden
  en que aplicarlos.

Con `--skip-infrastructure` se omite la aplicación de OpenTofu al bróker y al almacén de eventos. La renovación del certificado aún puede reiniciar el bróker. Si expones MQTT, ejecuta el comando sin esta opción o cierra primero el acceso con `--mqtt-exposure none`.

**Valores que configuraste manualmente.** Una actualización aplica la configuración con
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
`-var` de la línea de órdenes prevalezca sobre esos archivos y sobre `TF_VAR_`. Por ejemplo, `dcctl` pasa estos valores:

- **en una instancia instalada con `--compact`**, las solicitudes del bróker `nats_cpu_request` y
  `nats_memory_request`, y los tamaños de sus volúmenes. Fijar esas solicitudes en
  `terraform.tfvars` no tiene efecto en una instancia compacta. Un ajuste de tamaño puede aportar ambas solicitudes y `nats_memory_limit` si no los defines tú.
- **según la configuración del clúster**, `enable_database_backups=false` si desactivas las copias, `backup_snapshot_class` si la defines y la ubicación de las bases de datos en los nodos en cada aplicación. Cámbialos con `dcctl install`, no en este archivo.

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
  escuchara. Con la autenticación habilitada, `dcctl upgrade` crea un Secret llamado `dci-<instancia>-callout` con la semilla de
  firma y una nueva semilla de cifrado. Solo `device-management` las recibe como variables de entorno. La configuración conserva únicamente las claves públicas. Si falta activar el cifrado, la actualización aplica el bróker en dos pasos para que los dispositivos sigan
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
  una credencial y guarda su contraseña en el Secret `dci-<instancia>-identity`, que
  entrega la contraseña mediante `DC_NATS_IDENTITY_PASSWORD` solo a `user-management`. El bróker recibe una cuenta `IDENTITY` aparte, a la que solo esa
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
- **Cada credencial del bróker tiene sus propios permisos.** Hasta ahora todos los servicios entraban
  al bróker de mensajes con una sola credencial compartida, de modo que cualquier pod podía presentar,
  y cualquier fuga de su configuración exponía la credencial de todos. Con la autenticación activa, `dcctl upgrade` crea credenciales para las áreas que usan el bróker, para administración y para reproducción. Cada una tiene su Secret `dci-<instancia>-nats-<principal>`. `mcp`, `ai-inference` y `automation` no necesitan credencial del bróker. La reproducción usa `event-replay` y `event-replay-resolver`. Cada credencial queda limitada a lo que usa: los streams en los que escribe, los consumidores
  con los que lee (con nombre exacto, así que un área no puede reescribir, tomar mensajes de ni
  confirmar los de otra), los buckets clave-valor que abre y
  sus propios subjects de respuesta. Una credencial ya no puede publicar en los streams de otra área,
  escribir en la caché de otra ni suscribirse a las respuestas de otra. Los permisos se generan a
  partir de las mismas declaraciones contra las que se comprueban los servicios, así que no pueden
  quedar por detrás de lo que un servicio hace. La credencial compartida sigue en su sitio junto a
  las nuevas durante esta actualización, con los permisos que siempre tuvo, de modo que los servicios que aún no se han
  reiniciado siguen conectándose. Mientras la credencial compartida siga en la configuración, cualquier pod que la lea puede usarla. **Un servicio comprometido aún puede usarla.** Vuelve a ejecutar `dcctl upgrade` sin `--skip-infrastructure`. La ejecución anterior debe haber terminado en `Ready`, ya deben existir todos los Secrets y usuarios del bróker y la versión desplegada debe incluir el Job de administración del bróker. Solo entonces se elimina la credencial compartida del bróker y de la configuración de la instancia, con un reinicio más del bróker, y su
  resumen final indica qué fase se ejecutó (o por qué no retiró la credencial). Una instancia nueva nunca tiene una credencial
  compartida. Una vez retirada, no se admite volver a una versión anterior: ejecuta de nuevo el `dcctl upgrade` más reciente. Dos permisos son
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
  crea lo que falta, restablece los subjects, la ventana de duplicados y la política de descarte, comprueba que sea seguro reducir los límites y aumenta el número de réplicas si hace falta. Para el único stream de captura que una versión anterior creó con otra
  retención, espera a que su lector lo vacíe antes de recrearlo como se declara. Esa espera puede tardar unos
  minutos. Cada servicio comprueba que los streams y buckets que abre coincidan con lo
  que declara su versión, y se niega a arrancar, indicando el stream y en qué difiere, cuando falta alguno o es
  incorrecto. Si el job falla, la actualización falla antes de que se actualice ningún servicio, y `dcctl upgrade`
  muestra el log del job; los servicios de la versión anterior siguen funcionando. `dcctl broker reconcile
  <instancia>` ejecuta de nuevo el mismo job, que es también la forma de recuperar un stream o bucket borrado a mano.
  Las credenciales de área tienen permisos de gestión limitados. event-sources gestiona los almacenes MQTT del bróker. user-management puede borrar los antiguos buckets de inicio de sesión y gestiona los nuevos en la cuenta exclusiva.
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
  Los eventos esperan en `resolved-events`. Si detecta una interrupción del almacén, el servicio deja los eventos sin confirmar hasta que el almacén responda. Otros errores recuperables siguen sujetos a un límite de entregas.
- **Los dos pueden reiniciarse a la vez.** Se aplican juntos, y la actualización espera a que
  ambos estén sanos antes de mover los servicios.

Una versión que cambie la imagen del almacén de eventos llega ahora por este paso a las
instancias existentes: sus instancias se reinician con ella. Las notas de una versión así dicen
qué más necesita.

#### Se reparte el liderazgo del broker {#upgrade-broker-leadership}

Reiniciar de forma gradual los servidores del broker deja al reiniciado en último lugar sin liderar ningún stream
ni consumidor, mientras los demás lideran todo; con una carga medida, eso casi duplicó la latencia de confirmación
de publicación. Tras actualizar los servicios, `dcctl` compara los identificadores de los pods del bróker con los que leyó al principio. Si no coinciden o no puede compararlos, pide a cada líder de stream o consumidor apto para el cambio
que ceda el liderazgo a una réplica al día. Indica cuántos lidera cada servidor
antes y después. Los movimientos se hacen de uno en uno, y cada uno espera a que el nuevo líder esté al día antes del siguiente. El paso está acotado y es de mejor esfuerzo: si no puede terminar, avisa y la actualización sigue
siendo correcta.
Los streams con datos de dispositivo ya confirmados al dispositivo no se reequilibran deliberadamente nunca: los streams MQTT del broker, el stream de captura de dispositivos y todo stream en el que escribe un servicio de ingesta. Un cambio de líder en ellos ha perdido mensajes que se habían dicho seguros a los dispositivos, así que ninguna ganancia de latencia lo compensa y no hay opción para incluirlos. La carga puede seguir desequilibrada incluso tras reiniciar el bróker. `dcctl broker rebalance "<instance>"` ejecuta el mismo paso a demanda, para un broker reiniciado de otro modo.
Antes de equilibrar, `dcctl` intenta que el líder de resolved-events quede en un servidor distinto de los que lideran la captura de dispositivos, la entrada y `$MQTT_msgs`. El equilibrado por sí solo podría dejarlos juntos. El resumen termina indicando dónde se lideran esos streams: el de eventos resueltos aparece como "separated"; como "SHARED" cuando ninguna réplica al día está en un servidor libre (menos servidores que streams de este tipo, un servidor libre que no tiene réplica de él, como con cinco servidores y tres réplicas, o réplicas retrasadas); y como "NOT CONFIRMED" cuando el movimiento falló o se omitió. Los líderes de captura, entrada y `$MQTT_msgs` no se mueven durante el equilibrado. El resumen indica si comparten servidor. Pueden seguir compartiéndolo después del siguiente reinicio del bróker.

### Qué más comprueba una actualización {#upgrade-checks}

Dos cosas viajan con ella, porque un cambio de versión es lo que le ocurre de forma fiable a
una instancia en funcionamiento, y un calendario no.

**El certificado del bróker.** El bróker de mensajería sirve un certificado válido durante un
año, emitido por una autoridad que `dcctl` acuña en el arranque inicial y conserva en el
clúster. Una actualización vuelve a emitir ese certificado cuando está dentro de sus últimos 30
días o si deja de cubrir algún nombre entre brókeres o el host MQTT externo (`--mqtt-host`). Si amplías la instancia o añades ese host, el certificado puede seguir en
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
certificado reemitido en el clúster. Al recrear la instancia se generan una autoridad y un certificado nuevos. Si falta un host MQTT necesario en el certificado y no está disponible la autoridad firmante, la actualización se detiene. Restaura la autoridad firmante o desactiva el acceso externo a MQTT con `--mqtt-exposure none` y vuelve a intentarlo.

**La custodia de la clave raíz.** Tras una actualización de versión correcta, `dcctl` compara la huella del archivo de custodia con la de la clave en uso. Puede hacerlo **sin contraseña** porque la huella está en la cabecera. Proporciona la contraseña para comprobar que el archivo se abre y recupera esa clave.

| Qué encuentra | Qué hace |
|---|---|
| La huella coincide | Conserva el archivo e indica si verificó la clave, faltaba la contraseña o falló la apertura. Si falla, comprueba la contraseña o aparta el archivo y repite con `--escrow-passphrase-file` |
| La huella corresponde a una clave **distinta** | Avisa con claridad. Lo más habitual es que pertenezca a una instancia anterior con el mismo nombre, y restaurar desde él recuperaría un clúster incapaz de leer sus propios secretos |
| No hay artefacto | Escribe uno si pasaste `--escrow-passphrase-file` (o fijaste `DCCTL_ESCROW_PASSPHRASE`). Si no, avisa de que la única copia de la clave raíz está dentro del clúster |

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
Para seguir atendiendo solicitudes durante una actualización progresiva, usa `replicas: 2` o más en las áreas que lo admitan. Incluso con una réplica, la estrategia predeterminada `RollingUpdate` inicia el reemplazo antes de detener el pod anterior. Prevé una interrupción si el antiguo se detiene primero. Fija el número globalmente con `--set replicas=2`, o
`functionalAreas.<area>.replicas`. Las cuatro áreas de un solo pod mencionadas arriba son la excepción:
`mcp`, `sparkplug-ingest` y `lwm2m-ingest` rechazan más de una réplica con cualquier estrategia, y
`event-processing` admite réplicas adicionales solo como reservas en caliente, con `strategy: RollingUpdate`
configurada a su lado. De lo contrario, el chart rechaza el renderizado y explica por qué. Si usas el ajuste global, configura por separado cada área habilitada que exige una sola réplica. Por defecto, `podDisruptionBudget.enabled` añade un `PodDisruptionBudget` a las áreas con varias réplicas. Su valor predeterminado `maxUnavailable: 1` limita las expulsiones voluntarias al vaciar un nodo.

Los techos de tasa los aplica cada réplica por separado, de modo que dos réplicas de `event-sources`,
`outbound-connectors` o `ai-inference` pueden admitir hasta el doble del techo de un inquilino. Consulte
[Gobernanza](../concepts/governance.md#per-replica).
:::

### El formato de los eventos en el bróker {#event-wire-format}

Un evento suele pasar por `inbound-events` tal como se recibe y por `resolved-events` una vez asociado a su dispositivo. La captura MQTT del bróker añade antes `device-events-capture`.
`infrastructure.messaging.wireFormat` en la configuración de la instancia define cómo se codifican
esos mensajes:

| Valor | Codificación |
| --- | --- |
| `compact` | **El valor por defecto desde `v0.24.0`.** Cada instante como un recuento de nanosegundos y el sello de cada credencial de dispositivo en binario. Alrededor de un tercio más pequeño por mensaje, lo que significa menos disco, red y retención del bróker por evento. |
| `legacy` | Cada instante como texto y cada sello en su forma de texto, byte a byte lo que escribían `v0.22.0` y anteriores. `v0.23.0` lo escribe por defecto. |

Una cadena vacía selecciona `compact`. Cualquier valor desconocido, incluido `Compact`, se rechaza: el servicio no arranca y el registro indica la clave. Configúralo en la configuración montada, junto al [nivel de registro](./observability.md#el-nivel-de-registro). El archivo de valores de `dcctl` acepta los ajustes de los sobres pero excluye `wireFormat`.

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
`instance.config.infrastructure.messaging.envelopes`; consulta [Ajustar una instancia](./tuning-an-instance.md).
Leer no es un interruptor: desde `v1.1.0` todos los servicios leen sobres y mensajes de un solo
evento por igual, sean cuales sean los valores; los valores solo deciden si un servicio los
escribe. Todas las reglas siguientes valen para cualquiera de los dos y para ambos.

- **Cuándo es seguro activarlo.** Cuando todos los pods de la instancia ejecutan `v1.1.0` o
  posterior, y no antes. Un pod de una versión anterior no puede leer un sobre y lo aparta como
  fallido, y los eventos que contiene se pierden para ese pod. Actualiza primero, espera a que todos
  los pods estén en la nueva versión y activa el ajuste.
- **Qué hace el motor de detección con un duplicado.** En casos raros, como una confirmación
  perdida durante un reintento, un evento llega dos veces al flujo. El almacenamiento de eventos y
  el estado de los dispositivos ya lo absorben. Con cualquiera de los dos ajustes activo, el motor de detección recuerda los eventos unos diez minutos según el reloj del bróker (el intervalo de reentrega de la plataforma). Omite las copias y las cuenta en `devicechain_eventprocessing_detect_duplicate_events_skipped_total`. Una tasa sostenida por encima de cero indica que siguen llegando duplicados. Revisa los reintentos y las reentregas antes de concluir que se almacenaron dos veces. Con ambos ajustes desactivados, el motor no guarda esa memoria.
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
  tráfico; se informa en `devicechain_eventprocessing_detect_guard_prime_seconds` y `devicechain_eventprocessing_detect_guard_prime_events_total`, y
  `devicechain_eventprocessing_detect_guard_prime_partial_total` cuenta las veces que el flujo ya no llegaba tan atrás.
- **Qué queda fuera.** Cada repetición renueva el tiempo que el motor recuerda el evento. Si la entrada caduca o la caché la descarta por falta de espacio, una copia posterior puede contar dos veces en una regla de conteo o de ventana. Puede ocurrir al volver a crear un consumidor de entrada que lee desde el principio.
- **Cómo desactivarlo.** Pon ambos ajustes en `false` para desactivar la detección de duplicados. Los sobres que ya están en los flujos permanecen hasta que caducan o se consumen, y se siguen leyendo.
- **Pasar a una versión anterior a `v1.1.0`.** `dcctl upgrade` rechaza las bajadas de versión. También comprueba los sobres al pasar de una versión que los lee a un destino anterior a `v1.1.0` o desconocido. Omite esta comprobación si la etiqueta es la misma. Si activas cualquiera de los ajustes, `dcctl` lo registra. Al desactivar ambos, registra la última posición de cada flujo. La comprobación impide continuar si algún ajuste sigue activo, si no puede inspeccionar los flujos o si encuentra un sobre en el mensaje más antiguo o en los 256 más recientes de cualquiera de los dos. La muestra puede pasar por alto sobres intermedios, incluso los escritos fuera de `dcctl`. Tras un uso registrado, también bloquean el cambio las posiciones ausentes o ilegibles y los mensajes que quedan en esas posiciones o antes. Vuelve a ejecutar `dcctl upgrade` en la versión actual para registrar las posiciones que faltan. Deja que se vacíen ambos flujos o espera a que venza el plazo de retención. `--allow-envelope-downgrade` solo omite la comprobación de sobres y muestra una advertencia. **Un servicio anterior marca el sobre como fallido y pierde los eventos que contiene.**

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

Ahora `dcctl` guarda su estado local en `~/.devicechain/instances/<instance>/`. Las versiones anteriores lo guardaban en `~/.devicechain/<instance>/`, que el nuevo `dcctl` no lee, no lista ni elimina, de modo que `destroy` deduce el clúster a partir del nombre de la instancia y necesita `--without-state`. Cuando la instancia ya no exista, comprueba la ruta exacta y elimina ese directorio antiguo (`rm -rf ~/.devicechain/"<instance>"`; contiene el estado de la infraestructura en texto claro) y no toques `~/.devicechain/escrow/`. Allí se guarda por defecto `<instance>-rootkey.escrow`. Conserva también cualquier archivo de custodia que hayas guardado en otra ruta. La clave raíz sigue abriendo las copias de seguridad de la base de datos de esa instancia ([Recuperación ante desastres](./disaster-recovery.md#after-destroy)).

:::caution Exporte primero: recrear descarta sus datos
La [protección de destrucción](#data-durability) protege las bases de datos frente a una
operación corriente de `helm`, no frente a un `dcctl destroy` deliberado. Si la instancia
contiene telemetría, definiciones de dispositivos o paneles que le importan, vuélquelos antes
de empezar.
:::

Cuando tu versión registre una declaración, sigue los [pasos de actualización](#rolling-upgrades), incluidas las [comprobaciones y la pausa de v1.18 a v2.0](#v200-before-upgrade).

## Versiones recientes {#recent-releases}

Las tres líneas de versiones más recientes se documentan completas, de la más nueva a la más antigua. Dentro de una línea, las notas de una versión de parche van antes que las de la versión que corrige.

### v2.2.0 — planos de edificios, pruebas de intenciones de resultado y reglas de alarma reutilizables {#v220-upgrade}

#### Antes de actualizar a v2.2.0 {#v220-before-upgrade}

- **Las propuestas de los agentes sobre alarmas (vista previa) deben enviarse de nuevo.** Una propuesta para reconocer o borrar una alarma ahora identifica la activación exacta que se revisó. Si la alarma cambia antes de la aprobación final (se activa de nuevo, se reconoce o se borra, u otra regla también la activa o deja de activarla), la propuesta se rechaza y no se cambia ninguna alarma. Las propuestas que estaban pendientes antes de la actualización no identifican una activación, así que se rechazan al aprobarlas: pide al agente que las revise y las envíe de nuevo después de la actualización. Pausa las aprobaciones de propuestas sobre alarmas hasta que termine la actualización.
- **Haz una copia de seguridad de las dos bases de datos, del archivo de custodia de la clave raíz y de tu archivo de valores.** Si tu instancia es anterior a v2.1.0, sigue primero los [pasos para llegar a v2.1.0](#v210-before-upgrade). Con el `dcctl` de v2.2, ejecuta [`dcctl install` una vez por clúster](#rolling-upgrades) con los ajustes originales. Después ejecuta `dcctl upgrade` para cada instancia. La actualización es progresiva: no hace falta una pausa planificada.
- **Algunas solicitudes pueden fallar una vez mientras conviven pods v2.1 y v2.2.** v2.2 añade columnas a tablas existentes. En cada una de sus conexiones a la base de datos, un pod v2.1 puede fallar la primera vez que repite una consulta sobre una de esas tablas, con `cached plan must not change result type` (SQLSTATE `0A000`), y después funciona con normalidad. Puede afectar a:
  - fijar o eliminar un atributo compartido que el perfil del dispositivo declara como configuración (`setEntityAttribute`, por ejemplo): el cambio no se guarda;
  - leer la configuración de un dispositivo o sus revisiones (`deviceConfiguration`, `deviceConfigurationRevisions`);
  - leer o publicar un perfil de dispositivo (`deviceProfiles`, `publishDeviceProfile`);
  - leer la última ubicación de un dispositivo (`latestLocation`, `latestLocations`).

  No se pierden datos guardados: repite la solicitud.
- **Etiquetas del contador de duplicados.** Con los sobres de eventos activados, `jetstream_publish_duplicates_total` cuenta ahora un sobre duplicado bajo el `writer` que lo inició, `capture` o `resolution`. Antes, algunos duplicados de `capture` se contaban bajo `resolution`. Revisa los paneles o alertas que seleccionen una de estas etiquetas. Mientras conviven pods antiguos y nuevos aparecen las dos formas de contar.
- **Consola del proveedor (vista previa).** Usa `dcctl fleet-manager provider upgrade` de v2.2.0 para actualizar desde v2.1.0. Ambas bases de datos deben tener exactamente las migraciones y los permisos de ejecución de v2.1.0. El inicio de sesión se suspende durante la actualización. Si usas v2.0.0, actualiza primero a v2.1.0 con el `dcctl` de esa versión.
- **Espera a que todos los pods ejecuten v2.2 antes de activar cualquier función nueva en vista previa.** Conserva los ajustes que ya tienes en el [archivo de valores](./tuning-an-instance.md#changing) cuando ejecutes `dcctl upgrade --values`.
- **[Zonas 3D](./tuning-an-instance.md#tunable).** Espera a que todos los pods ejecuten v2.2 y todas las herramientas de recuperación admitan zonas 3D. Después activa `zones3dPreview.enabled` en una actualización aparte.
- **[Configuración a través de una pasarela](./tuning-an-instance.md#tunable).** Actualiza a v2.2 los agentes de borde que participen. Comprueba que cada servidor del broker que guarde una réplica tenga 128 MiB libres (16 MiB con `--compact`). Activa `gatewayConfigPreview.enabled` en una actualización aparte. Después configura `childConfiguration` en los agentes y reinícialos. Si actualizaste con `--skip-infrastructure`, ejecuta antes una actualización sin esa opción para que el broker tenga los permisos necesarios.
- **[Promedios por intervalo](../user-guide/calculated-metrics.md#time-window-averages).** Reserva hasta 1 GiB adicional en el disco del broker de mensajes. Activa `liveAveragesPreview.enabled` en una actualización aparte. `dcctl upgrade` comprueba que todos los pods ejecuten v2.2 y que el broker tenga espacio.
- **[Paquetes de automatización](../user-guide/setting-up-a-solution.md#import).** Cuando termine el despliegue, pon `automationPackagesPreview.enabled` en `true`.
- **[Intenciones de resultado](./automation-area.md#enable).** Activa el área de automatización si hace falta: solo el perfil `full` la instala, y `dcctl enable-area` la añade. Espera a que todos los pods de automation y device-management ejecuten v2.2. Activa primero `intentExecutionPreview.enabled` y luego `outcomeIntentsPreview.enabled` en otra actualización. Cada inquilino debe [permitir la revisión](../guides/intents.md#intent-promotion-review). En esta versión solo puedes probar y revisar estas intenciones.
- **[Planos de edificios](../user-guide/buildings.md#enable).** Prepara el almacén de objetos de la instancia para las imágenes de las plantas. En una actualización aparte, activa a la vez `fleetSnapshotScalePreview.enabled` y `buildingsPreview.enabled`. Espera a que se sustituyan todos los pods de device-management.
  - Usa el `dcctl` de v2.2 para las restauraciones. Activa `buildingsPreview.v2Writes` para varias plantas solo cuando todos los lectores y las herramientas de recuperación puedan leer esos planos. Después activa `buildingsPreview.v3Writes` para los equipos. Haz cada paso en una actualización aparte. Para las alarmas de sala, activa primero `zones3dPreview.enabled` para las zonas 3D y después `buildingsPreview.roomFences`.
  - **[Haz una copia aparte de las imágenes de las plantas](./disaster-recovery.md#object-store-backup).** Pausa la edición de edificios antes de copiar la base de datos. Después copia el almacén de objetos. Reanuda la edición cuando termine la copia.
  - Desactiva `roomFences` antes de desactivar `v3Writes` o las zonas 3D, o a la vez. Las alarmas de sala existentes siguen funcionando. Si desactivas `v3Writes`, aún puedes ver los planos publicados con equipos, pero no puedes guardar ni publicar planos con equipos. Si desactivas `buildingsPreview.enabled`, los planos se ocultan sin borrarse. Para detener una alarma de sala, quita la geocerca de la regla y publica el perfil. Si desactivas `v2Writes`, se bloquean las nuevas escrituras de varias plantas y los planos guardados se pueden seguir leyendo.

#### Novedades de v2.2.0 {#v220-whats-new}

- **Paquetes de automatización (vista previa).** `exportAutomationPackage` escribe en un archivo las reglas de alarma de un perfil de dispositivo publicado, `planAutomationPackage` muestra qué añadiría ese archivo a otro perfil, con resultados probados para cada alarma que nada bloquee, y `applyAutomationPackageRule` añade una regla revisada al borrador de ese perfil. El perfil debe exigir aprobación, y aprobar y publicar el borrador siguen siendo pasos separados. Desactivado de forma predeterminada: cuando todos los pods ejecuten esta versión, establece `automationPackagesPreview.enabled` en `true`.
- **Exportar e importar reglas de alarma en la consola (vista previa).** Donde los paquetes de automatización están activados, cada versión publicada de un perfil ofrece **Exportar reglas de alarma** y **Configurar una solución** ofrece **Importar desde un archivo**: haz corresponder las lecturas, mira qué haría cada regla aquí junto a las reglas que ya tienes y añade al borrador una regla cada vez. Consulta [Importa reglas de alarma desde un archivo](../user-guide/setting-up-a-solution.md#import).
- **Promedios en una ventana de tiempo en las métricas calculadas (vista previa).** Una fórmula puede promediar un número medido durante el último minuto o hasta las últimas 24 horas, como en `window.avg(temp, "15m")`. **Promedio en el tiempo…** la escribe por ti en el editor de fórmulas, y allí puedes probarla con las lecturas almacenadas de un dispositivo. En la API, `windowEstimate` explica esos valores y `historyOnly` marca una métrica que se puede probar pero no publicar.

  **La publicación está desactivada por defecto.** Hasta que el operador active `liveAveragesPreview.enabled`, un perfil así solo se puede guardar como borrador, y `dcctl product apply` rechaza publicarlo antes de escribir nada; `--no-publish` guarda el borrador. Con el ajuste activado, una lectura válida y a tiempo da un promedio nuevo si la ventana está completa. Una lectura tardía dentro de la ventana puede influir en promedios posteriores. Se ignoran las lecturas anteriores a la ventana. Los promedios almacenados se conservan. Si un límite desplaza una lectura, los promedios se suspenden hasta que salga de la ventana. Las alarmas lo usan de inmediato; los gráficos, el historial y los últimos valores pueden ir unos 10 segundos por detrás. Una ventana contiene como máximo 1024 lecturas, y el editor de fórmulas muestra los límites y lo que usa tu inquilino. Las vistas previas de reglas y las revisiones de cambios también calculan promedios de ventana a partir del historial.
- **En v2.2 puedes escribir, probar y revisar intenciones de resultado (vista previa), pero ninguna puede controlar equipos todavía.** Una intención de resultado fija un rango objetivo para una lectura de un dispositivo. La prueba muestra cómo cambiaría un ajuste en pequeños pasos para mantener la lectura en ese rango. Incluso después de la aprobación, la plataforma rechaza todos los intentos de inicio.
  - **Límites del equipo.** Quien mantiene el perfil de dispositivo define el rango, el tamaño del paso y los tiempos de espera del ajuste. Al publicar, el sistema comprueba los límites con las métricas y las claves de configuración del perfil y los fija para esa versión. Los archivos de `dcctl product` incluyen los límites. En la Consola los defines en la pestaña **Límites de resultado**; al guardar solo cambias el borrador. Con la vista previa desactivada puedes seguir leyendo los límites guardados, y la pestaña explica por qué no puedes guardar. Declarar límites no da permiso para cambiar el dispositivo.
  - **Lecturas de la prueba.** Al publicar, comienza una prueba que no cambia nada en el dispositivo. Solo cuentan las lecturas que el dispositivo envía en su propio nombre con su inicio de sesión, certificado o credencial. Se excluyen las que llegan por una pasarela, una integración, Sparkplug o LwM2M. Si sustituyes la unidad física, también se excluyen las lecturas enviadas con un inicio de sesión MQTT normal.
  - **Operar → Intenciones** muestra las intenciones publicadas, su estado y el progreso de cada prueba. Para crear una, elige un dispositivo y un rango objetivo. Necesitas un perfil publicado con límites de resultado, un grupo publicado que solo contenga ese dispositivo y una configuración actual del dispositivo que incluya el ajuste. La Consola completa la regla con los límites del perfil y muestra el resultado de la comprobación antes de que publiques.
  - Abre una intención para ver sus límites, sus versiones, las decisiones de la prueba y sus motivos. La página indica qué le falta a la prueba. Desde ahí puedes pedir una revisión o retirar la intención.
  - **Revisión.** La revisión está desactivada por defecto en cada inquilino. Para activarla, alguien con `intent:actuation-policy` en todo el inquilino llama a `setIntentActuationPolicy(enabled: true)`. Consulta [Revisar una intención publicada](../guides/intents.md#intent-promotion-review). Tras 24 horas con suficientes datos, puedes pedir una revisión si tienes `intent:write` y `device:read` en todo el inquilino.
  - **Bandeja de aprobaciones.** Revisores independientes aprueban o rechazan la solicitud con los datos guardados cuando pediste la revisión. Necesitan `intent:read`, `device:read`, `device:write`, `fleet:operate` y haber verificado hace poco un segundo factor. Quien tenga `intent:write` en todo el inquilino puede retirar la revisión en cualquier momento, incluso con la vista previa desactivada. Si al retirarla recibes `WITHDRAWAL_UNCONFIRMED`, automation ya ha retirado la revisión: repite la retirada para obtener la confirmación de device-management.
- **Planos de edificios (vista previa).** **Organización → Áreas → Edificios** muestra las plantas de un edificio como dibujo con tus dispositivos, sus lecturas y sus alarmas activas. Dibujas las salas sobre un PNG o JPEG de la planta, publicas el plano por versiones, copias una versión anterior al borrador y colocas dispositivos en el plano. Además del plano en 2D hay dos vistas en 3D: todas las plantas apiladas o el edificio con sus paredes. Los miembros limitados a algunos clientes pueden abrir un edificio por su dirección y solo ven sus propias salas y dispositivos. Un edificio que se ha publicado no se puede eliminar. Un plano publicado también puede mostrar bombas, ventiladores, válvulas, tanques y tuberías con el estado que indican sus lecturas, en todas las vistas; `publishedBuilding` los devuelve como `equipment` y `pipes`. Para ver dónde están necesitas el permiso para consultar las posiciones de instalación, y guardar planos con equipos tiene su propio interruptor, desactivado por defecto. La función está desactivada hasta que un operador activa `buildingsPreview.enabled` y `fleetSnapshotScalePreview.enabled` en una actualización independiente; para tener varias plantas hace falta también `buildingsPreview.v2Writes`. Consulta [Edificios](../user-guide/buildings.md).
  - **Un edificio en un panel (vista previa).** El nuevo widget **Edificio** muestra las salas de un edificio con sus dispositivos, lecturas y alarmas. El panel guarda solo un título y el ID del edificio, y cada persona ve solo las salas y los dispositivos que puede ver. Muestra el estado actual, y un panel que lo contiene no puede tener un enlace público. Consulta [Un edificio en un panel](../user-guide/buildings.md#dashboard).
  - **Posiciones enviadas dentro de un edificio (vista previa).** `buildingReportedPositions` sitúa la última posición enviada por hasta 100 dispositivos en las salas que puede ver quien consulta. Solo se indica la planta cuando la posición incluye `elevation` y `verticalAccuracy` y ese margen cabe dentro de la planta.
  - **El margen de error de la altura enviada.** Un evento `Location` ya puede incluir `verticalAccuracy`, el margen de error de `elevation` en metros. `latestLocations` lo devuelve; el historial de ubicaciones no lo guarda. Es un string de 0 a 99999999; cualquier otro valor cuenta como no enviado, y la posición se guarda como antes. Consulta [Location](../guides/connecting-a-device.md#location).
  - **Alarmas para una sala (vista previa).** Una regla de detección puede generar una alarma cuando un dispositivo entra en una sala de un plano de edificio publicado o sale de ella. En el editor del edificio, elige **Usar en reglas** junto a una sala; la sala recibe una geocerca que sigue al plano, y un plano que cambia una sala así solo se publica cuando una persona ha confirmado la nueva forma. Está desactivado por defecto: un operador activa `buildingsPreview.roomFences`, que también necesita `buildingsPreview.v3Writes` y `zones3dPreview.enabled`, en una actualización independiente cuando todos los pods ejecuten esta versión. Consulta [Alarmas para una sala](../user-guide/buildings.md#room-alarms).
  - **Geocercas de sala (vista previa).** Con los planos de edificios activos, puedes listar, revisar y retirar las geocercas de sala existentes aunque desactives las geocercas de sala o las zonas 3D, y retirarlas aunque desactives los planos con equipos. Quienes pueden leer los edificios de todo el inquilino ven el edificio, la sala y la planta en la geocerca.
- **Dibujar zonas 3D en la consola (vista previa, desactivada por defecto).** Tras actualizar todos los pods y las herramientas de recuperación, activa `zones3dPreview.enabled` en una actualización aparte. Dibuja un prisma o corredor solo para alarmas en metros locales o escribe las coordenadas, con una altura para cada punto de paso. Para guardar, una persona con `device:write` y `location:read` en todo el tenant revisa la forma que se guardará y la confirma con un segundo factor reciente. Otros clientes pueden usar `reviewZone`. Al desactivar la función se conservan la evaluación, el historial y la opción de eliminar zonas.
- **Cuadrícula local de permanencia y mapa de calor (vista previa).** Los miembros con acceso a todo el tenant y `location:read` pueden consultar `localDwellGrid` para hasta ocho dispositivos durante un máximo de 24 horas. Muestra los segundos estimados por celda sumados entre dispositivos dentro de un rango de altura, la cobertura y el tiempo excluido por motivo. La página de geocercas muestra el mapa de calor cuando se activa `zones3dPreview.enabled` (desactivado por defecto). La tabla solo incluye las celdas con tiempo contabilizado.
- **Configuración a través de una pasarela de borde (vista previa).** Un dispositivo situado detrás de una pasarela de borde puede recibir su configuración, e informar sobre ella, a través de esa pasarela. Está desactivada de forma predeterminada; para activarla, consulta [antes de actualizar](#v220-before-upgrade). Si vuelves a desactivar `childConfiguration` en un agente, los informes de sus dispositivos siguen esperando allí: nueve por dispositivo y 576 en total como máximo; y se descartan primero los más antiguos. Cuando se vuelve a activar, el agente lee el resto, pero descarta un estado que ya no corresponde a una entrega que conserve, por ejemplo uno publicado después de que esa entrega caducara. Tras una interrupción larga, haz que cada dispositivo envíe `sync` de nuevo e informe del estado de la revisión actual.
  - **Almacenamiento de JetStream para la configuración a través de una pasarela.** `gatewayConfigPreview.enabled` añade el flujo `gateway-desired`, que reserva por réplica el espacio de un flujo Cold (128 MiB por defecto, 16 MiB con `--compact`). Mientras el ajuste está desactivado, el flujo no se crea y el broker no necesita más almacenamiento que en v2.1. Antes de activarlo, comprueba el tamaño del volumen del broker. Con 10 000 eventos/s y un margen de 15 minutos, el mínimo pasa de 22Gi a 23Gi, o de 25Gi a 26Gi con MQTT en modo de cierre ante fallos. Si lo desactivas de nuevo, el flujo y su reserva permanecen.
- **Dos puntos de entrada de npm (vista previa).** `@devicechain/widgets/scada` convierte una lectura en el estado de un símbolo de proceso, con las mismas reglas que el widget de los paneles. `@devicechain/widget-sdk/thresholds` encuentra la banda de severidad de un valor. Ninguno necesita React. Consulta [Paquetes npm](../reference/npm-packages.md).
- **Todos los widgets del menú «Añadir widget» se alcanzan con el ratón.** En el editor de paneles el menú sobrepasaba el borde inferior de la pantalla y no se podía desplazar. Ahora permanece dentro de la pantalla y se desplaza con la rueda del ratón o con el dedo. Los demás menús largos de la consola hacen lo mismo.
- **Los enlaces a paneles se abren tras el inicio de sesión único.** En la aplicación de paneles, el enlace a un panel mostraba un error «unauthenticated» si llegabas mediante el inicio de sesión único, y tenías que cargar el panel a mano. Ahora se abre directamente.
- **Las tarjetas de valor muestran el número completo en un teléfono.** Con encabezados automáticos, una tarjeta de poca altura puede ocultar el subtítulo del dispositivo para dejar espacio al número y su unidad, incluso en un ordenador. El selector de dispositivos de un panel ya no aparece cortado por abajo.
- **Los nombres largos y las listas largas ya no dejan contenido fuera de tu alcance en los paneles.** En una tabla de alarmas agrupada por tipo de dispositivo, cuando hay muchas pestañas ahora se desplazan dentro de su franja y las alarmas siguen en pantalla. En una tabla de flota, un nombre de dispositivo muy largo se ajusta en varias líneas en lugar de tapar las lecturas. En el editor de paneles, una lista larga de observaciones de diseño se desplaza en lugar de ocultar la vista previa. En el visor de paneles, puedes desplazarte hasta el primer inquilino cuando perteneces a muchos.
- **Los paneles a página completa en la consola** se abren con el foco en el panel para que la ayuda emergente del primer widget permanezca cerrada. Al desplazarte hasta el final, ves la última fila encima del botón «Salir de la página completa» tanto en el ordenador como en el móvil.
- **Paneles de demostración.** Ejecuta `dcctl sim run campus` en una demo de `campuspulse` llamada `campus` para ver cómo se reparte el agua de la tubería principal entre ocho edificios en un diagrama de flujo y comparar su caudal medio a lo largo del día en un mapa de calor. Ejecuta `dcctl sim run site --play-devices` en una demo de `sitepulse` llamada `site` para reproducir el recorrido de un camión en el nuevo panel "Haul truck".
- **La consola descarta lo que mostraba cuando cambia la persona o cambian sus permisos.** Cuando cierras
  la sesión en una pestaña del navegador, o cuando otra persona inicia sesión en ella, tus demás pestañas
  terminan su sesión de inmediato y muestran la página de inicio de sesión. Cuando cambian tus roles, tus
  permisos o los clientes que puedes ver, la página se vuelve a leer con los permisos nuevos y se pierde lo
  que no hayas guardado en ella. Una renovación normal de la sesión conserva tu página y tu trabajo sin
  guardar. El paquete de cliente añade `viewerKey(claims)`, para que una aplicación tuya pueda hacer lo mismo.
- **Las lecturas muestran °C en lugar del código Cel.** Una métrica puede indicar su unidad con un código estándar. Las páginas de dispositivos, las listas de alarmas, los formularios de comandos y los paneles nuevos creados desde un perfil de dispositivo muestran ahora el símbolo habitual de los códigos comunes, como °C, °F, m² y m³. Una unidad escrita a mano en un widget se queda tal cual, así que una tarjeta antigua que dice Cel cambia cuando editas su unidad.
- **Ya puedes leer y alcanzar los valores largos en la consola.** Los selectores y las listas desplegables ajustan en varias líneas los nombres e identificadores largos, en lugar de cortarlos o salirse de la pantalla del teléfono. Una confirmación larga se desplaza, de modo que sus botones también quedan a tu alcance en un ordenador. La leyenda del gráfico circular se desplaza. La paleta de búsqueda muestra el identificador completo del resultado seleccionado, y los errores, valores de atributos, selectores de grupo y valores importados largos se muestran completos en sus tablas.
- **Una lista desplegable de la consola ya no se cierra sola cuando pasas rápido de una a la siguiente.** En un equipo ocupado, elegir en una lista con búsqueda y pulsar enseguida la siguiente podía volver a cerrar la segunda. Lo mismo ocurría después de elegir en un menú o en una lista simple. Además, los menús largos dejan un pequeño margen con el borde de la pantalla.
- **Una revisión de cambios rechazada explica el motivo.** Cuando la consola no puede ejecutar una revisión de cambios con los datos introducidos, ahora muestra también el motivo que da el servidor; por ejemplo, que una ventana de comparación debe terminar al menos dos minutos antes.
- **El archivo de filas fallidas de una importación de dispositivos no contiene tokens de acceso.** Las contraseñas ya se omitían. Vuelve a añadir los tokens de acceso desde tu propia fuente antes de importar el archivo corregido.
- **Máscaras de ID en pantallas estrechas.** En un teléfono, o en una ventana estrecha, cada máscara de **Consola de administración > Configuración** muestra ahora el tipo de entidad y la máscara en líneas propias. Antes, la casilla de la máscara quedaba tan comprimida que no se veía su texto.
- **Más textos de la consola dicen «ID».** Los mensajes sobre las máscaras de ID, un nivel desconocido y un lote de comandos sin confirmar ya no llaman token al ID de un registro.
- **El formulario de geocercas que sigue abierto vuelve a partir del registro guardado.** Un valor que se devolvía a su estado anterior en la misma visita parecía no haber cambiado y no se enviaba. Esto ocurría con todos los tipos de geocerca.
- **Volver desde los cambios de una instancia en la consola del proveedor.** El enlace para volver en la página de cambios de una instancia ahora abre esa instancia. Antes te llevaba a la selección de proyecto.
- **Los agentes de borde con `uplink.retireOn: accept` envían los eventos pendientes sin atascarse.** En la v2.1, cuando la plataforma rechazaba eventos de un dispositivo porque el inquilino superaba su techo de ingesta, el agente seguía enviando a toda velocidad y volvía a ofrecer cada evento rechazado a los 30 segundos, de modo que un dispositivo muy activo podía retrasar a los demás. Ahora el agente reduce el ritmo solo para ese dispositivo y lo vuelve a aumentar a medida que se aceptan sus eventos. Además, ya no guarda los eventos completos en memoria mientras espera una respuesta. El agente vuelve a intentar el envío de los eventos rechazados. Si se llena la cola en disco, se siguen descartando primero los eventos más antiguos. No tienes que cambiar nada. Los agentes con el valor predeterminado `puback` funcionan como antes.
- **El agente de borde se recupera al liberar espacio en el disco.** Si no puede guardar eventos, desconecta a los dispositivos locales, indica un fallo de salud y cuenta los eventos que no pudo guardar. Reanuda automáticamente el envío de los eventos guardados. Los dispositivos deben volver a conectarse.
- **Respuestas más claras a las propuestas de un asistente (vista previa).** Un `propose_intent` denegado ya no indica cuántos dispositivos contiene el grupo: `targetCount` es 0. La tarjeta de revisión de una prueba avisa cuando el impacto se determina al enviar la propuesta. Consulta [Vistas](../concepts/mcp.md#views).
- **Una intención que actúa indica cuándo la detiene el interruptor de la instancia (vista previa).** Mientras las intenciones que actúan están desactivadas en la instancia, el `waitingCode` de una intención iniciada es ahora `INTENT_EXECUTION_OFF`; antes conservaba el motivo anterior. Consulta [Por qué no ocurre nada](../guides/intents.md#acting-intents-waiting).
- **La lista de eventos de un dispositivo inactivo solo lee los eventos de ese dispositivo.** Antes, la lista de un dispositivo que llevaba tiempo sin enviar nada podía leer todos los eventos más recientes del tenant y se volvía más lenta a medida que el tenant crecía. Los eventos devueltos y su orden no cambian. Las listas filtradas además por cliente, área o activo, y las que lee un miembro limitado a algunos clientes, se leen como antes. No hay cambios de esquema.
- **Envío de actualizaciones durante la limpieza de un tenant.** Si la limpieza mantiene el bloqueo necesario para enviar una actualización, la plataforma hace hasta cuatro intentos. Si el bloqueo persiste, registra una advertencia y la actualización puede esperar hasta que el dispositivo se reconecte.
- **La dirección de inicio de sesión tras una instalación incluye el puerto.** En un clúster local
  que publica HTTP o HTTPS en un puerto distinto de 80 o 443, la línea final de `dcctl bootstrap`
  mostraba una dirección sin el puerto. Ahora imprime la misma dirección que la línea Console de
  más arriba.
- **La comprobación local de CPU ahora indica lo que pide una instalación de tamaño completo.** Pide
  unas 6,4 CPU, así que `dcctl install local` sin `--compact` ahora avisa cuando Docker tiene de 4 a
  6 CPU, donde antes pasaba, porque los pods pueden quedarse en `Pending`. Docker necesita al menos
  7 CPU para la instalación de tamaño completo; con menos de 4 se rechaza, como antes. `--compact` se
  comprueba ahora contra 2 CPU.

### v2.1.0 — despliegues de firmware por etapas, una sola página de aprobaciones y paneles que responden más {#v210-upgrade}

#### Antes de actualizar a v2.1.0 {#v210-before-upgrade}

- **Actualiza desde v2.0.0 con el `dcctl` de v2.1.** Primero haz una copia de seguridad de las dos bases de datos, de la custodia de la clave raíz y de tu archivo de valores. Después ejecuta `dcctl install` una vez para el clúster y `dcctl upgrade` para cada instancia, con los ajustes con los que se instaló el clúster. Esta actualización es progresiva: no necesita la pausa planificada de la actualización a v2.0. Una instancia en v1.18 debe pasar primero a v2.0.0; `dcctl` se niega a saltarla. Consulta [Actualizaciones progresivas](#rolling-upgrades).
- **Usa las funciones nuevas cuando todos los pods ejecuten v2.1.** Los ajustes en vista previa, los despliegues de firmware por etapas o programados, los comandos a través de una pasarela y las políticas de agentes para cambios masivos necesitan la versión nueva en todas partes. Las entradas siguientes indican qué hace un pod anterior con cada una.
- **Algunas solicitudes pueden fallar una vez mientras conviven pods v2.0 y v2.1.** v2.1 añade columnas a tablas existentes. En cada una de sus conexiones a la base de datos, un pod v2.0 puede fallar la primera vez que repite una consulta sobre una de esas tablas, con `cached plan must not change result type` (SQLSTATE `0A000`) en su registro, y después funciona con normalidad. No se pierden datos: repite la solicitud. Un dispositivo que renueve su certificado en ese momento puede ser rechazado con *Not authorized*, así que comprueba que tus dispositivos lo reintentan tras esa respuesta, como deben hacer tras cualquier reinicio del broker.
- **Crea los despliegues de firmware por etapas o programados después de la actualización.** Mientras siga en marcha un pod v2.0, puede responder a un dispositivo que pregunta por su actualización sin la ventana de mantenimiento, y el dispositivo puede entonces instalar fuera de ella. Un pod v2.0 también puede mostrar un límite de dispositivos negativo en un despliegue con hora de inicio o ventana de mantenimiento. El número vuelve a ser correcto cuando desaparece el último pod v2.0.
- **Políticas de agentes que nombran cambios masivos o intenciones.** Una política de agentes que usa `tools.bulkChanges` o `tools.intents` se guarda en el formato nuevo `v1alpha2`. Publícala solo cuando la actualización haya terminado: un pod de la v2.0 no conoce el formato y desactiva las acciones de agentes en ese inquilino hasta que se reemplaza. Las políticas existentes conservan su formato y no permiten ninguno de los dos tipos.
- **Actualiza la plataforma antes que los agentes de borde.** Un agente de borde v2.1 informa de su estado a la plataforma. Una plataforma anterior no conoce el informe y registra cada uno como mensaje fallido. Si un agente tiene que ir primero, define `status.disabled` en su configuración hasta actualizar la plataforma.
- **Comandos a través de un agente de borde: termina antes la actualización.** Espera a que todos los pods de `command-delivery` ejecuten v2.1 antes de depender de los comandos a través de una pasarela: mientras siga en marcha un pod v2.0, puede tomar un comando para un dispositivo tras la pasarela, y ese comando no llega al dispositivo y termina como `TIMEOUT` con el resultado `UNKNOWN`. Si actualizaste con `--skip-infrastructure` y los servicios tienen sus propias credenciales del broker, a este le faltan todavía los permisos que necesitan estos comandos, que quedan sin respuesta. Vuelve a ejecutar la actualización sin esa opción antes de usarlos.
- **Las métricas calculadas están activadas por defecto.** Un nivel que no define **Métricas
  calculadas por perfil** (`calculatedMetricsPerProfile`) permite ahora 8 por perfil en lugar de
  ninguna. Un nivel con `0` sigue desactivado, y uno con su propio número lo conserva. No se calcula
  ni se almacena nada hasta que alguien publica un perfil con una fórmula; entonces cada métrica
  calculada almacena una medición más por cada lectura a la que se aplica, así que dimensiona el
  almacén de eventos. Para mantenerlas desactivadas, pon el valor `0` en el nivel antes de actualizar.
- **La salud de las reglas respeta `location:read`.** Cuándo y cuántas veces se disparó una regla que lee posiciones solo se muestra ahora a quien además tiene `location:read`, igual que sus alarmas y detecciones en vivo. Para los demás, `ruleHealth` devuelve null y un conteo de disparos de 0, y `message` indica que se han retenido.
- **`sslMode: verify-ca` puede comprobar ahora el nombre de host del servidor de base de datos.** Sin
  un archivo de certificado raíz para la conexión, el controlador de PostgreSQL aceptaba cualquier
  certificado de confianza pública, fuera cual fuera el nombre para el que se hubiera emitido. Ahora
  exige además que el nombre coincida con el host al que te conectas. Si usas `verify-ca` de esta forma,
  asegúrate de que el certificado del servidor incluya ese host.
- **Las exportaciones CSV tienen nombres de columna nuevos.** La exportación de la lista de dispositivos usa ahora los encabezados `ID` e `ID del tipo` en lugar de los que decían `Token`, y las exportaciones de alarmas y de un lote de comandos usan `ID` en lugar de `Token`. La importación de dispositivos acepta ambos. Ajusta los scripts que lean estos archivos por sus encabezados.
- **Las respuestas de la IA pueden ser más largas.** Esto solo importa si usas el servicio de IA. El límite predeterminado de una respuesta sube de 2048 a 8192 tokens, porque un modelo que razona antes de responder gasta en ello la misma cuota. Si tu propio servidor de modelos acepta menos, configura `functionalAreas.ai-inference.config.maxOutputTokens` en tu archivo de valores y pásalo con `dcctl upgrade --values`.
- **Permisos de la consola del proveedor.** Tras esta actualización nadie puede cambiar una instancia desde la consola hasta que concedas `management:authorize`, `operations:request` y `operations:approve`. Una solicitud a `POST /instances/{id}/operations` requiere ahora `operations:request` en lugar de `adoption:plan`.
- **Permisos de base de datos de un proveedor de flota que gestionas tú.** Esta versión añade tablas a la base de datos Fleet, para los cambios solicitados en la consola y para el uso recopilado. `dcctl` aplica sus permisos a un proveedor que haya instalado. Si gestionas tú mismo los usuarios de la base de datos, sigue este orden: ejecuta las migraciones, aplica los permisos nuevos y solo entonces inicia la nueva API y la nueva consola del proveedor. Sin los permisos, la versión nueva no arranca. Tómalos de las [instrucciones del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). Un observador de clústeres independiente con su propio usuario necesita los permisos de las [notas de configuración del proveedor](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider). Un usuario de base de datos del proveedor que no es propietario de las tablas necesita también la clave de adopción de cada proyecto que gestiona.
- **Permiso para leer el uso recopilado.** La actualización no concede a nadie el nuevo permiso `usage:read`, tampoco a los administradores que el proveedor ya tiene. Solo el primer administrador de un proveedor recién instalado lo recibe de forma predeterminada. Para concederlo, usa [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant) con `--permission usage:read`. Una cuenta integrada necesita además su encarnación actual, que muestra `dcctl fleet-manager provider resolve`. [Uso de todas las instancias](./kubernetes-operator.md#provider-usage) enumera las opciones que necesitan ambos comandos.

#### Novedades de v2.1.0 {#v210-whats-new}

- **Configura una nueva clase de dispositivo de una sola vez (vista previa).** **Configurar una solución**, en Dispositivos, parte de una plantilla (cámara frigorífica, detalle del dispositivo o vigilancia de alarmas) y crea como borradores un perfil de dispositivo, un tipo de dispositivo, alarmas y un panel. Cambias lo que no encaje, ves cada alarma probada a ambos lados de su límite y apruebas exactamente lo que se crea. Una configuración interrumpida se puede terminar más tarde sin crear nada dos veces. Si el servicio de IA está instalado y permitido para el inquilino, también puedes describir los dispositivos con tus propias palabras y la IA redacta el mismo formulario para que lo revises. Consulta [Configurar una solución](../user-guide/setting-up-a-solution.md).
- **Despliegues de firmware por etapas desde la consola, sin que un operador los active.** **Nuevo despliegue**, en la consola, ya puede actualizar primero un grupo canario y después partes cada vez mayores de los dispositivos, con una aprobación entre etapas y una pausa cuando la tasa de fallos es demasiado alta. Una cohorte de `createUpdateRollout` ya puede indicar un grupo canario con `groupToken` en lugar de enumerar sus dispositivos. El ajuste de instancia `infrastructure.updateManagement.rolloutSafety` no tiene efecto, queda obsoleto y se sigue aceptando. Consulta [Por etapas](../concepts/over-the-air-updates.md#stages).
- **Una hora de inicio y una ventana de mantenimiento para un despliegue de firmware.** Un despliegue puede esperar a una hora de inicio y trabajar solo dentro de aperturas semanales, con días festivos, en una zona horaria o en la de cada dispositivo (su atributo `timezone` o el de su área). Se definen en **Nuevo despliegue**, en la consola, o en `createUpdateRollout`. Un dispositivo que está descargando cuando la ventana se cierra termina la descarga y espera a la siguiente apertura para instalar. La asignación lleva la ventana en dos campos nuevos, `opensAt` y `closesAt`, que el dispositivo debe respetar: uno que los ignora instala en cuanto la imagen está verificada. Antes de instalar, el dispositivo pregunta con un `syncId` en su `sync` y espera la asignación que lo repite. Un dispositivo que rechaza campos desconocidos, como el dispositivo de referencia de v2.0, rechaza la actualización. Las asignaciones y los sync sin ventana no cambian. Consulta [Una hora de inicio y una ventana de mantenimiento](../concepts/over-the-air-updates.md#rollout-windows).
- **Enviar un comando a muchos dispositivos como cambio masivo (vista previa).** Consulta la vista previa, inicia, pausa, reanuda y aborta un mismo comando en hasta 10 000 dispositivos, y consulta el resultado de cada uno. Un comando con resultado desconocido nunca se vuelve a enviar, y un comando enviado no se puede revertir. Consulta [Enviar un comando a muchos dispositivos](../guides/bulk-changes.md#commands).
- **Un panel por correo electrónico, según una programación (vista previa, desactivado de forma predeterminada).** **Supervisión → Informes de paneles** envía un panel publicado a miembros del inquilino, como máximo una vez al día, por uno de sus canales SMTP. El correo abarca las tarjetas de último valor, los indicadores y los gráficos de series temporales que muestran un solo dispositivo, y nombra los widgets que deja fuera. Muestra el valor mínimo, medio y máximo de cada serie y el cambio respecto al periodo anterior, y lleva adjunto un PDF con los gráficos. La página también te envía una prueba, pausa un informe, muestra durante 90 días quién recibió cada uno y por qué alguien no, y permite que cada destinatario detenga un informe para sí mismo. Un informe se lee con los permisos que su propietario tiene en el momento del envío, y solo llega a quienes en ese momento pueden ver todo el inquilino. Para activarlo, el operador añade el inquilino a `functionalAreas.notification-management.boardReports.tenants` en el archivo de valores y ejecuta `dcctl upgrade`. Da el nuevo permiso `report:write` a quienes configuren informes; solo los roles con `*` ya lo tienen. Consulta [Informes de paneles](../user-guide/board-reports.md).
- **Informes de paneles mediante la API (vista previa).** La API de notificaciones ofrece `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery`, `testBoardReport` y `boardReportRuns`. Guardar se rechaza con `BOARD_REPORTS_DISABLED` hasta que el operador permita el inquilino. Si el servidor de correo rechaza un informe, se vuelve a intentar durante aproximadamente una hora; un informe con más de 12 horas de retraso no se envía. El PDF dibuja texto latino, griego, cirílico y chino; un informe con otros caracteres, como los árabes o los coreanos, se envía sin él y lo indica. La actualización crea un Secret nuevo, `dci-<instance>-mint-board-report`, que solo leen notification-management y user-management.
- **Un gráfico de correlación para los paneles.** El nuevo widget representa una medición frente a otra: de un dispositivo a lo largo del intervalo de tiempo, o de muchos dispositivos según sus últimas lecturas. Indica cómo se emparejaron en el tiempo los dos valores de cada punto y cuántos quedaron sin pareja, y se puede leer como tabla. Un visor de una versión anterior lo muestra como widget no compatible, y un enlace público no puede incluirlo.
- **Un mapa de calor de la flota para los paneles.** El nuevo widget dibuja una fila por dispositivo y una columna por intervalo de tiempo, coloreadas según una medición, para un ancla, un grupo de dispositivos, un tipo de dispositivo o un cliente. Muestra hasta 50 dispositivos, indica cuántos omite y se puede leer con el teclado. Un visor de una versión anterior lo muestra como widget no compatible, y un enlace público no puede incluirlo.
- **Un diagrama de flujo para los paneles.** El nuevo widget muestra a dónde fue un total durante el intervalo de tiempo: un medidor principal, los medidores que dependen de él y lo que dejan sin explicar como un flujo propio. Suma cantidades, tasas por hora o totales acumulados, marca los medidores a los que les faltan lecturas, indica cuándo las partes superan a su origen y se puede leer como tabla. Un visor de una versión anterior lo muestra como widget no compatible, y un enlace público no puede incluirlo.
- **Comparar un gráfico con días anteriores.** Un gráfico de series temporales de una medición puede sombrear el rango del valor más bajo al más alto a la misma hora en los 2 a 7 días anteriores, e indica de cuántos días procede el rango. Es una comparación, no un pronóstico, y no genera alarmas. La opción está desactivada de forma predeterminada; un enlace público y un visor de una versión anterior muestran el gráfico sin el sombreado.
- **Reproducción de recorridos en los mapas de los paneles.** Un mapa vinculado a un solo dispositivo puede dibujar el camino que siguió durante el intervalo de tiempo del panel, con un control para reproducirlo o ir a cualquier momento. El marcador se sitúa solo en posiciones que el dispositivo comunicó, y la línea se interrumpe donde estuvo en silencio. La opción está desactivada de forma predeterminada; un visor de una versión anterior muestra el mapa sin el recorrido.
- **Notas en los gráficos de los paneles (vista previa).** Ya se pueden fijar notas breves a un momento o a un intervalo de tiempo de un panel, como "bomba sustituida", para el panel completo o para un solo dispositivo. Activa **Marcar notas** en un gráfico de series temporales para dibujarlas y elige **Añadir nota** debajo del gráfico para escribir una. Consulta [notas en los gráficos](../concepts/dashboards.md#chart-notes).
- **Los marcadores de los planos muestran una lectura desde el principio.** Un marcador de un widget de imagen empieza ahora con la última lectura guardada del dispositivo. Antes indicaba «Sin datos» hasta que el dispositivo enviaba la siguiente. La lectura guardada puede ser antigua; la información emergente del marcador indica su antigüedad.
- **Los paneles compartidos se abren con su propio intervalo de tiempo.** Un enlace público nuevo se abre con la última hora, las últimas 6 horas o las últimas 24 horas, el más corto que cubra el intervalo del panel, en lugar de abrirse siempre con la última hora. Un intervalo mayor se abre con las últimas 24 horas. Crea un nuevo enlace para un panel que compartiste antes de esta actualización.
- **Los gráficos de comparación nombran lo que muestran.** La leyenda usa el nombre de la métrica del perfil del dispositivo, como Caudal de agua, y muestra la clave solo cuando la métrica no tiene nombre.
- **Una sola bandeja de aprobaciones (vista previa).** **Supervisión → Aprobaciones** muestra ahora lo que espera tu aprobación, primero lo que vence antes: lo que los agentes de IA piden sobre alarmas, dispositivos, cambios masivos e intenciones, las revisiones de cambios de automatización, los cambios de la protección de publicación, los cambios masivos de configuración, firmware o un comando listos para iniciarse en una lista de dispositivos, los despliegues detenidos en una etapa y las revisiones de intenciones. Revisas y decides cada elemento allí, con las mismas comprobaciones que antes. La barra lateral muestra cuántos esperan. No se muestra lo que debe aprobar otra persona, por ejemplo una propuesta de tu propio agente cuando la política no te permite aprobarla; la página de esa propuesta indica el motivo. Si una parte de la plataforma no responde, se indica cuál, de modo que la página nunca parece vacía por error. La lista de todas las propuestas de agentes tiene ahora su propia página en **Todas las propuestas de agentes**, para los miembros que pueden leer propuestas. Los miembros con `agent:admin` encuentran allí también el interruptor de las acciones de agentes. Los enlaces a una propuesta concreta la siguen abriendo. Consulta [Aprobaciones](../user-guide/approvals.md).
- **Consultas para lo que espera tu aprobación (vista previa).** `automationApprovalsWaiting` devuelve las revisiones de cambios de automatización y los cambios de la protección de publicación que quien consulta puede aprobar ahora. `intentApprovalsWaiting` devuelve las revisiones de activación abiertas de intenciones en las que aún puede votar, primero las que vencen antes. Ambas omiten lo que esa persona no puede decidir, como sus propias solicitudes. `agentApprovalAccess` indica ahora también si puede aprobar lo que propuso su propio agente (`mayConfirmOwn`).
- **Favoritos en la consola (vista previa).** Elige la estrella junto al título de una página, un dispositivo o un panel para fijarlo. **Favoritos**, debajo de **Inicio**, muestra hasta 10 elementos, empezando por el más reciente. La lista es privada, pertenece a tu membresía en el inquilino y te acompaña en todos los navegadores. Mientras se ejecuta una actualización, la estrella puede faltar y la lista indica que estará disponible cuando termine.
- **Todas las páginas de la consola funcionan ahora igual.** Las listas muestran cada registro por su nombre con el ID debajo, y las preguntas y los mensajes nombran el registro. Una página o pestaña que no se pudo cargar tiene un botón **Reintentar**. Un formulario se desactiva cuando falla la actualización de su registro, para que al guardar no se escriban valores antiguos. Una lista vacía dice qué contendría y, si tienes permiso, ofrece crear el primer registro. Una lista con un filtro activo ofrece borrarlo, y un registro que ya no existe enlaza de vuelta a su lista. Esto abarca el registro de dispositivos, los paneles, las alarmas, las conexiones, las actualizaciones, las notificaciones y la consola de administración.
- **Una pregunta nunca actúa en otro inquilino.** Una confirmación que sigue abierta cuando cambia el inquilino o el usuario conectado se cierra ahora con «no».
- **Las páginas se abren aunque el navegador indique una etiqueta de idioma inusual.** Con un idioma como `en-US@posix`, las páginas que muestran fechas o números fallaban con un error general. La consola y el visor de paneles usan ahora la parte válida de la etiqueta.
- **Actuar sobre muchos dispositivos tiene su propio lugar en la navegación.** La nueva sección **Operar** contiene **Cambios masivos**, **Lotes de comandos**, **Actualizaciones** (artefactos, despliegues y firmantes), **Ventanas de mantenimiento** y **Mantenimiento de alarmas**. Antes estaban en **Dispositivos** y **Configuración**. Todas las direcciones siguen igual.
- **Seis pestañas en la página de un dispositivo en lugar de hasta quince.** La configuración y las actualizaciones son ahora secciones de
  **Comandos**; la conectividad, las credenciales, el envío de datos, la pasarela, la eSIM y la sustitución son secciones de
  **Conexión**; y los datos básicos, la asignación y las facetas son secciones de **Detalles**. **Eventos** se llama ahora
  **Lecturas y eventos**. Los enlaces guardados a una pestaña abren su sección.
- **¿Por qué no informa este dispositivo?** La página de un dispositivo sin conexión, o que nunca ha informado, comprueba
  ahora el camino de una lectura: habilitado, credencial, conexión, eventos rechazados y claves de métrica descartadas. Se
  detiene en el primer problema y enlaza al lugar donde se resuelve.
- **Los formularios de creación rellenan el ID a partir del nombre.** El campo y la columna que la consola llamaba «Token» se llaman ahora «ID», para que «token» signifique solo un secreto, como un token de acceso. El ID se rellena a partir del nombre mientras escribes, sigue el patrón de tu instalación y añade un número al final si ya está en uso. Puedes seguir escribiendo el tuyo. Nada cambia en la API, en `dcctl` ni en los registros existentes.
- **Cada miembro tiene su propia página.** Al seleccionar un miembro en **Miembros**, o en la pestaña **Usuarios** de un cliente, se
  abre una página con sus roles, lo que puede ver y las acciones disponibles, en una dirección que puedes compartir. Invitar sigue
  abriéndose junto a la lista.
- **Fila de filtros más corta en Dispositivos.** La búsqueda, **Estado** y **Tipo de dispositivo** siguen a la vista. Los
  filtros de aprovisionamiento y de eSIM se abren en **Más filtros**, que muestra cuántos están en uso. Los enlaces
  guardados a una lista filtrada siguen funcionando. Cada dispositivo aparece con su nombre y el ID debajo.
- **La barra superior muestra dónde estás.** Nombra la sección, la lista y el registro abierto, en lugar de repetir el título de la página. La lista es un enlace y sustituye al enlace de vuelta que estaba a la derecha. En un teléfono, la barra muestra el enlace a la lista.
- **Los valores que se muestran una sola vez se ven y se copian igual.** El secreto de un perfil de aprovisionamiento o de una cuenta de servicio, el token de una integración y el enlace de una invitación tienen un botón de copia junto al valor y una advertencia clara de que solo se muestran una vez. Si el navegador no permite que la consola copie, el valor queda seleccionado para que lo copies a mano; ahora también funciona con el enlace de una invitación.
- **Las reglas de inicio de sesión de un inquilino tienen su propia pestaña.** En **Admin → Tenants → el inquilino**, el inicio de sesión único y la autenticación de dos factores pasaron de encima de las pestañas a la pestaña **Seguridad**. El encabezado de la página muestra una insignia cuando alguno es obligatorio.
- **Pequeñas correcciones en la consola.** Un conector y un proveedor de IA también se pueden eliminar desde su propia página. Las credenciales de un dispositivo se llaman token de acceso, contraseña MQTT o certificado X.509 en lugar de su tipo técnico. Los lectores de pantalla nombran la casilla de un permiso solo con el permiso y leen después su explicación. En un teléfono, el inquilino de la barra superior ocupa una línea con su nombre, y la columna del nombre de cada lista conserva su ancho. La barra lateral se desplaza hasta la página en la que estás. Los textos de los ajustes del sistema y de los límites de autorregistro están ahora traducidos al español, al alemán y al chino.
- **El mantenimiento de alarmas funciona como las demás páginas.** La lista muestra cuándo se aplica cada ventana, y eliges por nombre lo que abarca en lugar de escribir un ID.
- **Al añadir una franja a una ventana de mantenimiento semanal se continúa con el día siguiente.** **Añadir franja** copia la última franja al siguiente día que no la tiene, en lugar de añadir otra vez el mismo sábado. Dos franjas iguales se señalan y se pueden guardar de todos modos.
- **Los botones de una tabla de alarmas estrecha siguen a la vista.** La columna Acciones del widget de tabla de alarmas se mantiene en el borde derecho mientras las demás columnas se desplazan, y sus botones se colocan uno encima del otro cuando el widget tiene poco espacio.
- **Todos los widgets del menú «Añadir widget» se alcanzan con el ratón.** En el editor de paneles el menú sobrepasaba el borde inferior de la pantalla y no se podía desplazar. Ahora permanece dentro de la pantalla y se desplaza con la rueda del ratón o con el dedo. Los demás menús largos de la consola hacen lo mismo.
- **Las tarjetas de valor muestran el número completo en un teléfono.** En una tarjeta pequeña el valor va ahora primero: la tarjeta omite el nombre del dispositivo y muestra el número y su unidad con un tamaño legible. El selector de dispositivos de un panel ya no aparece cortado por abajo. En una pantalla de escritorio las tarjetas se ven igual que antes.
- **Los widgets de los paneles están en alemán.** Con la consola o un panel en alemán, los mensajes, botones y encabezados de tabla de todos los widgets también aparecen en alemán, igual que los encabezados de columna de los archivos que exporta un widget.
- **Los mapas conservan el recorrido y los marcadores.** Un mapa ya no pierde sus marcadores, su recorrido ni su zoom cuando el mapa base del inquilino llega después de los datos, y el recorrido de un trayecto ya no se queda sin dibujar mientras el mapa sigue cargando sus teselas.
- **`publishedDashboard` devuelve el `id` del panel (vista previa).** Un panel eliminado y creado de nuevo con el mismo token tiene otro id, de modo que una integración que guarde el id puede distinguirlos.
- **Los agentes de IA pueden proponer cambios masivos (vista previa).** Un agente conectado por MCP puede proponer un cambio sobre hasta 1000 dispositivos con la nueva herramienta `propose_bulk_change`. La plataforma planifica el cambio y una persona aprueba exactamente ese plan en la consola, que lo inicia en nombre de esa persona. Si para entonces algo difiere, no se inicia nada. Un agente nunca puede crear ni iniciar un cambio masivo, y antes una política debe permitir las propuestas. Consulta [Proponer cambios masivos](../concepts/mcp.md#proposing-changes).
- **Los agentes de IA pueden proponer intenciones (vista previa).** En una instancia que ejecuta el área de automatización, un agente conectado por MCP puede proponer una intención nueva con la herramienta `propose_intent`. La plataforma comprueba el documento y cuenta sus dispositivos, y una persona lo aprueba en la consola. La intención se crea entonces y se publica en `SHADOW`, donde solo observa. Si los dispositivos han cambiado entretanto, no se crea nada. Antes, una política debe permitir las propuestas. Consulta [Proponer una intención](../concepts/mcp.md#proposing-an-intent).
- **Revisa la propuesta de un asistente antes de enviarla (vista previa).** En un asistente compatible con MCP Apps, una prueba de `propose_alarm_action` o `propose_command` muestra una tarjeta con lo que comprobó la plataforma: la acción, todos los objetivos, los valores que enviará un comando y las aprobaciones que necesita. **Submit for approval** envía exactamente eso, lo guarda una sola vez por muchas veces que se pulse, y se rechaza si el cambio ya no es el que se comprobó; **Open in console** abre la página donde las personas deciden. Aprobar y rechazar sigue siendo exclusivo de la consola. Consulta [Vistas](../concepts/mcp.md#views).
- **La propuesta de un asistente es exactamente lo que se comprobó (vista previa).** Una prueba de `propose_alarm_action` o `propose_command` devuelve ahora `submit`: los argumentos exactos que guardan lo que comprobó la plataforma. Si el cambio ya no es el mismo, la llamada se rechaza y no se guarda nada. Las propuestas guardadas incluyen `reviewUrl`, la página de la consola donde las personas deciden. Consulta [Proponer acciones](../concepts/mcp.md#proposing-actions).
- **Gráficos en tu asistente de IA (vista previa).** Un asistente compatible con MCP Apps muestra ahora los resultados de `aggregate_measurements` como un gráfico con la unidad, el intervalo de tiempo y los huecos visibles. Los demás asistentes siguen recibiendo la misma respuesta como texto. Consulta [Vistas](../concepts/mcp.md#views).
- **Una sola pregunta para saber cómo está un dispositivo (vista previa).** La nueva herramienta MCP `get_device_status` responde en una sola llamada: estado de conexión, últimas lecturas y alarmas abiertas. Una parte que no se pudo leer se nombra, no se muestra vacía. Consulta [MCP](../concepts/mcp.md).
- **Una tarjeta de estado del dispositivo en tu asistente de IA (vista previa).** Un asistente compatible con MCP Apps muestra la respuesta de `get_device_status` como una tarjeta con un botón para actualizar. Marca como inferido un estado de conexión deducido del silencio. Consulta [Vistas](../concepts/mcp.md#views).
- **Tendencias que dicen qué cubren.** La herramienta MCP `aggregate_measurements` responde ahora con el intervalo de tiempo y la amplitud que cubre y con la unidad que tiene ahora cada métrica, así que un asistente ya no tiene que adivinarlos. Consulta [MCP](../concepts/mcp.md).
- **Inicio de sesión de asistentes en Chrome y Edge.** Allow y Deny en la página de consentimiento ahora te devuelven al asistente que pidió el acceso. Antes, en Chrome, Edge y otros navegadores basados en Chromium, la página no reaccionaba. Los programas que completan el inicio de sesión sin navegador reciben la misma redirección que antes.
- **Los borradores con IA dicen qué falló.** Un borrador distingue ahora entre un servicio de IA ocupado, uno mal configurado, una respuesta cortada, una descripción que el modelo rechazó y un inquilino que no puede usar la IA. Una respuesta cortada ya no se pide por segunda vez.
- **Intenciones que actúan sobre los dispositivos (vista previa, desactivada de forma predeterminada).** Un administrador del inquilino puede permitir que una intención aprobada cambie su clave de configuración en los dispositivos revisados. Lo hace en cambios masivos de hasta 50 dispositivos, con al menos 15 minutos entre ellos, y se detiene sola cuando fallan o no responden demasiados dispositivos. `stopIntentExecution` la detiene antes del siguiente dispositivo, y también se detiene en un máximo de cinco minutos cuando el área de automatización deja de confirmar la aprobación. Una aprobación puede iniciar una intención una sola vez. **Solo funciona en un inquilino que no aplica las retenciones de control y las reclamaciones**; en los demás se rechaza con `DESIRED_CONFIGURATION_CLOSED`. El operador la habilita con `intentExecutionPreview.enabled` cuando todos los pods ejecuten esta versión, y después el administrador la habilita para el inquilino. `activationServed` ahora es verdadero: esta entrega puede permitir que una intención actúe, y ninguna puede hacerlo hasta que ambos estén activados. Mientras haya pods de automatización de ambas versiones, responden de forma distinta. En un inquilino que haya usado revisiones de activación, suspender, retirar, revocar una aprobación y publicar otra versión ahora comprueban antes de responder si la intención está actuando, y pueden tardar hasta cinco segundos más cuando device-management no responde, incluso con la función desactivada. Consulta [Permitir que una intención aprobada actúe](../guides/intents.md#acting-intents).
- **Los cambios masivos bajo una retención de control se registran con fiabilidad.** En modo SHADOW, cuando un cambio masivo de configuración escribe en un dispositivo bajo una retención de control, el registro ahora indica con mucha más fiabilidad que la retención habría rechazado la escritura, en lugar de `UNKNOWN`. Para ello, cada línea de un inquilino que usa retenciones de control puede esperar hasta 100 ms antes de escribirse. Lo que se escribe no cambia.
- **Un comando solicitado justo después de retenerse se registra correctamente.** En modo SHADOW, cuando un dispositivo solicita un comando justo después de que haya pasado a `HELD` porque el dispositivo estaba ausente, y una retención de control cubre ese comando, el registro ahora indica que la retención de control lo habría rechazado.
- **Tus agentes de borde en la consola (vista previa).** **Conectar → Agentes de borde** muestra cada pasarela con la versión de su agente, el último contacto, los eventos en espera y los comandos en espera. La consulta `edgeAgents` devuelve lo mismo. Consulta [los agentes en la consola](./edge-services.md#agent-status).
- **Comandos a dispositivos tras un agente de borde (vista previa).** Un comando a un dispositivo asignado a una pasarela puede pasar ahora por el agente de borde de su planta. Espera mientras el agente está desconectado, llega al dispositivo como máximo una vez y termina una sola vez. Si la plataforma no puede saber si llegó, se muestra como `TIMEOUT` con el resultado `UNKNOWN`, nunca como no entregado. Nada cambia para una pasarela cuyo agente no ha informado de que acepta comandos. Actualiza primero la plataforma, después el agente, y luego define `commands.enabled` en la configuración del agente. Un inquilino que envía comandos por esta vía no puede activar el cumplimiento de las reclamaciones de control. Consulta [comandos a dispositivos tras el agente](./edge-services.md#agent-commands).
- **Actualiza los agentes de borde desde la plataforma (vista previa).** Un agente de borde puede recibir ahora una versión nueva como actualización inalámbrica firmada de su dispositivo pasarela, y vuelve a arrancar la versión anterior si la nueva no se conecta. Actívalo en cada agente con `update.enabled`. El primer paso a esta versión sigue siendo manual. Consulta [actualizar el agente desde la plataforma](./edge-services.md#agent-upgrade).
- **Una renovación de certificado puede traer una clave nueva (vista previa).** Con **Permitir que una renovación cambie la clave del dispositivo** en un perfil de aprovisionamiento por certificado, un dispositivo sustituye su certificado y su clave privada en una sola conexión MQTT, con una prueba firmada por su clave actual. El certificado anterior deja de funcionar cuando el nuevo se conecta por primera vez. Desactivado de forma predeterminada; consulta [renovar con una clave nueva](../guides/device-x509.md#renewal-new-key).
- **Los dispositivos pueden enviar eventos por HTTPS con un certificado de cliente (vista previa).** Una dirección HTTPS propia acepta eventos de un dispositivo que presenta su certificado registrado, sin token en el cuerpo. Está desactivada hasta que `eventSources.deviceHttps.secretName` nombra un Secret TLS en tu archivo de valores. La dirección necesita un clúster que asigne direcciones a los Services `LoadBalancer`: sin ellas, `dcctl upgrade` espera 10 minutos y después falla. Un certificado revocado se rechaza al cabo de unos 10 segundos. Consulta [enviar eventos por HTTPS](../guides/device-x509.md#https).
- **Los dispositivos LwM2M pueden autenticarse con un certificado de cliente (vista previa).** Una entrada del archivo de `--lwm2m-identities` puede llevar `certificateSha256` en lugar de una clave precompartida, y el servicio presenta el certificado que nombra `functionalAreas.lwm2m-ingest.serverCertificateSecret`. El certificado del dispositivo debe estar ya registrado en DeviceChain; revocarlo termina el registro del dispositivo en su siguiente Update. Las claves precompartidas funcionan como antes en el mismo puerto. Termina primero la actualización a v2.1 y añade después las entradas con certificado en un segundo `dcctl upgrade`: un pod LwM2M de una versión anterior que se reinicie con una configuración que las contenga no arranca. Consulta [Dispositivos LwM2M con certificado de cliente](./edge-services.md#lwm2m-certificates).
- **Las listas de revocación de certificados se pueden descargar (vista previa).** `setDeviceRevocationListSource` da a un ancla de confianza una dirección de la que descargar la lista de revocación de su CA, cada hora de forma predeterminada. Cada lista pasa las mismas comprobaciones que una subida. El primer origen de un ancla hace que rechace los certificados cuando no tiene ninguna lista vigente; envía `revocationMode: ENTRIES` para admitirlos. Consulta [descargar una CRL](../concepts/device-certificates.md#crl-fetch).
- **Geocercas con un rango de altura (vista previa).** Una geocerca puede llevar una altura mínima y una máxima sobre el elipsoide WGS84, y `geo.inFence` comprueba ambas. Una posición que no informa su altura se omite y se cuenta; nunca se trata como si estuviera fuera. Guardarlas está desactivado de forma predeterminada: cuando todos los pods ejecuten esta versión, establece `areas3dPreview.enabled` en `true` en una actualización propia. Consulta [Geocercas con un rango de altura](../concepts/geofencing.md#height-range).
- **Marcos locales (vista previa).** Un marco local da a un sitio sus propias coordenadas en metros, con una revisión por cada cambio. Consulta [Marcos locales](../concepts/geofencing.md#local-frames).
- **Geocercas en forma de caja (vista previa).** Una geocerca puede ser ahora una caja en un marco local, y `geo.inFence` la comprueba en tres dimensiones. Guardarla requiere el mismo ajuste `areas3dPreview.enabled` que los rangos de altura. Consulta [Cajas en un marco local](../concepts/geofencing.md#boxes).
- **Reglas de paso por una puerta (vista previa).** Un nuevo tipo de regla de detección encuentra cuándo un dispositivo atraviesa una puerta, una geocerca de tipo caja, entre dos posiciones, y en qué sentido. Requiere el ajuste `areas3dPreview.enabled`. Consulta [Pasos por una puerta](../concepts/geofencing.md#gate-crossings).
- **Tiempos de vuelta (vista previa).** Los pasos que encuentran las reglas de paso por una puerta se registran durante 90 días: la pestaña **Pasos** de una puerta y la nueva consulta `gateCrossings` los muestran con su hora y velocidad. Los tiempos son para demostración, no un cronometraje certificado. Consulta [Tiempos de vuelta](../concepts/geofencing.md#lap-times).
- **La trayectoria de un dispositivo (vista previa).** La nueva consulta `devicePath` devuelve dónde estuvo un dispositivo durante un intervalo, opcionalmente en metros de un marco local. Consulta [Leer la trayectoria de un dispositivo](../concepts/geofencing.md#device-path).
- **Los eventos fallidos se pueden reproducir (vista previa, desactivado de forma predeterminada).** Corrige la causa y escribe los eventos fallidos en el historial desde **Fallos de ingesta** en la consola o con `dcctl events failed replay`. Cada evento se guarda una sola vez; las alarmas, los comandos y el último estado conocido no cambian. Actívalo con `dcctl upgrade <provider> <instance> --failed-event-replay`, que detiene `device-management` y `event-management` durante 1 o 2 minutos aproximadamente. Solo se pueden reproducir los eventos que fallen después de la activación. No se pueden reproducir los eventos de pasarelas e integraciones ni los de conexión y desconexión. Consulta [Reproducción de eventos fallidos](../user-guide/ingest-failures.md#replay). Mientras está activa, cada payload sin procesar que pasa por un decodificador añade una pequeña fila al almacén de eventos, que se conserva unos 80 días. Si una instancia conserva el ajuste en su documento de configuración con la reproducción desactivada, `devicechain_eventmanagement_failed_event_replay_unavailable` y `devicechain_devicemanagement_failed_event_replay_unavailable` llevan ahora `reason="not_switched_on"` en lugar de `not_available_in_this_release`.
- **Una alarma que vuelve durante un reinicio es una alarma nueva.** Una alarma que se resolvía y volvía a activarse durante el reinicio del servicio de gestión de dispositivos podía aparecer como una sola alarma prolongada sin una nueva notificación. Ahora el servicio registra dos alarmas y envía una notificación por cada una. Esto se refiere a las alarmas. Una lectura que llega tarde a la detección de reglas, por ejemplo porque el servicio de gestión de dispositivos se detuvo mientras la procesaba, se guarda, pero no genera por sí sola una alarma.
- **Un cambio masivo de firmware indica cuándo se desconoce el resultado.** Si eliminas un dispositivo después de que su línea se entregara al servicio de actualizaciones y antes de que llegara la respuesta, la línea termina ahora como `AMBIGUOUS` con el código `TARGET_ERASED`. Antes terminaba como `SKIPPED`, aunque la actualización podía haberse asignado.
- **Revisión de una primera regla de alarma.** La revisión de automatización de la primera regla de alarma de un perfil ahora puede aprobarse cuando la versión publicada no tiene reglas habilitadas. Antes, esa revisión no podía aprobarse.
- **Ahora se pueden cambiar tres ajustes con `dcctl upgrade --values`.** `fleetMembershipPreview.enabled` permite ejecutar los cambios masivos `groups.membership` (vista previa). `delegatedAlarmAckPreview.enabled` permite que los miembros de un cliente propongan reconocimientos de alarmas (vista previa). `functionalAreas.dashboard-management.shareLinks.epoch` invalida todos los enlaces públicos de paneles emitidos antes; es el paso que hay que dar después de restaurar una copia de seguridad. Las dos funciones en vista previa siguen desactivadas y la época no cambia hasta que los configures. Consulta [Ajustar una instancia](./tuning-an-instance.md).
- **Publicar el uso para un proveedor (vista previa).** Una instancia puede publicar su uso diario cerrado por inquilino para que un proveedor lo recopile con acceso de solo lectura a Kubernetes. Está desactivado por defecto. Pon `usageReports.enabled: true` en tu archivo de valores, aplícalo con `dcctl upgrade --values` y vincula el nuevo Role de lectura a la identidad del proveedor. Consulta [Permitir que un proveedor recopile el uso](./running-as-a-service.md#publishing-usage).
- **Actualizar una instancia desde la consola del proveedor (vista previa).** La consola puede actualizar una instancia adoptada y habilitar o deshabilitar sus áreas. Antes, el propietario de la instancia lo permite con `dcctl executor manage` y ejecuta los cambios con `dcctl executor run`. Cada cambio se comprueba, se aprueba tras un inicio de sesión reciente y se sigue hasta su final real, aunque un proceso se detenga a medias. Consulta [Cambiar una instancia desde la consola del proveedor](./kubernetes-operator.md#provider-changes).
- **Uso de todas las instancias (vista previa).** El proveedor de flota recopila el uso diario cerrado de cada instancia inscrita que lo publica y lo suma por instancia, inquilino y mes, con un gráfico en la consola del proveedor y descarga en CSV. Los días que faltan se indican y nunca cuentan como cero. Leerlo requiere el nuevo permiso de proyecto `usage:read`. Consulta [Uso de todas las instancias](./kubernetes-operator.md#provider-usage).
- **Actualizar una consola del proveedor desde v2.0.0 (vista previa).** `dcctl fleet-manager provider upgrade` lleva a v2.1.0 una consola instalada con v2.0.0. El inicio de sesión permanece cerrado mientras se ejecuta, y se conservan las cuentas y los proyectos. Si se interrumpe, ejecuta de nuevo el mismo comando. Tras un cierre inesperado, dcctl pide antes que liberes su bloqueo con `dcctl instances reclaim`. Consulta [Gestor de flota](./fleet-manager.md#rerun).
- **El proveedor de Fleet puede adoptar instancias v2.0.0 (vista previa).** Un proveedor v2.1 crea planes de adopción para instancias que ejecutan v2.0.0 y sigue aceptando los planes vigentes que emitió un proveedor v2.0.0.
- **La demostración del campus sigue el consumo de agua.** La demostración `campuspulse` tiene un panel nuevo, "Alderbank Campus water". Muestra en el dibujo del campus cuánta agua usa cada uno de los ocho edificios y abre un edificio en su propia página junto al día anterior. Una demostración que ya tengas lo recibe la próxima vez que inicies en ella el simulador más reciente; no hace falta crearla de nuevo.
- **La demostración del campus tiene un dibujo nuevo.** El panel de energía de `campuspulse` muestra el campus desde arriba, con el nombre de cada edificio y su estado junto al tejado. La alarma de la biblioteca ahora se llama "Extra demand above agreed limit", porque el valor que muestra es la cantidad por encima del límite. Una demostración que ya tengas cambia la próxima vez que inicies en ella el simulador más reciente.
- **Una pantalla de pared para la demostración del campus.** "Night desk" recorre sola el campus de `campuspulse`, desde el dibujo hasta la piscina y la biblioteca, y pasa a un edificio cuando se activa una alarma. Una demostración que ya tengas la recibe la próxima vez que inicies en ella el simulador más reciente.
- **El agente de borde arranca con el almacén lleno en un disco lento.** Antes se rendía si abrir los eventos guardados tardaba más de 15 segundos, y volvía a empezar sin fin. Ahora espera hasta 10 minutos e indica en su registro que todavía los está abriendo.
- **Una intención que actúa se detiene cuando su guía lo dice (versión preliminar, desactivada de forma predeterminada).** Cada minuto, la plataforma vuelve a preguntar si la persona que inició la intención conserva los tres permisos necesarios para iniciarla, y si el propietario de la intención sigue cumpliendo los requisitos. Si alguno no los cumple, la intención se detiene. Si no hay respuesta, la aprobación no se renueva. Una intención también se detiene cuando su grupo supera el límite aprobado, y entre sus cambios masivos nunca pasa menos tiempo que el `reconcile.minIntervalSeconds` de la especificación aprobada. Una intención detenida necesita una nueva revisión. Consulta [Qué la limita](../guides/intents.md#acting-intents-limits).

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

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, mientras el sitio siga publicando esa versión; el sitio conserva las cuatro versiones más recientes, y un enlace a una versión anterior abre en su lugar la entrada de esa versión en esta página. Cada entrada enlaza también con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v1.18.0 — el puente hacia v2.0, los cambios masivos en la Consola y paneles más completos {#v1180-upgrade}

<ReleaseNoteAnchor id="v1180-before-upgrade" /><ReleaseNoteAnchor id="v1180-whats-new" />

Notas completas: [documentación de v1.18](/1.18/deployment/releases-and-upgrades#v1180-upgrade). Versión en GitHub: [v1.18.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.18.0).

### v1.17.0 — los cambios masivos activan dispositivos y editan la pertenencia a grupos {#v1170-upgrade}

<ReleaseNoteAnchor id="v1170-before-upgrade" /><ReleaseNoteAnchor id="v1170-whats-new" />

Notas completas: [documentación de v1.17](/1.17/deployment/releases-and-upgrades#v1170-upgrade). Versión en GitHub: [v1.17.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.17.0).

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

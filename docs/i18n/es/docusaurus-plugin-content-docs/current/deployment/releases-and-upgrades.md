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

- **[v2.3](#v230-upgrade)**: [v2.3.0](#v230-upgrade)
- **[v2.2](#v220-upgrade)**: [v2.2.0](#v220-upgrade)
- **[v2.1](#v210-upgrade)**: [v2.1.0](#v210-upgrade)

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

### v2.3.0 — en desarrollo {#v230-upgrade}

Estas notas son de la versión en desarrollo y crecen hasta su publicación.

#### Antes de actualizar a v2.3.0 {#v230-before-upgrade}

#### Novedades de v2.3.0 {#v230-whats-new}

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

## Versiones anteriores {#older-releases}

Cuando se añade una nueva línea de versiones menor, la línea más antigua documentada completa pasa aquí como una entrada breve. Cada entrada enlaza con las notas completas en la documentación de esa versión, tal como estaban en su publicación, mientras el sitio siga publicando esa versión; el sitio conserva las cuatro versiones más recientes, y un enlace a una versión anterior abre en su lugar la entrada de esa versión en esta página. Cada entrada enlaza también con su versión en GitHub. Todas las versiones aparecen en [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v2.0.0 — firmware en los cambios masivos, sustitución de hardware más segura y paneles que se pueden compartir {#v200-upgrade}

<ReleaseNoteAnchor id="v200-before-upgrade" /><ReleaseNoteAnchor id="v200-whats-new" />

Notas completas: [documentación de v2.0](/2.0/deployment/releases-and-upgrades#v200-upgrade). Versión en GitHub: [v2.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v2.0.0).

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

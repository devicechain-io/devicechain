---
sidebar_position: 3
title: Despliegue y operador
---

# Despliegue y operador

DeviceChain se despliega en dos capas, y cada una la coloca un comando de `dcctl`:

- **`dcctl install`** prepara el **clúster**. Instala los requisitos previos que comparten todas
  las instancias, más el **operador** de Kubernetes (construido con controller-runtime) y sus
  definiciones de recursos. No sabe nada de ninguna instancia concreta.
- **`dcctl bootstrap`** crea una **instancia**. Escribe un recurso **`Instance`** de ámbito de
  clúster que declara lo que va a construir, y el **chart de Helm** renderiza las cargas de
  trabajo de esa instancia.

El operador observa el recurso `Instance`. Los inquilinos no forman parte de su trabajo: son
registros de base de datos del plano de control (consulta
[Recursos personalizados](#custom-resources)).

:::note Estado
Disponible: el chart de Helm renderiza las cargas de trabajo y la configuración por servicio, y
`dcctl bootstrap` y `dcctl upgrade` gestionan el ciclo de vida de una instancia. El operador
observa el recurso `Instance` y escribe en su [estado](#instance-status) lo que observa de las
cargas de trabajo de la instancia. Su otra única tarea es en un clúster
instalado con [`--backup-snapshot-class`](./bootstrap.md#snapshot-base-backups): cada diez
minutos borra los respaldos base como instantáneas de volumen de las bases de datos que han
salido de su ventana de recuperación, cosa que CloudNativePG no hace. Planificado, sin empezar:
los overlays de Kustomize por entorno.
:::

`kubectl get dci` responde «¿está en marcha, y en qué versión?» sin leer las cargas de trabajo:

```text
NAME   PROVIDER   CLUSTER           PROFILE   REQUESTED   OPERATION   READY   RUNNING   AGE
prod   local      kind-devicechain  default   v1.0.3      Ready       True    v1.0.3    12d
```

<a id="desplegando-con-helm"></a>

## Instalación con dcctl {#deploying-with-helm}

Sigue la [guía de instalación](./bootstrap.md) para preparar el clúster y crear una
instancia. El [instalador de terminal](./install-terminal-ui.md) te guía por los
mismos comandos.

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

El chart en `deploy/helm/devicechain` renderiza:

- un Deployment y un Service por cada área funcional habilitada;
- los ConfigMaps de configuración por servicio;
- el Secret de configuración de la instancia. Lleva credenciales de persistencia, y por eso es
  un Secret y no un ConfigMap.

Cada pod expone `/healthz` (liveness) y `/readyz` (readiness), de modo que un servicio que no
está listo se mantiene fuera de rotación.

Eliges qué servicios ejecutar con un perfil con nombre o con un conjunto explícito:

| Perfil | Áreas funcionales |
|---|---|
| `default` | user-management, device-management, event-sources, event-management, device-state, dashboard-management, command-delivery, notification-management, event-processing, update-management — el sistema estándar, y a lo que resuelve un perfil sin establecer |
| `full` | todo lo que incluye esta compilación: `default`, más `ai-inference`, `outbound-connectors`, `mcp`, `sparkplug-ingest`, `lwm2m-ingest`, `automation` — las áreas que `default` deja fuera porque cada una conlleva una decisión que conviene tomar deliberadamente (una clave de proveedor de pago, una superficie de salida, una API orientada a agentes, un transporte de dispositivos Sparkplug B o LwM2M que abre su propio puerto de entrada, la habilitación de la gestión de intenciones) |
| `telemetry` | user-management, device-management, event-sources, event-management, device-state, dashboard-management |
| `ingest-only` | user-management, device-management, event-sources |

### La clave raíz del almacén de secretos {#root-key}

Todos los perfiles requieren la **clave raíz del almacén de secretos** de la instancia.
`user-management`, que se ejecuta en todos los perfiles, sella con ella la clave que firma los
tokens de inicio de sesión. Las áreas que almacenan credenciales de integración también sellan
las suyas con ella. Sin la clave, el chart falla el renderizado en lugar de dejar que
`user-management` entre en crash-loop.

En una instalación nueva, `dcctl bootstrap` genera la clave y, de forma predeterminada, guarda una copia en custodia (`--no-escrow` lo desactiva). `dcctl upgrade`
reutiliza la misma clave. Cambiarla impide leer los secretos almacenados e iniciar sesión.

El chart guarda la clave en `dci-<id>-root-key`. Solo montan ese Secret las áreas habilitadas
que abren el almacén de secretos o derivan claves de credenciales. El chart puede generar
el Secret de `instance.config.infrastructure.secrets.rootKey`. Una clave externa usa
`instance.existingRootKeySecret=dci-<id>-root-key`, con `immutable: true` y la clave original
de 32 bytes codificada en base64 bajo `rootKey` en el espacio de nombres de la instancia.

El chart necesita conectarse al clúster para comparar la clave proporcionada con las copias
desplegadas. Argo CD, `helm template | kubectl apply` y `--dry-run` del lado del cliente
omiten esa comparación. El chart y dcctl crean el Secret dedicado como inmutable, por lo que
la API de Kubernetes rechaza los cambios de su clave incluso al aplicar manifiestos generados
sin conexión. La configuración anterior está en otro Secret y aún puede cambiar.
Para pasar de una clave en línea a un Secret de clave raíz externo, usa dcctl o Helm con
conexión al clúster. Un cambio sin conexión puede eliminar la copia anterior que los pods de
v1.11 necesitan para reiniciarse. Si Helm aún administra la configuración, conserva el valor
en línea original.

Si también configuras `instance.existingSecret`, añade `instance-runtime` a `dci-<id>-config`.
Guarda allí el JSON de la instancia sin `infrastructure.secrets.rootKey` y establece
`instance.existingSecretChecksum` al SHA-256 de ese documento. En v1.12, mantén ambas entradas
actualizadas: las áreas que usan la clave raíz siguen montando `instance` de forma permanente, así que
quitarla impide que arranque su próximo pod y dejarla desactualizada las mantiene con configuración
antigua. Una versión posterior indicará cuándo se puede retirar `instance`.

Cuando dcctl o Helm administra `dci-<id>-config`, mantiene sincronizadas las dos entradas. Si
editas el Secret compartido a mano, aplica los mismos cambios de configuración a ambas entradas.
Las áreas que usan la clave raíz leen `instance`. Las demás áreas que montan el Secret compartido
leen `instance-runtime`, que contiene la misma configuración sin la clave raíz. Las áreas con su
propio Secret de configuración reducida, como `automation`, se configuran por separado. Una edición
manual no reinicia los pods, así que reinicia los Deployments afectados. Si la configuración está
administrada por `dcctl`, usa `dcctl upgrade` para volver a generar ambas entradas y reiniciar los pods de forma gradual.

### Versiones publicadas {#released-version}

Elige una versión siguiendo los [pasos para instalar una versión específica](./releases-and-upgrades.md#installing-a-specific-version).

Para actualizar, consulta [Actualizaciones progresivas](./releases-and-upgrades.md#rolling-upgrades). Si instalaste la instancia directamente con Helm, consulta [Actualizar una instalación existente de Helm](./releases-and-upgrades.md#chart-only-upgrade).

### Reglas de selección de servicios {#selection-rules}

`user-management` y `device-management` son el núcleo requerido. `event-management`,
`device-state` y `command-delivery` son opcionales de forma independiente. El chart **falla el
renderizado** si una selección omite un servicio del núcleo requerido o una dependencia dura de
un servicio habilitado, de modo que una topología rota se detecta en el momento de la
instalación, no después de que los pods entren en crash-loop. Los valores se validan contra el
`values.schema.json` del chart en el momento de aplicarlos.

## Ejecutor dentro del clúster (vista previa) {#in-cluster-executor}

`dcctl install` añade las definiciones en vista previa `ExecutorEnrollment` e `InstanceOperation`.
Para desplegar el ejecutor hay que registrarlo expresamente. Acepta actualizaciones
y cambios de áreas mientras haya [un runner conectado](#executor-runner), para las instancias y versiones
que el propietario aprobó. Cualquier otra solicitud válida se rechaza con `NotExecutableInThisBuild`. Como en cada versión,
un dcctl anterior rechaza un clúster cuyas definiciones haya actualizado un `dcctl install` de la versión 1.9.

Un administrador del proveedor puede registrar un propietario y una imagen fijada por su
resumen SHA-256. El registro exige un archivo de custodia cuya huella coincide con la clave raíz
desplegada para **cada** Instance del clúster (`OwnerOffline`). Se usa el directorio de custodia existente de
dcctl; `--escrow-dir` selecciona otro directorio con los mismos archivos
`<instance>-rootkey.escrow`. Volver a ejecutar `dcctl bootstrap` reconcilia la custodia y
escribe un archivo ausente. Investigue una discrepancia antes de sustituir el archivo.

```bash
dcctl executor enroll --owner platform --image "$EXECUTOR_IMAGE" --kube-context prod
dcctl executor status --kube-context prod
dcctl executor unenroll --kube-context prod
```

Establezca `EXECUTOR_IMAGE` como `ref@sha256:<64 dígitos hexadecimales en minúsculas>`. El registro
instala el espacio de nombres `dc-executor-system`, una ServiceAccount, un Deployment fijado
y los permisos RBAC del ejecutor, un ClusterRole de solicitante sin vincular y
`ExecutorEnrollment/cluster`. No escribe ningún Secret, archivo de credenciales ni kubeconfig.
La comprobación previa de permisos es orientativa, no una garantía; si falla la aplicación,
se informa del resultado de cada objeto. El registro espera hasta cinco minutos al despliegue
y a una observación Ready actual de la imagen fijada. `--dry-run` comprueba e imprime el plan
sin aplicarlo. Status muestra la declaración, las capacidades, las condiciones y las
InstanceOperations no terminales; un clúster sin registro también devuelve éxito.

La retirada conserva las instancias, el historial de operaciones y las definiciones. Rechaza
operaciones pendientes salvo que `--force` las marque primero como `Refused/Unenrolled`.
Esta acción explícita de recuperación administrativa es la única escritura del estado de
operaciones ajena al ejecutor: cierra solicitudes antes de retirar su ejecutor y comprueba
la versión del recurso para conservar decisiones terminales concurrentes. La retirada espera
hasta que desaparezca el espacio de nombres del ejecutor.

El registro etiqueta su espacio de nombres con `app.kubernetes.io/managed-by: dcctl-executor`.
Tanto el registro como la retirada rechazan un espacio de nombres `dc-executor-system` existente
sin esa etiqueta antes de cambiar nada, incluso con `--force`. Su eliminación exige que el UID
coincida con el observado. Sin registro ni espacio de nombres propio, la retirada informa
"not enrolled" y no hace cambios. Cambiar `owner` o `escrowDelivery` de un registro existente
también se rechaza antes de aplicar: retire primero el registro y vuelva a registrarlo con los
nuevos valores.

### Versiones aprobadas {#executor-approved-releases}

El ejecutor rechaza una solicitud Bootstrap o Upgrade como `ReleaseNotAllowed` salvo que la
solicitud nombre su versión (`spec.release`) y esa versión esté aprobada en el registro. Aprueba
una versión con el `dcctl` de esa misma versión:

```bash
dcctl executor releases allow --kube-context prod
```

Un `dcctl` publicado lleva el digest del chart de su versión y de cada imagen que la versión
publicó; `dcctl version` muestra el digest de esa lista en su línea `manifest:`. La aprobación
los registra en `ExecutorEnrollment/cluster` bajo `spec.approvedReleases`. El ejecutor consulta
esas aprobaciones al validar las solicitudes. Una compilación de desarrollo de `dcctl` carece de
digests de publicación y rechaza las aprobaciones de versiones. Una aprobación no se puede editar ni
eliminar: aprobar de nuevo la misma versión con los mismos digests no cambia nada, y con
digests distintos se rechaza. Para empezar de cero, cancela el registro y vuelve a registrar.
Volver a registrar conserva las aprobaciones.

Los ejecutores anteriores a 1.15 hablan el protocolo de ejecutor 1, que no tiene aprobaciones.
Un registro hecho con un `dcctl` 1.15 declara el protocolo 2, así que una imagen de ejecutor
anterior lo marca `ProtocolUnsupported` y no decide nada; registra la imagen de ejecutor de la
misma versión. El protocolo de un registro nunca baja, y una aprobación requiere el protocolo 2:
el clúster rechaza un protocolo menor. El `dcctl executor enroll` de una versión anterior es
rechazado en el registro, pero puede haber apuntado ya el ejecutor a su propia imagen, que entonces
marca `ProtocolUnsupported`; vuelve a ejecutar el `dcctl executor enroll` de esta versión para
restaurarlo.

`bootstrap`, `upgrade`, los cambios de área, `destroy`, `instances release` e `instances reclaim`
se detienen ante operaciones InstanceOperation incompatibles, incluso sin registro. Solo `Refused`,
`Failed` y `Succeeded` en los protocolos 1 y 2 son estados finales, y solo cuando el protocolo del
ejecutor registrado en la decisión también es 1 o 2. `dcctl install` no está exento: sustituye
requisitos previos que comparten todas las instancias, así que se detiene ante una InstanceOperation
incompatible en cualquier instancia y ante cualquier instancia cuyo estado de infraestructura
controla el destino. Detén el envío de solicitudes antes de cancelar el registro. `dcctl executor unenroll --force` solo puede rechazar solicitudes
de esos protocolos con fase vacía o `Pending`. Si el protocolo es más reciente o el destino
controla el estado de la infraestructura, usa la versión correspondiente.

Si el ejecutor ha desaparecido definitivamente, sigue las instrucciones de `dcctl executor unenroll --help`.
Impide los reinicios, verifica que todo se haya detenido y concilia el estado antes de retirar una
operación huérfana. Archívala y exige que coincidan su UID y resourceVersion al eliminarla.
El vencimiento del Lease por sí solo no demuestra que se haya detenido el trabajo.

Estos comandos también leen el ConfigMap `dcctl-infra-custody` del espacio de nombres del
operador (`dc-k8s-system`). Ninguna versión lo escribe todavía. Su formato es `version: "1"` más
una entrada `instance.<nombre>: target` por cada instancia cuyo estado de infraestructura controla
el destino. Si el ConfigMap no existe, nada cambia. Si incluye la instancia, indica una versión,
clave o propietario que esta versión no conoce, contiene `binaryData` o no se puede leer, el
comando se detiene. No lo crees ni lo edites a mano.

Un clúster sin la definición `InstanceOperation` solo supera estas comprobaciones después de que
dcctl confirme que la definición no existe, lo que requiere el permiso `get` sobre
`customresourcedefinitions`. Si la definición existe pero no se sirve la versión de la API de este
dcctl, o no se puede leer la confirmación, el comando se detiene.

### Ejecutar las solicitudes aprobadas {#executor-runner}

Un proveedor solo puede cambiar tu instancia si se lo permites, y solo mientras tu runner esté
conectado. El runner es `dcctl` en una máquina que ya administra la instancia: usa allí el estado de
infraestructura y el archivo de custodia de la instancia, y ninguno sale de esa máquina.

```bash
dcctl executor manage prod --plan "$PLAN" --kube-context prod
dcctl executor run local --kube-context prod
```

- `dcctl executor manage` permite al proveedor registrado solicitar cambios en una instancia, según
  el plan de adopción cuyo resumen (`sha256:` y 64 caracteres) te dio el proveedor, aquí en `$PLAN`.
  `dcctl executor unmanage` lo retira.
- `dcctl executor run` realiza las solicitudes aceptadas de una en una hasta que lo detengas. Cada una
  se ensaya primero y pasa las mismas comprobaciones que el comando que escribirías. Un runner solo
  despliega la versión de su propio `dcctl`, así que antes de actualizar a una versión nueva ejecuta
  `dcctl install`, `dcctl executor enroll` y `dcctl executor releases allow` con esa versión.

Una solicitud termina como `Succeeded` o `Failed`, y su motivo indica si se cambió algo. Si un runner
se detiene durante un cambio, el siguiente runner lee en la propia instancia cómo terminó. Si el cambio
quedó a medias, termina como `Interrupted`: libera el bloqueo de la ejecución detenida con
`dcctl instances reclaim` y vuelve a solicitar el cambio.

### Solicitudes Bootstrap {#executor-bootstrap-requests}

Una solicitud Bootstrap declara lo que instalaría en un bloque cerrado, `spec.bootstrap`: un
`profile` (`default`, `full`, `telemetry` o `ingest-only`), un `size` (`base`, `compact`,
`perf-12k`, `perf-16k` o `perf-20k`, los nombres que admite `dcctl bootstrap --size`) y
`extraAreas` opcionales, áreas funcionales añadidas al perfil, como máximo 32 y cada una nombrada
una sola vez. No se puede declarar nada más: ni valores de Helm ni configuración de la instancia.
El bloque requiere el protocolo de ejecutor 2, pertenece solo a un Bootstrap y, como el resto de
la solicitud, no se puede cambiar una vez creado.

El ejecutor comprueba el bloque después de la versión: un Bootstrap cuya versión falta o no está
aprobada se rechaza primero como `ReleaseNotAllowed`. Después rechaza como `BootstrapInputInvalid`
un Bootstrap sin bloque, o con un perfil, un tamaño o un área que no conoce, o una combinación de
áreas que el catálogo rechaza. También rechaza como `BootstrapInputInvalid` la solicitud en la que algún área
resuelta a partir del perfil y de `extraAreas` no tenga imagen en la versión aprobada. Registra el
digest de las opciones aceptadas en `status.inputDigest`, que no cambia una vez escrito. Una
solicitud puede declarar el digest que espera en `spec.bootstrapDigest`; cuando es el digest de
otras opciones, el ejecutor la rechaza como `BootstrapDigestMismatch`; entonces `status.inputDigest` contiene el digest que el ejecutor calculó para las opciones enviadas. El orden de `extraAreas`
no cambia el digest. Ningún runner realiza un Bootstrap en esta vista previa, así que una solicitud cuyo bloque se acepta
sigue terminando `NotExecutableInThisBuild`.

### Métricas del ejecutor {#executor-metrics}

El ejecutor tiene tres contadores. El despliegue en `dc-executor-system` desactiva el endpoint
de métricas con `--metrics-bind-address=0`. Para recogerlos, cambia ese argumento a
`--metrics-bind-address=:8080` y configura Prometheus para que rastree el pod del ejecutor.
Por defecto, el Prometheus del chart omite ese espacio de nombres. Los contadores no llevan
el prefijo `devicechain_` ni etiquetas de instancia u operación.

| Métrica | Significado |
| --- | --- |
| `dc_executor_decisions_total{verdict,reason}` | Cuenta cada veredicto escrito en un recurso `InstanceOperation`, incluido `Pending` con motivo `Accepted` mientras se espera a un runner. Para los veredictos `Refused`, la etiqueta `reason` indica si falló la comprobación del registro o de la instancia de destino (`StaleEnrollment`, `InstanceExists`, `InstanceNotFound`, `StaleTarget`), la de [aprobación de la versión](#executor-approved-releases) (`ReleaseNotAllowed`) o la de [los parámetros de Bootstrap](#executor-bootstrap-requests) (`BootstrapInputInvalid`, `BootstrapDigestMismatch`). Las solicitudes que ningún runner conectado puede realizar se rechazan con `NotExecutableInThisBuild`. |
| `dc_executor_operations_skipped_total{reason}` | Operaciones que el ejecutor dejó intactas porque la solicitud indica un protocolo más reciente (`protocol`) o una acción desconocida (`action`). |
| `dc_executor_status_writes_total{kind,result}` | Intentos de escribir el estado de una `InstanceOperation` o una `ExecutorEnrollment` (`kind`), por `result`: `success`, `conflict` (otro escritor se adelantó; el ejecutor reintenta de inmediato) o `error`. Algún conflicto ocasional es normal. Una tasa sostenida de `error` significa que el ejecutor no puede escribir el estado, por lo que las operaciones quedan sin veredicto; revisa el registro del ejecutor y su RBAC. |

## Recursos personalizados {#custom-resources}

`dcctl install` define cuatro recursos personalizados de ámbito de clúster:

- **`Instance`** (`instances.core.devicechain.io`, nombre corto `dci`) — uno por instalación,
  que declara la identidad y la configuración de la instancia.
- **`InstanceConfiguration`** (`instanceconfigurations.core.devicechain.io`, nombre corto `dcic`)
  — un recurso que puede contener un documento de configuración de instancia. La definición se
  instala, pero `dcctl bootstrap` no crea ninguno y el operador no lo observa. Cada pod lee la
  configuración de la instancia del Secret de configuración de instancia montado en él.
  **Obsoleto:** el servidor de API avisa cuando se lee o se escribe uno, y una versión mayor
  posterior elimina la definición.

- **`ExecutorEnrollment`** (`executorenrollments.core.devicechain.io`, `dce`) — el registro único del propietario, la imagen fijada y las capacidades observadas del ejecutor.
- **`InstanceOperation`** (`instanceoperations.core.devicechain.io`, `dcop`) — una solicitud de operación inmutable y su decisión. Esta vista previa acepta una solicitud solo mientras hay un proceso de ejecución conectado (`dcctl executor run`), y para una instancia y una versión que el propietario aprobó.

Dos campos de una declaración `Instance` están **obsoletos**, y una versión mayor posterior los
elimina. Nada cambia para una instancia que los lleve:

- `spec.grafanaSSO` no tiene efecto. El inicio de sesión de Grafana se configura para todo el
  clúster, no por instancia.
- `spec.compact` se sustituye por `spec.size: compact`. **Conserva ambos campos; no quites
  `compact`.** dcctl escribe ambos, sigue leyendo `compact` y rechaza una declaración cuyo `size`
  es `compact` sin `compact`, así que quitarlo a mano bloquea todos los arranques iniciales y las
  actualizaciones posteriores. No hace falta hacer nada.

Install es una solicitud del clúster: prohíbe `spec.instance` y `spec.instanceUID`. Las demás acciones
requieren `spec.instance`; Upgrade y Teardown también requieren `spec.instanceUID`, mientras que
Bootstrap puede omitirlo porque su destino aún no existe. Todas requieren el `spec.enrollmentUID`
actual. Una decisión terminal incluye `Decided=True` con su motivo en `status.conditions`.
La fase, el motivo, el mensaje y la fecha de decisión terminales son inmutables; las condiciones
pueden cambiar de forma independiente para mantener sus marcas de tiempo. La retirada solo elimina RBAC de ámbito de
clúster con `app.kubernetes.io/managed-by: dcctl-executor`, con una precondición de UID, e informa
de los objetos que omite.

[`dcctl install`](./bootstrap.md#install) instala las cuatro definiciones junto con el propio
controlador. Tienen ámbito de clúster en todos los sentidos: una sola copia por clúster,
compartida por todas las instancias que haya en él, y versionada con el clúster y no con
ninguna instancia concreta. Por eso el comando que prepara un clúster es el comando que las
mueve.

`dcctl bootstrap` y `dcctl upgrade` solo leen las definiciones. Rechazan un clúster sin
definiciones, o con unas identificablemente de otra versión, e indican el comando de
instalación que hay que ejecutar. Las definiciones instaladas a mano no dejan constancia de qué
versión las puso, así que esas se dejan pasar con una nota que nombra el mismo comando, en
lugar de rechazarse.

### Estado de la instancia {#instance-status}

El operador escribe el `status` de una `Instance` a partir de sus Deployments, ReplicaSets y
Pods. Al observar cambios en estas cargas, el estado sigue el despliegue mientras avanza.
Un único operador descubre las instancias a medida que se crean sus espacios de nombres.
Sus permisos sobre Pods y ReplicaSets son `list` y `watch` en todo el clúster. Los
informadores seleccionan objetos con la etiqueta de instancia, y las lecturas de estado
se limitan al espacio de nombres de cada instancia.
La cuenta de servicio del operador puede listar Pods y ReplicaSets en todo el clúster, incluidas las especificaciones completas de los Pods.

| Dónde | Qué dice | Quién lo escribe |
|---|---|---|
| `status` | lo que el operador **observó** de las cargas de trabajo | solo el operador |
| anotaciones (`core.devicechain.io/phase`, `last-applied-by`, `last-applied-at`) | lo que la última ejecución de `dcctl` **pretendía** o hizo; la columna `OPERATION` | `dcctl` |
| el Lease `dcctl` en el espacio de nombres del operador | quién opera sobre el clúster **ahora mismo** | `dcctl` |

`OPERATION` puede mostrar `Upgrading` mientras `READY` muestra `True`. Las condiciones siguen
lo observado en el clúster. El operador también lee las fechas de certificado y el resumen de
enrutamiento de alertas publicados.

| Campo | Significado |
|---|---|
| `status.observedGeneration` | la generación de la especificación a partir de la cual se calculó el estado |
| `status.conditions` | `Ready`, `WorkloadsAvailable`, `RolloutComplete`, `BrokerCertificateValid`, `AlertsRouted`, `Progressing`, `Degraded` y `UpgradeInProgress` |
| `status.version.requested` | `spec.imageVersion` |
| `status.version.running` | etiqueta observada en los contenedores principales en ejecución, `mixed` si hay varias etiquetas o vacío si se desconoce la versión |
| `status.version.runningVersions` | etiquetas distintas observadas en los contenedores principales en ejecución, ordenadas e incluidas ambas durante una actualización gradual |
| `status.areas[]` | una fila por área funcional conocida. `enabled` refleja el perfil y las áreas adicionales. `present` indica si existe el Deployment. `ready` indica que se desean réplicas y que todas están listas. Para cada área presente, la fila incluye el recuento de réplicas, la imagen y revisión del Deployment y, cuando se conoce, la versión observada en ejecución. |
| `status.lastUpgrade` | última transición de versión observada, con `from`, `to`, `result` y las revisiones de las áreas participantes. `startedAt` y `completedAt` indican cuándo se observó el cambio. `completedAt` aparece en los resultados terminales. |

Un área habilitada sin Deployment muestra `enabled: true`, `present: false` y `ready: false`.
Esto impide que la instancia esté lista y que la actualización termine. Un Deployment
escalado a cero sigue presente y queda exento del requisito de disponibilidad. Los mensajes
de condición usan nombres del catálogo y versiones de publicación. Las etiquetas
personalizadas siguen visibles en los campos de versión. Consulta las columnas
`Running` y `Progressing` con `kubectl get dci`, y el estado completo con
`kubectl get dci <nombre> -o yaml`.

`Progressing=True` usa `RolloutInProgress` mientras convergen las cargas. Cuando es False,
usa `RolloutIdle` o `ProgressDeadlineExceeded`. `Degraded=True` indica que faltan áreas
habilitadas (`AreaMissing`), hay cargas no disponibles, el despliegue se ha estancado o ha
caducado el certificado del broker. `Degraded=False` usa `NoDegradationObserved`. Si los
Pods dejan de estar disponibles una vez desplegada su revisión, `Degraded` indica la
pérdida y `Progressing` sigue en False.

`UpgradeInProgress=True` usa `UpgradeObserved` cuando el operador observa una transición de
versión. Antes de observar una actualización, cambiar solo `spec.imageVersion` deja la condición
en False con `NoUpgradeObserved`. El intento termina con éxito cuando convergen los
Deployments participantes y sus Pods ejecutan las versiones de destino. Un área fijada a
otra versión puede dejar la versión global en `mixed` tras una actualización exitosa. Un
despliegue estancado o una reversión marca el intento como `Failed`. Una nueva revisión
puede iniciar otro intento para el mismo destino. Las condiciones terminales usan
`UpgradeSucceeded` o `UpgradeFailed`. Ambas versiones servidas exponen estos campos.

| Condición | Motivo (`reason`) | Estado | Significado |
|---|---|---|---|
| `WorkloadsAvailable` | `AllAreasAvailable` | True | cada área que quiere pods tiene todos disponibles |
| | `NoWorkloads` | False | no existe ningún Deployment de área (aún no renderizado, o eliminado), o todas las áreas están a cero réplicas |
| | `AreaMissing` | False | un área habilitada no tiene Deployment |
| | `AreaUnavailable` | False | al menos un área quiere pods y no tiene ninguno disponible |
| | `AreaDegraded` | False | cada área que solicita pods tiene al menos uno disponible, pero alguna tiene menos de los que solicita |
| `RolloutComplete` | `RolloutComplete` | True | cada Deployment ha convergido a su plantilla actual y la versión en ejecución es la solicitada |
| | `NoWorkloads` | False | no existe ningún Deployment de área |
| | `AreaMissing` | False | faltan Deployments de áreas habilitadas |
| | `AreaUnavailable` | False | la disponibilidad ha disminuido tras completarse el despliegue de una revisión |
| | `RolloutInProgress` | False | un área no ha convergido: quedan pods antiguos, o el controlador del Deployment no ha observado la última plantilla |
| | `ProgressDeadlineExceeded` | False | un Deployment informa de que su despliegue ha dejado de progresar |
| | `VersionMismatch` | False | ha convergido, pero en una versión distinta de `spec.imageVersion` |
| | `VersionUnknown` | Unknown | ha convergido, pero la versión en ejecución no se puede derivar (imágenes fijadas solo por digest) |
| `BrokerCertificateValid` | `CertificateValid` | True | el certificado TLS del broker y la autoridad que lo firmó tienen más de 30 días de vigencia |
| | `CertificateExpiringSoon` | True | uno de los dos caduca en 30 días o menos; `dcctl upgrade` renueva el certificado, pero nunca la autoridad; para renovar esta última hay que reconstruir la instancia |
| | `CertificateExpired` | False | uno de los dos ha caducado: el broker rechaza las conexiones TLS hasta que se renueve el certificado (o, si es la autoridad, se reconstruya la instancia) |
| | `CertificateNotPublished` | Unknown | no se ha publicado ninguna caducidad para la instancia (la tocó por última vez un `dcctl` anterior a esto) |
| | `CertificateUnreadable` | Unknown | la caducidad publicada no es una hora RFC 3339 |
| `Ready` | `Ready` | True | `WorkloadsAvailable` y `RolloutComplete` son ambas True, y el certificado del broker no ha caducado |
| | (el motivo de la primera condición que no es True) | False / Unknown | |

Una carga de trabajo ausente siempre se informa con un motivo; nunca se lee como sana. `Ready`
es el estado asentado: es False mientras hay un despliegue en curso aunque los pods sigan
sirviendo, así que lee `WorkloadsAvailable` para saber si la instancia está sirviendo.

#### Caducidad del certificado del broker {#broker-certificate-expiry}

El certificado TLS del broker es válido durante un año y solo se renueva cuando se ejecuta
`dcctl upgrade`, dentro de los últimos 30 días del certificado. Una instancia que nunca se
actualiza perdería por tanto el TLS del broker en el aniversario de su bootstrap sin que nada lo
avisara. `BrokerCertificateValid` es ese aviso en la propia `Instance`.

El operador no tiene acceso a los Secrets, así que no lee el certificado. `dcctl` publica cuándo
caducan el certificado y su autoridad, como dos anotaciones de la `Instance`: las fechas del
certificado del Secret del broker, escritas cuando el broker ya lo sirve (`dcctl bootstrap` y cada
`dcctl upgrade`, también uno que no renueva nada, de modo que una instancia más antigua las
obtiene en su siguiente upgrade). Si una renovación reinicia el broker y el reinicio no termina,
se conserva la fecha anterior, así que la condición peca de pesimista:

| Anotación | Valor |
|---|---|
| `core.devicechain.io/broker-certificate-not-after` | cuándo caduca el certificado del broker, RFC 3339, UTC |
| `core.devicechain.io/broker-ca-not-after` | cuándo caduca la autoridad de certificación que lo firmó |

El operador compara esas fechas con su propio reloj, así que la condición cambia con el paso del
tiempo sin que cambie nada más en el clúster: se revisa en cada límite y al menos cada hora. El
mensaje nombra la fecha, de modo que no cambia de una revisión a la siguiente.

`Ready` solo sigue al caso False. Un certificado próximo a caducar deja `Ready` como está, porque
la instancia está sirviendo y un estado que pasara a no listo por una fecha renovable enseñaría a
ignorarlo; uno caducado significa que el TLS hacia el broker falla, que es lo que `Ready` existe
para decir. `Unknown` nunca cambia `Ready`. Si las cargas de trabajo tampoco están sanas, `Ready`
conserva el motivo de las cargas de trabajo, porque es lo primero que hay que arreglar.

Las instancias con monitorización activada también reciben las alertas
`BrokerCertificateExpiringSoon` y `BrokerCertificateExpiryCritical`, que leen la caducidad del
certificado que el broker está sirviendo y no de estas anotaciones (consulta el [runbook de
alertas](./observability.md#broker-client-certificates)). La condición es lo que cubre una
instancia sin monitorización, y lo único que cubre la autoridad de certificación.

`Instance` es una API soportada. Pueden añadirse campos de estado, tipos de condición y motivos
nuevos; nada se elimina ni cambia de significado. Un lector debe tratar como Unknown un tipo de
condición o un motivo que no reconozca.

Los inquilinos **no** son recursos personalizados. Son registros de base de datos del plano de
control, creados a través de la API de administración de la instancia y la consola `/admin`, y
comparten los servicios de la instancia (consulta
[Multitenencia](../concepts/multi-tenancy.md)).

```bash
kubectl get instances      # platform
```

## La declaración de la instancia {#instance-declaration}

`dcctl bootstrap` escribe un objeto `Instance` para la instancia que va a construir. Después lo
vuelve a leer y trabaja con lo que ha leído, no con los flags que lo produjeron. Eso hace que el
registro de lo que es la instancia esté en el clúster, y no en la máquina donde se escribió el
comando:

- a qué proveedor y clúster pertenece;
- el perfil y la versión de imagen que ejecuta;
- si sus bases de datos se recuperaron desde un archivo;
- qué compilación de `dcctl` lo escribió por última vez;
- qué intentaba hacer la última ejecución.

Por tanto, un operador en una segunda máquina puede leer la instancia sin ningún estado local:

```bash
kubectl --context <kube-context> get instances
kubectl --context <kube-context> get instance <id> -o yaml
```

Parte de la especificación es **inmutable** una vez escrita. Lo que más importa es el vínculo
con el clúster, porque reescribirlo apuntaría `dcctl destroy` a un clúster distinto. Ambas
capas rechazan esa edición:

- El CRD lleva las reglas como expresiones de validación, así que el servidor de la API
  rechaza una edición a mano hecha con `kubectl`.
- `dcctl` compara esos mismos campos con la declaración que ya está en el clúster antes de
  escribir.

### Referencias de políticas de recuperación {#recovery-references}

La versión `v1beta1` de Instance está obsoleta desde v2.0 y sigue disponible durante toda la serie v2.x. Usa `core.devicechain.io/v1` en los manifiestos de Instance. Kubernetes devuelve una advertencia de obsolescencia en las solicitudes a `v1beta1`. El operador observa `v1`, la única versión de almacenamiento.

Ambas versiones admiten los campos opcionales `spec.recovery.backupPolicyRef` y `spec.recovery.escrowPolicyRef`. Cada referencia tiene un `name` y una `version` que identifican una revisión de política. Los campos solo registran referencias. Instala el CRD de Instance actualizado y usa el `dcctl` de esta versión antes de definirlos: `dcctl` conserva el bloque cuando reescribe la declaración, pero el `dcctl` de la versión anterior rechaza las escrituras de la declaración, incluidas las del bootstrap y la actualización, cuando esta contiene `spec.recovery`.

### Inventario del proveedor y planificación de adopción (vista previa) {#provider-inventory}

El proveedor de flota con alcance de proyecto ofrece inventario y planes de adopción, y su consola puede [cambiar una instancia](#provider-changes) cuando ambas partes lo han acordado. Su contrato está en `/provider/v1/openapi.yaml`. Cada elemento del inventario indica `desiredGeneration`, `ready`, `stale` y, si existe una observación, `observedAt` y `observationAgeSeconds`. `ready` es `Unknown` cuando no hay una observación de disponibilidad vigente para la generación declarada, y el proveedor estándar considera obsoleta una observación de más de 45 segundos.

Para planificar una adopción, el proveedor estándar admite instancias cuya versión registrada coincide exactamente con la de su compilación, incluida la misma versión candidata. También admite `v1.14.0`, `v1.15.0`, `v1.16.0`, `v1.17.0`, `v1.18.0` y `v2.0.0` si son anteriores a la versión del proveedor. Para cualquier otra versión, la planificación devuelve HTTP 422 con `ReleaseCatalogUnavailable`. Una compilación candidata devuelve ese error para otra candidata de la misma versión o para su futura versión final.

A partir de v2.0, la vista previa se distribuye como la imagen firmada `fleet-provider`. Sigue los [pasos de instalación del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) para habilitar la API HTTPS.

Una solicitud lleva un token de identidad del emisor configurado del proveedor, y la identidad necesita un permiso de proyecto como `inventory:read` o `adoption:plan`. Un token sin la reclamación `sid` se rechaza con HTTP 401, también cuando el actor de un verificador personalizado la omite. Un permiso indica la encarnación actual de la identidad, así que vuelve a conceder el acceso después de que la cuenta se elimine y se vuelva a crear, se deshabilite y se rehabilite, se cierren todas sus sesiones o se establezca o restablezca su contraseña o su segundo factor. Un token emitido antes del cambio conserva su encarnación anterior y funciona hasta que caduca.

En `/provider/v1/projects/{project}`, usa `POST /placements` con `placements:write` tras verificar el inquilino local en una instancia adoptada y lista. Envía el `instanceId` del inventario, el `binding` completo, el `id` permanente de plataforma, el `token` local y los orígenes `https` y `mqtt` observados. Con `inventory:read`, si pierdes la respuesta, consulta `GET /placements/{id}` o recorre `GET /placements` con `limit` y `after` (el `nextAfter` de la página anterior). `POST /placements/{id}/retire` requiere `placements:write`. Las entradas con `retiredAt` son históricas. Para los pasos y sus límites, consulta [Inquilinos en varios clústeres](./many-clusters.md).

Para un inquilino nuevo, envía los mismos datos con `name`, `tier` y un `requestId` único a `POST /placements/reserve` y pide al operador de esa instancia que ejecute `dcctl tenant create` con el `token` local como `--id`, `--name` y `--tier` (usa `--resume` si se pierde la respuesta). Tras verificar el registro local activo, repite el cuerpo exacto en `POST /placements/confirm` para publicar los orígenes o usa `POST /placements/{id}/abandon` para abandonar una reserva sin usar.

Una reserva pendiente o una entrada activa bloquea el `token` local en esa instancia. Al retirar la entrada o abandonar la reserva, liberas el `token`. Usa un `id` de directorio nuevo y, para una reserva, un `requestId` nuevo. Si repites el registro o la reserva original, recibes la entrada histórica.

### Uso de todas las instancias (vista previa) {#provider-usage}

El proveedor puede recopilar el uso diario cerrado de cada instancia inscrita y sumarlo por instancia, inquilino y mes. El propietario de cada instancia tiene que [publicar las cifras](./running-as-a-service.md#publishing-usage) y dar acceso a ellas a la identidad de Kubernetes del proveedor. El observador del clúster las lee entonces cada diez minutos con el mismo kubeconfig que usa para el inventario y las conserva en la base de datos del proveedor cuando la instancia ya no las tiene.

El endpoint de ese kubeconfig tiene que llegar siempre al mismo clúster. No pongas ahí un balanceador de carga ni un nombre DNS que apunte a varios clústeres. El proveedor detecta que el endpoint ha pasado a otro clúster, pero no puede detectar un endpoint que envía cada petición a uno distinto, y entonces podría guardar el uso de una instancia con el mismo nombre en el clúster equivocado.

Leer el uso requiere el permiso de proyecto `usage:read`. Un proveedor nuevo se lo concede a su primer administrador. Una actualización no se lo concede a nadie, ni siquiera a los administradores que el proveedor ya tiene. Para concederlo a una cuenta integrada, ejecuta `dcctl fleet-manager provider resolve --subject <correo>`, que muestra la encarnación actual de la cuenta. Después ejecuta [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant) con `--permission usage:read`, `--issuer`, `--subject` y esa `--incarnation`. Para un usuario de un proveedor de identidad externo, ejecuta solo `grant`, sin `--incarnation`. Ambos comandos necesitan además `--kube-context`, `--plan`, `--escrow`, `--passphrase-file` y un ID en `--request`, uno nuevo para cada comando.

En la [consola del proveedor](./fleet-manager.md#provider-console), abre tu proyecto y elige **Ver el uso**. La página muestra los totales del mes, un gráfico por día y una tabla de instancias. Selecciona una instancia para ver sus inquilinos, y un inquilino para ver sus días y correcciones. Un día que falta aparece rayado en el gráfico, y un día que alguna instancia aún no ha cerrado se dibuja más claro. Dos botones descargan el mes en CSV.

La consola usa la misma API que pueden usar tus propias herramientas:

| Solicitud bajo `/provider/v1/projects/{project}` | Devuelve |
|---|---|
| `GET /usage?month=2027-05` | El mes por instancia y por día |
| `GET /usage/tenants?month=2027-05&cluster=…&instance=…` | El mes de una instancia por inquilino, 50 inquilinos por página (`limit` admite hasta 100). Mientras la respuesta incluya `nextAfter`, envíalo como `after` para obtener la página siguiente |
| `GET /usage/tenant?month=2027-05&cluster=…&instance=…&tenant=…` | Los días de un inquilino, con sus correcciones. Si la fila del inquilino en la lista anterior tiene un `epoch` no vacío, añade `&epoch=…`: su ID lo usó antes un inquilino eliminado, y sin `epoch` obtienes las cifras de aquel o HTTP 404 |
| `GET /usage/export?month=2027-05&rows=month` | CSV, una línea por inquilino. Con `rows=day`, una línea por inquilino y día |

Cómo leer las cifras:

- Solo cuentan los días cerrados. Cada total indica sus `sealedDays` y `missingDays`. Es `null` cuando no hay ningún día cerrado, y nunca aparece un cero en lugar de una cifra que falta. El día de ayer falta hasta que la instancia lo cierra y lo publica.
- Los dispositivos registrados se cuentan al final de cada día. Su suma mensual es `registeredDeviceDays`: un dispositivo registrado durante todo junio suma 30.
- El día de un inquilino es `absent` cuando la instancia informó de ese día y el inquilino no estaba en ella. No es un día que falte ni un cero.
- Si la instancia cambia más tarde una cifra cerrada, la nueva sustituye a la anterior. Las `corrections` del inquilino conservan ambas.
- Cuando no se puede leer una instancia, se conservan sus últimas cifras. `ageSeconds` es el tiempo desde la última recopilación completa y `problem` indica qué ocurre: `off` (la instancia no publica nada), `denied`, `unreachable`, `unverified` (el clúster responde, pero su registro no es el que consta en el proveedor o no está verificado) o `damaged`.
- `damaged` significa que faltan algunos informes o que se rechazaron. Los demás se guardaron. Un informe se rechaza si su día aún no ha terminado, si según el reloj del proveedor tiene una fecha futura, si contiene más de 10.000 inquilinos o si con él el día llegaría a tener más de 100.000, incluidos los eliminados que el proveedor aún conserva.
- Las llamadas de IA, los envíos de conectores y los bytes almacenados aparecen en `notAvailable`, porque las instancias no los cierran.

Una instancia conserva 62 días. Si el proveedor estuvo ausente más tiempo, los días intermedios seguirán faltando. Una instancia se identifica por el ID de su clúster y su nombre, así que una que restaures en un clúster registrado con otro ID cuenta como una segunda instancia.

Eliminar un inquilino en su instancia no borra el uso que el proveedor ya ha recopilado. El proveedor conserva el ID del inquilino con sus cifras diarias y correcciones, para que los meses pasados sigan siendo correctos.

### Cambiar una instancia desde la consola del proveedor (vista previa) {#provider-changes}

La consola puede actualizar una instancia y habilitar o deshabilitar sus áreas. La adopción por sí sola
no permite nada de esto. Primero, una vez por instancia:

1. En la consola, acepta el plan de adopción de la instancia. La página de la instancia muestra entonces
   un comando `dcctl executor manage`.
2. El propietario de la instancia ejecuta ese comando en el clúster de la instancia e inicia
   [un runner](#executor-runner).
3. En la consola, una persona con el permiso `management:authorize` confirma la administración.

El propietario puede retirar la aprobación en cualquier momento. El proveedor no puede entonces solicitar
nada hasta que el propietario vuelva a aprobar.

Para cada cambio:

1. Elige el cambio y compruébalo. La consola indica qué lo impide, por ejemplo una instancia que no está
   lista, una versión que el propietario no ha permitido o un runner que no está conectado.
2. Solicítalo. Requiere el permiso `operations:request`.
3. Otra persona lo aprueba, con el permiso `operations:approve` y un inicio de sesión con un código
   de un solo uso de los últimos cinco minutos. Un código de recuperación no basta. Si nadie más puede aprobarlo, puede hacerlo quien lo solicitó, tras una espera y
   escribiendo una frase.
4. Síguelo. La consola muestra el paso actual y cómo terminó el cambio.

Nadie tiene estos permisos de forma predeterminada. Concédelos con `dcctl fleet-manager provider grant`.

Un cambio que no se puede enviar en 15 minutos falla, y no se cambió nada. Un cambio enviado se sigue
hasta que el clúster de la instancia informa de su final. Si el proveedor ya no puede conocer el
resultado, la consola lo indica y deja el cambio abierto. Revisa la instancia y después deja de seguir
el cambio.

La consola no tiene ninguna credencial de tus clústeres. Los cambios los envía el proceso que observa un
clúster, y solo si su entrada para ese clúster establece `"operate": true` y su kubeconfig tiene el rol
`dc-executor-requester`. Consulta las
[notas de configuración del proveedor](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider#changes).

### Leer la columna OPERATION {#phase}

`kubectl get instances` imprime una columna **OPERATION**, leída de la anotación
`core.devicechain.io/phase` de la declaración. `dcctl instances list` lee la misma anotación y
la muestra en palabras en su columna STATUS. Solo funciona en la máquina que arrancó la
instancia, a partir de los registros locales de esa máquina.

:::warning La operación es intención, no salud
Registra lo que **la última ejecución de `dcctl` intentaba hacer**. Nada de lo que la escribe
ha mirado un pod, y por eso `dcctl instances list` nunca dice `running`. Si las cargas de
trabajo están en marcha lo dice la columna **READY**, que el operador calcula a partir de los
Deployments (consulta [Estado de la instancia](#instance-status)).
:::

| OPERATION | STATUS en `dcctl instances list` | Qué significa |
|---|---|---|
| `Bootstrapping` | `bootstrap started, not finished` | `dcctl bootstrap` escribió la declaración y todavía no ha escrito una fase final. Así se ve también un bootstrap sano que se está ejecutando ahora mismo en otra terminal. |
| `Upgrading` | `upgrade started, not finished` | Lo mismo, para `dcctl upgrade`. |
| `Ready` | `declared ready` | El último bootstrap o upgrade terminó. No dice nada sobre los pods de hoy. |
| `Failed` | `last run failed` | El último bootstrap o upgrade devolvió un error. |
| `Destroying` | ``PART-WAY DESTROYED — re-run `dcctl destroy` `` | `dcctl destroy` empezó y no terminó. Lo escribe **antes** de borrar nada, así que un destroy interrumpido en cualquier punto posterior se ve aquí. |
| *(vacío)* | `declared, phase not recorded` | La declaración la escribió un `dcctl` anterior a la existencia de la anotación. |

Antes de actuar sobre `Bootstrapping` o `Upgrading`, comprueba si la ejecución sigue en marcha.
Una ejecución viva reescribe la fase a `Ready` o `Failed` al terminar, incluso cuando se
interrumpe con Ctrl+C. Solo una ejecución que nunca llegó a escribir su final deja uno de estos
valores atrás: una máquina que perdió la corriente, una terminal que fue matada. Ninguno de los
dos bloquea nada: `dcctl bootstrap` y `dcctl upgrade` se ejecutan sobre ellos sin objeción. El
único valor de fase sobre el que actúan los comandos es `Destroying` (consulta
[más abajo](#finalizer)).

Además de la fase, hay otra anotación sobre la que actúan.
`core.devicechain.io/bootstrap-unfinished: "true"` marca una instancia cuyo primer arranque
inicial todavía no ha terminado con éxito. Mientras está ahí, y la fase no es `Ready`,
`dcctl bootstrap` se ejecuta sobre la instancia para terminarla aunque su documento de
configuración exista. El arranque inicial o la actualización
que termina con éxito la retira en la misma escritura que registra `Ready`. No la añadas a mano:
en una instancia en marcha cuya fase no sea `Ready`, deja pasar una nueva ejecución del arranque
inicial sobre ella.

Una fila que dice `declared, unknown phase "…"` la escribió un `dcctl` más nuevo que el que la
está listando.

`dcctl instances list` comprueba algunas cosas antes de llegar a la fase. Cada una recibe sus
propias palabras en lugar de una que parezca sana:

| STATUS | Cuándo |
|---|---|
| `PART-WAY DESTROYED` | A partir del marcador de destroy de esta misma máquina, incluso cuando no se puede alcanzar el clúster |
| `cluster gone — stale local state` | El clúster ya no existe |
| `no record — destroy will guess the cluster` | Una instancia arrancada antes de que se registrara el clúster |
| `cluster present, no declaration` | El clúster existe pero no contiene ninguna declaración |
| `declaration marked for deletion` | Consulta [más abajo](#finalizer) |
| `could not check: …` | Una comprobación falló o agotó su tiempo |

### `kubectl delete instance` no termina {#finalizer}

Una declaración lleva un **finalizador**. Borrarla a mano deja el objeto en su sitio, marcado
para eliminación, hasta que `dcctl` lo libere:

```bash
kubectl delete instance prod    # no retorna; el objeto permanece, ahora terminando
```

Es deliberado, y protege dos cosas distintas:

- **La instancia.** Una declaración borrada a mano dejaría huérfana una instancia viva:
  namespaces, bases de datos, volúmenes y cargas de trabajo todos en marcha, sin nada en el
  clúster que registre a qué pertenecen.
- **El vínculo con el clúster.** Las reglas de inmutabilidad funcionan comparando la nueva
  versión del objeto con la anterior. Un objeto recreado no tiene versión anterior contra la
  que comparar, así que borrar y volver a aplicar reapuntaría el vínculo con el clúster en dos
  pasos que, por separado, parecen legítimos.

**`dcctl destroy` libera el finalizador por sí mismo**, como su último paso en el clúster: una
vez desaparecido el namespace y antes de eliminar el estado local. En el caso normal no hay
nada que hacer a mano. `destroy` nunca elimina el clúster en sí, así que este es el paso que
elimina la declaración.

Un destroy que falla deja la declaración en su sitio a propósito, salvo que falle solo al
eliminar el estado local, cuando la declaración ya no está. La declaración que queda:

- sigue registrando en qué clúster vive la instancia, que es lo que necesita una nueva
  ejecución;
- dice `Destroying` en lugar de `Ready`, de modo que el siguiente lector puede saber que está
  mirando un desmontaje en curso.

:::note Bootstrap y upgrade rechazan una instancia a medio destruir
`dcctl bootstrap` y `dcctl upgrade` sobre una declaración así se niegan, en lugar de construir
media instancia nueva sobre media instancia antigua. Para reanudar el desmontaje, ejecuta
`dcctl destroy <provider> <id>`. Si estás seguro de que no queda nada de la instancia,
retira la declaración con `dcctl instances release <id>`, que no destruye
nada.
:::

### Eliminar una declaración sin destruir nada {#release}

```bash
dcctl instances release <id> --kube-context <kube-context>
```

Esto libera el finalizador y borra la declaración. **No destruye nada.** Los namespaces, las
bases de datos, los volúmenes y las cargas de trabajo siguen todos en marcha después, y `dcctl`
deja de tener un registro de a qué pertenecen. Por eso el comando te obliga a confirmar
explícitamente que eso es lo que quieres. Existe porque, de lo contrario, un finalizador cuyo
liberador ha desaparecido dejaría al clúster con un objeto que nadie puede borrar.

Primero comprueba el operador de DeviceChain del clúster. Un clúster cuyo operador no es para el
que se construyó este `dcctl` se rechaza: ejecuta la liberación desde el `dcctl` que coincide con
el clúster, o pasa `--force` para liberarla de todos modos, con un aviso. Un clúster sin ningún
operador se deja pasar, porque una declaración que se quedó sin él es para lo que existe el
comando. Solo cambia la lista de finalizers (un patch, no una actualización de toda la
declaración), así que necesita `get` y `patch` sobre `instances.core.devicechain.io`, `delete`
sobre él, y `get` sobre `customresourcedefinitions`.

Imprime lo que va a hacer y te pide que escribas de vuelta el nombre de la instancia; `--yes`
omite esa confirmación para uso automatizado. `--kube-context` hace falta desde cualquier
máquina que no haya arrancado la instancia, ya que es lo que le dice a `dcctl` qué clúster
tiene la declaración.

Para eliminar la **instancia**, ejecuta `dcctl destroy`.

## Separación de responsabilidades

DeviceChain asigna deliberadamente cada capa a una sola herramienta:

| Capa | Herramienta | Responsabilidad |
|---|---|---|
| Infraestructura | **OpenTofu** | NATS, TimescaleDB, namespaces, ingress, TLS |
| Cargas de trabajo | **Chart de Helm** | Deployments, Services y los ConfigMaps de configuración por área |
| Ciclo de vida | **Operador** | observa el recurso `Instance` y sus Deployments y escribe el [estado](#instance-status) observado; poda los respaldos base como instantáneas de volumen a su ventana de recuperación |
| Identidad y configuración de instancia | **`dcctl`** | escribe la declaración `Instance` y el Secret de configuración de instancia que montan las cargas de trabajo |
| Configuración de negocio | API de administración de la instancia / consola `/admin`, y la API / consola propia de cada inquilino | los inquilinos y los ajustes propios de cada inquilino (como la marca) |

Cada capa se ejecuta en un momento distinto:

- **OpenTofu** se ejecuta al instalar un clúster (`dcctl install`, para los requisitos previos
  que comparten todas las instancias) y al arrancar una instancia (para el bróker y el almacén
  de eventos propios de esa instancia).
- **`dcctl install`** aplica además el operador y sus definiciones, a partir de manifiestos
  incrustados en la CLI y no a través de ninguna de las otras dos capas.
- **El chart** renderiza las cargas de trabajo.
- **El operador** observa el recurso `Instance` y los Deployments de la instancia (consulta
  [Estado de la instancia](#instance-status) para saber qué escribe).

El arranque del clúster nunca vive en el código de la aplicación ni del operador; es tarea de la
capa de infraestructura. Los módulos de OpenTofu viven en
[`deploy/opentofu`](https://github.com/devicechain-io/devicechain/tree/main/deploy/opentofu).
Aprovisionan el nivel de base de datos con guardas de retención para que sobreviva al
desmontaje de la aplicación (consulta
[Versiones y actualizaciones](./releases-and-upgrades.md#data-durability)).

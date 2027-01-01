---
sidebar_position: 5
title: Observabilidad y métricas
---

# Observabilidad y métricas

DeviceChain se distribuye con observabilidad integrada, no añadida después: cada servicio
está instrumentado con **métricas de Prometheus** y sondas de salud estándar de Kubernetes, y
`dcctl install` despliega una pila completa de **Prometheus + Grafana + Alertmanager**
en el clúster, para todas sus instancias, de modo que una instalación nueva se puede observar desde su primer minuto,
sin necesidad de armar un proyecto de monitoreo aparte.

:::note Estado
La pila de monitoreo (kube-prometheus-stack a través de `dcctl install`) y sus paneles de Grafana
están implementados y validados de extremo a extremo: un resumen de la instancia y siete paneles por etapa,
descritos en [Paneles de Grafana](./grafana-boards.md), con reglas de alerta incluidas.
:::

Las métricas (`/metrics`) y las sondas de salud (`/healthz`, `/readyz`) usan el puerto 8083 (`ops`) de los pods y del Service de cada área. Las rutas públicas `/api/<area>/...` apuntan únicamente al puerto de la API (`graphql`, 8080) y no permiten acceder a estos endpoints operativos. Si utilizas tu propio controlador de entrada, dirige la API a `graphql`, nunca a `ops`. [Endurecimiento de producción](./production-hardening.md#public-port) enumera qué sirve cada puerto y cómo comprobar el perímetro público desde fuera.

## Trazado distribuido (OpenTelemetry)

El trazado está **desactivado de forma predeterminada**. Al activarlo, las solicitudes GraphQL
y la ingesta HTTP/MQTT crean spans. W3C TraceContext sigue los eventos entrantes por NATS,
la resolución en device-management, la publicación de eventos resueltos, el almacenamiento
en event-management y event-processing. Cada servicio se identifica como `devicechain-<area>`.
Solo se propaga TraceContext; baggage queda excluido.

Configure un receptor OTLP administrado por el operador, como OpenTelemetry Collector,
Jaeger o Tempo con su receptor OTLP activado. Añada esta superposición de valores Helm
(también admitida por `dcctl bootstrap|upgrade --values`) y actualice para reiniciar los servicios:

```yaml
instance:
  config:
    infrastructure:
      tracing:
        enabled: true
        protocol: grpc
        endpoint: otel-collector.observability.svc:4317
        insecure: true
        samplingRatio: 0.1
```

El ejemplo usa texto sin cifrar dentro del clúster. Mantenga `insecure: false` para TLS.
Para OTLP sobre HTTP, use `protocol: http`, `endpoint: http://otel-collector.observability.svc:4318`
e `insecure: true`; para TLS, use una URL `https://` e `insecure: false`.
El receptor se despliega por separado; DeviceChain no lo instala.

Un endpoint HTTP sin ruta publica en `/v1/traces`; indique una ruta (para un receptor tras un
prefijo) y se usa tal cual. El exportador sigue leyendo las variables estándar
`OTEL_EXPORTER_OTLP_*`, por lo que, si las define en un pod, pueden anular estos valores.

El muestreo respeta al padre entre servicios de DeviceChain: una traza muestreada en el primer
servicio sigue muestreada en el resto del flujo. El `traceparent` de un dispositivo o de quien
llama a la API nunca decide el muestreo: la solicitud inicia una traza local nueva enlazada a la
del llamante. Los eventos que fallan la resolución y van a la cola de errores, y los eventos
republicados para reintento, inician una traza nueva en lugar de continuar la original.
Si se omite `samplingRatio`, se muestrea el 10 % de las nuevas trazas raíz. El valor explícito
`0` no muestrea nuevas raíces y `1` las muestrea todas. Empiece con un valor bajo en flotas
ocupadas y auméntelo brevemente para diagnosticar problemas. Nunca se registran credenciales,
tokens de dispositivos, variables GraphQL ni el texto de los documentos. Se registran el ID
del tenant, transporte, nombre de operación y estado HTTP.

El trazado consume CPU, tráfico de red, bytes de cabeceras y almacenamiento del receptor.
Dimensione juntos la retención y el muestreo. Para desactivarlo, establezca `enabled: false`
y reinicie; desactivado, no crea exportadores ni goroutines de trazado.

## Lo que expone cada servicio

Cada servicio de área funcional se instrumenta a sí mismo con métricas de cliente de Prometheus y
sirve las dos sondas estándar de Kubernetes:

- **`/healthz`** — vitalidad (liveness): ¿puede el proceso seguir haciendo su trabajo, o necesita un
  reinicio? Falla una vez que la conexión del servicio con el broker de mensajería se ha cerrado de
  forma definitiva, de modo que Kubernetes reinicia el pod. Un bucle que lee mensajes de un flujo
  también termina el proceso cuando sus lecturas siguen fallando durante dos minutos sin ninguna
  respuesta del broker de mensajería entre medias, y Kubernetes lo reinicia después. Hasta entonces
  reintenta con una pausa creciente de hasta cinco segundos. Un bucle sobre un flujo tranquilo
  comprueba cada pocos segundos que el broker sigue respondiendo, y una reconexión al broker también
  cuenta como respuesta, así que dos fallos separados por minutos cuentan como dos y no como uno
  largo. Esperar a un broker inaccesible no cuenta como lectura fallida. La desconexión
  continua tiene su propio límite. Consulta [Un contenedor que se reinició](#container-restarts).
- **`/readyz`** — disponibilidad (readiness): ¿está listo para recibir tráfico? Un servicio que no está
  listo se mantiene fuera de rotación por su Service de Kubernetes (consulta
  [Despliegue y operador](./kubernetes-operator.md)).

Debido a que cada pod habla las mismas convenciones, la pila de monitoreo recolecta métricas de
toda la instancia de manera uniforme; no hay trabajo de integración por servicio.

**Durante una caída del broker**, el servicio puede seguir listo para recibir tráfico.
Busca `Disconnected from NATS` y `Reconnected to NATS` en el registro. El cliente
guarda las publicaciones en el búfer hasta el límite de tamaño habitual. Un mensaje
puede llegar al reconectarse aunque haya vencido el plazo de confirmación.
Comprueba el resultado antes de reintentar el envío.

Si la conexión principal o la de identidad permanece interrumpida **durante
aproximadamente una hora**, el servicio cierra la conexión afectada y descarta sus
mensajes pendientes. Cada reconexión correcta reinicia el cómputo. Si solo falla
la conexión de reproducción, el servicio sigue funcionando. Los mensajes de MQTT
externo tienen un límite independiente de aproximadamente una hora en las colas
locales desde su admisión para la decodificación. Esta espera se puede sumar al
tiempo de desconexión, por lo que un mensaje puede llegar más de una hora después.

Busca `NATS outage limit reached` en el registro y HTTP 503 en `/healthz`.
Kubernetes reinicia el pod. Si el bróker sigue caído, el servicio espera hasta
60 segundos por la conexión principal al arrancar. Si el arranque falla,
Kubernetes vuelve a intentarlo. Los consumidores duraderos continúan desde la
última confirmación. Las lecturas almacenadas solo en memoria pueden perderse.

### Resultados de los mensajes {#message-results}

La mayoría de los servicios que consumen un flujo cuentan cada mensaje que terminan de tratar en un
contador llamado `devicechain_<area>_<loop>_messages_total`, por ejemplo
`devicechain_eventmanagement_persist_messages_total`. Su etiqueta `result` indica qué fue del
mensaje:

| Resultado | Qué fue del mensaje |
| --- | --- |
| `ok` | Se trató. |
| `invalid` | El servicio puede descartar un mensaje sin inquilino o enviar a `failed-events` un evento ilegible de un inquilino conocido. |
| `unwanted` | El servicio rechazó el mensaje, por ejemplo porque el dispositivo estaba deshabilitado. |
| `failed` | Se abandonó y se registró, como carta muerta o en el flujo `failed-events`. |
| `dropped` | Se abandonó tras su última entrega y deliberadamente no se registró, porque lo que habría actualizado se puede reconstruir. |
| `retry` | Su tratamiento falló por una causa que puede desaparecer, así que se dejó para que se entregue de nuevo. |
| `erased` | Su inquilino se ha eliminado y la base de datos del servicio rechazó la escritura. Se liquidó en la misma entrega en que llegó y no se registró en ningún sitio. Consulta [Eliminación de inquilinos](./tenant-deletion.md#database-writes). |

Todos los resultados se exportan a cero desde que arranca el servicio, así que una alerta sobre el
aumento de uno de ellos ve el primer mensaje contado, no solo el segundo. La única excepción es un
mensaje contado antes de que Prometheus haya leído el pod por primera vez: la serie se ve por primera
vez en 1, lo que no es un aumento.

Cada servicio puede servir además perfiles del runtime de Go en un listener propio. Está
desactivado por defecto; consulta [Perfilar un servicio](#profiling).

## Registros {#logs}

Por defecto, los servicios escriben registros JSON estructurados en stderr, un objeto por línea.
Para usar el formato de consola, asigna un valor no vacío a `DC_LOG_CONSOLE`. Cada entrada
lleva la `instance` y el `area` de los que procede, y `tenant` cuando el pod atiende a un solo
tenant, de modo que un pipeline de registros puede filtrar por ellos sin analizar los mensajes.

### El nivel de registro

Cuánto registra un servicio se fija una sola vez para toda la instancia, con
`infrastructure.logging.level` en la configuración de la instancia. Acepta exactamente uno de
estos valores, en minúsculas:

| Nivel | Lo que se obtiene |
| --- | --- |
| `trace` | Todo, incluidos los diagnósticos más detallados. |
| `debug` | Líneas de diagnóstico, algunas escritas una vez por mensaje en la ruta de ingesta. |
| `info` | **El valor por defecto.** Arranque, apagado, configuración y eventos relevantes. |
| `warn` | Solo advertencias y errores. |
| `error` | Solo errores. |

Cualquier otro valor, incluidos `INFO`, un número o un valor con un espacio, se rechaza: el
servicio no arranca, y su registro nombra la clave y los valores aceptados. No existe ningún
nivel que desactive el registro de errores.

`debug` y `trace` sirven para diagnosticar un problema, no para operar. En la ruta de ingesta
escriben una línea por cada mensaje de dispositivo, así que a ritmos de producción multiplican
el volumen que tiene que transportar su pipeline de registros.

Cada servicio arranca en `info` y cambia al nivel configurado en cuanto ha leído la
configuración de la instancia, al principio del arranque. Registra una línea que indica a qué
nivel ha cambiado, escrita antes del cambio para que aparezca incluso con `warn` o `error`.

El nivel forma parte de la configuración montada, no es algo que un servicio en ejecución
recargue. Cambiarlo cambia la suma de comprobación de la configuración, y los pods se
reinician con el nuevo valor.

**Quién puede cambiarlo depende de cómo se instaló la instancia:**

- **Instalada con `dcctl bootstrap`:** la instancia se ejecuta en `info`, y `dcctl` aún no
  tiene ninguna opción para cambiar el nivel. No edite a mano el Secret de configuración para
  sortearlo: `dcctl` escribe ese Secret por sí mismo y lo reemplaza en su siguiente ejecución,
  y una edición hecha fuera de `dcctl` tampoco reinicia los pods.
- **Instalada directamente desde el chart de Helm:** fíjalo junto con sus demás valores, por
  ejemplo `--set instance.config.infrastructure.logging.level=debug`.
- **Instalación del chart con `instance.existingSecret`:** añade `logging.level` bajo
  `infrastructure` en el documento que tú proporcionas, y actualiza
  `instance.existingSecretChecksum` con la suma de comprobación del nuevo documento. Esa suma
  es lo que reinicia los pods; sin ella, el nuevo nivel no se aplica.

:::note La salida de depuración estaba activada por defecto
Antes de que el nivel de registro fuera configurable, todos los servicios registraban en
`debug` lo pidiera alguien o no. Si compara registros de una instancia actualizada a través de
ese cambio, las líneas por mensaje de la ruta de ingesta, las confirmaciones de lectura y
escritura del broker y diagnósticos similares ya no aparecen en el nivel por defecto. No se ha
perdido nada: fija `debug` para volver a verlos.
:::

### Líneas que se escriben en todos los niveles {#audit-lines}

Un tipo de línea ignora el nivel: el registro que escribe el servicio `mcp` por cada llamada de herramienta de IA. No lleva campo `level` y se escribe también con `warn` y `error`, porque bajar la verbosidad no es una decisión de dejar de auditar. Selecciónalo por su campo `audit`; su formato se describe en [Qué se registra](../concepts/mcp.md#audit).

### Lo que nunca se registra

El documento de configuración propio de un servicio nunca se escribe en el registro, en ningún
nivel. En su lugar, el servicio registra un hash corto del documento (`config_sha256`, los
primeros 16 caracteres hexadecimales de su SHA-256). Para comprobar qué configuración está
ejecutando un pod, calcule el hash de la entrada de ese servicio en el ConfigMap de
configuración renderizado y compare ambos.

### Mensajes de la base de datos

La actividad de la base de datos se registra con el mismo registrador que todo lo demás:
líneas JSON con los campos `instance` y `area` del servicio, filtradas por el
`infrastructure.logging.level` configurado. Una sentencia que falla se registra en `error`
(`database statement failed`, con el mensaje de la base de datos en `error`), y una que tarda
más de 200 ms en `warn` (`slow database statement`). Cada línea lleva la sentencia (`sql`),
las filas afectadas (`rows`), su duración en milisegundos (`elapsed_ms`) y el código que la
emitió (`caller`). Una consulta que no encuentra filas no ha fallado, así que nunca se registra
como un fallo; solo se registra si es lenta, o con `sqlDebug` activado.

El registro de todas las sentencias es un interruptor aparte, por servicio: `sqlDebug` en la
configuración del almacén de datos de un servicio. Sus líneas se escriben en `info`, así que un
nivel `warn` o `error` las oculta.

El campo `sql` muestra los marcadores de una sentencia (`$1`, `$2`, …), nunca los valores
asociados a ellos, en cualquier nivel y con `sqlDebug` activado. El mensaje de error de la
propia base de datos se registra tal cual, y algunos citan el valor que rechazaron (por
ejemplo, `invalid input syntax for type uuid: "…"`).

## La pila de monitoreo

[`dcctl install`](./bootstrap.md#install) aprovisiona el monitoreo como uno de sus módulos
de OpenTofu integrados, **activado por defecto** (`--no-monitoring` lo omite, y también
`--compact`): la misma capa que aprovisiona la base de datos relacional, cert-manager e
ingress también levanta
[kube-prometheus-stack](https://github.com/prometheus-community/helm-charts/tree/main/charts/kube-prometheus-stack)
(Prometheus, Grafana y Alertmanager). Se instala una vez por clúster, y observa a todas las
instancias arrancadas en ese clúster:

- **Recolección entre espacios de nombres (cross-namespace)** — Prometheus se ejecuta en su propio espacio de nombres y recolecta métricas de
  los servicios de cada instancia a través de los espacios de nombres, de modo que una sola pila observa todo el
  despliegue.
- **Los paneles se distribuyen con la plataforma** — los paneles de Grafana viven en el chart de Helm
  (`deploy/helm/devicechain/dashboards/`) y son importados automáticamente por el sidecar de
  paneles de Grafana. Un panel nuevo es un cambio de chart, no una importación manual.
- **Una carpeta por instancia** — cada instancia tiene su propia carpeta de Grafana,
  `devicechain-<instancia>`, con su propia copia de cada panel. Cada copia está acotada a
  esa instancia y lleva su id en el título; no hay selector de instancia que ajustar. Los
  archivos de `dashboards/` son plantillas que el chart genera por instancia, no paneles
  para importar a mano. La carpeta proviene de una anotación
  `grafana_folder: devicechain-<instancia>` en cada ConfigMap de panel, y solo un sidecar
  configurado para leerla organiza los paneles en carpetas: el sidecar debe ejecutarse con
  `FOLDER_ANNOTATION=grafana_folder` y su proveedor de paneles debe tener
  `foldersFromFilesStructure: true`. La pila que despliega `dcctl install` fija ambos. Si
  instaló con `--no-monitoring` y apunta su propio sidecar de Grafana a estos ConfigMaps
  sin ellos, la anotación se ignora y los paneles de todas las instancias quedan planos en
  un mismo lugar: siguen siendo paneles separados, cada uno acotado a su propia instancia,
  solo que sin carpetas.
- **Las instancias de un clúster mantienen sus paneles separados** — una vez que todas las
  instancias de un clúster usan un chart con carpetas por instancia, eliminar o actualizar
  una deja intactos los paneles de las demás. Hasta entonces, las instancias que aún usan un
  chart anterior comparten un panel por cada tablero fuera de cualquier carpeta de
  instancia, y actualizar cualquier instancia elimina ese archivo compartido: el panel de
  una instancia anterior falta hasta que el sidecar de paneles de Grafana vuelve a
  explorar. Un clúster cuya pila de monitoreo es anterior a esta organización muestra los
  paneles de todas las instancias fuera de sus carpetas hasta que se vuelva a ejecutar
  `dcctl install`.
- **Los enlaces antiguos dejan de funcionar** — los antiguos ids compartidos de los paneles
  (`dc-event-processing-ops`, `dc-command-delivery-ops`) no los usa ninguna instancia
  actualizada, así que los marcadores que apuntan a ellos dejan de funcionar una vez que
  todas las instancias se actualizan.
- **Destruir una instancia deja una carpeta vacía** — sus paneles se eliminan, pero su
  carpeta `devicechain-<instancia>`, ya vacía, permanece en Grafana; elimínala a mano.

### Actualizar la pila

Volver a ejecutar `dcctl install` actualiza la pila de monitoreo a la versión que fija este lanzamiento. Helm nunca
actualiza las definiciones de recursos personalizados de un chart, así que la pila
ejecuta primero el Job de actualización de CRD del propio chart: un Job de corta duración en el
espacio de nombres `monitoring` aplica del lado del servidor las CRD de Prometheus Operator antes de
que arranque el nuevo operador, y no hay nada que aplicar a mano. El Job descarga dos imágenes
(`busybox` y `registry.k8s.io/kubectl`); un clúster sin ruta a esos registros debe replicarlas antes.

Pasar de la pila de versiones anteriores a esta cruza una versión mayor de Prometheus (de 2 a 3) y
una de Grafana (de 11 a 13). Prometheus, Alertmanager y Grafana se reinician una vez; el inicio de
sesión de administrador de Grafana, su Service `ClusterIP` y las carpetas de paneles por instancia no
cambian. Prometheus conserva sus métricas en un clúster con volumen persistente y arranca vacío en un
clúster local, que las guarda solo en el disco del nodo.

## Enrutar las alertas a una persona {#alert-routing}

La plataforma incluye reglas de alerta que vigilan la pérdida de datos, los consumidores atascados,
las copias de seguridad que fallan y los certificados a punto de caducar. Una regla solo sirve si
alguien se entera cuando se dispara, y de fábrica nadie se entera: Alertmanager arranca con un
receptor que descarta todas las alertas. Una instancia en ese estado lo indica.
`dcctl instances list` muestra `ALERTS NOT ROUTED` junto a ella, y la condición `AlertsRouted` de la
instancia es `False`. La condición no hace que la instancia deje de estar lista.

Da un receptor a Alertmanager al instalar, o más tarde en cualquier instancia:

```bash
# Un webhook: los relés compatibles con Slack, PagerDuty, Opsgenie y la mayoría de las herramientas de incidentes lo aceptan.
dcctl install local --alert-webhook https://hooks.example.com/services/T000/B000/XXXX

# Correo electrónico. La contraseña se lee de un archivo para que no quede en el historial del shell.
dcctl install local \
  --alert-email oncall@example.com --alert-email backup@example.com \
  --alert-smtp-host smtp.example.com:587 --alert-smtp-from alerts@example.com \
  --alert-smtp-user alerts --alert-smtp-password-file ~/.secrets/smtp-password

# Cambiarlo más tarde sin tocar los requisitos previos del clúster.
dcctl upgrade local my-instance --alert-webhook https://hooks.example.com/services/T000/B000/YYYY
```

- **Una alerta `critical` silencia tanto `warning` como `info`** para el mismo nombre de alerta y namespace.
  Las rutas generadas descartan `InfoInhibitor` y envían `Watchdog` por separado.
  Si no configuras su webhook, también descartan `Watchdog`.
- **Las URL y la contraseña SMTP se guardan en un Secret** (`dc-alertmanager-config`, en el namespace
  `monitoring`), no en el estado de la infraestructura de tu máquina. La instancia solo registra qué
  tipos de receptor existen.
- **Indicar cualquier opción `--alert-*` vuelve a declarar todo el enrutamiento.** `--alert-email`
  por sí sola elimina un webhook configurado antes. Una ejecución sin ninguna opción `--alert-*` deja
  el enrutamiento como está, de modo que volver a ejecutar `dcctl install` para cambiar otra cosa no
  lo deshace. `--clear-alert-routing` lo elimina.
- **`dcctl upgrade` solo puede cambiar un clúster que `dcctl install` haya preparado.** Un clúster
  instalado con una versión anterior debe ejecutar `dcctl install` una vez, con las mismas opciones
  de antes más las de alertas. Aplica los requisitos previos del clúster en el sitio.
- **Sin la pila de monitoreo no hay enrutamiento.** Con `--no-monitoring` la instancia no genera
  reglas de alerta y se rechazan las opciones `--alert-*`.

### Saber cuándo se ha detenido el propio sistema de alertas

Si Alertmanager está caído o no alcanza su receptor, no llega ninguna alerta, y un clúster sin
alertas se ve igual que uno sano. Para esto existe la alerta `Watchdog`, que se dispara siempre, por
diseño. Envíala a un servicio de interruptor de hombre muerto (Healthchecks, Dead Man's Snitch,
Cronitor) que te avise cuando los avisos dejen de llegar:

```bash
dcctl install local --alert-webhook https://hooks.example.com/... \
  --alert-watchdog-webhook https://hc-ping.example.com/your-check-uuid
```

El Watchdog se envía a su propio receptor una vez por minuto y nunca al receptor que lee una persona.
Sin `--alert-watchdog-webhook` se descarta, y la condición `AlertsRouted` indica que un sistema de
alertas en silencio pasaría inadvertido.

### Receptores más allá del webhook y el correo

`--alert-config <archivo>` usa tu propia configuración de Alertmanager tal cual. Úsala para receptores
de Slack, PagerDuty, Opsgenie o Teams, o para enrutar por etiquetas. No se puede combinar con las
demás opciones `--alert-*`. `dcctl` comprueba que el archivo se analiza, que cada ruta nombra un
receptor definido en el archivo y si algún receptor entrega a alguna parte. No envía ningún mensaje
de prueba, y no es el analizador de Alertmanager: ejecuta antes `amtool check-config` sobre el archivo, porque un Alertmanager que rechaza una configuración sigue funcionando con la anterior. Enruta la alerta `Watchdog` dentro de tu archivo: `dcctl` la cuenta como enrutada cuando
una ruta selecciona `alertname = "Watchdog"` y su receptor entrega.

Cada alerta incluye un `runbook_url` que abre su entrada en la [Guía de alertas](./alert-runbook.md),
de modo que una notificación enlaza directamente con lo que significa y lo que hay que hacer.

## Iniciar sesión en Grafana

Por defecto, usa el **inicio de sesión de administrador** de Grafana. Si tu clúster tiene
configurado OAuth de DeviceChain para Grafana (`monitoring_grafana_oauth_enabled`), también
puedes usar el [Inicio de sesión único](../concepts/single-sign-on.md) de DeviceChain.
Solo las cuentas con el atributo `sudo` pueden iniciar sesión de esta forma.

Las métricas son a nivel de instancia y entre inquilinos, por lo que Grafana es una superficie
de *operador*, no algo a lo que los usuarios de inquilinos puedan acceder. Los inquilinos ven
sus propios datos a través de la consola y los paneles, nunca a través de Grafana.

### Acceder a Grafana

La pila que despliega `dcctl install` no publica ninguna ruta de ingress para Grafana; su
Service es `ClusterIP`. Haz un port-forward y abre `http://localhost:3000/`:

```bash
kubectl -n monitoring port-forward svc/kube-prometheus-stack-grafana 3000:80
```

### La contraseña de administrador

Inicia sesión como `admin`. La contraseña la genera `dcctl install` y se guarda en el Secret
`dc-grafana-admin` del espacio de nombres `monitoring`, clave `admin-password`:

```bash
kubectl -n monitoring get secret dc-grafana-admin -o jsonpath='{.data.admin-password}' | base64 -d
```

El informe de la instalación imprime estos mismos dos comandos. Grafana se ejecuta **una vez
por clúster**, así que este es el inicio de sesión *del clúster*, compartido por todas las
instancias que hay en él, no una contraseña por instancia. Rotarla deja fuera a los operadores
de todas las instancias de ese clúster, no solo a los de la suya.

### Rotarla

Volver a ejecutar `dcctl install` **conserva** la contraseña: el Secret se vuelve a leer y se
reutiliza, y solo se genera una nueva cuando el Secret no existe. Editar el Secret a mano
tampoco la rota: Grafana lee la contraseña del Secret como variable de entorno al arrancar,
un Secret modificado no reinicia nada, y Grafana sigue aceptando la contraseña con la que
arrancó mientras el Secret nombra una que nunca ha visto. Para rotarla a propósito, ejecuta
los tres pasos:

```bash
# Usa el proveedor y las opciones originales. Este ejemplo regenera el Secret en el clúster local por defecto.
kubectl -n monitoring delete secret dc-grafana-admin
dcctl install local
kubectl -n monitoring rollout restart deployment/kube-prometheus-stack-grafana
```

:::caution
No omita el reinicio. Tras los dos primeros pasos el Secret contiene una contraseña nueva y
Grafana sigue aceptando la anterior, así que la rotación parece hecha y no lo está, y la
siguiente persona que lea el Secret no podrá iniciar sesión. El reinicio es lo que la aplica,
y funciona porque el Grafana desplegado no conserva una base de datos persistente.
:::

## El panel de operaciones de event-processing

El motor DETECT/REACT (consulta [Procesamiento de eventos](../concepts/event-processing.md))
es el componente que un operador más necesita vigilar, y se distribuye con un panel de Grafana
dedicado y alertas. El motor emite métricas orientadas al operador, incluido
un **indicador de retraso del consumidor (consumer-lag gauge)**: cuánto se ha retrasado la detección respecto al
flujo de eventos resueltos, y **recuentos de disparo de reglas**, de modo que "¿el motor de alarmas está al día, y qué
está haciendo?" se puede responder de un vistazo. El panel se describe, junto con el resto del conjunto,
en [Paneles de Grafana](./grafana-boards.md#event-processing-board).

## Mensajes que un consumidor nunca leyó {#unread-loss}

Cada flujo (stream) de JetStream tiene un límite. Cuando un flujo está lleno descarta sus mensajes
**más antiguos** para hacer sitio, de modo que la ingesta sigue funcionando. Un consumidor que aún no
había leído un mensaje cuando se descartó no lo leerá nunca. Los dos flujos de ingesta cuya pérdida
serían datos de dispositivos rechazan eventos nuevos antes de que eso le ocurra al consumidor que no
puede perderlos (consulta [Contrapresión en la ruta de ingesta](#ingest-backpressure)). Todos los
demás flujos, y todos los demás consumidores, se cubren aquí. El broker no informa de esta pérdida,
así que cada servicio la mide para cada consumidor duradero que lee, y estas alertas vigilan el
resultado:

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `JetStreamDurableUnreadNearFull` | warning | Durante 5 minutos, los mensajes que un consumidor aún no ha leído han ocupado más del 80% de la capacidad de su flujo. Todavía no se ha perdido nada. Los mensajes que ya leyó no cuentan, así que un flujo lleno de historial ya procesado no la dispara. Cuando la cola sin leer llega al límite, el flujo descarta los mensajes más antiguos y este consumidor nunca procesará los que no había alcanzado. Para el consumidor de detección de `event-processing` mide el consumidor, no el punto de control desde el que la detección vuelve a leer; el punto de control nunca va por detrás de lo que el consumidor ha confirmado, así que el número es al menos lo que la detección podría perder. | Averigua por qué el consumidor va lento: los registros de su servicio, su base de datos, `JetStreamDurableFallingBehind`. Si el tráfico ha superado el flujo, aumenta su límite y, con él, el volumen de JetStream. Los dos consumidores que frenan la ingesta los cubre `JetStreamUnreadBacklogNearFull` (consulta [Contrapresión en la ruta de ingesta](#ingest-backpressure)). |
| `JetStreamCaptureBacklogWillOverflow` | critical | El stream de captura, que guarda los eventos de los dispositivos MQTT hasta que `event-sources` los reenvía, se llenará en menos de diez minutos al ritmo al que creció su atraso sin reenviar en los últimos tres, y ese atraso es al menos el 10% del límite. El broker ya confirmó cada uno de esos eventos a su dispositivo, así que nada puede rechazarlos: una vez lleno, el stream descarta los más antiguos sin reenviar (`JetStreamDurableLostUnread`) y los dispositivos nunca se enteran. Salta minutos antes que `JetStreamDurableUnreadNearFull`, porque un atraso rápido puede pasar de vacío a descartar en menos de sus 5 minutos. | Los dispositivos publican más rápido de lo que `event-sources` reenvía. Si `event-sources` no está ocupado en CPU, el límite es su ventana de publicación: `devicechain_eventsources_jetstream_publish_window_full_seconds_total{writer="capture"}` crece cerca de un segundo por segundo. Añade réplicas de `event-sources`, cada una con su propia ventana: `capture.publishWindow` ya vale por defecto su máximo, 1024, así que súbelo solo si se bajó. Si salta `JetStreamIngestBackpressureEngaged`, el consumidor lento está más abajo. Para ganar tiempo, sube `streamMaxBytes` junto con el volumen de JetStream, y también `streamMaxMsgs` si el stream se llena antes por número de mensajes (cargas pequeñas); el stream de captura toma esos límites completos y `event-sources` los aplica al reiniciarse. |
| `JetStreamCaptureBacklogGrowing` | warning | El aviso temprano de `JetStreamCaptureBacklogWillOverflow`. El stream de captura, que guarda los eventos de los dispositivos MQTT hasta que `event-sources` los reenvía, se llenará en menos de veinte minutos al ritmo al que creció su atraso sin reenviar en los últimos cinco, y ese atraso es al menos el 10% del límite. El broker ya confirmó cada uno de esos eventos a su dispositivo, así que nada puede rechazarlos: una vez lleno, el stream descarta los más antiguos sin reenviar (`JetStreamDurableLostUnread`) y los dispositivos nunca se enteran. En una prueba de carga la alerta crítica saltó dos minutos antes de que empezara la pérdida; esta deja tiempo para añadir capacidad antes. | Los dispositivos publican más rápido de lo que `event-sources` reenvía. Añade ya réplicas de `event-sources`, cada una con su propia ventana de publicación, y revisa su CPU y `devicechain_eventsources_jetstream_publish_window_full_seconds_total{writer="capture"}`. Si salta `JetStreamIngestBackpressureEngaged`, el consumidor lento está más abajo. Para ganar tiempo, sube `streamMaxBytes` junto con el volumen de JetStream. |
| `JetStreamCaptureLeaderChanged` | warning | El stream de captura cambió de líder en los últimos 15 minutos durante la ingesta activa. La información del broker se consulta cada 30 segundos. Una elección entre muestras que vuelve al mismo broker puede pasar inadvertida. | Consulta `MqttCaptureGapSuspected` y el panel Ingest. Revisa la CPU y los logs del broker para detectar `Leader falling behind, stepping down` y comprueba si los líderes de captura e inbound-events comparten broker. Programa los reinicios planificados con poco tráfico. |
| `MqttCaptureGapSuspected` | warning | Una elección del líder de captura MQTT con cobertura en modo fail-open tuvo un límite inferior conservador positivo en los últimos 15 minutos. | Consulta la estimación y la cobertura en Ingest. Revisa el líder y el cuórum de captura, así como los logs, la CPU y el almacenamiento del broker. Con `infrastructure.nats.mqttFailClosed` activado, la ingesta QoS 1 lee del almacén de mensajes MQTT y evita esta brecha de captura. |
| `MqttCaptureGapUnestimated` | warning | Un incidente de captura MQTT en modo fail-open registrado en los últimos 15 minutos terminó sin estimación: el déficit de captura no se estabilizó en 20 segundos (`recovery_timeout`, normalmente un broker sobrecargado durante el cambio), no había un punto de control anterior (`no_checkpoint`), el muestreador perdió de vista los cambios de líder durante más tiempo del que puede estimar mientras los dispositivos publicaban (`advisory_interrupted`, una desconexión del broker o un relevo del muestreador), tras la estabilización, la última lectura y al menos dos tercios de las lecturas de una ventana móvil de al menos 10 segundos situaron el déficit por encima del límite superior del incidente más la tolerancia (`deficit_grew`), las lecturas posteriores al cambio situaron el déficit por debajo del punto de control anterior en más de lo que había oscilado el retraso de la captura, porque la captura iba muy retrasada en ese punto de control, así que no pueden acotar la pérdida (`recovery_unusable`), o un stream cambió durante el incidente. El número de eventos confirmados que la captura no registró es desconocido y puede ser grande. | Consulta en Ingest el déficit observado, que no es ni un límite inferior ni uno superior. Revisa la CPU del broker y el líder y el cuórum de captura, y concilia los dispositivos con los eventos almacenados en la ventana del incidente. Con `infrastructure.nats.mqttFailClosed` activado, la ingesta QoS 1 evita esta brecha de captura. |
| `JetStreamReaderForeignDropped` | warning | El lector de captura de dispositivos descartó, en los últimos 15 minutos, mensajes guardados bajo un subject que no lee (`devicechain_*_jetstream_reader_foreign_dropped_total`). El broker le entrega todo el stream de captura, y el lector se queda solo con los subjects en los que los dispositivos publican telemetría. Una publicación de un dispositivo nunca llega ahí bajo otro subject, así que un mensaje descartado entró en el stream por otra vía, muy probablemente un consumidor push de otro stream cuyo subject de entrega es un subject de telemetría de dispositivo. No se reenvió nada y no falta ningún evento de dispositivo. Busca el consumidor push (`nats consumer ls` en cada stream) y la credencial que lo creó. event-sources registra el subject y la secuencia del primer mensaje que descarta. |
| `FailedEventsSustained` | warning | Se han rechazado o no se han podido almacenar eventos a más de uno por segundo por un mismo motivo durante 15 minutos. Puede ser un solo dispositivo enviando a esa velocidad o muchos dispositivos fallando a la vez. | La etiqueta `reason` indica el motivo. Abre **Fallos de ingesta** en la consola (o consulta `failedEvents`) para ver los dispositivos y lo que dijo la plataforma: `unauthenticated` es una credencial incorrecta o ausente en muchos dispositivos, `device_not_found` son dispositivos nunca registrados o que envían un token equivocado, `not_gateway_child` es una pasarela que publica para dispositivos que no tiene, `api_call_failed` es un servicio de la plataforma que falla. Nada se reenvía automáticamente: corrige la causa para que se acepten los siguientes eventos. Si la reproducción está habilitada, puedes reproducir aquí los eventos aptos. Consulta [Por qué no aparecen los datos de mi dispositivo](../guides/why-isnt-my-data-showing-up.md). |
| `JetStreamStreamNearFull` | info | Un flujo que guarda registros para un operador, en lugar de mensajes que procesa un servicio, lleva 10 minutos por encima del 80% de su límite (en bytes o en mensajes). Son los registros de mensajes que fallaron (`failed-decode`, `failed-events`, `connector-dispatch.dead`), `max-deliveries`, y `dead-letters` mientras `user-management`, que guarda sus cartas muertas, no informe de que lo lee. Nada procesa lo que contienen, así que cuando se llenan descartan registros que nadie ha mirado. Los flujos que leen los servicios no se cubren: conservan una semana de historial que normalmente está cerca del límite, y las alertas de esta tabla vigilan a sus consumidores. | Busca qué lo está llenando: un decodificador que rechaza los mensajes de un dispositivo, eventos que no se pueden resolver o guardar, un conector cuyo destino rechaza todos los envíos. En `dead-letters`, comprueba que `user-management` está en marcha. Aumenta el límite solo si hay que conservar los registros más tiempo. La configuración predeterminada de Alertmanager de kube-prometheus-stack suprime las alertas `info`, así que enrútela explícitamente si la quiere recibir. `failed-events` lo lee el índice de eventos fallidos (event-management), así que mientras ese lector informa, esta alerta lo deja fuera y `JetStreamDurableUnreadNearFull` vigila el atraso del lector. |
| `JetStreamDurableLostUnread` | critical | Un consumidor pasó por encima de mensajes que se eliminaron antes de que los leyera. Nunca se procesaron. | Si en ese momento se estaba eliminando un tenant, es lo esperado: la eliminación borró mensajes a los que el consumidor aún no había llegado. Si no, el flujo estaba lleno mientras este consumidor iba atrasado. O bien el límite es demasiado pequeño para el tráfico, o bien el consumidor es más lento que su productor. En una instancia con la [confirmación MQTT con cierre ante fallo](#mqtt-fail-closed) activada, el durable del stream de captura no dispara esta alerta, porque las copias que ese stream descarta se pueden omitir; los demás durables siguen disparándola. |
| `JetStreamDurableStalledBehindStream` | critical | Un consumidor lleva al menos dos minutos sin recibir ningún mensaje, y el flujo ya ha descartado mensajes por delante de él. Un consumidor que está leyendo, aunque sea despacio, no dispara esta alerta; sus pérdidas disparan `JetStreamDurableLostUnread`. | El servicio está en marcha, ya que es él quien lo informa, pero su consumidor no lee. Busca un procesamiento de mensajes bloqueado en una dependencia, como la base de datos, o pods esperando a estar listos. Si no se puede arreglar rápido, aumenta el límite del flujo para que deje de descartar. |

Un muestreador por cuenta del broker y stream de captura compara los avances de secuencia del almacén
MQTT y del stream de captura en cada elección observada. Conserva el punto de control anterior a la
elección aunque fallen las lecturas y espera a que el nuevo líder se estabilice antes de guardar el
resultado. Un líder recién elegido puede tener más escrituras en curso que el anterior y tardar
segundos en aplicarlas, lo que parece una pérdida adicional hasta que llegan, así que un incidente
estabilizado entra en una fase de afinamiento que normalmente dura 30 segundos: su estimación es el menor déficit observado y su
límite inferior descuenta cuánto osciló el déficit entre lecturas sanas antes de la elección. Solo
entonces el contador `devicechain_eventsources_mqtt_capture_gap_estimated_total` suma el límite
inferior del incidente, en el muestreador que lo guarda. Ingest muestra el último incidente con
cobertura en el intervalo seleccionado, con la estimación y los dos límites, en cuanto se estabiliza.
La métrica de baja precisión señala los incidentes en los que la mitad del ancho del intervalo supera
el 10% de la estimación. Los límites se aplican a un conjunto de mensajes QoS 1 coincidente y
estabilizado. Otros temas MQTT, niveles de QoS y un líder nuevo cuyo retardo de aplicación siga siendo
mayor que el del anterior pueden afectar todavía al déficit de secuencias.

`MqttCaptureGapSuspected` usa el último límite inferior positivo y la hora del incidente. Un intervalo
amplio que empieza en cero es inconcluyente. La serie
`devicechain_eventsources_mqtt_capture_gap_coverage_status` indica el estado del muestreador, incluidos
los fallos de lectura o la cobertura incompleta tras un cambio de modo, un reinicio de secuencias o
una recuperación sin puntos de control utilizables. La serie
`devicechain_eventsources_mqtt_capture_gap_incident_coverage_status` conserva el último resultado de cobertura.
Una elección que termina sin estimación se conserva en
`devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds` (la hora del incidente, con el
motivo como etiqueta) y, cuando alguna lectura posterior a la elección era utilizable, en
`devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences`, el déficit observado. Ingest
la muestra como un incidente sin estimación y se dispara `MqttCaptureGapUnestimated`: la falta de
estimación nunca se lee como ausencia de pérdida. Cada uno incrementa además
`devicechain_eventsources_mqtt_capture_gap_unestimated_total` cuando se registra, y eso es lo que lee la
alerta, así que un incidente que termina mucho después de empezar sigue avisando. Un incidente ya
estabilizado se sigue comparando durante 30 segundos, con tiempo adicional para evaluar un aumento ya iniciado.
Termina sin estimación (`deficit_grew`) si la última lectura y al menos dos tercios de las lecturas de una
ventana móvil de al menos 10 segundos sitúan el déficit por encima del límite superior de recuperación más
la tolerancia. Es posible que la captura haya dejado de almacenar o que aún se esté poniendo al día. El déficit observado en Ingest es el valor registrado cuando terminó el incidente y no cambia después, así que no permite distinguir los dos casos. Para distinguirlos, concilia los dispositivos con los eventos almacenados en la ventana del incidente: si todos los eventos que enviaron los dispositivos están almacenados, la captura solo iba con retraso y no se perdió nada; si faltan eventos, la captura dejó de almacenar y la pérdida es real. Una lectura posterior al cambio que sitúa el déficit por debajo del punto de control en más de lo que había oscilado el retraso de la captura muestra que la captura iba muy retrasada cuando se leyó el punto de control, así que no acota nada. Un incidente termina sin estimación (`recovery_unusable`, sin déficit observado) en lugar de cerrarse en cero cuando todas las lecturas de la recuperación quedan así de por debajo, o cuando llega una lectura así mientras su estimación se acota.
La contabilidad mide la pérdida solo alrededor de un cambio de líder de la captura: si la captura deja de
almacenar sin cambio de líder, o después de que termine la fase de afinamiento, no la estima. Una desconexión del
broker o un relevo del muestreador pueden ocultar una elección que devuelva la captura al mismo
servidor, así que el intervalo que el muestreador no pudo vigilar se trata como un incidente propio: se
estima cuando un punto de control lo delimita, se cierra en cero cuando el almacén MQTT no guardó nada
en él y queda sin estimación en los demás casos. Una segunda elección mientras una estimación todavía
se afina se mide junto con la primera desde el punto de control de esta, así que el límite provisional
de la primera nunca se cuenta como definitivo. Cuando la segunda termina sin estimación, o un relevo del
muestreador deja un intervalo demasiado largo para medirlo junto con la primera, la primera sigue
afinándose por su cuenta y se cuenta, y la segunda queda sin estimación. `devicechain_eventsources_mqtt_capture_accounting_enabled` vale 1
cuando el muestreador activo tiene un intervalo comparable y 0 en los demás casos.

Los límites son `streamMaxBytes` (los flujos de alto volumen), `streamMaxBytesCold` (los demás) y
`streamMaxMsgs`, bajo `instance.config.infrastructure.nats`. El volumen de JetStream se dimensiona a
partir de su suma, así que aumenta el volumen junto con ellos (consulta
[Arrancar una instancia](./bootstrap.md)). Los tres flujos que llevan un mensaje por evento se dimensionan además por tiempo; consulta
[Cuánto pueden esperar los flujos de eventos durante una interrupción](#outage-runway).

Las alertas de acumulación (`JetStreamCaptureBacklogWillOverflow`, `JetStreamCaptureBacklogGrowing`,
`JetStreamDurableFallingBehind` y `JetStreamDurableUnreadNearFull`) leen la acumulación de cada consumidor
del servicio que lo lee y, si ese servicio no informa de nada, de las métricas del propio bróker de
mensajes (`nats_consumer_num_pending`, `nats_consumer_num_ack_pending` y los límites `nats_stream_*`,
del sidecar de métricas del bróker). Por eso un servicio lector caído, que es la forma habitual en que un
flujo se acumula, no las silencia. Las cifras del bróker se limitan a los flujos de la propia instancia y
solo el líder del consumidor informa de un recuento, así que las alertas toman el valor más alto entre los
pods del bróker. Si su Prometheus no recoge las métricas del bróker (el monitor de bróker del chart sí lo
hace), la alternativa queda vacía y estas alertas necesitan que el servicio lector esté en marcha, como antes.

Las alertas leen estas series. Cada servicio exporta las tres primeras para cada consumidor duradero
que lee:

- **`devicechain_<area>_jetstream_consumer_unread_skipped_total{stream, durable}`** cuenta los
  mensajes que el consumidor pasó por encima sin leerlos. Es un límite inferior: una reentrega, o un
  mensaje eliminado por detrás del consumidor, hace que cuente menos, nunca más.
- **`devicechain_<area>_jetstream_consumer_unread_gap_messages{stream, durable}`** es cuántos
  mensajes se han descartado por delante de un consumidor que no ha recibido ningún mensaje desde la
  muestra anterior (cada 30 segundos). Vale 0 mientras el consumidor lee, aunque vaya atrasado: esas
  pérdidas son del contador. Vuelve a 0 cuando el consumidor lee de nuevo, y el contador anterior
  toma el relevo.
- **`devicechain_<area>_jetstream_consumer_unread_ratio{stream, durable}`** es la cola sin leer del
  consumidor (pendientes más sin confirmar) dividida entre lo que cabe en el flujo, en mensajes o en
  bytes, según qué límite sea más estricto. No se exporta para los dos consumidores que frenan la
  ingesta; los servicios que escriben en sus flujos exportan el mismo número como
  `jetstream_backpressure_unread_ratio`. No aparece hasta la primera muestra ni mientras no se
  puede medir.

Cada servicio exporta además **`devicechain_<area>_jetstream_stream_sink{stream}`** para cada flujo
que escribe o lee: 1 para un flujo que guarda registros para un operador, 0 para cualquier otro.
`JetStreamStreamNearFull` solo lee el llenado de un flujo donde vale 1.

Las dos primeras existen con valor 0 desde que el servicio crea el lector del consumidor; la
proporción aparece con la primera muestra. Todas las réplicas de un servicio informan
del mismo consumidor y cuentan la misma pérdida, así que combínalas con `max`, no con `sum`. Reiniciar
un pod pone el contador a cero, así que léelo con `increase()` o `rate()`. Cada pod mide desde su
propia primera muestra, así que una pérdida que el consumidor pasa por encima mientras todos los pods
del servicio lector se reinician a la vez puede quedar sin contar. Si todos los pods del lector están
caídos, las alertas de pérdida y de bloqueo dejan de recibir muestras. Comprueba la salud de los pods.
Las alertas de acumulación aún pueden dispararse si Prometheus recoge las métricas del broker.

## Un consumidor que se queda atrás {#consumer-backlog}

Un consumidor puede no perder nada y aun así ir muy atrasado: todo lo que su servicio deriva del
flujo va entonces igual de desfasado. Cada servicio informa, para cada consumidor duradero que lee,
de cuántos mensajes le esperan, con una muestra cada 30 segundos:

- **`devicechain_<area>_jetstream_consumer_pending_messages{stream, durable}`**: mensajes del flujo
  que todavía no se le han entregado al consumidor.
- **`devicechain_<area>_jetstream_consumer_ack_pending_messages{stream, durable}`**: mensajes que
  se le han entregado y aún no ha confirmado.

Ambas series aparecen con la primera muestra tras arrancar el servicio, no antes, y vuelven a
desaparecer mientras no se puede leer el consumidor. Una serie ausente significa «no medido», nunca
«no hay nada esperando». Todas las réplicas informan del mismo consumidor, así que combínalas con
`max`. Un atraso que crece y se reduce es normal durante las ráfagas. El que se mantiene es el que
vigila `JetStreamDurableFallingBehind`. Si el lector deja de informar, la alerta usa el recuento del broker.
El contador de 15 minutos sigue en marcha si el mismo flujo y consumidor se mantienen por encima
de 10 000 mensajes pendientes, incluso durante un reinicio. Vigila también los reinicios de los pods.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `JetStreamDurableFallingBehind` | warning | Un consumidor ha tenido más de 10000 mensajes esperándole durante 15 minutos. Todo lo que ese servicio deriva del flujo va así de atrasado: en `device-state`, el estado en vivo de un dispositivo va por detrás de sus eventos almacenados. No cubre el consumidor de detección de `event-processing`, porque lo vigila `DetectConsumerBacklogHigh` y una toma de control lo vuelve a leer por diseño. | Compara el ritmo del consumidor con el del flujo. Si mantiene el paso pero no recupera, dale capacidad (en `device-state`, consulta [sus ajustes](#live-state-projection) y su base de datos). Si se ha detenido, `JetStreamDurableStalledBehindStream` y los registros del servicio indican por qué. Si el flujo se llena antes de que se ponga al día, se descartarán los mensajes a los que aún no ha llegado, salvo para los dos consumidores que frenan la ingesta (consulta [Contrapresión en la ruta de ingesta](#ingest-backpressure)), donde antes se rechazan los eventos nuevos. |

## Contrapresión en la ruta de ingesta {#ingest-backpressure}

Dos flujos llevan eventos que la plataforma no puede perder antes de procesarlos:
`inbound-events` (eventos pendientes de resolver) y `resolved-events` (eventos pendientes de
almacenar). Cada uno tiene un consumidor cuyos eventos sin leer se perderían si el flujo los
descartara: el de `device-management` en `inbound-events` y el de `event-management` en
`resolved-events`. En estos dos flujos la plataforma rechaza eventos nuevos en lugar de descartar
los que ese consumidor aún no ha leído.

- Cuando la cola **sin leer** de ese consumidor alcanza el **90%** de lo que cabe en el flujo, los
  servicios que escriben en él empiezan a rechazar eventos nuevos. Vuelven a aceptarlos cuando la
  cola baja del **80%**. Para este umbral solo cuenta la cola sin leer: los eventos ya procesados
  que el flujo conserva durante una semana no cuentan.
- Un flujo lleno descarta primero sus eventos más antiguos, así que los eventos ya procesados que
  conserva por delante de los no leídos del consumidor son lo que se agota antes de que se pierda
  un evento sin leer. Los servicios también rechazan cuando ese historial procesado se descartaría
  entero en **30 segundos** al ritmo al que el flujo lo está descartando. Lo que dura no depende del
  tamaño de los eventos, así que una ráfaga de eventos grandes sobre un historial de eventos
  pequeños se rechaza aquí aunque la cola sin leer esté muy por debajo del 90%. Vuelven a aceptar
  eventos cuando ese historial duraría **un minuto**, o el consumidor lo ha leído todo. Un flujo
  lleno cuyo consumidor mantiene el ritmo no rechaza nada: lo que el flujo descarta se sustituye
  por eventos que el consumidor ya ha terminado. La excepción es un flujo lleno que contiene menos
  de un minuto aproximadamente de su propio tráfico: un consumidor que se retrasa unos segundos
  puede hacer que rechace, y entonces solo vuelve a aceptar cuando ese consumidor lo ha leído todo.
  Es más probable con límites de flujo pequeños, como en una instalación creada con `--compact`, y
  eventos grandes que llegan deprisa.
- Un evento que el consumidor recibió pero no ha confirmado cuenta como no leído, también uno que
  espera a entregarse de nuevo tras un fallo. Mientras un evento así está cerca del principio de un
  flujo lleno, el flujo puede rechazar eventos nuevos hasta que se confirme o se abandone, en lugar
  de descartarlo.
- Cada servicio mide el flujo cada 5 segundos, y también en cuanto él mismo ha escrito alrededor de
  una milésima parte del límite del flujo desde su última medición, como mucho cada 100 ms.
- Un servicio que no puede medir la cola durante 30 segundos trata el flujo como lleno y también
  rechaza.
- `device-management` deja de leer `inbound-events` mientras `resolved-events` rechaza, y
  `event-sources` deja de leer el flujo de captura MQTT mientras `inbound-events` rechaza. La cola
  espera en el flujo anterior, y ningún mensaje gasta sus intentos de entrega.
- El rechazo afecta a **todos los inquilinos**, porque los flujos son compartidos. Antes de
  consultar la compuerta compartida, cada inquilino se limita a su propio techo de ingesta, contado
  en lecturas. Con el valor por defecto de 1000 lecturas por segundo, los dispositivos de un solo
  inquilino no pueden enviar por sí mismos más de lo que se midió que almacena una instalación de
  alta disponibilidad por defecto, en el clúster descrito en
  [qué permite el valor por defecto](../concepts/governance.md#ingest-default), con una réplica de
  `event-sources`. Varios inquilinos juntos sí pueden, igual que un inquilino cuyo nivel eleva su
  techo, cualquier inquilino en un clúster más pequeño y un cliente que publica por HTTP con muchos
  nombres de inquilino, porque un nombre se mide antes de comprobar su credencial. Entonces la
  compuerta rechaza a todos.
- En una instancia con grupos de fragmentos de NATS, cada grupo tiene su propia copia de un flujo
  fragmentado y su propia compuerta, así que "todos los inquilinos" significa todos los inquilinos
  asignados a ese grupo. Una publicación HTTP se admite contra el grupo de su propio inquilino, así
  que una cola en un grupo no rechaza a un inquilino asignado a un grupo sano. Un lector que reenvía
  a un flujo fragmentado desde un flujo que no lo está, como `event-sources` al leer el flujo de
  captura MQTT, puede enviar a cualquier grupo, así que deja de leer mientras cualquiera de ellos
  esté rechazando.
- El broker sigue descartando el mensaje más antiguo cuando un flujo está lleno, así que aún se
  puede perder un evento sin leer en tres casos. Los servicios que escriben en el flujo pueden
  gastar, entre dos de sus mediciones, más historial procesado del que se vio descartar al flujo en
  los 30 segundos anteriores. Un flujo puede llegar a su límite por primera vez casi sin historial
  procesado, antes de que se haya medido ningún ritmo de descarte. Y las transiciones de conexión
  y desconexión se admiten mientras el flujo rechaza (ver más abajo). Las alertas de
  [Mensajes que un consumidor nunca leyó](#unread-loss) lo informan.
- Eliminar un inquilino quita sus eventos de los dos flujos. Eso libera espacio, así que por sí
  solo no hace que el flujo rechace, con una excepción: un inquilino cuyos eventos son los más
  antiguos que conserva un flujo lleno, y tan pocos que el flujo sigue lleno sin ellos. Quitarlos
  parece lo mismo que un flujo que descarta su historial deprisa, así que el flujo puede rechazar
  hasta que el consumidor se ponga al día. No se pierde nada.

Qué hace cada transporte mientras el flujo rechaza:

| Transporte | Qué ve el dispositivo |
| --- | --- |
| HTTP | `503` con `Retry-After: 10`, después de que la solicitud haya pasado el techo de su inquilino (un inquilino por encima recibe `429`). El evento no se almacenó. Reinténtalo. |
| MQTT (el broker de la plataforma) | Nada. El broker confirmó el mensaje antes de que la plataforma pudiera rechazarlo. El mensaje espera en el flujo de captura, que descarta sus mensajes más antiguos cuando se llena (`JetStreamDurableLostUnread`). Con `infrastructure.nats.mqttFailClosed` activado, un mensaje QoS 1 espera en cambio en el almacén de mensajes del broker, que rechaza las publicaciones nuevas cuando está lleno: el dispositivo no recibe PUBACK y vuelve a enviar el mensaje (consulta [MQTT con cierre ante fallo](#mqtt-fail-closed)). |
| Broker MQTT externo | Nada. El mensaje ya estaba confirmado. Se descarta y se cuenta en `devicechain_eventsources_total_msg_backpressured{source}` (un mensaje por encima del techo de su inquilino se cuenta en `devicechain_eventsources_total_msg_rate_limited`). |
| Sparkplug | Las lecturas se descartan sin reintentar y se cuentan en `devicechain_sparkplugingest_ingest_failures_total`. |
| LwM2M | Las notificaciones se descartan y se cuentan en `devicechain_lwm2mingest_notify_ingest_dropped_total`. La siguiente notificación sustituye a la perdida. |

Las transiciones de conexión y desconexión (del broker, los nacimientos y muertes de Sparkplug, los
registros de LwM2M) se siguen aceptando mientras el flujo rechaza, porque nada volvería a enviar una
transición rechazada. Ocupan el 10% del flujo que queda por encima del umbral de rechazo. La
compuerta de contrapresión no limita cuántas admite (el techo del inquilino sigue aplicándose a la
toma del broker): los dispositivos deciden con qué frecuencia se conectan y desconectan,
así que una flota que se reconecta en bucle puede llenar ese margen, y entonces el broker descarta
los eventos más antiguos, incluidos los no leídos, como hacía antes de esta versión. Solo estos dos consumidores frenan
la ingesta. Un `device-state` o un `event-processing` lentos no lo hacen. Sus pérdidas sin leer las
siguen informando las alertas anteriores. La posición real de `event-processing` es su propio punto
de control, que la compuerta no ve. `ReplayCoveredDeliveriesExhausted` lo vigila.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `JetStreamUnreadBacklogNearFull` | warning | Un consumidor que controla la compuerta lleva 1 minuto con más del 75% de su flujo sin leer. Al 90% el flujo rechaza eventos nuevos para todos los inquilinos: los dispositivos HTTP reciben `503` con `Retry-After`, los eventos de los dispositivos MQTT esperan en el flujo de captura, y las lecturas de Sparkplug y LwM2M, y los eventos de un broker MQTT externo, se descartan y se cuentan. | Averigüe por qué el consumidor va lento: los registros de su servicio, su base de datos, `JetStreamDurableFallingBehind`. Si el tráfico ha superado el flujo, aumenta su límite y, con él, el volumen de JetStream. |
| `JetStreamOutageRunwayShort` | warning | Un consumidor de `inbound-events` o `resolved-events` tiene sin leer más del 10% de su flujo, y al ritmo con que creció ese atraso en los últimos cinco minutos el flujo rechazará eventos nuevos (lo hace al 90%) en menos de veinte minutos, durante 2 minutos. El flujo está dimensionado para retener el margen de interrupción configurado (`streamRunwayMinutes` a `streamDesignRate` eventos por segundo, cuando hay una tasa fijada), y ese tiempo es el que se está consumiendo. | Averigüe por qué el consumidor va retrasado: su servicio no está en marcha o falla en bucle, su base de datos no está disponible o va lenta (`EventStoreRefusingWrites`, `ConsumerHoldingForDatabase`), o el tráfico ha superado la tasa de diseño. Si es así, aumenta `streamDesignRate` junto con el volumen de JetStream (consulta [Cuánto pueden esperar los flujos de eventos durante una interrupción](#outage-runway)). |
| `JetStreamIngestBackpressureEngaged` | critical | Un flujo lleva un minuto rechazando eventos nuevos, para todos los inquilinos: la cola sin leer de un consumidor está cerca del límite, o el flujo lleno descarta el historial procesado por delante de ella tan deprisa que se agotaría en 30 segundos, o un servicio que escribe en él lleva 30 segundos sin poder medir esa cola. | `JetStreamUnreadBacklogNearFull` indica qué consumidor va atrasado. La causa más probable es que el servicio de ese consumidor no esté funcionando: escalado a cero réplicas o en un bucle de reinicios. Un servicio desplegado que no funciona sigue frenando la ingesta, a propósito. Si `JetStreamUnreadBacklogNearFull` no se dispara, es el segundo caso: `jetstream_backpressure_history_runway_seconds` lo muestra, y el registro del servicio que escribe indica el consumidor y el ritmo. El rechazo se levanta solo cuando la cola de ese consumidor baja del 80% y, si la causa era el historial, cuando ese historial duraría un minuto o el consumidor lo ha leído todo. Si ninguno de los dos indica un consumidor, puede que el servicio que escribe no esté llegando al broker: consulta [Una conexión con el broker que murió en silencio](#broker-connection-dead). |

Los servicios que escriben en los dos flujos exportan estas series:

- **`devicechain_<area>_jetstream_backpressure_unread_ratio{stream, durable}`**: la cola sin leer
  del consumidor (pendientes más sin confirmar) dividida entre lo que cabe en el flujo, en mensajes
  o en bytes, según qué límite sea más estricto. No aparece mientras no se puede medir. Combina los
  pods con `max`.
- **`devicechain_<area>_jetstream_backpressure_history_runway_seconds{stream, durable}`**: cuánto
  durarían los eventos procesados que quedan por delante de los no leídos del consumidor al ritmo
  al que el flujo lleno los ha estado descartando. `+Inf` mientras el flujo no está en su límite,
  no descarta ninguno, o el consumidor lo ha leído todo. El flujo empieza a rechazar por debajo de
  30 y vuelve a aceptar a partir de 60. No aparece mientras no se puede medir. Combina los pods con
  `min`.
- **`devicechain_<area>_jetstream_backpressure_engaged{stream}`**: 1 mientras el servicio rechaza,
  también mientras no puede medir la cola. Se lee cuando Prometheus hace el scrape, así que no
  puede mostrar 0 cuando el servicio de hecho está rechazando.
- **`devicechain_<area>_jetstream_publish_refused_total{stream}`**: mensajes que el servicio no
  publicó porque el flujo estaba rechazando.

## Cuánto pueden esperar los flujos de eventos durante una interrupción {#outage-runway}

Mientras el almacén de eventos, un servicio o la base de datos están caídos, los eventos esperan en
el broker de mensajes. Tres flujos llevan un mensaje por cada evento que se ingiere: el flujo de
captura de dispositivos (eventos MQTT que el broker ya confirmó y que `event-sources` aún no ha
reenviado), `inbound-events` y `resolved-events`. Cuánto pueden esperar es el **margen de
interrupción**, y también es hasta dónde pueden leer hacia atrás la vista previa de reglas y la
reproducción de detección. Lo fija el tamaño de esos flujos.

**Qué ocurre cuando uno se llena.** Cada flujo conserva como máximo 7 días, un límite de bytes y un
límite de cantidad de mensajes, y al alcanzar cualquiera de ellos el broker descarta su mensaje más
**antiguo**, lo haya leído o no un consumidor. Lo que eso significa depende del flujo:

| Flujo | Al llegar al límite |
| --- | --- |
| `inbound-events`, `resolved-events` | La plataforma deja de aceptar eventos nuevos antes de que el broker descarte uno sin leer: cuando el consumidor que controla el flujo lleva sin leer el 90% de lo que cabe, todo servicio que escribe en él rechaza los eventos nuevos (consulta [Contrapresión en la ruta de ingesta](#ingest-backpressure)). El descarte de mensajes antiguos por parte del broker queda como respaldo contabilizado. |
| Flujo de captura de dispositivos | Aquí nada puede rechazar un evento, porque el broker ya lo confirmó al dispositivo. El broker descarta los eventos más antiguos que `event-sources` no ha reenviado, y `JetStreamDurableLostUnread` lo notifica. Con [MQTT con cierre ante fallo](#mqtt-fail-closed) activado, los eventos QoS 1 esperan en cambio en el almacén de mensajes del broker, que rechaza nuevas publicaciones cuando está lleno. |
| Cualquier otro flujo | El broker descarta los mensajes más antiguos que un consumidor no ha leído, y `JetStreamDurableLostUnread` lo notifica. |

Por tanto, el límite de un flujo decide cuánto puede durar una interrupción antes de que se rechace
la ingesta (`inbound-events`, `resolved-events`) o se pierdan eventos (el flujo de captura). Un
límite expresado solo en bytes no dice nada sobre ese tiempo: el valor anterior de 1 GiB retenía
`resolved-events` unos 2,8 minutos a 20 000 eventos por segundo.

**La regla de dimensionamiento.** Cada uno de los tres flujos recibe como mínimo

> `streamDesignRate` × `streamRunwayMinutes` × 60 × el coste por evento del flujo

donde el coste por evento es su tamaño almacenado, redondeado hacia arriba: 384 bytes para el flujo
de captura e `inbound-events`, y 448 para `resolved-events`. `streamMaxBytes` sigue siendo el
mínimo, de modo que se aplica el mayor de los dos. El límite de cantidad de mensajes `streamMaxMsgs`
se eleva del mismo modo, hasta `streamDesignRate` × `streamRunwayMinutes` × 60, para que tampoco
pueda acortar el margen. Los flujos cuyo volumen no sigue la tasa de eventos (disparos de reglas,
comandos, envío a conectores, los flujos del plano de control) conservan los límites de su nivel.

Ambas claves están bajo `instance.config.infrastructure.nats`:

| Clave | Significado | Valor por defecto |
| --- | --- | --- |
| `streamDesignRate` | El máximo de eventos por segundo que ingiere toda la instancia, sumando los inquilinos. Es la tasa para la que se dimensiona el disco, no un límite de tasa. `0` o ausente dimensiona los flujos solo con `streamMaxBytes`, como antes de que existiera esta clave. | `dcctl` fija `1000` (`50` con `--compact`); el valor por defecto del chart es `0` |
| `streamRunwayMinutes` | Cuántos minutos de eventos a esa tasa retienen los flujos. De 10 a 10 080, los 7 días tras los cuales el broker descarta un mensaje sea cual sea el límite. | `15` |

Los valores por defecto piden menos de lo que ya dan los límites de bytes existentes, así que una
instalación por defecto conserva su límite de 1 GiB y el margen que informa es mayor que los 15
minutos pedidos: unos 47 minutos a 1000 eventos por segundo para el flujo de captura e
`inbound-events`, y 40 para `resolved-events`. Una instalación `--compact` conserva su límite de
64 MiB, que retiene unos 50 minutos a sus 50 eventos por segundo. Un valor fuera de los límites
detiene el servicio al arrancar y nombra la clave. El valor por defecto del chart es `0` para que una
instancia ejecutada desde el chart sin `dcctl`, y reducida a mano con `streamMaxBytes`, nunca reciba
una reserva mayor por una actualización que no pidió; `dcctl` fija la tasa porque comprueba la reserva
contra el volumen.

**Configurarlo con `dcctl`.** Pon las claves en un archivo de valores y pásale al arrancar o actualizar:

```yaml
# runway.yaml
instance:
  config:
    infrastructure:
      nats:
        streamDesignRate: 20000
        streamRunwayMinutes: 15
```

```bash
dcctl upgrade local my-instance --values runway.yaml
```

`streamMaxBytes`, `streamMaxBytesCold` y `streamMaxMsgs` se pueden configurar igual. El archivo queda
registrado en la instancia, así que las actualizaciones posteriores lo siguen aplicando. En una
instancia que ya está en marcha, la actualización ejecuta el administrador del broker antes de
reiniciar los servicios, y eso es lo que aplica los nuevos límites a los flujos existentes, conservando
lo que contienen. Los servicios no modifican un flujo: solo lo comprueban. `dcctl broker reconcile
my-instance` ejecuta el administrador a demanda, para un límite cambiado sin actualización.

**Bajarlo.** El broker descarta de inmediato los mensajes más antiguos cuando se baja un límite por
debajo de lo que contiene un flujo, y en estos tres flujos eso significa historial de reproducción y,
en el flujo de captura, eventos MQTT que se dijo a los dispositivos que fueron aceptados. Por eso el
administrador del broker se niega a bajar el límite de bytes o de mensajes de `inbound-events`,
`resolved-events` o del flujo de captura por debajo de lo que contienen ahora, nombra el flujo y la
diferencia, y no cambia nada. Para aceptar la pérdida, pase `--allow-ceiling-shrink` a `dcctl broker
reconcile my-instance`, o ponga `brokerAdmin.allowCeilingShrink: true` en el archivo de valores solo
para esa actualización y quítalo después.

**Dimensionar el volumen.** Los límites se reservan por adelantado en el volumen del broker, en cada
servidor del broker, así que un margen que el volumen no pueda alojar dejaría a los últimos servicios
en arrancar sin poder crear sus flujos. `dcctl` compara la reserva con el volumen antes de cambiar nada
y se niega, nombrando el volumen que la alojaría (el `max_file_store` del broker es el 90% del volumen,
redondeado hacia abajo a una unidad entera) y diciendo cuándo lo que no cabe es el margen. Para los
tres flujos con los 15 minutos por defecto y [MQTT con cierre ante fallo](#mqtt-fail-closed)
desactivado:

| Tasa de diseño (eventos por segundo) | Flujo de captura | `inbound-events` | `resolved-events` | Volumen que cabe | Volumen a usar |
| --- | --- | --- | --- | --- | --- |
| 1000 o menos | 1 GiB | 1 GiB | 1 GiB | 16Gi (el valor por defecto) | 16Gi |
| 5000 | 1,6 GiB | 1,6 GiB | 1,9 GiB | 16Gi | 16Gi |
| 10 000 | 3,2 GiB | 3,2 GiB | 3,8 GiB | 22Gi | 24Gi |
| 20 000 | 6,4 GiB | 6,4 GiB | 7,5 GiB | 34Gi | 36Gi |

«Volumen que cabe» es el menor volumen cuyo `max_file_store` aloja la reserva, junto con los demás
flujos, los almacenes de la pasarela MQTT y los cubos clave-valor (unos 8,8 GiB en conjunto con los
valores por defecto); la fila de 10 000 lo supera por menos de 100 MiB. Usa la cifra mayor, que deja
espacio para los flujos y cubos que añadan versiones posteriores. `dcctl` no tiene ninguna opción para
el volumen de JetStream. La reclamación de volumen de un StatefulSet no se puede cambiar en el sitio,
así que ampliarlo es un paso manual:

```bash
kubectl -n dci-my-instance delete statefulset dc-nats --cascade=orphan
kubectl -n dci-my-instance get pvc          # luego ajusta la solicitud de cada reclamación del broker al nuevo tamaño
kubectl -n dci-my-instance patch pvc dc-nats-js-dc-nats-0 -p '{"spec":{"resources":{"requests":{"storage":"36Gi"}}}}'
```

Ajusta todas las reclamaciones del broker (`dc-nats-js-dc-nats-0`, `-1`, etc., una por servidor) y
después vuelve a ejecutar `dcctl upgrade`. Con el StatefulSet eliminado y sus reclamaciones en su
sitio, la actualización lee el nuevo tamaño de las reclamaciones (la menor, de modo que una
reclamación aún sin ajustar aparece como no ampliada), recrea el StatefulSet con ese tamaño alrededor
de los servidores que siguen en marcha y deriva de él el límite de almacenamiento de archivos del
broker. Se niega, sin cambiar nada, mientras una reclamación sigue expandiéndose o un servidor que
existe no está listo; espera a que `kubectl get pvc,pods` se estabilice y ejecútalo de nuevo. Un
servidor que ha desaparecido por completo (eliminado o expulsado tras quitar el StatefulSet) no lo
bloquea: nada más lo arrancaría, y el StatefulSet recreado sí. También se niega, nombrando las
reclamaciones por debajo de la mayor, cuando todas siguen en el tamaño con el que el broker se ejecutó
por última vez, porque el StatefulSet solo se recrea cuando el tamaño difiere, que es lo que significa
ampliarlo. La receta requiere una StorageClass que permita la expansión.

**Las alertas.** Un consumidor que se detiene a la tasa de diseño llena su flujo a un ritmo constante,
así que los avisos se miden contra el momento en que la plataforma deja de aceptar eventos (el 90% del
flujo), que para un margen de R minutos es 0,9R. `JetStreamOutageRunwayShort` lo predice: salta cuando,
al ritmo con que creció el atraso en los últimos cinco minutos, el flujo rechazará eventos en menos de
veinte minutos, lo que en el margen más corto (10 minutos) son unos cinco minutos antes del rechazo.
`JetStreamUnreadBacklogNearFull` sigue al 75% durante un minuto, y `JetStreamIngestBackpressureEngaged`
salta cuando el flujo ya está rechazando.

## Una conexión con el broker que murió en silencio {#broker-connection-dead}

Un servidor del broker cuya máquina se detiene o se reinicia de golpe, o que una partición de red
deja aislado, no cierra nada: las conexiones de sus clientes siguen abiertas y simplemente dejan de
recibir respuesta. Cada servicio envía un ping a su servidor del broker cada 10 segundos y da una
conexión por perdida tras tres intervalos sin respuesta (30 segundos), o en cuanto una escritura
lleva 10 segundos sin avanzar, así que una conexión muerta se detecta en 40 segundos como mucho. Un
servidor que deja de leer durante 10 segundos mientras el servicio le escribe se abandona de la
misma forma. Después el servicio se reconecta, normalmente en pocos segundos. Mientras está aislado
no puede publicar ni recibir: en `event-sources`, la ingesta HTTP se rechaza (`503`) o agota su
tiempo, y la [compuerta de contrapresión](#ingest-backpressure) se declara activada porque no
puede medir la cola.

| Alerta | Gravedad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `BrokerConnectionDiedSilently` | warning | Un servicio abandonó una conexión con el broker que había dejado de responder, en los últimos 15 minutos, y se reconectó. | Comprueba si se perdió o se reinició un nodo: `kubectl get nodes`, y los eventos de máquinas virtuales de tu proveedor de nube, porque Kubernetes no registra nada de una máquina que se reinicia dentro del periodo de gracia del nodo (entre 40 y 50 segundos, aproximadamente). Ejecuta `dcctl ha verify`. Si se repite para un mismo servicio sin ningún evento de nodo, el problema está en la red entre ese servicio y el broker. |

- **`devicechain_<area>_nats_connection_dead_total{detected_by}`**: conexiones que este servicio
  abandonó. `detected_by="ping"` significa que el servidor dejó sus pings sin respuesta;
  `detected_by="write"`, que una escritura llevaba 10 segundos sin avanzar. Combina los pods con
  `sum`.
- **`devicechain_<area>_nats_connection_dead_last_timestamp_seconds`**: cuándo abandonó el servicio
  la última, en segundos Unix, o 0 si no lo ha hecho desde que arrancó. La alerta lee esta, así que
  se dispara aunque Prometheus estuviera en el nodo perdido y no viera el momento en que cambió el
  contador.

El registro del servicio dice lo mismo e indica el servidor: `Disconnected from NATS: the server
left 2 pings sent 10s apart unanswered…` o `Disconnected from NATS: a write to the server made no
progress for 10s…`, y después `Reconnected to NATS`. La segunda conexión con el broker que mantiene
`event-sources`, la que observa las conexiones de los dispositivos al broker, tiene el mismo límite
pero no se cuenta: su registro dice `A write to the NATS server made no progress` o `Lost the NATS
system-account connection`.

## Una fuente MQTT externa que nadie lee {#external-mqtt-owner}

Una fuente que lee de un bróker MQTT que tú operas la lee un solo pod de `event-sources` a la vez;
los demás quedan a la espera y siguen listos, porque siguen atendiendo todo lo demás (consulta la
[Matriz de transportes](../reference/transport-matrix.md#external-mqtt-broker)). Así que una
fuente que nadie lee no es un pod caído: es un pod que tomó la fuente y no pudo llegar a tu
bróker, y lo vuelve a intentar cada 15 segundos, o pods que no pueden acordar cuál la lee porque
no llegan al bróker de mensajería de la plataforma.

- **`devicechain_eventsources_external_mqtt_owner{source}`**: 1 en el pod que lee la fuente, 0 en
  todos los demás. Cada pod lo exporta para cada fuente externa desde que arranca, así que combina
  los pods con `sum`: 1 es lo sano.
- **`devicechain_eventsources_total_msg_not_owner{source}`**: mensajes que a un pod le seguían
  llegando después de perder la fuente, descartados en lugar de almacenados, porque el pod que la
  tomó recibe los mismos mensajes.
- **`devicechain_eventsources_total_msg_publish_failed{source}`** cuenta los mensajes
  de MQTT externo que se descartan al alcanzar el límite de la cola local, incluso durante la decodificación,
  y las publicaciones fallidas o sin confirmar en el flujo de eventos entrantes.
  La fuente no reintenta el envío. Un mensaje caducado se descarta. Si se agota
  el tiempo de espera de la confirmación, la entrega queda en duda porque el bróker
  aún puede almacenar el evento al restablecerse la conexión.

La fuente publica con una ventana de eventos esperando a la vez la confirmación del bróker de la
plataforma, de modo que no queda limitada a una confirmación a la vez por cada worker de
decodificación, que en un bróker replicado (una confirmación tarda unos 11 ms) dejaba a una fuente
cerca de 440 eventos por segundo para todo el clúster, porque un solo pod lee cada fuente.

| Ajuste (configuración de `event-sources`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `externalMqtt.publishWindow` | `128` | Cuántos eventos mantiene una fuente MQTT externa esperando a la vez la confirmación del bróker de la plataforma, de 1 a 1024. Un valor fuera de ese rango, o un 0 explícito, detiene el servicio al arrancar; nunca se ajusta. La publicación no puede ir más rápido que este número dividido por lo que tarda una confirmación. Es un ajuste fijo, leído al arrancar. **También es cuánto más puede perder un pod.** Este transporte es como mucho una vez: a tu bróker se le dice que un mensaje llegó en cuanto la plataforma lo ha puesto en cola para decodificar, y un pod que se detiene de golpe pierde lo que había tomado y aún no almacenó, que son hasta 105 mensajes en cola o en decodificación, más hasta este número esperando confirmación. Un pod que se detiene limpiamente, o que cede la fuente a otro pod, espera (hasta 8 segundos) a que se almacenen primero. Vigila `devicechain_<area>_jetstream_publish_window_full_seconds_total{suffix="inbound-events", writer="external-mqtt"}`: una tasa cercana a 1 significa que la ventana es lo que limita la publicación. |

`ExternalMqttSourceNotReadByOnePod` (aviso) salta cuando esa suma lleva dos minutos sin valer 1.
En 0, nadie lee la fuente y lo que tu bróker entrega mientras tanto se pierde; el registro del
último pod que tomó la fuente dice por qué. Una instalación sin fuentes externas no exporta esa
serie, y la alerta no salta.

`ExternalMqttSourceLosingEvents` (aviso) se activa si
`devicechain_eventsources_total_msg_publish_failed` sigue aumentando durante diez minutos.
Busca la fuente, el inquilino y el error en el registro de event-sources. Revisa el
bróker de la plataforma y comprueba si hubo entregas tardías antes de reenviar.
Si la ráfaga es aislada, la alerta se resuelve sola.

`MqttIngestShedAfterAcknowledgement` (aviso) salta en cuanto una fuente MQTT ha descartado algún mensaje en
el techo de ingesta de su tenant durante los últimos diez minutos (`devicechain_eventsources_total_msg_shed_acknowledged`
en aumento). No tiene periodo de espera, porque una parada de la plataforma descarta en una ráfaga de
segundos. El bróker ya había confirmado cada uno de esos mensajes a su dispositivo (PUBACK), así que el
dispositivo no lo reenviará: se han perdido, no aplazado. O bien un tenant envía por encima de su techo, o
bien la plataforma se detuvo un instante y los mensajes acumulados llegaron juntos. El contador lleva la
fuente, no el tenant: compara `total_msg_rate_limited` y `total_msg_reading_limited` por clase de descarte,
sube el nivel de registro a `debug` para ver el tenant, contrasta su techo con lo que envían sus
dispositivos y busca en el registro del bróker de mensajería una suscripción interna que tardó demasiado.
Los descartes por HTTP se responden con `429` y se reintentan, así que no se cuentan aquí.

Con `eventSources.ingestMetering: lagCredit`, `devicechain_eventsources_ingest_shed_cause_total{stream,route,cause}` indica por qué se descartó cada mensaje. Un descarte `cause="ceiling"` en `route="fresh"` mientras `ingest_lag_credit_seconds` es alto es un tenant que se mantuvo dentro de su techo pero fue descartado tras una parada mayor que el crédito: infórmalo. `cause="contention"` y `cause="hard_drop"` son las bandas de sobrecarga haciendo lo configurado, y los descartes con `route="backlog"` son un tenant por encima de su techo en un atraso que se drena. `reader_lag_seconds` y `append_skew_seconds` muestran lo que midió cada réplica; un desfase que se queda en 2 segundos en cualquiera de los dos sentidos (`append_skew_clamped_total` en aumento) significa que el reloj del bróker de mensajería está más lejos de los relojes de los pods de lo que la compuerta corrige. Las alertas [`IngestShedBeyondLagCredit`](./alert-runbook.md#ingestshedbeyondlagcredit) e [`IngestAppendSkewLarge`](./alert-runbook.md#ingestappendskewlarge) vigilan estas series en este modo; en el modo `legacy` las series están vacías y ninguna de las dos puede dispararse.

## Leases de partición y traspasos {#lease-handovers}

Parte del trabajo corre en un solo pod a la vez: cada grupo de DETECT en `event-processing`, los
adaptadores de Sparkplug y LwM2M, y cada fuente MQTT externa. El pod que lo hace tiene un lease en
el bróker de mensajería y lo renueva con regularidad; los demás pods quedan a la espera y vuelven a
pedir el lease a intervalos cortos. Cuando el dueño se detiene, uno de ellos toma el lease. Un
traspaso **limpio** es aquel en que el dueño liberó el lease al detenerse, así que el sucesor
empieza de inmediato. Uno **no limpio** es aquel en que no lo hizo (se cayó, se atascó o perdió el
bróker), así que el sucesor espera primero a que el lease expire, lo que tarda hasta 30 segundos.

La fila *Partition leases and handovers* del tablero de mensajería muestra estas series. Separa los
pods en espera que piden un lease que otro pod tiene, lo cual es normal y constante, de los fallos.
Cada serie lleva una etiqueta `lease`: el nombre del lease, como `sparkplug`, `lwm2m` o un grupo de
DETECT, o `event-sources:mqtt` para todas las fuentes MQTT externas juntas, de modo que el id de una
fuente nunca se convierte en etiqueta. Un pod crea en 0 todas las series de un lease la primera vez
que lo pide.

- **`devicechain_<area>_lease_held{lease}`**: leases con ese nombre que el pod tiene ahora mismo.
  Suma los pods: un lease de dueño único está sano en 1, y 0 significa que nadie hace ese trabajo.
- **`devicechain_<area>_lease_acquisitions_total{lease,handover}`**: veces que el pod pasó a ser el
  dueño. `handover="clean"` cuando el dueño anterior había liberado el lease; `handover="unclean"`
  cuando no constaba ninguna liberación, que es también lo que registra el primer dueño de un lease,
  o el de uno que estuvo sin dueño más de 30 segundos. Un pod en espera rechazado nunca cuenta aquí.
- **`devicechain_<area>_lease_standby_refusals_total{lease}`**: peticiones de un lease que otro pod
  tiene. Un ritmo constante en cada pod en espera es la postura prevista, no una falla.
- **`devicechain_<area>_lease_acquire_errors_total{lease}`**: peticiones de un lease que el bróker de
  mensajería hizo fallar o no respondió.
- **`devicechain_<area>_lease_renew_failures_total{lease}`**: renovaciones que no se aplicaron. El
  dueño conserva el lease a pesar de ellas hasta que pasan 30 segundos sin que se aplique ninguna.
- **`devicechain_<area>_lease_ownership_lost_total{lease,cause}`**: periodos de propiedad que
  terminaron sin que el pod liberara el lease. `cause="expired"`: ninguna renovación se aplicó en 30
  segundos. `cause="displaced"`: otro dueño tomó el lease mientras este pod aún contaba con él.
- **`devicechain_<area>_lease_releases_total{lease,result}`**: liberaciones del dueño al detenerse.
  `result="released"` se aplicó y da al sucesor un traspaso limpio; `result="unconfirmed"` el bróker
  no la confirmó, así que el lease expira en su lugar; `result="not_held"` no encontró nada del pod
  que liberar; `result="withheld"` fue un dueño de DETECT que se detuvo antes de terminar de esperar a
  un predecesor no limpio, así que dejó expirar el lease a propósito y el siguiente dueño también espera.

Durante un despliegue se esperan cambios de dueño, uno o dos por lease. Traspasos no limpios o
pérdidas sin despliegue apuntan a un pod que se atasca o pierde el bróker de mensajería: revisa las
[conexiones al bróker que murieron en silencio](#broker-connection-dead) y los reinicios de ese pod.
Estas series no tienen alerta: un lease perdido por una falla del bróker ya lo cubren las alertas del
bróker y de replicación, y una fuente que nadie lee, `ExternalMqttSourceNotReadByOnePod`.

## Mensajes retenidos más allá de su ventana de confirmación {#held-past-ack-wait}

El broker da a un servicio una ventana fija para confirmar cada mensaje que le entrega. Un
mensaje que sigue sin confirmar cuando la ventana se cierra se entrega de nuevo, y el servicio
lo trata como si fuera nuevo. Para los dos servicios cuyo trabajo es un envío lento hacia fuera
de la plataforma —las notificaciones de alarmas y los conectores de salida— eso puede
significar una segunda notificación o una segunda llamada a un webhook. Ambos leen solo tantos
mensajes como trabajadores tienen libres para empezarlos, así que nada espera en una cola
mientras corre la ventana, y cada envío se corta con margen antes de que la ventana se cierre.
La alerta siguiente informa de los casos que aun así se producen.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `ReaderHeldMessagePastAckWait` | warning | Un manejador retuvo un mensaje más allá de su ventana de confirmación, así que se volvió a entregar. `stage=worker`: un envío tardó demasiado, así que el mensaje pudo enviarse dos veces. `stage=buffer`: un mensaje se descartó antes de entregarse, y se procesó su nueva entrega en su lugar. | Para `stage=worker`, busca un destino lento o que no responde detrás del servicio que indica la etiqueta `durable`. Para `stage=buffer`, el servicio no está al día con su stream. |

El aviso lee `devicechain_<area>_reader_held_past_ack_wait_total{durable, stage}`. El contador
existe con valor 0 desde que se crea el lector, así que `increase()` ve la primera vez que ocurre en
un pod. Cada pod cuenta solo los mensajes que retuvo él, así que combina los pods con `sum`, no con
`max`.

## Lectura anticipada {#fetch-ahead}

De forma predeterminada, un servicio pide 256 mensajes al broker y pide los 256 siguientes mientras
todavía procesa los que tiene, de modo que el tiempo de cada petición se solapa con el trabajo en
lugar de sumarse a él. Está activado para mantener pequeña la cola del motor de detección, no para
aumentar el rendimiento: con él, el número de eventos en espera delante de la detección se mantuvo
en cientos donde sin él llegaba a miles, sin coste de CPU, y la velocidad que sostiene la
plataforma no cambió. Los ajustes de `infrastructure.nats.fetch` lo cambian. Se leen al arrancar el
servicio, así que un cambio requiere un reinicio, y no modifican ningún consumidor del broker.

| Ajuste | Valor predeterminado | Qué hace |
| --- | --- | --- |
| `batch` | 256 | Cuántos mensajes pide cada petición, de 1 a 256 (0 o ausente significa 256; cualquier otro valor se rechaza al arrancar). Un lote mayor reparte el tiempo de la petición entre más mensajes. Es también lo máximo que una conexión caída puede hacer perder de una sola petición, y el motor de detección vuelve a leer ese intervalo del flujo antes de continuar. |
| `ahead` | activado | Pide el lote siguiente mientras se entrega el actual, de modo que la petición se solapa con el trabajo. Con `ahead: false` se pide un lote cada vez. Los mensajes se siguen procesando en el orden en que llegan. |
| `aheadHoldBudgetMillis` | 1000 | Un lote pedido por adelantado espera mientras se procesa el anterior, y su ventana de confirmación ya está corriendo. Si los últimos lotes tardan más que este valor en entregarse, el servicio deja de pedir por adelantado y vuelve a una petición cada vez. Como máximo una décima parte de la ventana de confirmación; de lo contrario el servicio se niega a arrancar. |

Los servicios que leen solo tantos mensajes como trabajadores libres tienen (las notificaciones
de alarmas y los conectores salientes) ignoran estos ajustes. Cuando un servicio se detiene, un
lote que había pedido por adelantado no se confirma, de modo que el broker se lo entrega al
siguiente lector cuando se cierra su ventana.

## Mantener el tráfico en un solo servidor del broker {#leader-affinity}

En un broker en clúster, cada stream, y cada consumidor que lo lee, tiene como líder a uno de
los servidores NATS. Un servicio conectado a otro servidor paga un salto adicional entre
servidores por todo lo que hace con ellos: cada publicación se reenvía al líder del stream y su
confirmación se reenvía de vuelta, y cada entrega y cada confirmación cruzan entre el líder del
consumidor y el servidor del lector. En un clúster de tres servidores bajo carga, estos mensajes
reenviados eran alrededor de una cuarta parte de todo lo que manejaba el broker, y el trabajo del
broker crece con el número de mensajes, no con su tamaño. Los dos ajustes de
`infrastructure.nats.affinity` los eliminan. `publishToLeader` está activado por defecto y
`consumerLeaders` desactivado; ambos se leen al arrancar el servicio. Ninguno cambia qué se
guarda, en qué orden ni qué se confirma.

| Ajuste | Por defecto | Qué hace |
| --- | --- | --- |
| `consumerLeaders` | desactivado | Cuando el líder de un consumidor ha estado en un servidor distinto al de su lector durante tres muestras seguidas (alrededor de un minuto y medio), el servicio pide al broker que lo mueva al servidor del lector. No lo pide mientras el broker no está sano: mientras un stream o un consumidor no tiene líder o tiene una réplica atrasada, ni en los dos minutos siguientes a una reconexión del servicio. Mueve un mismo consumidor como mucho una vez por minuto, y deja el líder donde está cuando las réplicas del servicio están repartidas entre servidores sin mayoría en ninguno. Lo pide una réplica, y las demás no. |
| `publishToLeader` | activado | Los servicios que mantienen muchas publicaciones en curso (los eventos resueltos que publica `device-management` y los eventos de dispositivo que reenvía `event-sources`) abren una segunda conexión al servidor que lidera el stream. Cuando el broker elige un nuevo líder se pasan a él, después de que se confirmen las publicaciones que ya estaban en curso. Si esa conexión no se puede abrir, o se pierde, publican por su conexión habitual, como con el ajuste desactivado. |

Pon `publishToLeader: false` para desactivar la mitad que publica, o `consumerLeaders: true`
para activar la otra. En un clúster de tres servidores bajo carga, publicar al líder redujo los
mensajes que el broker maneja por evento de unos 11 a 9 o 10, redujo entre un tercio y casi la
mitad la mediana de lo que `device-management` espera a que el broker confirme un evento
resuelto, y elevó en torno a un 6%
lo máximo que resolvía una réplica de `device-management`. Durante una elección forzada de líder,
un reinicio escalonado y un escalado siguió publicando y se pasó al nuevo líder. Mover el líder de
un consumidor detiene brevemente sus entregas, y en el mismo clúster funcionó como se describe pero
no resolvió más eventos, así que `consumerLeaders` sigue desactivado. En un broker de un solo
servidor ninguno tiene nada que hacer.

- **`devicechain_<area>_jetstream_consumer_leader_local{stream, durable}`**: 1 mientras el líder
  del consumidor es el servidor al que está conectado este servicio, 0 mientras es otro. Ausente
  mientras no se puede leer el consumidor. Cuando varias réplicas leen un consumidor desde
  servidores distintos, las que están en minoría marcan 0, y es lo esperado.
- **`devicechain_<area>_jetstream_publish_leader_local{suffix, writer}`**: 1 mientras todos esos
  escritores de ese nombre en el stream publican por una conexión a su líder, 0 mientras alguno
  publica a través de otro servidor. `writer` es el mismo nombre que llevan las métricas de la
  ventana de publicación.
- **`devicechain_<area>_jetstream_consumer_leader_moves_total{stream, durable, result}`**:
  movimientos que este servicio pidió al broker. `result="moved"` es un movimiento hecho;
  `result="failed"` es uno que el broker rechazó o no respondió, y que no cambió nada.

Los dos indicadores se exportan también con los ajustes desactivados, de modo que desactivar un
ajuste muestra lo que estaba haciendo.

## Mensajes que agotaron sus intentos de entrega {#max-delivery-records}

Tras cinco entregas sin confirmar, el broker deja de entregar un mensaje. Publica un aviso la
siguiente vez que se lee del consumidor después de que venza la ventana de confirmación de la última
entrega, así que, para un servicio caído, el aviso espera hasta que el servicio vuelve a funcionar. Un
stream de la plataforma, `max-deliveries`, captura esos avisos, y cada servicio convierte los
suyos en entradas de la cola de mensajes no entregados con el motivo `no-outcome`. Define `DC_EMAIL` y `DC_PASSWORD`
con tus credenciales de operador y ejecuta `dcctl dead-letters list --email "$DC_EMAIL" --password "$DC_PASSWORD" -o json` para ver los motivos. El stream es una cola de trabajo: un aviso registrado se borra,
así que en una instancia sana está vacío. El contador
`devicechain_<área>_max_delivery_records_total{stream,outcome}` dice qué se hizo con cada aviso.

El grabador traslada cada aviso a un segundo consumidor sin límite de entregas antes de confirmar el primero, de modo que una caída de la base de datos o del bróker mientras se escribe un mensaje fallido deja el aviso en espera y se reintenta hasta que el mensaje se escribe. El grabador ya no tiene un último intento. El resultado `lost` se conserva en el contador y los pods nuevos ya no lo generan; los pods de la versión anterior aún pueden generarlo mientras se despliega una actualización.

Hay un consumidor que es una excepción, y está declarado como tal: el motor de detección de
`event-processing` lee `resolved-events` desde su propio punto de control guardado. Confirma un
evento solo cuando un punto de control lo cubre, y tras un reinicio vuelve a leer el stream desde
el último punto de control, así que un evento que agotó sus intentos de entrega no se ha perdido.
Cuando su punto de control no se puede guardar (normalmente porque su base de datos no responde)
durante más tiempo del que el broker sigue reentregando, todos los eventos de ese intervalo agotan
sus intentos. Esos avisos no se convierten en mensajes no entregados, que informarían de cientos de
pérdidas que no ocurrieron. Se cuentan con `outcome="replay-covered"`, y la alerta siguiente
informa de ellos. Los demás servicios que leen `resolved-events` no tienen ese punto de control, y
sus avisos se registran como mensajes no entregados como siempre.

| Alerta | Qué significa | Qué hacer |
| --- | --- | --- |
| `MaxDeliveryRecordsWaiting` | Hay avisos de mensajes que agotaron sus intentos esperando desde hace 15 minutos sin convertirse en registros. | Comprueba que todos los servicios están en marcha: uno caído registra tarde. Si el aviso persiste con todo sano, nombra un consumidor que ya ningún servicio lee (un lector retirado en una actualización); no se registrará y puede borrarse del stream. |
| `ReplayCoveredDeliveriesExhausted` | Un consumidor que lee su stream desde su propio punto de control agotó intentos de entrega en los últimos 15 minutos, porque el punto de control lleva sin guardarse más tiempo del que el broker sigue reentregando. Todavía no se ha perdido nada. | Corrige lo que impide al servicio que indica la etiqueta `job` guardar su punto de control, normalmente su conexión a la base de datos. Mientras el servicio sigue en marcha, guarda lo que ha leído en cuanto el punto de control se guarda. Si se reinicia antes, vuelve a leer el stream desde el último punto de control guardado, y los eventos que el stream ya haya descartado no se pueden volver a leer, así que vigila también `JetStreamDurableUnreadNearFull`. |

## Un contenedor que se reinició {#container-restarts}

Un servicio de DeviceChain termina por sí mismo, con un estado de salida distinto de cero, cuando
ya no puede hacer su trabajo: cuando las lecturas de uno de sus bucles en el broker de mensajería
llevan dos minutos fallando sin ninguna respuesta entre medias, o cuando una de sus partes informa
de que el proceso no puede continuar. Su sonda de vitalidad también falla, y Kubernetes lo
reinicia, cuando su conexión con el broker se ha cerrado de forma definitiva. El pod suele volver a
estar listo en segundos. Los mensajes que el contenedor había leído del broker sin confirmar se
entregan de nuevo, así que un reinicio no los pierde. Las peticiones que un dispositivo o un cliente
tenía en curso con el contenedor reiniciado fallan y hay que reintentarlas, y cada reinicio alarga
la interrupción que lo provocó.

| Alerta | Qué significa | Qué hacer |
| --- | --- | --- |
| `InstanceContainerRestarted` (warning) | Kubernetes reinició en los últimos 15 minutos el contenedor que indican las etiquetas `pod` y `container`. Se dispara una vez por contenedor y se despeja 15 minutos después del último reinicio de ese contenedor. | Lee el registro del contenedor que terminó: `kubectl logs --previous -n <namespace> <pod>`. La última línea de error dice por qué, normalmente tras "A component has declared this process unfit to continue". Un bucle de lectura que se rindió nombra su flujo y su último error del broker. Si varios servicios se reiniciaron a la vez, mira primero el broker: comprueba que sus servidores están en marcha y ejecuta `dcctl ha verify`. Si el contenedor reiniciado es un servidor del broker (`dc-nats-*`), lee también su registro anterior; sus streams tardan unos minutos en volver a estar al día. Si el último estado del contenedor es `OOMKilled`, aumenta su límite de memoria. Los reinicios en los primeros minutos de una instalación o una actualización son de esperar. |
| `InstanceAreaUnavailable` (critical) | Un deployment de esta instancia quiere al menos un pod y lleva diez minutos sin ninguno disponible, así que esa área no está sirviendo. Cuando todos los pods de un área desaparecen, el área deja de informar de su propia disponibilidad y de sus métricas, por lo que los paneles de disponibilidad y de objetivos de recogida del resumen no la muestran; esta alerta y el panel "Areas with no pod available" sí. Un área reducida a cero a propósito no quiere pods y no cuenta. | Ejecuta `kubectl describe deployment <deployment> -n <namespace>` y `kubectl get pods -n <namespace>`. Muestran una descarga de imagen fallida, un pod que no se puede planificar por falta de CPU o memoria, una sonda de disponibilidad fallida o una caída antes de estar listo (`kubectl logs --previous`). Si el área se redujo a cero por error, vuelve a escalarla. Lee `kube_deployment_spec_replicas` y `kube_deployment_status_replicas_available` de kube-state-metrics, así que sin él nunca se dispara. Las áreas arrancan en orden durante una instalación o una actualización, por eso espera diez minutos. |

La alerta lee `kube_pod_container_status_restarts_total` de kube-state-metrics, que instala la pila
de monitoreo. Si usas tu propio Prometheus sin kube-state-metrics, nunca se dispara. Un pod que se
sustituye en lugar de reiniciarse, por ejemplo durante una actualización o tras
`kubectl delete pod`, empieza una cuenta nueva y no la dispara. Un pod que se reinicia una y otra
vez lo notifica también la propia `KubePodCrashLooping` de la pila de monitoreo, a los 15 minutos.

La alerta también notifica un reinicio ocurrido mientras kube-state-metrics se estaba moviendo, por
ejemplo tras perder su nodo, siempre que kube-state-metrics vuelva antes de 15 minutos. Tras una
caída así se despeja 15 minutos después de la última vez que kube-state-metrics informó antes de la
caída. Un reinicio durante una caída más larga de kube-state-metrics no se notifica.

## La solicitud de certificados de dispositivo del broker {#broker-client-certificates}

El broker de mensajes es la compilación propia de DeviceChain del servidor NATS: el servidor
original, sin cambios, con un añadido. Su listener MQTT pide a cada dispositivo un certificado de
cliente TLS sin exigirlo, de modo que un dispositivo que se autentica con certificado demuestra que
posee la clave del certificado durante el handshake TLS, y un dispositivo que usa un token o una
contraseña se conecta exactamente como lo haría con cualquier servidor NATS. El broker vuelve a
aplicar ese ajuste cada vez que recarga su configuración, y comprueba su propio listener al
arrancar, después de cada recarga y una vez por minuto.

| Alerta | Qué significa | Qué hacer |
| --- | --- | --- |
| `BrokerMqttClientAuthLost` (warning) | Durante diez minutos, el servidor del broker indicado por la etiqueta `pod` ha servido MQTT sobre TLS sin pedir certificados de cliente, o no ha ejecutado la imagen del broker de DeviceChain (el sidecar de métricas informa del servidor, pero el servidor no publica ninguna de sus propias métricas). Los dispositivos que se autentican con certificado no pueden conectarse; los dispositivos con token o contraseña no se ven afectados. | Comprueba la imagen del servidor: `kubectl get pod -n <namespace> <pod> -o jsonpath='{.spec.containers[0].image}'`. Si es la imagen original `nats`, la instancia volvió a ella, y los dispositivos con certificado seguirán rechazados hasta que se restaure la imagen de DeviceChain. Si es la imagen de DeviceChain, lee el log del servidor en torno a su última recarga de configuración y busca la línea que dice que el listener no está pidiendo certificados de cliente, o que la comprobación no pudo completarse; después reinicia el pod e informa del log. |
| `BrokerLeadershipImbalanced` (warning) | Durante treinta minutos, al menos un servidor del broker ha liderado menos de la mitad de los streams que le corresponderían en un reparto equitativo. Solo se cuentan los streams que `dcctl` puede mover: los streams replicados de esta instancia salvo los de ingesta de dispositivos, que nunca se reequilibran. Tras un reinicio gradual, el servidor reiniciado en último lugar no lidera nada y los demás lideran todo, lo que aumenta la latencia de publicación y resta algo de rendimiento de ingesta. `dcctl upgrade` reparte el liderazgo tras reiniciar el broker, así que esto salta tras un reinicio hecho de otro modo (un drenaje de nodo, la pérdida de un pod, un despliegue manual) o cuando ese paso emitió una advertencia. | Ejecuta `dcctl broker rebalance <instance>`; cada movimiento es una breve elección para un stream, y un broker que ya está equilibrado se deja como está, salvo que se aparta el stream de eventos resueltos del servidor que lidera la captura o el stream de entrada. El panel *Stream leaders per server* del panel de mensajería muestra el reparto. Si vuelve poco después, busca reinicios repetidos del broker. |
| `BrokerCertificateExpiringSoon` (warning) | Durante una hora, el certificado TLS que presenta el servidor del broker indicado por la etiqueta `pod` caduca en menos de 30 días y en más de 7. Cuando caduca, el broker rechaza las conexiones TLS de los dispositivos y de los servicios de la propia instancia. El certificado solo lo renueva `dcctl upgrade`, así que una instancia que no se actualiza durante unos once meses llega hasta aquí. | Ejecuta `dcctl install <provider>` y luego `dcctl upgrade <provider> <instance>`, con el mismo `dcctl` y los ajustes con que se instaló el clúster: vuelve a emitir el certificado dentro de sus últimos 30 días y, cuando solo cambió el certificado, lo sustituye sin reiniciar el broker. La alerta se resuelve cuando el servidor presenta el certificado nuevo. Si sigue saltando tras un upgrade, el servidor no cambió; lee su log y reinicia el pod. |
| `BrokerCertificateExpiryCritical` (critical) | Durante diez minutos, el certificado que presenta el servidor caduca en menos de 7 días, o ya ha caducado. | Ejecuta `dcctl install <provider>` y luego `dcctl upgrade <provider> <instance>`, con el mismo `dcctl` y los ajustes con que se instaló el clúster, ahora. Una instancia creada con una versión temprana no conserva su autoridad de certificación y no puede volver a emitir el certificado en su sitio; `dcctl upgrade` lo indica y la instancia debe reconstruirse. Si ya se ejecutó un upgrade y sigue saltando, reinicia el pod del servidor. |

Las dos alertas de certificado leen `dc_broker_mqtt_tls_cert_not_after_seconds`, la caducidad del
certificado que el broker presenta ahora mismo a las conexiones nuevas, así que siguen lo que ven
los dispositivos: una renovación escrita pero que nunca se aplicó sigue alertando, y las alertas
se resuelven en cuanto el broker cambia. Callan si el broker no termina TLS y no cubren la
autoridad de certificación (válida diez años). Si el puerto de métricas del broker no se recopila
(por ejemplo, una instancia compacta cuyo `dc-metrics` falla), nada alerta y la condición de
arriba es la única señal. La condición `BrokerCertificateValid` de la
Instance informa de la misma caducidad, y de la de la autoridad, sin Prometheus; consulta
[Caducidad del certificado del broker](./kubernetes-operator.md#broker-certificate-expiry).

El broker exporta estas series en su propio puerto de métricas (`dc-metrics`, 7778):
`dc_broker_mqtt_client_auth_request` vale 1 mientras el listener pide certificados,
`dc_broker_mqtt_tls` vale 1 mientras termina TLS, y `dc_broker_info` indica la versión del
servidor NATS en la que se basa la compilación. Un broker sin TLS en MQTT no puede pedir
certificados y no dispara la alerta. En una instancia sin el sidecar de métricas (el preset
compacto) solo se detecta el primero de los dos estados anteriores.

## Inquilinos medidos con el valor por defecto de la plataforma {#tenant-ceilings}

Cada servicio que aplica un techo por inquilino lee el techo de cada inquilino desde
user-management. Mientras no tiene respuesta, mide al inquilino con el valor por defecto de la
plataforma, y el endpoint de ingesta HTTP da a los nombres de inquilino que no puede confirmar un
conjunto acotado de asignaciones. [Gobernanza](../concepts/governance.md#unresolved-ceilings)
explica ambos casos.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `TenantsMeteredAtPlatformDefault` | warning | Durante 15 minutos, el servicio indicado por la etiqueta `job` ha seguido midiendo a los inquilinos con su valor por defecto de la plataforma porque user-management no era accesible o fallaba. Un inquilino cuyo techo está por encima del valor por defecto se descarta antes de tiempo, y uno cuyo techo está por debajo se admite por encima de su techo. | Comprueba que user-management está en ejecución y que el servicio puede contactar con él. |
| `RateLimiterOverflowInUse` | warning | Durante 10 minutos, la ingesta HTTP ha admitido peticiones para nombres de inquilino que no pudo confirmar a través de la única asignación que todos comparten. Llegan muchos nombres sin confirmar, lo que suele indicar peticiones que nombran inquilinos inventados. | Revisa quién envía peticiones de ingesta HTTP. Consulta [nombres de inquilino que no se pueden confirmar](../concepts/governance.md#unconfirmed-tenants). |
| `ReactShedLettersOverBudget` | warning | Durante 10 minutos, el motor de detección ha descartado acciones de salida más rápido de lo que las registra una a una, así que el exceso se resume en un mensaje no entregado por inquilino y minuto. Un inquilino supera con creces su techo de salida. | Busca el inquilino en `dcctl dead-letters list --email "$DC_EMAIL" --password "$DC_PASSWORD" -o json` (motivo `shed`) y revisa sus reglas, o sube su techo de salida si el tráfico es legítimo. Consulta [la gobernanza de salida](../concepts/outbound-connectors.md#governance). |
| `RateMeteringClockFallback` | warning | Durante una hora, el servicio indicado por la etiqueta `job` ha medido acciones de salida según la hora del bróker o de llegada porque no llevaban hora de desencadenamiento, así que una puesta al día tras un reinicio puede volver a descartarse como una inundación. Una hora de desencadenamiento posterior a la hora del bróker del mensaje que la lleva también se mide según esa hora del bróker, pero se cuenta con el origen `capped` y no dispara este aviso: indica que los relojes del pod y del bróker no coinciden, no que falte la hora. | Comprueba que event-processing y outbound-connectors ejecutan la misma versión. |
| `ConnectorDispatchRateLimited` | warning | Durante 15 minutos, outbound-connectors ha descartado envíos por superar la tasa de salida de su inquilino. El motor de detección mide el mismo techo sobre la misma línea de tiempo y descarta las acciones que lo superan antes de enviarlas, así que estas se admitieron en un extremo y se rechazaron en el otro. Un inquilino por encima de su techo no dispara este aviso; dispara `ReactConnectorEgressShedding` en el motor de detección. | Comprueba que la tasa de salida por defecto de la plataforma (`outboundCallsPerSecond` y `outboundBurst`) es la misma para event-processing y outbound-connectors, y si `TenantsMeteredAtPlatformDefault` está activo para alguno de los dos. Los envíos que fallan y se reintentan también se vuelven a medir en el extremo de los conectores, así que busca también un destino que falle. Eso también significa que un solo inquilino cuyo destino falla repetidamente mientras envía cerca de su cuota puede activar este aviso por sí solo, y por eso es un aviso de tipo warning y no critical. Los envíos descartados son mensajes no entregados con el motivo `rate_limited`. |

Las series detrás de estos avisos:

- `TenantsMeteredAtPlatformDefault` lee
  `devicechain_<area>_governance_unresolved_admissions_total{dimension, cause}` con
  `cause="unreachable"`.
- `RateLimiterOverflowInUse` lee `devicechain_eventsources_ratelimit_overflow_admissions_total`.
- `ReactShedLettersOverBudget` lee
  `devicechain_eventprocessing_react_connector_shed_unlettered_total{action}`.
- `RateMeteringClockFallback` lee `devicechain_<area>_rate_clock_fallback_total{source}`, donde
  `source` es `append`, `capped` o `now`. El aviso ignora `capped`.
- `ConnectorDispatchRateLimited` lee el resultado `rate_limited` de
  `devicechain_outboundconnectors_connector_dispatch_total`.

Solo el resultado `rate_limited` de `devicechain_outboundconnectors_connector_dispatch_total`
genera un aviso. Sus otros resultados de fallo son la configuración de un solo inquilino, como un
webhook que falla o un destino al que la plataforma se niega a conectarse. Esos envíos ya se
registran como mensajes no entregados y aparecen en `dcctl dead-letters list --email "$DC_EMAIL" --password "$DC_PASSWORD"`, y no avisan al operador.

## Resolución de eventos {#event-resolution}

`device-management` resuelve cada evento entrante antes de que nada lo almacene o lo evalúe. Un
resolvedor (cada uno de los trabajadores que resuelven eventos) autentica la credencial del evento,
lo que supone una lectura de la base de datos relacional, después consulta el perfil, las
relaciones y el alcance de grupos del dispositivo en el almacén clave-valor del bróker de
mensajes, y entrega el evento resuelto para que se publique. Esas tres consultas se hacen a la
vez. Lo que el almacén clave-valor no puede responder se lee de la base de datos una consulta
tras otra, así que un resolvedor sigue ocupando como máximo una conexión a la base de datos. Un
resolvedor pasa la mayor parte de cada evento esperando respuestas, no usando CPU. Varios resolvedores trabajan a la
vez. Los eventos que llegan mientras todos están ocupados esperan delante de ellos, en orden: hasta
100 en la cola de entrega del pod y, detrás de ellos, los lotes que cada lector de entrada ha leído
del flujo (un lector salvo que `resolution.inboundReaders` indique otra cosa): hasta 256 en el
lote que se está entregando y, con la [lectura anticipada](#fetch-ahead) activada, hasta 256 más
en el lote pedido por adelantado. El resto espera
en el flujo.

| Métrica | Qué indica |
| --- | --- |
| `devicechain_devicemanagement_resolve_workers` | Cuántos resolvedores ejecuta el pod. |
| `devicechain_devicemanagement_resolve_inflight` | Cuántos de ellos están ocupados. Cuando se mantiene en `resolve_workers`, los eventos llegan más rápido de lo que el pod los resuelve y se acumulan delante de él. El recuento de pendientes del consumidor de entrada de `device-management` crece entonces (consulta [Un consumidor que se queda atrás](#consumer-backlog)). |
| `devicechain_devicemanagement_resolve_messages_total` | Eventos resueltos, por resultado. Mientras todos los resolvedores están ocupados, su ritmo es cuántos eventos por segundo puede resolver el pod. |
| `devicechain_devicemanagement_resolve_not_gateway_child_total` | Eventos rechazados porque una pasarela publicó por un dispositivo que no tiene asignado. Consulta [la referencia de métricas](./metrics-reference.md) e [identidad de pasarela](./edge-services.md#gateway-identity). |

`resolve_duration_seconds` incluye el tiempo que un resolvedor espera para entregar su resultado.
Su intervalo más bajo es de 5 ms, así que un cuantil por debajo de eso es una estimación, no una
medida.

### Ajustarlo

| Ajuste (configuración de `device-management`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `resolution.workers` | `10` | Resolvedores que trabajan a la vez. Cada resolvedor puede reutilizar datos de credenciales y de búsqueda de la caché (consulta [Cachés que dejan de responder](#kv-caches)). Un fallo de caché puede requerir leer la credencial en la base de datos. Para admitir un evento, el resolvedor comprueba si el token del dispositivo sigue vigente, incluso si los datos están en caché. Las comprobaciones de un mismo tenant pueden compartir una lectura nueva de la base de datos. Mantén el número de resolvedores por debajo del pool de conexiones del servicio (`rdbConfiguration.maxOpenConnections`, 20 si no se indica), que comparten con la API GraphQL, las comprobaciones de conexión MQTT y el consumidor de alarmas. Se permite usar más de la mitad del pool y se registra al arrancar. |
| `resolution.publishWindow` | `512` | Cuántos eventos resueltos (y fallidos) mantiene un pod esperando la confirmación del broker a la vez, de 1 a 1024. Un valor fuera de ese rango detiene el servicio al arrancar; nunca se ajusta. La publicación no puede ir más rápido que este número dividido por lo que tarda una confirmación, y en un broker replicado una confirmación tarda de 8 a 11 ms aproximadamente, así que 128 dejaba a un pod cerca de 11.000 eventos por segundo y 512 no. Súbelo cuando `devicechain_<area>_jetstream_publish_window_full_seconds_total` crezca cerca de un segundo por segundo. Una ventana más profunda deja más eventos de origen sin confirmar en el pod: si el pod muere se reentregan tras la espera de confirmación del consumidor y se publican de nuevo con el mismo id de mensaje, que el stream reconoce (consulta `jetstream_publish_duplicates_total`). Cada evento de la ventana se guarda en memoria, junto con su origen, hasta que se confirma. Es un ajuste fijo, leído al arrancar. |
| `resolution.inboundReaders` | `1` | Cuántas lecturas mantiene un pod en curso a la vez sobre el consumidor de eventos de entrada, de 1 a 4. Un valor fuera de ese rango detiene el servicio al arrancar; nunca se ajusta. Cada lector pide al broker su lote siguiente mientras se resuelve el que tiene, así que un lector entrega como máximo un lote por viaje de ida y vuelta al broker: en un clúster de tres nodos con carga, un solo lector dejaba a un pod cerca de 10.000 eventos por segundo con sus resolvedores casi siempre libres. Los lectores comparten un mismo consumidor, así que cada evento va exactamente a uno de ellos, y comparten los resolvedores, las cachés y la publicación del pod, así que un lector cuesta mucho menos que una réplica. Cada lector mantiene hasta dos lotes sin confirmar (véase arriba), que un reinicio deja para que el broker los reentregue tras la espera de confirmación. Con más de un lector, una acumulación se entrega a razón de un lote por lector a la vez, así que mientras el consumidor se pone al día, eventos separados hasta un lote aproximadamente pueden llegar al flujo de eventos resueltos en el orden inverso, como ocurre con varias réplicas. En una flota lenta un lote puede abarcar más tiempo que el retraso permitido de la detección, y las reglas de detección que comparan una lectura con la anterior, o que cuentan lecturas en el orden en que llegan, notan ese desorden. Súbelo solo cuando los resolvedores estén casi siempre libres y el consumidor de entrada de `device-management` se siga quedando atrás: por debajo de unos 10.000 eventos por segundo por pod la lectura no es lo que lo limita, y cuando el límite es la CPU del nodo, otro lector no ayuda. Es un ajuste fijo, leído al arrancar. |
| `inMemoryCache.ttlSeconds` | `300` | Cuánto tiempo guarda una réplica un valor en su propia memoria, de 1 a 3600 segundos. Un cambio descarta el valor en todas las réplicas a la vez, así que esto solo acota un mensaje de descarte que se perdió. El tiempo de vida de la propia caché de clave-valor lo limita (véase más abajo). Consulta [Cachés que dejan de responder](#kv-caches). |
| `deviceCacheTtlSeconds`, `relationshipCacheTtlSeconds`, `metricDefCacheTtlSeconds`, `membershipCacheTtlSeconds` | `300` | El tiempo de vida de cada caché de clave-valor en el broker, de 1 a 3600 segundos. |
| `inMemoryCache.perDeviceCacheEntries` | `131072` | Cuántas entradas, como máximo, guarda cada réplica en memoria de cada una de las tres cachés que se guardan por dispositivo: un dispositivo por su token, sus relaciones seguidas y sus pertenencias a grupos. Consulta [Cachés que dejan de responder](#kv-caches). |
| `inMemoryCache.perDeviceCacheMiB` | `80` | Cuánta memoria, en MiB, ocupa como máximo cada una de esas tres cachés en cada réplica: unos 4 por cada 1.000 dispositivos que se resuelven por su token. Sube con él el límite de memoria del servicio. Consulta [Cachés que dejan de responder](#kv-caches). |
| `inMemoryCache.credentialCacheMiB` | `32` | Cuánta memoria, en MiB, ocupa como máximo la caché de credenciales de dispositivo en cada réplica, de 1 a 256. En el valor por defecto caben unos 29.000 dispositivos con credencial; 60.000 necesitan unos 70. Sube con él el límite de memoria del servicio. Consulta [Cachés que dejan de responder](#kv-caches). |

Súbelo cuando `resolve_inflight` se mantenga en `resolve_workers` mientras al pod le sobra CPU. Si
el pod está en su límite de CPU, más resolvedores no ayudan: dale más CPU (consulta
[Dimensionamiento de los servicios](./bootstrap.md#service-sizing)). Medido dentro del
proceso contra un bróker de tres servidores, con cada consulta tardando 750 µs y hechas una tras
otra, 5 resolvedores resolvieron unos 1500 eventos por segundo y 10 unos 2900. Los resolvedores terminan los eventos
fuera del orden de llegada, por una fracción de segundo; la detección los aplica en el orden en que
llegan al flujo de eventos resueltos. Un valor fuera de rango impide que el servicio arranque, y el
error nombra el ajuste. El servicio registra el valor que usa al arrancar.

### Ventana de publicación de ingesta {#ingest-publish-window}

`event-sources` publica cada evento decodificado en el broker y mantiene varias de esas publicaciones esperando la confirmación del broker a la vez, igual que `device-management`.

| Ajuste (config de `event-sources`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `capture.publishWindow` | `1024` | Cuántos eventos mantiene un pod esperando la confirmación del broker a la vez, de 1 a 1024. Un valor fuera de ese rango, incluido 0, detiene el servicio al arrancar; nunca se ajusta. La ingesta no puede ir más rápido que este número dividido por lo que tarda una confirmación. En un broker replicado sin carga una confirmación tarda de 8 a 11 ms aproximadamente, pero en uno cargado se midieron unos 70 ms, donde 512 dejaba a un pod cerca de 7.100 eventos por segundo mientras los dispositivos MQTT publicaban más rápido y el stream de captura se llenaba. Por encima de 1024, añade réplicas. Súbelo cuando `devicechain_eventsources_jetstream_publish_window_full_seconds_total{writer="capture"}` crezca cerca de un segundo por segundo. Cada evento de la ventana se guarda en memoria, junto con el mensaje de dispositivo del que viene, hasta que se confirma, así que la memoria crece en la ventana por el tamaño de un evento y un mensaje de origen: unos pocos MiB con 1024 para cargas habituales. Si el pod muere, esos mensajes de origen se reentregan tras la espera de confirmación del consumidor y se publican de nuevo con el mismo id de mensaje, que el stream reconoce (consulta `jetstream_publish_duplicates_total`). Es un ajuste fijo, leído al arrancar. |
| `brokerPresence.publishWindow` | `128` | Cuántas transiciones de presencia mantiene un pod esperando la confirmación del broker a la vez, de 1 a 1024. Un valor fuera de ese rango, incluido 0, detiene el servicio al arrancar; nunca se ajusta. El lector de presencia del broker esperaba cada confirmación antes de tomar la siguiente conexión o desconexión, así que procesaba unas 88 transiciones por segundo y por asunto (unos 11 ms cada una en un broker replicado) y la reconexión de 10.000 dispositivos tardaba unos dos minutos en una réplica; con 128 procesa unas 11.000 por segundo. La reconexión de N dispositivos tarda unas N veces el tiempo de una confirmación dividido por este número, repartida entre las réplicas: alrededor de un segundo para 10.000 dispositivos con 128. Vigila `devicechain_eventsources_jetstream_publish_window_full_seconds_total{suffix="inbound-events", writer="presence"}`: una tasa cercana a 1 significa que esta ventana es lo que limita el lector. El broker no confirma ni reentrega los avisos de conexión, así que también es un límite de pérdida: si el pod muere, se pierden hasta tantas transiciones como hubiera aceptado y aún no confirmado, junto con los avisos que aún esperaban ser leídos, y la reconciliación las recupera en su siguiente pasada (véase más abajo). Una transición que no se puede escribir nunca se descarta en silencio: se registra y se cuenta en `devicechain_eventsources_presence_events_failed_total`, y un dispositivo cuya conexión falló no despierta sus comandos retenidos. Es un ajuste fijo, leído al arrancar. |

Una transición perdida así la repara la siguiente pasada de reconciliación, que compara las conexiones vivas del broker con el estado almacenado. La pasada se ejecuta cada `brokerPresence.reconcileSeconds` (300 por defecto) en cada réplica, y una vez al arrancar. Así que, en el peor caso, un dispositivo cuya conexión se perdió aparece **desconectado mientras está conectado** durante hasta un intervalo (cinco minutos por defecto) más lo que tarde la pasada, y uno cuya desconexión se perdió aparece conectado durante lo mismo. La primera pasada de un pod de reemplazo se ejecuta en cuanto arranca. La ventana por defecto es de 128 para la presencia, 1024 para `capture.publishWindow` y 512 para `resolution.publishWindow`. La presencia llega en ráfagas tan grandes como la flota. Una ventana de 128 ya vacía la reconexión de 10.000 dispositivos en alrededor de un segundo, y una ventana mayor aumentaría lo que un pod que muere a mitad de ráfaga deja a la reconciliación sin hacer la reconexión apreciablemente más rápida.

`BrokerPresenceLosingTransitions` (aviso) salta cuando lleva diez minutos fallando la escritura de transiciones de presencia en el stream de eventos (`devicechain_eventsources_presence_events_failed_total` en aumento). Cada una se pierde hasta la siguiente pasada de reconciliación, así que mientras tanto hay dispositivos que pueden aparecer desconectados estando conectados. Revisa el bróker de mensajería de la plataforma, y el registro de event-sources en busca de `Failed to emit a broker presence transition`, que nombra cada dispositivo. Una transición que llega mientras el lector se detiene no se cuenta, así que una actualización progresiva no la dispara, y una ráfaga aislada se despeja sola.

`MqttGatewayStreamUnbounded` (aviso) salta cuando un stream de la pasarela MQTT del broker (`$MQTT_msgs`, `$MQTT_out` o `$MQTT_qos2in`) lleva diez minutos sin límite de tamaño y `event-sources` no ha podido ponerlo (`devicechain_eventsources_mqtt_gateway_stream_unbounded` en 1). El broker crea estos streams sin límite cuando se conecta el primer dispositivo MQTT, que en una instancia nueva ocurre mucho después de que arrancara `event-sources`; por eso cada pod los revisa cada 30 segundos y pone el límite en cuanto existen, y `devicechain_eventsources_mqtt_gateway_stream_bounded_late_total` cuenta cada vez que lo hizo. La alerta indica que no se pudo poner el límite, casi siempre porque al broker no le queda almacenamiento para reservarlo. Un stream sin límite puede llenar el almacenamiento del broker y tumbar la instancia: libere almacenamiento en el broker y busca en el registro de `event-sources` `Could not bound the MQTT gateway`.

`IntegrationAuthFailuresSustained` (aviso) salta cuando más de 30 solicitudes en cada uno de los últimos diez minutos se rechazaron en la ruta de integraciones entrantes por un token desconocido o incorrecto, o porque se agotó el presupuesto de fallos de la propia integración (`devicechain_eventsources_integration_requests_total` con `result` de `unauthorized` o `bad_auth_limited`), y lleva así diez minutos. Un servidor de red o un webhook que conservó el token antiguo tras rotarlo se ve exactamente igual, y también alguien que conoce la URL y prueba tokens. Si rotó el token, actualízalo en el remitente; si no, la hora del último fallo de autenticación de la integración indica cuál se está probando. Una integración que tú desactivaste se rechaza como `disabled` y no se cuenta aquí.

`IntegrationShedAccepted` (aviso) salta cuando, en los últimos diez minutos, se descartaron envíos que llegaban por integraciones entrantes porque un inquilino supera su límite de ingesta (`devicechain_eventsources_integration_requests_total` con `result="shed_accepted"`, o `devicechain_eventsources_integration_uplinks_total` con `result="shed"`). Estas rutas responden 202 y no 429, porque un rechazo pierde el mensaje igualmente y algunos servidores de red suspenden un webhook rechazado, con lo que se perdería tráfico que estaba dentro del límite. Por eso el remitente cree que los datos llegaron y no fue así. Sube el límite de ingesta del inquilino o reduce lo que envía la integración.

`IntegrationUndecodedHigh` (aviso) salta cuando más de la mitad de al menos 20 envíos de los últimos 30 minutos llegaron por integraciones entrantes sin nada que almacenar (`devicechain_eventsources_integration_uplinks_total` con `result="undecoded"`), y lleva así 30 minutos. La causa habitual es un perfil de dispositivo LoRaWAN del servidor de red sin códec de carga útil: el servidor reenvía la trama en bruto y la plataforma no tiene valores decodificados que leer. Configura el códec en el servidor de red; la última muestra sin decodificar de la integración muestra una trama que no pudo leer.

### Confirmación MQTT con cierre ante fallo {#mqtt-fail-closed}

`MqttFailClosedDurableMissing` (crítica) y `MqttFailClosedStoreNotAsDeclared` (crítica) solo pueden saltar en una instancia con `infrastructure.nats.mqttFailClosed` activado. El ajuste está desactivado por defecto. Con él activado, un PUBACK de QoS 1 del bróker significa que la plataforma guarda el mensaje (consulta [calidad de servicio](../guides/connecting-a-device.md#quality-of-service) para lo que ve un dispositivo). `event-sources` declara el almacén de mensajes MQTT del propio bróker (`$MQTT_msgs`) para que, lleno, rechace una publicación en lugar de descartar otra que ya confirmó, mantiene en ese almacén un consumidor propio por cada tipo de publicación de dispositivo (eventos, respuestas a comandos e informes de dispositivo) y reenvía lo que leen esos consumidores. La copia de la misma publicación que llega directamente a un flujo de la plataforma se omite, así que cada publicación llega una vez; una publicación QoS 0 nunca se almacena y sigue llegando a la plataforma por el stream de captura. Cada pod comprueba el almacén y esos consumidores cada 30 segundos, vuelve a crear lo que falte y restablece lo que se haya cambiado. Un almacén que tiene que volver a crear no acepta ninguna publicación de dispositivo hasta que existen sus consumidores, así que en ese momento los dispositivos reciben un rechazo en lugar de una confirmación hacia un almacén que nadie lee. Durante una actualización progresiva que activa o desactiva el ajuste, el almacén se queda como lo quieren los pods con el ajuste anterior hasta que se detiene el último de ellos, y cambia después; al desactivar el ajuste, los consumidores se conservan hasta que se han leído por completo, así que no se pierde nada de lo que guardan. Una publicación hecha mientras el almacén cambia de manos puede llegar dos veces, nunca ninguna. El ajuste se rechaza al arrancar en un bróker que también sirve a otra instancia, porque todas las instancias de un bróker comparten el almacén.

Para activarlo, pasa `--mqtt-fail-closed` a `dcctl bootstrap <provider> <instance>`, o a `dcctl upgrade <provider> <instance>` si la instancia ya está en marcha; `--mqtt-fail-closed=false` lo desactiva de nuevo. `dcctl` registra la elección en la instancia, así que cada `dcctl upgrade` posterior la conserva sin repetir el indicador, y una instancia a la que se le dijo que siguiera desactivada sigue desactivada. Un valor puesto a mano en la configuración de la instancia no dura, porque `dcctl` vuelve a componer ese documento en cada actualización, y `--values` no acepta este ajuste. La contrapartida es la de arriba: mientras el almacén de mensajes del bróker no tiene líder, una publicación QoS 1 se rechaza en lugar de confirmarse, y la instancia sostiene menos tráfico, así que dimensiónala para mantenerte por debajo de ese techo. La garantía se enuncia para un bróker replicado, por lo que conviene instalar el clúster con `--ha`; `dcctl` lo advierte cuando activas el ajuste en un clúster instalado sin él. El ajuste necesita las áreas `event-sources` y `device-management`, que todo perfil incluye, y `dcctl` lo rechaza si al conjunto de áreas le falta alguna. Antes de cambiar nada, `dcctl upgrade` también comprueba que los techos de los streams que reserva la nueva configuración caben en el límite de almacenamiento de archivos de JetStream del bróker (una instancia conserva el volumen con el que se construyó), y lo rechaza mostrando las cifras si no caben; `--mqtt-fail-closed=false` es el camino de vuelta. La elección pertenece a la declaración de la instancia, así que `dcctl destroy` seguido de `dcctl bootstrap` vuelve a empezar desde el valor por defecto.

`MqttFailClosedDurableMissing` salta en cuanto una comprobación encuentra que falta uno de esos consumidores (`devicechain_eventsources_mqtt_failclosed_durable_missing_total` en aumento), y mientras un pod informe de uno que no pudo crear (`devicechain_eventsources_mqtt_failclosed_durable_present` a 0). Mientras falta un consumidor, el bróker confirma las publicaciones de dispositivo de su tipo sin guardarlas, así que cada una se pierde aunque al dispositivo se le dijo que había llegado. Una actualización progresiva no elimina ningún consumidor, así que no hace saltar esta alerta. Averigua qué borró el consumidor y busca en el registro de event-sources `platform durable on the MQTT message store`. `MqttFailClosedStoreNotAsDeclared` salta cuando una comprobación tuvo que restablecer un ajuste del almacén (`devicechain_eventsources_mqtt_failclosed_store_repaired_total`, por ajuste) o vio otra instancia en el bróker (`devicechain_eventsources_mqtt_failclosed_foreign_instances` por encima de 0). Un ajuste cambiado se restablece en 30 segundos, pero mientras duró, un almacén lleno pudo descartar mensajes confirmados o rechazar todas las publicaciones. Un límite de tamaño o un número de réplicas cambiado en la configuración no es un cambio que esta alerta notifique. Otra instancia en el bróker comparte el almacén y su límite de tamaño, así que da a cada instancia su propio bróker o desactiva el ajuste.

Dos mecanismos evitan que un almacén lleno se convierta en una avalancha de reconexiones. Mientras el almacén supera el 80 % de su límite de tamaño, `device-management` rechaza toda conexión MQTT nueva de dispositivo, antes de comprobar ninguna credencial, hasta que el almacén vuelve a estar por debajo del 60 %. Los dispositivos ya conectados siguen publicando, y la plataforma va vaciando el almacén. A un dispositivo rechazado se le dice que su conexión no está autorizada (código de retorno 5 de CONNACK de MQTT), porque la pasarela MQTT del bróker no puede enviar el código 3 (servidor no disponible) en este caso, así que el firmware del dispositivo debe seguir reintentando tras el código 5 en lugar de rendirse. Y cuando el bróker cierra la conexión de un dispositivo porque el almacén rechazó o no confirmó una de sus publicaciones (el motivo de la desconexión es `Protocol Violation`), el dispositivo no se da por desconectado durante 30 segundos. Un dispositivo que se reconecta en ese tiempo nunca aparece desconectado, así que la entrega de comandos no retiene sus comandos y las reglas de desconexión no saltan. Uno que no se reconecta se da por desconectado al terminar los 30 segundos, con la hora a la que se desconectó. `devicechain_eventsources_presence_disconnects_deferred_total` cuenta las desconexiones retenidas así. Una pasada de reconciliación que se ejecuta mientras un dispositivo está entre un rechazo y su reconexión todavía puede darlo por desconectado hasta que se reconecte.

`MqttStoreBackoffEngaged` (aviso) salta cuando `device-management` lleva dos minutos rechazando conexiones MQTT nuevas de dispositivo porque el almacén está casi lleno (`devicechain_devicemanagement_mqtt_store_backoff_engaged` a 1). `devicechain_devicemanagement_mqtt_store_fill_ratio` indica cuánto está lleno el almacén, y `devicechain_devicemanagement_callout_refused_store_full_total` cuenta las conexiones rechazadas. Mientras salta no se pierde nada, pero se está dejando a dispositivos fuera de la plataforma, porque la plataforma lee las publicaciones de los dispositivos más despacio de lo que los dispositivos las envían. `devicechain_eventsources_mqtt_failclosed_durable_pending{durable}` y `devicechain_eventsources_mqtt_failclosed_durable_ack_pending{durable}` muestran qué lector va retrasado: los mensajes de cada consumidor que aún no se le han entregado, y los que se le entregaron y aún no confirmó, cada 30 segundos. El consumidor de eventos lee el almacén entero y descarta lo que no es un evento, así que su recuento de pendientes incluye todos los tipos; los consumidores de respuestas a comandos y de informes de dispositivo cuentan solo los suyos. No aparecen mientras un consumidor no se puede leer, ni mientras su recuento no es fiable: el stream o el consumidor no tiene líder, una réplica está fuera de línea, o el consumidor no indica nada pendiente mientras el almacén aún guarda mensajes para él, que es lo que puede informar un servidor NATS cuya copia del almacén va retrasada tras un cambio de líder o un reinicio. Revisa `event-sources` y lo que lee el stream de eventos de entrada o, para respuestas a comandos e informes de dispositivo, `command-delivery` y `device-management`.

Limitaciones conocidas del ajuste:

- La garantía se da para un bróker replicado (`streamReplicas` 3). Con una sola réplica, la caída de un nodo puede perder mensajes que el bróker había confirmado y aún no había escrito en disco.
- Un consumidor borrado a mano en el bróker se vuelve a crear en 30 segundos. Hasta entonces, y durante unos segundos más mientras los pods vuelven a consultar el almacén, las publicaciones de su tipo se confirman y no se guardan, y por eso `MqttFailClosedDurableMissing` es crítica.
- Un mensaje por encima del techo de ingesta de su inquilino se sigue confirmando y descartando, igual que con el ajuste desactivado.
- El bróker MQTT propio del agente de borde no está cubierto. Su enlace de subida a la plataforma es una publicación QoS 1 como la de cualquier otro dispositivo, y sí está cubierto.
- El stream de captura sigue recibiendo una copia de cada publicación QoS 1, que su lector omite. Si se llena bajo sobrecarga, el stream descarta esas copias omitibles junto con las publicaciones QoS 0, que son de mejor esfuerzo. `JetStreamDurableLostUnread` las contaría todas como pérdida, así que en una instancia con el ajuste activado no se dispara para el durable de captura (sigue disparándose para todos los demás). La consecuencia es que esta alerta guarda silencio sobre el stream de captura en ese caso: los eventos QoS 1 confirmados que aún se pueden perder con el ajuste activado no generan ni alerta ni contador. Por el mismo motivo, con el ajuste activado `JetStreamCaptureLeaderChanged` no pierde nada de QoS 1.
- Los pods juzgan la concesión de los demás con su propio reloj. Relojes separados más de unos 30 segundos pueden hacer que se pasen el almacén de unos a otros, lo que cuesta duplicados y no pierde nada.
- La sobrecarga aún no genera contrapresión, y el ajuste no es una garantía ante un bróker que se queda sin memoria. En la configuración descrita en [calidad de servicio](../guides/connecting-a-device.md#quality-of-service), una de tres ejecuciones a 9000 eventos QoS 1 por segundo dejó a un servidor del bróker sin memoria y perdió 294 740 de 2,64 millones de eventos confirmados; a 12 000 por segundo lo hicieron los tres servidores y se perdieron 621 280 de 3,36 millones (18,5 %). Ni el límite de tamaño del almacén ni el rechazo de conexiones al 80 % llegaron a actuar: el almacén estaba por debajo del 30 % cuando cayeron los servidores, porque lo que crecía era la cola de publicaciones del bróker pendientes de guardar, antes del almacén. La pérdida empezó antes de agotarse la memoria, ningún contador se movió y no se ha determinado dónde se pierden los eventos. Manténgase por debajo del techo medido allí (unos 8000 por segundo) y no cuente con el ajuste ante la caída de un bróker.
- El almacén le cuesta al bróker más por publicación que el stream de captura, y con el ajuste activado la plataforma sostiene menos tráfico. En la configuración descrita en [calidad de servicio](../guides/connecting-a-device.md#quality-of-service), los PUBACK en el percentil 99 tardaron 45 ms a 6000 eventos por segundo, 485 ms a 7500 y 1,12 s a 8250, frente a 55 ms a 6000 con el ajuste desactivado; el techo limpio medido con él activado es de unos 8000 por segundo.
- El mecanismo de espera mide el tamaño del almacén en bytes y solo rechaza conexiones nuevas: los dispositivos ya conectados siguen publicando. Un atraso muy por debajo del 80 % del límite puede ser grande igualmente.
- Un atraso en el propio almacén ocupa poca memoria del bróker, decenas de MiB por servidor con el almacén lleno. La memoria de cada servidor NATS se va sobre todo en las ventanas de detección de duplicados, unos 89 KiB de heap vivo por cada evento por segundo sostenido en cada servidor, y la memoria residente de un servidor es de aproximadamente el doble de su heap vivo, así que a 8000 eventos por segundo sostenidos un servidor ya ronda los 3 GiB de su límite de 4 GiB, con el ajuste activado o desactivado. Un servidor al que le falta CPU también acumula trabajo en memoria. Aumenta `nats_memory_limit` cuando el conjunto de trabajo de un servidor esté en su límite blando, y no solo después de que el sistema lo mate por falta de memoria (OOM): un servidor en el límite blando recolecta sin parar y se vuelve lento sin reiniciarse. [La memoria del bróker](./bootstrap.md#broker-sizing) tiene el conjunto de trabajo medido de 8.000 a 20.000 eventos por segundo y una regla para el límite. Ninguna alerta vigila la memoria del bróker, porque un servidor sano funciona cerca de su límite. `InstanceContainerRestarted` informa de una muerte (un contenedor del bróker cuyo último estado es `OOMKilled`).

## Persistencia de eventos {#event-persistence}

`event-management` escribe los eventos por lotes. Cada escritor toma los eventos que ya lo esperan,
hasta un límite, y los confirma en una sola transacción, escribiendo cada tabla una vez por cada
inquilino del lote en lugar de una vez por cada evento. Los eventos de conexión y desconexión se
siguen escribiendo uno a uno dentro del lote. Un evento se reconoce solo después de que la
transacción que lo contiene se haya confirmado. Si se rechaza un evento de un lote, no se conserva
nada de esa transacción: el evento rechazado se vuelve a escribir por separado, y se reintenta o se
notifica exactamente como sin lotes. El resto del lote se vuelve a confirmar sin él. Un evento
rechazado porque su inquilino se ha eliminado es la excepción: el rechazo se aplica a todos los
eventos de ese inquilino, así que ninguno se vuelve a escribir. Se reconocen enseguida, no se
notifican en ningún sitio y se cuentan como `erased` (consulta
[Eliminación de inquilinos](./tenant-deletion.md#database-writes)). Cuando la base
de datos rechaza una fila de una sentencia que lleva varios eventos, no indica de qué evento venía,
así que primero el lote se vuelve a escribir en una transacción nueva, evento a evento, para
encontrarlo. Si la transacción falla por una causa que no se debe a ningún evento concreto, como una
conexión perdida con la base de datos, cada uno de sus eventos se vuelve a escribir por separado.

Un escritor que encuentra menos eventos esperando que un lote completo espera hasta 10
milisegundos a que lleguen más antes de confirmar (`persistence.lingerMillis`). Un escritor que
encuentra eventos ya esperando los toma enseguida, así que con cola acumulada la espera no cuesta
nada. Los escritores se turnan para recibir un lote, así que la espera llena un solo lote al ritmo
total de la réplica: un lote contiene aproximadamente el ritmo por la espera, hasta el límite del lote,
sea cual sea el número de escritores. Por debajo de ese ritmo el lote queda incompleto y un evento espera
hasta 10 milisegundos más que sin la espera. Los lotes ayudan sobre todo con carga: en un almacén de
eventos replicado, la mayor parte de cada confirmación se va en esperar a la réplica, y un lote paga
esa espera una sola vez.

| Métrica | Qué indica |
| --- | --- |
| `devicechain_eventmanagement_persist_batch_size` | Eventos por transacción confirmada. Lotes pequeños indican que los escritores van al día. Lotes que crecen hacia el límite indican que los escritores están ocupados. Con 10 escritores compartiendo un mismo flujo, los lotes rara vez llegan al límite aunque el almacenamiento vaya retrasado, así que léela junto a la cola del consumidor. |
| `devicechain_eventmanagement_persist_batch_fallbacks_total` | Transacciones de lote que no se confirmaron, tras lo cual sus eventos se volvieron a escribir. Un aumento ocasional es un evento rechazado, o dos cuando la base de datos rechazó una fila de una sentencia que llevaba varios eventos, porque encontrar el evento requiere un segundo intento. Un ritmo constante indica que algo rechaza escrituras una y otra vez, por ejemplo un inquilino eliminado cuyos dispositivos siguen enviando: cada lote que contiene sus eventos cuesta una transacción adicional, por muchos que contenga. Esos eventos aparecen en `persist_messages_total` como `erased`. |
| `devicechain_eventmanagement_persist_insert_fallbacks_total` | Lotes cuya primera escritura, sin tratamiento de duplicados, encontró filas ya almacenadas y se volvió a escribir con ese tratamiento. La primera pasada lo omite porque cuesta cerca del 8 % del volumen de escritura del almacén de eventos, así que debería mantenerse cerca de cero. Un aumento indica eventos entregados dos veces, por ejemplo tras reiniciar el broker o perder una confirmación; un ritmo constante indica un bucle de reentrega, y cada lote así cuesta una pasada adicional dentro de la misma transacción. |
| `devicechain_eventmanagement_persist_rows_total` | Filas almacenadas. Un evento de mediciones almacena una fila por entrada, incluidas las calculadas, por lo que esta es la tasa que debe mantenerse igual al comparar un perfil con métricas calculadas con otro sin ellas; los eventos por segundo no. |
| `devicechain_eventmanagement_persist_batch_rows` | Filas por transacción confirmada. |
| `devicechain_eventmanagement_persist_commit_duration_seconds` | Tiempo real de una transacción confirmada, con intervalos de 1 ms a 2,5 s. Divide la tasa de `_sum` entre la tasa de `persist_rows_total` para obtener la latencia por fila almacenada. A diferencia de `persist_duration_seconds`, que es por evento, crece con las filas de un lote y usa intervalos gruesos, esta es la cifra que conviene comparar entre dos ejecuciones. |
| `devicechain_eventmanagement_persist_inflight` | Eventos que tienen los escritores, incluidos los que esperan a que su lote se confirme. |
| `devicechain_eventmanagement_persist_collect_full_total` | Lotes que alcanzaron `persistence.maxBatch` sin agotar la espera. Una proporción cercana al 100% de las observaciones de `persist_batch_size` indica cola acumulada. |
| `devicechain_eventmanagement_persist_handoff_depth` | Eventos esperando en el canal de entrega cuando un escritor terminó de recibir su lote. Cerca del tamaño del canal con lotes completos indica que el límite son los escritores o el almacén de eventos; cerca de 0 con pocos lotes completos es un goteo, lo cual es sano. |
| `devicechain_eventmanagement_persist_store_held_events` | Eventos retenidos sin confirmar porque el almacén de eventos no puede aceptar escrituras. 0 cuando todo está sano; ve [Cuando el almacén de eventos no puede aceptar escrituras](#event-store-down). |
| `devicechain_eventmanagement_persist_fence_conflict_held_events` | Eventos retenidos sin confirmar porque sigue activo el bloqueo de escritura del inquilino y este está activo o no se pudo verificar su estado. |

`persist_duration_seconds` mide cada evento desde que un escritor lo toma hasta que su lote se
confirma, incluido el tiempo, hasta `persistence.lingerMillis`, que espera a que el lote se llene y la espera a que otro escritor termine de recibir su lote,
así que con poca carga su mediana queda unos 10 milisegundos por encima que con la espera
desactivada.

### Cuando el almacén de eventos no puede aceptar escrituras {#event-store-down}

Cuando la base de datos rechaza una escritura porque no puede aceptar ninguna (su volumen está
lleno, es de solo lectura, se quedó sin conexiones o no responde),
`event-management` no lo cuenta en contra de los eventos. Un evento rechazado por sí mismo se
reintenta unas cuantas veces y luego se informa como fallido. Un evento rechazado porque el
almacén está caído, cuando el almacén respondía a cada escritura de inmediato con un error (un
volumen lleno, un servidor de solo lectura, sin conexiones libres, una conexión rechazada), se
informaría tras unos cuatro minutos de interrupción, y un volumen lleno dura más que eso. Cuando
cada intento se quedaba colgado (sin ningún destino accesible), los escritores se volvían más lentos
y la pérdida llegaba más tarde, tras un tiempo que dependía de la interrupción. Por eso estos eventos se **retienen**: el escritor los mantiene sin confirmar, avisa al bróker de inmediato, y de nuevo cada 20 segundos, de que siguen en trámite (lo que no gasta sus entregas), espera entre intentos, primero 2 segundos y duplicando hasta 30 segundos con variación aleatoria mientras el almacén siga rechazando escrituras (un volumen lleno aún responde a una consulta trivial), los vuelve a escribir cuando puede y los confirma solo cuando el almacén los ha consolidado. Un escritor
que retiene no lee más, así que la acumulación espera en el flujo `resolved-events`, donde la
compuerta de [contrapresión de la ingesta](#ingest-backpressure) rechaza eventos nuevos antes de que
el flujo descarte los no leídos. Cuando se amplía el volumen o la base de datos se recupera, los
eventos retenidos y la acumulación detrás de ellos se almacenan, en orden, sin pérdida. Un error de conexión por sí solo no retiene eventos: si el almacén responde a esa consulta, el problema es el evento y consume sus intentos de entrega como antes.

Los límites son los del bróker: un evento retenido no se pierde, pero un flujo lleno descarta su
mensaje más antiguo. Al 90 % del techo de `resolved-events` se rechazan los eventos nuevos de todos
los inquilinos. Los eventos MQTT que el bróker ya confirmó esperan en el flujo de captura, que
descarta los más antiguos cuando se llena salvo que esté activado el
[MQTT con cierre seguro](../guides/connecting-a-device.md#quality-of-service). Un apagado termina la
retención y deja los eventos sin confirmar para el siguiente pod.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `EventStoreRefusingWrites` | crítica | `event-management` retiene desde hace 2 minutos eventos que su base de datos rechazó (`devicechain_eventmanagement_persist_store_held_events` por encima de 0). No se está almacenando nada nuevo. | Averigüe por qué la base de datos rechaza escrituras. La causa habitual es un volumen lleno (`DatabaseVolumeCritical`; busca `No space left on device` en el registro del pod de la base de datos): amplíalo, ve [Dimensionar el almacén de eventos](./tuning-an-instance.md#event-store-sizing). Si no, busca un primario de solo lectura o un límite de conexiones agotado. Evita reiniciar `event-management` mientras tanto: cada reinicio gasta una de las cinco entregas de cada evento retenido. |
| `EventPersistenceFenceConflict` | crítica | Un conflicto con el bloqueo de escritura de un inquilino lleva 2 minutos reteniendo eventos. | Comprueba el estado del inquilino y los puntos de restauración del registro y del almacén de eventos. |
| `EventPersistBacklogGrowing` | advertencia | El consumidor de `event-management` tiene más de 1000 eventos en espera y la acumulación ha crecido de forma constante durante 10 minutos. | O bien el almacén está caído (`EventStoreRefusingWrites`), o bien la ingesta supera a la persistencia: ve [Ajustarlo](#tuning-it-1). |
| `ConsumerHoldingForDatabase` | crítica | Un servicio retiene desde hace 2 minutos mensajes que su base de datos rechazó (`devicechain_<servicio>_store_held_messages` por encima de 0). Ese consumidor no avanza: no se resuelven eventos de dispositivos, no se aplican flancos de alarma, no se responden comandos, no se envían notificaciones o no se registran informes de actualización, según `consumer`. | Averigüe por qué la base de datos de ese servicio rechaza escrituras. La causa habitual es un volumen lleno (`DatabaseVolumeCritical`; busca `No space left on device` en el registro del pod de la base de datos): amplíalo (`spec.storage.size`). Si no, busca un primario de solo lectura o un límite de conexiones agotado. Evita reiniciar el servicio mientras tanto: cada reinicio gasta una de las cinco entregas de cada mensaje retenido. |

### Cuando la base de datos de otro servicio no puede aceptar escrituras {#service-store-down}

`event-management` no es el único servicio cuyos mensajes se perdían en una interrupción de la base
de datos. Cada consumidor de la tabla siguiente se rendía con un mensaje tras su quinta entrega
(unos cuatro minutos), escribía una carta de mensajes fallidos o lo descartaba, y lo confirmaba.
Una base de datos que siguiera respondiendo de inmediato con un error (llena, de solo lectura, sin
conexiones) durante más tiempo descartaba lo que la plataforma ya había confirmado, mientras que una
en la que cada intento se quedaba colgado solo ralentizaba a los consumidores y perdía más tarde. Lo
perdido eran eventos de dispositivos aún sin resolver, flancos de alarma (un aviso descartado
no se vuelve a enviar hasta que cambie la condición), informes de dispositivos, respuestas a
comandos y las notificaciones de una alarma. Ahora **retienen** igual que se describe arriba: el
mensaje queda sin confirmar y se avisa de que sigue en trámite, no gasta una entrega, el servicio espera, primero 2 segundos y duplicando hasta 30 segundos mientras la base de datos
sigue rechazando (aunque aún responda a una consulta trivial, como hace un volumen lleno), y
vuelve a ejecutar el trabajo, confirmándolo cuando lo logra. Un consumidor que retiene no lee más,
así que la acumulación espera en el flujo. El resolvedor de eventos de dispositivos es un grupo:
un evento retenido por un resolvedor detiene a ese resolvedor, y cuando todos retienen la
resolución se detiene hasta que la base de datos responde.

| Servicio | Consumidores que retienen (etiqueta `consumer`) |
| --- | --- |
| `device-management` | `inbound-event-resolution`, `raise-alarm`, `device-reports` |
| `command-delivery` | `command-responses`, `dead-letter-writeback`, `device-roster` |
| `notification-management` | `alarm-notification` |
| `update-management` | `device-reports`, `device-roster` |
| `device-state` | `device-ownership` |
| `event-management` | `failed-events` |


`devicechain_<servicio>_store_held_messages{consumer="..."}` es el número de mensajes que un
consumidor está reteniendo. Vale 0 cuando todo está sano, y `ConsumerHoldingForDatabase` salta
cuando se mantiene por encima de 0 durante 2 minutos. Igual que con los eventos, un error de
conexión por sí solo no retiene un mensaje: si la base de datos responde a la consulta, el problema
es el mensaje y consume sus intentos de entrega como antes. Un apagado termina la retención y deja
el mensaje sin confirmar para el siguiente pod, pero cada reinicio de un servicio que retiene gasta
una de las cinco entregas de cada mensaje, así que evita reiniciar servicios mientras
`ConsumerHoldingForDatabase` o `EventStoreRefusingWrites` estén activas. `device-state` retiene
solo su consumidor de propiedad, porque un dispositivo vendido que no informa de nada seguiría en
la vista de su antiguo propietario. Su proyección de estado en vivo no retiene: se reconstruye
desde el historial de eventos y el siguiente evento la vuelve a sellar, así que descarta lo que no
puede aplicar.

### Ajustarlo {#tuning-it-1}

| Ajuste (configuración de `event-management`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `persistence.writers` | `10` | Escritores en paralelo. Cada uno ocupa una conexión a la base de datos mientras escribe, así que debe ser menor que el pool de conexiones del servicio (`tsdbConfiguration.maxOpenConnections`, 20 si no se indica). Se permite más de la mitad del pool, y se registra al arrancar, porque entonces las lecturas compiten con los escritores por el resto. |
| `persistence.maxBatch` | `64` | Máximo de eventos confirmados en una transacción, de `1` a `64`. `1` desactiva los lotes. |
| `persistence.lingerMillis` | `10` | Cuánto espera un escritor con un lote incompleto a más eventos antes de confirmarlo, hasta `1000`. Un escritor que encuentra eventos esperando no espera. `0` desactiva la espera y confirma lo que ya está esperando. |

Los valores por defecto son el lote más grande y la mitad del pool de conexiones por defecto. Si la
cola del consumidor de `event-management` sigue creciendo, el almacenamiento va retrasado, sea cual
sea el tamaño de los lotes (ver [Un consumidor que se queda atrás](#consumer-backlog)). Añadir
escritores no lo arregla con seguridad: reparten los mismos eventos en lotes más pequeños, y cada
confirmación cuesta CPU al almacén de eventos. En el clúster de tres nodos de las
[mediciones en que se basan estos valores](./bootstrap.md#measured-throughput), el almacenamiento
dejó de crecer cerca de 6000 eventos por segundo con lotes de unos 21 eventos de media ahí y de 28
a 30 por encima, por debajo del límite, mientras dos de los tres nodos, uno de ellos el del almacén de eventos, estaban al
86-95% de CPU; no se aisló cuál de esas dos cosas limitó el ritmo. En una medición anterior, dos
réplicas de 20 escritores cada una redujeron los lotes a unos 3 eventos, la base de datos del
almacén de eventos usó más de 4 núcleos, y el conjunto almacenó menos que una réplica de 10. Los
escritores son por réplica. Un valor fuera de rango impide que el servicio arranque, y el error
nombra el ajuste. El servicio registra los valores que usa al arrancar.

La espera de 10 milisegundos se midió en la prueba de rendimiento de la versión, en el clúster en
la nube de seis nodos de [Rendimiento medido](./bootstrap.md#measured-throughput). A 3000 eventos
por segundo, las transacciones por evento almacenado bajaron un 37% (de 0,126 a 0,080), el tiempo
mediano para almacenar un evento subió unos 5 milisegundos y el 1% más lento bajó un 18%; esa
comparación también cambió las claves del almacén de eventos y la compresión de su archivo, las solicitudes de CPU de los servicios y su colocación, los escritores de `device-state` y el límite de CPU de la detección, y las solicitudes y el límite de memoria de los servidores NATS, así que
no aísla la espera. En una ejecución de cinco minutos con 6800 eventos por segundo ofrecidos, el
camino que confirma un evento cada vez se llevó el 4,8% de la CPU de `event-management`, con 0,050
transacciones por evento, frente al 24% en la prueba anterior, con la compilación previa a la espera
y en otros nodos de servicios. Si cuesta más latencia de la que ahorra, indique
`persistence.lingerMillis: 0`.

### Relleno de métricas calculadas {#calculated-backfill}

El [relleno](../user-guide/calculated-metrics.md#backfilling-history) de un inquilino completa
métricas calculadas en el historial almacenado. Se ejecuta en `event-management`: un único
trabajador para toda la instancia, que toma un trabajo cada vez por turnos entre inquilinos, a un
ritmo acotado. Sin trabajos cuesta un intento de bloqueo y dos consultas pequeñas cada diez
segundos. Un relleno solo escribe filas de mediciones. No publica nada en el broker y nunca llega
al estado en vivo ni a la detección.

| Ajuste (configuración de `event-management`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `calculatedBackfill.enabled` | sin definir | Tres estados. **Sin definir**: el trabajador se ejecuta cuando el pool de conexiones tiene sitio para él junto a los escritores de persistencia (`persistence.writers` + 1 + 4 conexiones libres deben caber en `tsdbConfiguration.maxOpenConnections`) y se queda apagado, con una advertencia al arrancar que nombra los ajustes, cuando no. **`true`**: pides el trabajador, así que un pool que no puede alojarlo detiene el servicio al arrancar. **`false`**: el trabajador no se ejecuta. Iniciar un relleno se rechaza entonces como no disponible, con el motivo. Ese motivo lo leen los usuarios de los inquilinos, así que solo dice que el trabajador está apagado o que el pool no tiene sitio para él; los ajustes y los tamaños del pool están en la advertencia de arranque, no en el motivo. La consola consulta `calculatedMetricBackfillAvailability` al abrir la página (sin sondeo) y desactiva el control desde el principio con ese mismo motivo, así que un cambio de este ajuste se ve en la consola la próxima vez que se abra la página; un trabajo que estaba en curso sigue en curso hasta que se vuelva a activar el trabajador o se cancele el trabajo. |
| `calculatedBackfill.rowsPerSecond` | `20000` | El máximo de filas que el trabajador lee más escribe por segundo, entre todos los trabajos, de `1` a `200000`. Este valor por defecto es provisional y no se ha medido en una instancia con carga: en una instancia ocupada empieza bajo y vigila la CPU del almacén de eventos. |

El trabajador mantiene una conexión del pool durante toda su vida. El intervalo de un trabajo (90
días), el tamaño de lote y la regla de un trabajo activo por inquilino son fijos.

| Métrica | Qué indica |
| --- | --- |
| `devicechain_eventmanagement_calc_backfill_rows_written_total` | Filas de mediciones insertadas. |
| `devicechain_eventmanagement_calc_backfill_samples_total` | Lecturas evaluadas. |
| `devicechain_eventmanagement_calc_backfill_skipped_total{reason}` | Valores no calculados, por el motivo de omisión de la fórmula, más `ambiguous`. |
| `devicechain_eventmanagement_calc_backfill_windows_skipped_total{why}` | Tramos sin tocar: `compressed`, o `retention` (al alcance de la política de retención). |
| `devicechain_eventmanagement_calc_backfill_jobs_finished_total{status}` | Trabajos terminados, por estado. |
| `devicechain_eventmanagement_calc_backfill_oldest_active_job_age_seconds` | Antigüedad del trabajo en cola o en curso más antiguo; `0` si no hay. Un trabajo atascado la hace crecer sin límite, así que conviene alertar sobre ella. |
| `devicechain_eventmanagement_calc_backfill_batch_seconds`, `..._rollup_refresh_seconds` | Tiempo para procesar un lote y para refrescar el agregado de mediciones sobre un tramo. |
| `devicechain_eventmanagement_calc_backfill_rollup_refresh_conflicts_total` | Refrescos que coincidieron con el propio trabajo de política del agregado y se reintentaron. |
| `devicechain_eventmanagement_calc_backfill_rollup_tail_windows_skipped_total{reason}` | Fragmentos de historial antiguo de la preagregación que el barrido horario no refrescó: `timeout`, `conflict` (el bloqueo del trabajo de política), `error` o `backoff` (un fragmento que falló hace poco y espera una demora creciente). Un `timeout` o `error` sostenido es un fragmento cuyas lecturas fechadas más de 30 días atrás aún no están en los gráficos basados en la preagregación. |

Cada toma de un trabajo, final de porción y estado final también se registra una vez, con el
inquilino, el token del trabajo, el perfil, la versión, los recuentos y cualquier fallo.

#### Detener un relleno {#calculated-backfill-stop}

Para detener **todos** los rellenos en cola y en curso, conéctate a la base de datos del almacén de
eventos y ejecuta:

```sql
UPDATE "event-management".calculated_backfills
   SET cancel_requested_at = now()
 WHERE status IN ('QUEUED', 'RUNNING');
```

Añade `AND tenant_id = '<tenant>'` para detener solo los de un inquilino. El trabajador lo advierte
en su siguiente confirmación y cada trabajo termina como `CANCELLED` en un lote. Las filas ya
escritas se conservan, y un trabajo en cola que ningún trabajador ha tomado termina igual cuando el
trabajador se ejecuta de nuevo. Para detener el propio trabajador, defina
`calculatedBackfill.enabled: false` y reinicia `event-management`.

### Estado en vivo de los dispositivos {#live-state-projection}

`device-state` mantiene el estado en vivo de cada dispositivo (conectividad, actividad, últimas
lecturas y última posición) a partir del mismo flujo de eventos, y los fusiona de la misma manera:
cada escritor toma los eventos que ya lo esperan, hasta un límite, y los fusiona en una sola
transacción. Dentro de esa transacción, el estado de todos los dispositivos que ya tienen uno se
escribe en una sola sentencia por cada inquilino del lote, en lugar de una sentencia por
dispositivo; un dispositivo que aparece por primera vez se crea por separado. Un evento se reconoce
solo después de que esa transacción se confirme. Varios eventos de un mismo dispositivo en un lote
dejan exactamente lo que dejaría fusionarlos de uno en uno. Una lectura o una posición sustituye a
la almacenada solo si es estrictamente más reciente, así que una más antigua o igual de antigua
nunca la sobrescribe; las horas se comparan tal como las guarda la base de datos, al microsegundo.
Si se rechaza la parte de un lote que corresponde a un inquilino, los eventos de ese inquilino se
vuelven a fusionar de uno en uno, de modo que solo se reintenta un evento que es rechazado por sí
mismo, y los eventos de los demás inquilinos se confirman juntos sin ellos. Si la transacción falla
por una causa que no se debe a ningún inquilino, como una conexión perdida con la base de datos,
cada uno de sus eventos se vuelve a fusionar por separado.

| Métrica | Qué indica |
| --- | --- |
| `devicechain_devicestate_state_batch_size` | Eventos por transacción confirmada. Si casi siempre es `1`, los escritores van al día. |
| `devicechain_devicestate_state_batch_fallbacks_total` | Transacciones de lote que no se confirmaron, tras lo cual sus eventos se volvieron a fusionar. Un ritmo constante indica que las escrituras de un inquilino se rechazan una y otra vez, por ejemplo las de un inquilino eliminado cuyos dispositivos siguen enviando. |
| `devicechain_devicestate_state_write_conflict_retries_total` | Escrituras de un solo evento que se repitieron en el momento tras abortarlas PostgreSQL como víctima de un interbloqueo o por un fallo de serialización. Un ritmo que sigue subiendo indica que el barrido de inactividad y los escritores colisionan a menudo; un evento cuyos reintentos se pierden todos queda para reentrega y se cuenta como `retry` en los resultados de mensajes. |
| `devicechain_devicestate_dropped_measurement_evicted_total` | Registros de mediciones descartadas expulsados porque un dispositivo superó su límite de 32 pares (clave, motivo) distintos; sale primero el par visto hace más tiempo. Un dispositivo que sigue enviando claves de texto nuevas hace subir este contador, y la lista de claves descartadas del dispositivo muestra entonces solo las más recientes. |
| `devicechain_devicestate_state_inflight` | Eventos que tienen los escritores, incluidos los que esperan a que su lote se confirme. |
| `devicechain_devicestate_state_collect_full_total` | Lotes que alcanzaron `projection.maxBatch` sin agotar la espera. Una proporción cercana al 100% de las observaciones de `state_batch_size` indica cola acumulada. |
| `devicechain_devicestate_state_handoff_depth` | Eventos esperando en el canal de entrega cuando un escritor terminó de recibir su lote. Cerca del tamaño del canal con lotes completos indica que el límite son los escritores o la base de datos; cerca de 0 con pocos lotes completos es un goteo, lo cual es sano. |
| `devicechain_devicestate_state_batch_conflict_retries_total` | Lotes que perdieron un conflicto de transacción (víctima de un interbloqueo o fallo de serialización) y se ejecutaron de nuevo una vez, sin cambios. Un lote que pierde dos veces cuenta también en `state_batch_fallbacks_total`. Normalmente 0. |

`state_duration_seconds` mide cada evento desde que un escritor lo toma hasta que su lote se
confirma, incluido el tiempo, hasta `projection.lingerMillis`, que espera a que el lote se llene y la espera a que otro escritor termine de recibir su lote.

| Ajuste (configuración de `device-state`) | Valor por defecto | Qué hace |
| --- | --- | --- |
| `projection.writers` | `4` | Escritores en paralelo, cada uno con una conexión a la base de datos mientras fusiona. Debe ser menor que `rdbConfiguration.maxOpenConnections` (20 si no se indica). |
| `projection.coalesceWindowMillis` | `0` | Ventana máxima para fusionar entre lotes eventos repetidos del mismo inquilino y dispositivo en una réplica. Admite de `0` a `500` ms. Usa `150` para una ventana breve o `0` para el procesamiento por lotes habitual. |
| `projection.deviceAffinity` | `off` | Ajuste de arranque. Déjalo en `off`: esta versión sigue negándose a dar servicio con `on`, porque los escritores por dispositivo no están en esta compilación. |
| `projection.maxBatch` | `64` | Máximo de entregas recogidas por lote de entrada, de `1` a `64`. `1` recoge una entrega cada vez. La fusión entre lotes puede combinar miembros de varios lotes de entrada. |
| `projection.lingerMillis` | `10` | Cuánto espera un escritor a más eventos antes de fusionar un lote incompleto, hasta `1000`. Los escritores se turnan para recibir un lote, así que la espera llena un solo lote al ritmo total de la réplica. Un escritor que encuentra eventos esperando no espera. `0` fusiona lo que ya está esperando. |

Con la fusión entre lotes activada, la ventana se cierra cuando se agota el tiempo o un lector
de eventos resueltos alcanza 64 pares distintos de inquilino y dispositivo, 1 MiB de carga
contabilizada o 256 miembros admitidos. Añade el ajuste cuando todas las réplicas de
`device-state` se hayan actualizado a la versión 1.12. Las réplicas anteriores rechazan la
nueva clave al arrancar. La ventana puede añadir latencia al estado en vivo.
Para medir el efecto sobre la base de datos, divide la tasa de
`devicechain_devicestate_state_parent_writes_total` por la de
`devicechain_devicestate_state_admitted_events_total`. El numerador cuenta las filas insertadas
o actualizadas en transacciones confirmadas y el denominador incluye las reentregas.
`devicechain_devicestate_state_coalesce_events_per_write` mide los miembros fusionados por dispositivo.
`devicechain_devicestate_state_coalesce_flushes_total` indica los motivos de cierre de la ventana, y
`devicechain_devicestate_state_coalesce_buffer_devices` y
`devicechain_devicestate_state_coalesce_buffer_bytes` indican la ocupación del búfer.

Los lotes ayudan a sostener el rendimiento en una base de datos replicada. Las fusiones del mismo
dispositivo compiten por el bloqueo de la misma fila. En pruebas de carga sostenida en un clúster
en la nube, cuatro escritores por réplica mantuvieron el ritmo a 16 000 y 20 000 eventos por
segundo. A ambos ritmos, con diez escritores se acumularon las esperas por bloqueos de fila y se
desplomó el rendimiento. Mide el rendimiento y la latencia de la proyección con carga sostenida
antes de subir `projection.writers` por encima de cuatro.

`projection.maxBatch` es 64 por defecto, el mayor valor admitido. Cada lote se divide por inquilino
antes de escribirse, así que con muchos inquilinos un lote de 32 escribe pocas filas por inquilino;
un límite mayor permite que una cola acumulada o un `projection.lingerMillis` más largo llenen más
de ellas. Sin cola acumulada, un lote sigue conteniendo solo unos tantos eventos como el ritmo de
la réplica por `projection.lingerMillis`, así que a unos pocos miles de eventos por segundo y con la
espera por defecto el límite no es lo que cierra el lote. El servicio registra los valores que usa al arrancar. Si el
estado en vivo sigue quedándose atrás, `JetStreamDurableFallingBehind` salta para el consumidor de
`device-state` (consulta [Un consumidor que se queda atrás](#consumer-backlog)).

Un evento que `device-state` no logra aplicar en su último intento de entrega se confirma y se
descarta en lugar de registrarse en ningún sitio, porque el estado en vivo se puede reconstruir a
partir del historial de eventos. Se cuenta como `dropped` en los
[resultados de los mensajes](#message-results).
`DeviceStateDroppingEvents` (warning) salta en cuanto se cuenta uno, y se desactiva 15 minutos
después del último. Cada evento descartado dejó desactualizada la conectividad, una lectura o la
última posición de su dispositivo hasta que llegue un evento más reciente de ese dispositivo; el
historial de eventos almacenado no se ve afectado. La causa habitual es que la base de datos del
servicio rechaza o falla las escrituras durante más tiempo que la ventana de reentrega. Revisa la
base de datos y, en el registro de `device-state`, `Giving up on`, que indica la escritura y el
dispositivo.

`ProjectionRelaySourceDataLoss` (critical) solo existe en una instancia con la afinidad de
device-state activada (`projection.deviceAffinity`, desactivada de forma predeterminada; en esta
versión no puede dar servicio, así que esta alerta está inactiva). Salta cuando un evento resuelto que el retransmisor de afinidad aún no
había guardado como avance desaparece de su flujo de origen, por retención o por una purga, y ningún
borrado de inquilino registrado lo explica. El retransmisor detiene ese origen en lugar de saltarse
trabajo que nunca entregó. Revisa los límites de retención y de almacenamiento del flujo de origen, y
si algo lo purgó.

## Replicación {#replication}

Una instancia de alta disponibilidad necesita dos cosas: flujos de JetStream creados con el
número de réplicas para el que está configurada la instancia, y un clúster de NATS lo bastante
grande para alojarlos. Cualquiera de las dos puede fallar aunque la configuración parezca
correcta. Por eso cada servicio informa cada 30 segundos de lo que el bróker dice sobre cada flujo
y cada bucket KV que usa, y cinco avisos vigilan el resultado:

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `JetStreamNotReplicatedAsConfigured` | warning | Durante 15 minutos, un flujo ha tenido menos réplicas de las configuradas para la instancia, según el servicio indicado por la etiqueta `job`. La instancia no es de alta disponibilidad para ese flujo. | Asegúrate de que el clúster de NATS tiene servidores suficientes para `instance.config.infrastructure.nats.streamReplicas`. El aumento de réplicas solo se ejecuta cuando un servicio arranca, así que, cuando el clúster sea lo bastante grande, reinicia los Deployments afectados. |
| `JetStreamReplicaPeersDegraded` | warning | Durante 20 minutos, un flujo ha tenido menos copias en línea que réplicas: una copia está fuera de línea o falta. Perder su líder puede perder datos o disponibilidad. Una copia que solo va por detrás de su líder sigue contando como en línea, así que el retraso no lo activa. | Revisa el estado y la ubicación de los pods de NATS. Tres réplicas en pods que comparten un nodo no sobreviven a la pérdida de ese nodo. |
| `JetStreamReplicaPeersLagging` | warning | Durante 15 minutos, tras una ventana de 15 minutos, al menos una copia en línea de un flujo no estuvo al día en ninguna comprobación. Una copia que se retrasa unos segundos bajo carga y se recupera no lo activa; una que sigue por detrás, sí. | Busca presión de CPU o de disco en los pods de NATS. Una copia tan atrasada no puede asumir el liderazgo sin perder mensajes recientes. |
| `JetStreamLeaseBucketNotReplicated` | critical | En una instancia configurada para más de una réplica, el bucket que decide qué pod puede escribir tiene menos de tres réplicas. Perder su servidor impide que cualquier réplica en espera tome el relevo. | Igual que para `JetStreamNotReplicatedAsConfigured`. No confíes en la conmutación por error mientras esté activo. |
| `JetStreamClusterUnused` | warning | El bróker está en clúster, pero todos los flujos están configurados para una réplica, así que la instancia ejecuta varios servidores de NATS y no sobrevive a la pérdida de ninguno. | Ajuste `streamReplicas` al clúster (`dcctl install --ha` fija ambos), o reduce el clúster de NATS si lo que querías era un solo servidor. |
| `JetStreamReplicationUnobserved` | warning | Durante 15 minutos, un pod en ejecución no ha podido leer el estado de replicación de un flujo que antes sí podía leer. Mientras está activo, los avisos anteriores no pueden juzgar ese flujo para ese pod, así que su replicación es desconocida, no correcta. | Si se activa para todos los flujos a la vez, el bróker o JetStream no está disponible: revisa los pods de NATS y los registros de conexión del servicio. Si es un solo flujo, lo más probable es que ese flujo haya perdido su líder: inspecciónelo con `nats stream info`. |

`JetStreamReplicationUnobserved` tiene límites que conviene conocer:

- Se activa para **todos los flujos en todos los pods** durante una caída del bróker. Es
  deliberado: el aviso es correcto, y ningún otro aviso del chart informa de que el bróker no es
  accesible. Agrupa sus notificaciones por nombre de aviso si son demasiadas.
- Vigila cada pod por separado, así que una réplica que pierde un flujo lo activa aunque otra
  réplica del mismo servicio todavía pueda leerlo. Un pod sustituido, y una versión que deja de
  usar un flujo, no lo activan.
- Solo ve un flujo que el pod ha leído al menos una vez. Un pod que no ha podido leer un flujo
  desde que arrancó no lo activa, y eso incluye un pod de sustitución creado después de que
  empezara el problema. Un contenedor reiniciado en el mismo pod (tras un fallo, una terminación
  por falta de memoria o una sonda de actividad fallida) conserva el nombre del pod, así que lo que
  leyó el proceso anterior sigue contando y el aviso se sigue activando.
- Se resuelve seis horas después de la última lectura del flujo por el pod, aunque el flujo siga
  sin poder leerse. Una notificación de resolución no demuestra la recuperación.
- Un pod que no está en ejecución no exporta nada, así que no puede activarlo. Los avisos de
  salud de los pods cubren ese caso.

Con tasas de eventos altas y sostenidas, una copia de uno de los flujos con más tráfico se queda
un momento por detrás de su líder, cuenta como no actualizada hasta que lo alcanza, y después lo
alcanza. En dos pruebas de 10 minutos a 6000 eventos por segundo con un bróker de tres servidores,
el flujo con más tráfico tuvo una copia no actualizada en aproximadamente una de cada cinco
comprobaciones, y nunca durante más de unos segundos seguidos. Un aviso sobre ese recuento pasó a
pendiente y se despejó repetidas veces en un clúster que no había perdido nada, por lo que
`JetStreamReplicaPeersDegraded` lee el recuento de copias en línea, que el retraso no reduce.
`JetStreamReplicaPeersLagging` cubre el otro caso, una copia que sigue por detrás: mira el mejor
valor de 15 minutos, así que un retraso que se despeja una y otra vez no lo activa y uno que no se
despeja, sí. Para comprobar la replicación, ejecuta `dcctl ha verify`: sigue comprobando durante
hasta 90 segundos (`--settle`) antes de informar de un fallo, así que una copia que va brevemente
por detrás no lo hace fallar, y pasó al ejecutarlo después de cada una de esas pruebas.

Los avisos leen estas series, que exporta cada servicio que usa JetStream:

- **`devicechain_<area>_jetstream_replicas_desired{stream}`**, **`_replicas_actual{stream}`**,
  **`_peers_online{stream}`** y **`_peers_current{stream}`**: el número de réplicas configurado, el
  que informa el bróker, las copias en línea y las copias en línea y al día. Un servicio que no puede
  leer un flujo elimina las cuatro para ese
  flujo en lugar de seguir informando de sus últimos valores.
- **`devicechain_<area>_jetstream_broker_clustered`**: 1 cuando el bróker conectado está en
  clúster y 0 en otro caso, también mientras el servicio está desconectado. Existe mientras el pod
  está en ejecución.

Ningún aviso lee la serie siguiente, pero es la que hay que mirar cuando publicar va lento:

- **`devicechain_<area>_jetstream_publish_duration_seconds{suffix, mode}`**: cuánto tardó cada
  publicación en un flujo de JetStream, desde que se envía hasta que el servicio actúa sobre la
  confirmación del bróker o sobre su fallo, según el flujo al que se envió. `mode="sync"` es una
  publicación que el servicio esperó sola. `mode="pipelined"` es una de varias en curso a la vez
  (los eventos resueltos que publica `device-management`, y los eventos de dispositivo que
  `event-sources` reenvía de lo que los dispositivos publican por MQTT en el bróker de la
  plataforma), y su tiempo incluye además la espera a
  que se resuelvan todas las publicaciones anteriores, y a la pausa que el servicio hace tras una
  fallida, así que los dos modos no se comparan directamente. Una publicación `mode="sync"` que el
  bróker nunca respondió se cuenta en el límite de 5 segundos, así que para ese modo la cuenta por
  encima del bucket `le="5"` son las publicaciones que llegaron a él. Una publicación
  `mode="pipelined"` puede contarse por encima de 5 segundos sin haber llegado al límite.
- **`devicechain_<area>_jetstream_publish_window_full_seconds_total{suffix, writer}`**: segundos en que un
  escritor en pipeline no pudo enviar porque toda su ventana esperaba confirmaciones. Una tasa
  cercana a 1 significa que la ventana, y no el broker, limita la publicación: sube
  `resolution.publishWindow` (`device-management`) o `capture.publishWindow` (`event-sources`).
  Una tasa cercana a 0 significa que la ventana tiene espacio. `writer` indica qué escritor fue,
  porque varios comparten un mismo sufijo: `resolution` (`device-management`), `capture`,
  `external-mqtt` y `presence` (`event-sources`) y `sparkplug` (`sparkplug-ingest`). Todas las
  fuentes MQTT externas cuentan bajo `external-mqtt`. Una consulta que no nombra `writer` puede usar
  `sum by (suffix)` para leer el total.
- **`devicechain_<area>_jetstream_publish_window_full_total{suffix, writer}`**: cuántos envíos encontraron
  la ventana llena y tuvieron que esperar. Los segundos anteriores divididos por esta cifra son la
  espera media.
- **`devicechain_<area>_jetstream_publish_duplicates_total{suffix, writer}`**: publicaciones que el broker
  confirmó como copias de un mensaje que ya tenía con el mismo id de mensaje. El mensaje se
  guardó una sola vez. Tras un reinicio del pod o una confirmación perdida, que esta cifra suba es
  el stream absorbiendo la republicación, no un fallo.

## Cachés que dejan de responder {#kv-caches}

`device-management` guarda las búsquedas que repite para cada evento (un dispositivo por su
token, las relaciones seguidas del dispositivo, el perfil publicado de su tipo y las pertenencias
a grupos) en buckets de clave-valor de NATS. Cada búsqueda espera como máximo medio segundo. Un
bucket que no responde a tiempo, o por el que no responde ningún servidor, se omite durante cinco
segundos: sus búsquedas van directamente a la base de datos, que contiene los mismos datos, y
después se vuelve a intentar una búsqueda. Solo cuando esa búsqueda obtiene respuesta el bucket
deja de omitirse. El servicio registra una advertencia cuando un bucket se omite por primera vez
(`A key-value cache stopped answering`) y una línea cuando vuelve a responder (`A key-value cache
is answering again`), con cuánto tiempo pasó y cuántas búsquedas y escrituras fueron a la base de
datos mientras tanto. Un error con el que responde el bucket, como un bucket lleno que rechaza una
escritura, se cuenta pero no hace que se omita.

La causa habitual es un servidor NATS que se ha caído de la red sin cerrar sus conexiones. Todas
las réplicas de un bucket responden lecturas, así que hasta que los demás servidores notan el
silencio, lo que tarda entre un minuto y un minuto y medio, parte de las lecturas se envía al
servidor que ya no está. Durante ese tiempo los eventos se siguen resolviendo, a costa de más
lecturas de la base de datos.

Cada réplica de `device-management` también guarda en memoria lo que leyó de un bucket, o escribió
en él, durante hasta cinco minutos (`inMemoryCache.ttlSeconds`, y nunca más que el tiempo de vida
de la caché), y responde desde ahí sin preguntar a NATS, incluso mientras el bucket se está
omitiendo. El tiempo cuenta desde que se leyó el valor, no desde la última vez que se usó. Las
tres cachés que se guardan por dispositivo (un dispositivo por su token, sus relaciones seguidas y
sus pertenencias a grupos) guardan cada una hasta 131.072 entradas o 80 MiB por réplica, según
`inMemoryCache.perDeviceCacheEntries` e `inMemoryCache.perDeviceCacheMiB`. Un dispositivo ocupa de 2,5 a
3,1 KB en la caché por token (el dispositivo y su tipo de dispositivo, guardados codificados y
decodificados), así que 80 MiB guardan unos 27.000 dispositivos ahí; la caché de relaciones seguidas
guarda unos 34.000 dispositivos con una relación seguida, o las 131.072 entradas para los que no tienen ninguna. La caché por
token se llena primero. El límite era de 24 MiB antes de la `v1.2.0`, y solo guardaba de 8.000 a
10.000 dispositivos: con 16.000 dispositivos la caché por token expulsó una entrada en el 73 % de las
consultas, la CPU que costaba cada evento en `device-management` pasó de 0,048 a 0,105 segundos de
CPU por cada 1.000 eventos entre 8.000 y 16.000 dispositivos, y con 20.000 las lecturas pasaban al
cubo clave-valor y agotaban el tiempo.

**Dimensionar las cachés por dispositivo para una flota.** Cada réplica guarda toda la flota activa,
no su parte, porque el consumidor de `inbound-events` es compartido y una réplica resuelve el
siguiente lote que obtenga. Para N dispositivos que informan dentro de `inMemoryCache.ttlSeconds`:

- `inMemoryCache.perDeviceCacheMiB`: 4 por cada 1.000 dispositivos que se resuelven por su token
  (N × 3,1 KB, más una cuarta parte; 3 por cada 1.000 dispositivos que presentan una credencial y tienen una relación seguida). Los 80 por defecto cubren 20.000 dispositivos con una cuarta
  parte de margen. Una flota de más de unos 131.000 dispositivos sube también
  `perDeviceCacheEntries`.
- `inMemoryCache.credentialCacheMiB`: 1,4 por cada 1.000 dispositivos que presentan una credencial.
  Un evento toma un camino o el otro, así que las dos se llenan con dispositivos distintos.
- El límite de memoria del servicio: 2 × (3 × `perDeviceCacheMiB` + `credentialCacheMiB` + 36 + 60)
  MiB. Los 36 son las dos cachés pequeñas y los 60 el resto del servicio. Los 768Mi por defecto son
  esta regla para los límites por defecto. La regla cuenta las tres cachés por dispositivo como
  llenas, y con estos tamaños solo la de por token lo está, así que es el lado prudente.

Para 60.000 dispositivos que se resuelven por su token, fija `perDeviceCacheMiB` en 240 y el límite de
memoria en 1,7Gi. `DeviceLookupCacheTooSmall` salta cuando la caché de una réplica está llena y
expulsa entradas en más del 5 % de las consultas durante 15 minutos; es la señal de que la flota ha superado el
ajuste. Las cachés de perfil y de alcance
de grupos, que se guardan por tipo de dispositivo y por inquilino, guardan 4096 entradas o 4 MiB.
Cada una descarta primero la entrada usada hace más tiempo cuando está llena. Al guardar una
entrada nueva también descarta las caducadas desde su extremo de uso más antiguo, y se detiene en
la primera que no ha caducado. Una búsqueda que NATS informó como ausente nunca se guarda.

**Un cambio llega a todas las réplicas a la vez, y el tiempo solo cubre un mensaje perdido.** Un
cambio que deja incorrecto un valor guardado (un dispositivo actualizado o borrado, una relación
añadida o quitada, un perfil publicado o revertido, cambios en los miembros de un grupo, un
inquilino borrado) quita el valor del bucket y luego envía un mensaje en NATS que hace que cada
réplica de `device-management` descarte su copia. Una réplica que pierde la conexión con NATS y la
recupera descarta todo lo que guarda, porque puede haberse perdido mensajes. Así que una réplica
sirve un valor cambiado durante más de un instante solo si se perdió un mensaje mientras estaba
conectada, por ejemplo porque iba demasiado atrasada para recibirlo, y entonces solo hasta que
se agote el tiempo. Lo mismo ocurre con una lectura que estaba en curso al producirse el cambio y
guardó lo que había leído antes de él. Los mensajes se cuentan en `cache_eviction_broadcasts_total`.

**Credenciales de dispositivo.** Cada réplica guarda también en memoria una credencial de
dispositivo que acaba de verificar, con su dispositivo, durante cinco minutos desde que la leyó.
Nunca se guarda en un bucket de clave-valor, porque contiene la contraseña de la credencial. Cada
réplica guarda hasta `inMemoryCache.credentialCacheMiB` de ellas (32 MiB por defecto). Cada
comprobación de una credencial guardada compara su contraseña y su expiración igual que la de la
almacenada, y una credencial que no se pudo verificar nunca se guarda. Un cambio en una credencial
o en su dispositivo descarta la copia en la réplica que lo hace, y un mensaje en NATS avisa a las
demás réplicas para que descarten la suya. Así que una revocación, o un dispositivo borrado a
través de otra réplica, surte efecto en el siguiente evento en todas, y cuando caduque la copia si
ese mensaje se pierde. Las conexiones MQTT siempre leen la base de datos.

**Dimensionar para la flota.** Un valor se guarda en memoria cinco minutos desde que se leyó, así
que un dispositivo que informa al menos con esa frecuencia se responde desde memoria en todos sus
eventos salvo el primero. Un dispositivo que informa con menos frecuencia nunca se responde desde
memoria, y cada uno de sus eventos cuesta una lectura del bucket de clave-valor y otra de la base
de datos para su credencial. En ambos casos, el token del dispositivo de cada evento se sigue confirmando con una lectura nueva
de la base de datos antes de admitir el evento; las comprobaciones que esperan para el mismo tenant
comparten una lectura. Dimensiona cada réplica para toda la flota activa, no para la flota dividida entre las
réplicas: el flujo de entrada es un único consumidor duradero compartido por todas las réplicas, así
que los eventos no se reparten entre réplicas por dispositivo, y cuando el número de réplicas por el
intervalo de informe de un dispositivo es menor que el tiempo, cada réplica ve casi todos los
dispositivos. Una caché menor que la flota la recorre en ciclo y casi no responde nada. Por ejemplo,
60.000 dispositivos que informan cada 10 s, cada uno con una relación seguida y que presentan una
credencial, necesitan en cada réplica un `inMemoryCache.credentialCacheMiB` de unos 80 (una entrada
ocupa unos 1,1 KB) y un `inMemoryCache.perDeviceCacheMiB` de unos 180 (un conjunto de relaciones
cuesta unos 2,4 KB contado), y un límite de memoria de 1,4Gi para alojarlos; la misma flota resolviendo
por su token necesita un `perDeviceCacheMiB` de 240 y 1,7Gi (ve la regla de arriba). La señal es
`kv_cache_local_lookups_total{cache="relationships-by-source", result="miss"}` (o
`cache="device-by-token"`) cerca del ritmo de
eventos, mientras `kv_cache_local_entries` de esa caché se mantiene muy por debajo de
`kv_cache_local_max_entries`. Una flota demasiado grande para la caché muestra en cambio
`kv_cache_local_evictions_total{reason="capacity"}` creciendo cerca del ritmo de eventos, con
`kv_cache_local_entries` en `kv_cache_local_max_entries` o `kv_cache_local_bytes` en
`kv_cache_local_max_bytes`; en las credenciales, las mismas señales están en
`credential_cache_evictions_total{reason="capacity"}`. El chart avisa de esto con
`DeviceCredentialCacheTooSmall` y `DeviceLookupCacheTooSmall` (aviso): una réplica cuyas expulsiones
por capacidad llevan 15 minutos por encima del 5% de sus consultas. Cuando salte una, sube el límite
(`inMemoryCache.credentialCacheMiB` o `inMemoryCache.perDeviceCacheMiB`), y con él el límite
de memoria: con los valores por defecto las seis cachés en memoria guardan como máximo 308 MiB.
`device-management` se ejecuta con `GOGC=400` y un límite blando de memoria (`GOMEMLIMIT`) al 75 %
de su límite de memoria, de modo que el recolector deja crecer el heap hasta unas cinco veces lo
que guarda, y trabaja más al acercarse a ese límite blando; donde no hay `GOMEMLIMIT`, el heap
puede crecer hasta aproximadamente el doble de lo que guarda antes de recolectarse. Para resolver una flota más rápido también puede añadir resolvedores
(`resolution.workers`, dentro del pool de conexiones) o réplicas de `device-management`.

Un decodificador de carga útil se compila cuando se lee la resolución de un tipo de dispositivo y no se conserva su copia decodificada, y uno grande tarda decenas de milisegundos, de modo que los decodificadores descartados y compilados de nuevo ralentizan los propios eventos. `payload_decoder_compiles_total` cuenta las compilaciones, y `PayloadDecoderRecompileSustained` (aviso) salta cuando una réplica compila más de una vez por segundo durante 15 minutos mientras su caché de resoluciones también expulsa entradas por falta de espacio (`reason` `capacity` o `tenant_share`), lo que la distingue de muchos decodificadores pequeños que solo caducan. La causa es que los decodificadores que un inquilino mantiene en uso no caben en su cuota de la caché de resoluciones (unos 6 MiB cada uno si es máximo, frente a 8 MiB por defecto): compare `kv_cache_local_evictions_total{cache="profile-resolution-by-type"}` por `reason`, donde `tenant_share` apunta a la cuota y `capacity` a la caché entera. Sube `inMemoryCache.profileResolutionCacheMiB` o `inMemoryCache.profileResolutionTenantSharePercent`, y el límite de memoria con ellos.

Eliminar una entrada tras un cambio (un dispositivo borrado, un perfil publicado) nunca se omite.
Espera hasta cinco segundos, porque solo el líder del bucket puede aceptarlo. Si aun así falla, el
servicio registra `A key-value cache eviction failed`, y la entrada antigua puede servirse hasta
que caduque, que es el tiempo de vida configurado de la caché, o el tiempo en memoria en las
réplicas que ya la tenían, el que sea menor.

- **`devicechain_devicemanagement_kv_cache_unavailable{cache}`**: 1 mientras el bucket se está
  omitiendo.
- **`devicechain_devicemanagement_kv_cache_failures_total{cache, op, reason}`**: operaciones que
  agotaron el tiempo (`reason="timeout"`) o fallaron (`reason="error"`). Las consultas de un evento
  se hacen a la vez, así que cuando un bucket deja de responder, varias pueden agotar el tiempo
  juntas antes de que se omita, y cada una cuenta aquí.
- **`devicechain_devicemanagement_kv_cache_bypassed_total{cache, op}`**: búsquedas y escrituras que
  fueron a la base de datos en su lugar.
- **`devicechain_devicemanagement_kv_cache_request_duration_seconds{cache, op}`**: cuánto tardó
  cada operación en el bucket. Una búsqueda o una escritura se corta a medio segundo, una
  eliminación a cinco segundos. Una búsqueda respondida desde memoria nunca llega al bucket, así
  que `op="get"` cuenta solo las búsquedas que la memoria no pudo responder.
- **`devicechain_devicemanagement_kv_cache_local_lookups_total{cache, result}`**: búsquedas
  respondidas desde memoria (`result="hit"`) o pasadas al bucket (`result="miss"`).
- **`devicechain_devicemanagement_kv_cache_local_evictions_total{cache, reason}`**: entradas
  descartadas de la memoria porque habían superado su tiempo (`reason="expired"`), porque la caché
  estaba llena (`reason="capacity"`) o porque la entrada se eliminó tras un cambio
  (`reason="deleted"`).
- **`devicechain_devicemanagement_kv_cache_local_entries{cache}`** y
  **`devicechain_devicemanagement_kv_cache_local_bytes{cache}`**: cuántas entradas, y
  aproximadamente cuántos bytes, guarda una réplica en memoria para la caché. Las entradas
  caducadas cuentan hasta que una búsqueda las encuentra, la caché las descarta desde su extremo
  de uso más antiguo al guardar una entrada nueva, o la caché necesita el espacio.
- **`devicechain_devicemanagement_kv_cache_local_max_entries{cache}`** y
  **`devicechain_devicemanagement_kv_cache_local_max_bytes{cache}`**: cuántas entradas, y cuántos
  bytes, guarda como máximo la caché en memoria antes de descartar la usada hace más tiempo.

Una caché creada sin la copia en memoria no tiene ninguna de las seis series `kv_cache_local_`.
Hoy todas las cachés de `device-management` la tienen.

La copia de las credenciales tiene series propias:

- **`devicechain_devicemanagement_credential_cache_lookups_total{result}`**: comprobaciones de
  credenciales respondidas desde memoria (`result="hit"`) o pasadas a la base de datos
  (`result="miss"`).
- **`devicechain_devicemanagement_credential_cache_evictions_total{reason}`**: credenciales
  descartadas de la memoria porque habían superado su tiempo (`reason="expired"`), porque la copia
  estaba llena (`reason="capacity"`) o porque la credencial o su dispositivo cambiaron, en esta
  réplica o en otra (`reason="revoked"`).
- **`devicechain_devicemanagement_credential_cache_entries`**,
  **`devicechain_devicemanagement_credential_cache_bytes`**,
  **`devicechain_devicemanagement_credential_cache_max_entries`** y
  **`devicechain_devicemanagement_credential_cache_max_bytes`**: lo que guarda una réplica, y lo
  máximo que guarda.
- **`devicechain_devicemanagement_cache_eviction_broadcasts_total{cache, result}`**: los mensajes
  que avisan a las demás réplicas para que descarten una copia, enviados (`result="published"`),
  no enviados (`result="publish_failed"`), recibidos (`result="received"`) o recibidos y
  descartados por ilegibles (`result="malformed"`). Un `publish_failed` constante significa que los
  cambios llegan a las demás réplicas solo cuando caducan sus copias.

Por otra parte, resolver un evento que tarda más de cinco segundos, por la razón que sea, se
registra como advertencia (`Event resolution is slow`): la primera vez de inmediato y después como
máximo una línea cada 30 segundos, con cuántas hubo y la más lenta.

## Llamadas de inferencia de IA {#ai-inference}

Donde la creación asistida por IA está habilitada (consulta
[Autoría Asistida por IA](../concepts/ai-authoring.md)), el servicio `ai-inference` cuenta lo que
sus inquilinos le piden. Ambas series están acotadas: sus etiquetas toman un conjunto fijo de
valores, nunca un inquilino, un modelo o un proveedor, así que no crecen con el número de inquilinos.

- **`devicechain_aiinference_ai_inference_calls_total{outcome}`**: solicitudes de inferencia de los
  inquilinos, según cómo terminó cada una.
- **`devicechain_aiinference_ai_inference_tokens_total{direction}`**: tokens que el proveedor informó
  haber usado, por `direction` (`input` u `output`). Es la señal de gasto: ninguna otra métrica de la
  plataforma cuenta tokens. Es un contador para vigilar, no un libro contable, y nada se hace cumplir
  a partir de él.

| Resultado | Significado |
| --- | --- |
| `served` | El proveedor respondió y se devolvió un candidato. |
| `rate_limited` | El inquilino superó su límite de tasa de inferencia y la llamada se rechazó antes de llegar a ningún proveedor. Un aumento sostenido indica que un inquilino está por encima de su cuota. |
| `consent_required` | El inquilino no ha aceptado el enrutamiento externo de IA, así que nada salió de la plataforma. Es lo esperado para un inquilino sin consentimiento concedido. |
| `unavailable` | La plataforma no está configurada para atender la llamada: sin modelo asignado, proveedor deshabilitado, falta una clave. El registro del servidor indica cuál. |
| `provider_error` | Se llegó al proveedor y este falló la llamada (error de transporte, un estado de error, una respuesta vacía). La dependencia externa no funciona bien. |
| `timed_out` | Se llegó al proveedor y no respondió dentro de `inferenceTimeoutMs` (40 segundos por defecto, 120 como máximo). El autor ve un tiempo agotado en lugar de un fallo genérico. |

Lee `timed_out` y `provider_error` por separado. Un `provider_error` creciente indica que el
proveedor está fallando. Un `timed_out` creciente con `provider_error` estable indica que el modelo
en uso es más lento de lo que permite el tiempo límite: elige un modelo más rápido o aumenta
`inferenceTimeoutMs`, que la configuración de `ai-inference` del chart expone y que impide arrancar
si supera su máximo.

## Pasadas de mantenimiento {#maintenance-passes}

Varios servicios ejecutan una tarea de mantenimiento con un temporizador: un barrido, un
reconciliador o un planificador. Cada una exporta cuatro métricas con el nombre de su servicio,
`devicechain_<area>_<task>_…`. Si la tarea define un intervalo entre ejecuciones con éxito,
también exporta `<task>_expected_success_interval_seconds`.

- **`<task>_pass_interval_seconds`**: el intervalo configurado entre pasadas.
- **`<task>_passes_total{outcome}`**: pasadas realizadas, por resultado.
- **`<task>_pass_duration_seconds`**: cuánto tardó una pasada. Una pasada `skipped` no se cronometra.
- **`<task>_last_success_timestamp_seconds`**: la hora Unix de la última pasada que hizo su trabajo
  (`complete` o `partial`). Vale NaN hasta la primera pasada así, de modo que una regla como
  `time() - X > umbral` no se dispara en un pod que acaba de arrancar.

| Servicio | Tareas |
| --- | --- |
| user-management | `dead_letter_sweep`, `tenant_purge` |
| notification-management | `retention_sweep`, `escalation_scheduler` |
| event-management | `anchor_sweep` |
| device-state | `inactivity_sweep`, `orphan_sweep` |
| event-sources | `presence_demote`, `presence_reconcile`, `presence_canary` |
| device-management | `ownership_drain`, `session_kick_drain` |
| command-delivery | `command_sweep`, `hold_reconcile`, `stranded_reconcile`, `campaign_scheduler` |
| event-processing | `detect_tick`, `rule_health_flush`, `rule_stat_sweep`, `shed_summary` |
| lwm2m-ingest | `tenant_sweep` |
| sparkplug-ingest | `presence_probe` |
| automation | `intent_reconciler`, `intent_permits`, `intent_plan_prune` |

Tres de ellas solo se ejecutan mientras algo las impulsa: `detect_tick` y `tenant_sweep` de
lwm2m-ingest en la réplica que tiene el liderazgo, y `presence_probe` una vez por cada sesión
Sparkplug conectada, con todas las sesiones en una sola serie. En una réplica en espera, o
mientras sparkplug-ingest no tiene sesión, la hora del último éxito sigue en NaN o conserva el
valor de su último mandato. Aplica `max by (job)` entre réplicas antes de compararla con `time()`.

Por ejemplo, el coordinador de eliminación de inquilinos de user-management exporta
`devicechain_usermanagement_tenant_purge_passes_total`.

| Resultado | Significado |
| --- | --- |
| `complete` | La pasada se ejecutó y terminó su trabajo. |
| `partial` | La pasada se ejecutó e hizo parte de su trabajo, por ejemplo algunos inquilinos pero no otros. |
| `failed` | La pasada no pudo hacer su trabajo. |
| `skipped` | Otra réplica tiene el bloqueo de la tarea, así que esta no se ejecutó, como corresponde. No es un fallo, y no mueve la hora del último éxito. |
| `cancelled` | La pasada se interrumpió porque el servicio se estaba deteniendo. No es un fallo. |

Genera avisos sobre `failed` y sobre una hora de último éxito que ha dejado de avanzar, no sobre
`skipped` ni `cancelled`: un servicio con más de una réplica omite la pasada en todas las réplicas
menos una, y cada despliegue puede cancelar una pasada. Los barridos de user-management,
notification-management y event-management empiezan cada pasada en un momento aleatorio dentro de
un 10 % a cada lado de su intervalo, para que las réplicas que arrancaron juntas no lleguen a la
base de datos todas a la vez.

Una tarea puede completar sus pasadas sin fallos mientras el trabajo para el que existe está
atascado. La eliminación de inquilinos es el caso para el que el chart tiene avisos propios; ve
[Eliminación de inquilinos](./tenant-deletion.md#stalled-alert).

## Respaldos que dejan de enviarse {#backup-archiving}

Los respaldos de una base de datos fallan en silencio. El archivado se ejecuta junto a las
escrituras, no en su camino, así que un archivo del log de escritura anticipada que no puede
llegar a su destino no ralentiza nada ni hace fallar ninguna comprobación de salud. Pero
PostgreSQL conserva cada segmento que no ha enviado, en el propio volumen de la base de datos, y
solo los guarda el primario: las réplicas no ayudan. Cuando ese volumen se llena, PostgreSQL se
detiene, y el operador de la base de datos no hace failover ante un disco lleno. La cadena
habitual es: se llena el almacén de objetos de los respaldos, falla el archivado y después se
llena el volumen del primario.

Las alertas del chart para cada eslabón de esa cadena:

| Alerta | Se dispara cuando | Qué hacer |
| --- | --- | --- |
| `PostgresWALArchivingFailing` | El último intento de archivado falló más recientemente que el último que tuvo éxito, durante 5 minutos. | Comprueba que el almacén de objetos es accesible, tiene espacio y acepta las credenciales. |
| `PostgresWALArchiveBacklog` | Una base de datos tiene más de 32 segmentos de log terminados (512 MiB) esperando a enviarse, durante 5 minutos. Incluye un archivador lento o bloqueado que no registra ningún fallo. | Si también se dispara la alerta de fallo, arregla el destino. Si no, revisa los logs del sidecar de respaldos y el espacio libre del almacén, y amplía el volumen de la base de datos si la cola sigue creciendo. |
| `BackupDestinationFillingFast` | El almacén de objetos interno está lleno en más de un 65 % y, al ritmo de los últimos 10 minutos, se llenará en menos de una hora. | Averigua qué escribe: una instancia que ingiere más rápido de lo previsto para el almacén, respaldos de instancias que ya no existen o una programación de respaldos base que se detuvo, de modo que nada se poda. Amplía el almacén, elimina lo que no pertenezca a ninguna instancia en marcha o saca los respaldos del clúster. |
| `BackupDestinationAlmostFull` | El almacén de objetos interno está lleno en más de un 85 %, durante 15 minutos. | Lo mismo, con menos tiempo. |
| `PostgresHasNeverArchivedWAL` | Una base de datos nunca ha enviado un segmento de log, durante una hora. El primer respaldo base fuerza un cambio de segmento, así que un clúster que funciona sale de este estado a los pocos minutos de crearse; una hora en él significa que el archivado nunca ha funcionado aquí, no que la base de datos esté tranquila. No registra ningún fallo, así que la alerta de archivado fallido no puede verlo: un archivador que se bloquea en lugar de dar error se ve exactamente así. | Revisa los logs del sidecar de respaldos y que el almacén de objetos es accesible. |
| `PostgresWALArchivingNotConfigured` | Una base de datos tiene el archivado activado y ningún plugin de respaldo detrás, durante 15 minutos. Cada segmento de log se «archiva» con un comando que lo descarta e informa de éxito, así que nada más te avisa: el contador de archivados sube, no se registra ningún fallo, el disco no crece y todas las demás alertas de respaldo siguen en verde. **La base de datos no se puede restaurar a ningún punto en el tiempo.** | Comprueba que el Cluster sigue teniendo su entrada barman-cloud en `spec.plugins` y que existe su ObjectStore. |
| `DatabaseVolumeFillingFast` | Un volumen del almacén de eventos está lleno en más de la mitad y, al ritmo de los últimos 15 minutos, se llenará en menos de una hora, durante 3 minutos. | Si solo sube el primario, es log sin enviar: arregla primero el archivado. Si suben todos los miembros, son datos: amplía el volumen o acorta la retención de datos. |
| `DatabaseVolumeFillingUp` | Un volumen de base de datos está lleno en más de un 75 %, durante una hora. El almacenamiento de la base de datos aquí no se recupera por sí solo: varias tablas son de solo anexado por diseño y nada las poda (el diario de auditoría y los historiales de versiones de perfiles de dispositivo, grupos de entidades, paneles, conectores y conjuntos de geocercas, además del archivo de geometrías de geocercas), porque un evento almacenado nombra la versión contra la que se resolvió y una reversión vuelve a una versión almacenada. Los ajustes de retención no se aplican a ellas; esos podan el almacén de series temporales. | Amplía el volumen mientras haya margen para trabajar y averigua qué está produciendo versiones. En el primario relacional, cuenta las filas por inquilino en una tabla de historial, por ejemplo `SELECT tenant_id, count(*) FROM "device-management".geo_fence_set_versions GROUP BY tenant_id ORDER BY 2 DESC LIMIT 10;`. Lo habitual es un inquilino que reescribe en bucle. Para un volumen del almacén de eventos, revisa los ajustes de retención del ciclo de vida de los datos; para un volumen `-wal`, la causa está en las alertas de archivado de arriba. |
| `DatabaseVolumeAlmostFull` | Un volumen de base de datos está lleno en más de un 85 %, durante 15 minutos. | Amplíalo ya. |
| `DatabaseVolumeFillsWithinDay` | Un volumen del almacén de eventos tiene menos de un 80 % libre y, al ritmo de las últimas 2 horas, estará lleno en menos de 24 horas, durante 15 minutos. | Tiene un día: amplía el volumen, acorte la retención o comprueba que la compresión actúa. Ve [Dimensionar el almacén de eventos](./tuning-an-instance.md#event-store-sizing). |
| `DatabaseVolumeCritical` | Un volumen de base de datos está lleno en más de un 95 %, durante 2 minutos. No necesita historial, así que también detecta un volumen que saltó de golpe. | Amplíalo ya. En un volumen del almacén de eventos, los eventos que no puede aceptar quedan retenidos en el bróker de mensajes mientras tanto (`EventStoreRefusingWrites`), pero ese búfer es finito. |

Las alertas de ritmo existen porque los umbrales fijos son demasiado lentos para un volumen
que se llena en minutos, que es lo que la ingesta sostenida hace con él. Se comprobaron con una
prueba de rendimiento en la que el primario del almacén de eventos pasó del 45 % a lleno en unos
nueve minutos después de que se llenara el almacén de objetos: la alerta de ritmo se dispara unos
dos minutos antes de que el volumen se llene, mientras que la alerta del 85 %, que espera 15
minutos, solo se habría disparado después.

El almacén de objetos lo comparten todas las instancias del clúster, igual que la base de datos
relacional. El chart de cada instancia lleva estas alertas, así que una alerta sobre un volumen
compartido o sobre la base de datos compartida aparece una vez por instancia. El almacén
predeterminado está dimensionado para una instancia con ingesta continua: con más, puede llenarse
antes que cualquier almacén de eventos, y estas alertas son el aviso.

Para saber qué tamaño necesita el almacén interno, consulta
[Tamaño del almacén de objetos de respaldo](./bootstrap.md#backup-store-size).

### Respaldos base como instantáneas de volumen {#snapshot-backup-alerts}

En un clúster instalado con
[`--backup-snapshot-class`](./bootstrap.md#snapshot-base-backups), el respaldo base diario es una
instantánea de volumen y el del almacén de respaldos es semanal. `PostgresNoRecentBaseBackup`, que
vigila los respaldos base del almacén de respaldos, espera entonces 8,5 días en lugar de 36 horas,
y se generan tres alertas más:

| Alerta | Se dispara cuando | Qué hacer |
| --- | --- | --- |
| `PostgresNoRecentSnapshotBackup` | Una base de datos no ha completado ninguna instantánea en 36 horas, o su programación de instantáneas no ha completado nunca ninguna, durante una hora. | Lee los eventos del ScheduledBackup `<cluster>-snapshot` y de sus Backups más recientes. Una VolumeSnapshotClass que se borró, o que pertenece a otro controlador de almacenamiento distinto del de los volúmenes de las bases de datos, hace fallar todas las instantáneas. Mientras tanto, la recuperación a un punto en el tiempo sigue funcionando desde el respaldo base semanal. |
| `DatabaseSnapshotPruningStalled` | El operador de DeviceChain lleva más de una hora sin terminar de podar una programación de instantáneas, durante 30 minutos. | Comprueba que el operador está en marcha, en la versión con la que se instaló el clúster, y lee los eventos del ScheduledBackup. Si el operador está en marcha y su log no muestra ningún error `snapshot retention pass failed`, pero el ScheduledBackup nunca ha llevado la anotación `devicechain.io/snapshot-retention-checked-at`, y sus eventos no muestran ningún aviso `SnapshotRetentionIgnored` (una programación cuyo método no es `volumeSnapshot`), el operador no lo está seleccionando: solo actúa sobre ScheduledBackups con la etiqueta `app.kubernetes.io/component: database-snapshot-backup` que llevan `devicechain.io/snapshot-retention`, en un namespace que creó DeviceChain. Hasta que vuelva a funcionar, se conservan todas las instantáneas, cada una una copia completa de la base de datos. |
| `DatabaseSnapshotBackupsUnobserved` | Los respaldos como instantáneas están activados, pero la monitorización no ve ninguna programación de instantáneas, durante una hora. | Comprueba que existen los ScheduledBackup de instantáneas, y que el kube-state-metrics de la pila de monitorización lee los Backups y ScheduledBackups de CloudNativePG. Hasta entonces, ninguna de las dos alertas anteriores puede dispararse. |

Estas alertas leen los objetos Backup y ScheduledBackup a través de kube-state-metrics, no el
indicador de respaldos del propio CloudNativePG, que solo se establece en el primario de cada base
de datos.

## El plano de control de la base de datos {#database-control-plane}

Una base de datos puede estar sana y aun así no poder hacer failover. El operador de PostgreSQL
(CloudNativePG) y su plugin de respaldos deciden qué instancia pasa a ser el primario. Un Cluster
cuyo plugin el operador no puede alcanzar deja de reconciliarse, así que nunca se promueve: el
primario puede perderse estando sano, hay réplicas completamente al día esperando y nada elige una.
Todos los pods de instancia siguen en `Running` todo el tiempo, y ninguna de las alertas de respaldo
de arriba se dispara, porque nada de PostgreSQL va mal. También existe el fallo contrario: un Cluster
que informa `Ready` mientras todos los servicios están bloqueados fuera de él. Estas cinco alertas
cubren ambos casos y los huecos de monitorización que los esconderían. Se generan cuando se le indica
al chart el namespace del operador de bases de datos.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `CNPGClusterNotReady` | critical | Un Cluster de PostgreSQL ha informado `Ready=False` durante 15 minutos. **Esto bloquea el failover.** Un Cluster pasa por `Ready=False` durante un switchover, un reinicio progresivo y su primer arranque, pero una recuperación tarda segundos, así que un cuarto de hora no es una operación en curso. Una fase de «Cluster cannot proceed to reconciliation» apunta al operador o al plugin de respaldos, no a PostgreSQL. | Lee el `.status.phase` y las condiciones del Cluster (la alerta nombra el Cluster y el motivo). Si la fase menciona plugins, revisa `CNPGControlPlaneUnavailable`. |
| `CNPGControlPlaneUnavailable` | critical | Un Deployment del namespace del operador de bases de datos lleva 10 minutos sin réplicas disponibles. Con el operador caído, ningún Cluster puede hacer failover, escalar ni reconfigurarse, y las bases de datos siguen sirviendo sin gestión. Con el plugin de respaldos caído, el operador no puede reconciliar ningún Cluster que lo referencie, así que se aplica el mismo bloqueo de failover. | Restaura el Deployment que nombra la alerta. Espera que `CNPGClusterNotReady` la siga en un cuarto de hora si no lo haces. Reiniciar kube-state-metrics reinicia el temporizador de esta alerta, así que una caída puede notificarse más tarde de lo que empezó. |
| `CNPGClusterUnusable` | critical | Durante 5 minutos, al menos una instancia de un Cluster no puede ser consultada por su propio recolector de métricas, mientras que los pods y la condición `Ready` del Cluster pueden parecer sanos. La alerta no puede decir qué instancia. Si es el primario, los clientes se ven afectados, y la causa más probable es el **agotamiento de conexiones**: cada servicio con base de datos abre un pool de hasta 20 contra el primario, una actualización progresiva duplica brevemente los pods, y entonces los servicios fallan con «remaining connection slots are reserved for roles with the SUPERUSER attribute». Si es una standby, los clientes no se ven afectados y una réplica está fallando. | Como superusuario, que sigue funcionando mientras esto se dispara, compara `SELECT count(*) FROM pg_stat_activity` con `SHOW max_connections` en cada instancia. Cambiar `max_connections` es en sí un reinicio progresivo, que la espera de 5 minutos absorbe. |
| `CNPGCollectorAbsent` | warning | Durante 10 minutos nada ha informado esa serie del recolector en un namespace de bases de datos, así que no se sabe si las instancias pueden responder, y `CNPGClusterUnusable` no puede dispararse porque lee la misma serie. | Comprueba que existe el PodMonitor de CloudNativePG para el Cluster y que selecciona sus pods, que Prometheus puede leer el namespace, y que los pods de instancia están en marcha y sirven el puerto 9187. |
| `CNPGClusterStateUnobserved` | warning | Durante 30 minutos nada ha informado las condiciones de los Cluster en un namespace de bases de datos, así que se desconoce la salud del failover, y `CNPGClusterNotReady` no puede dispararse. Es un hueco de monitorización, pero el que esconde un bloqueo de failover. | Comprueba que kube-state-metrics está en marcha, que se inició con una configuración de custom-resource-state (el módulo de monitorización de OpenTofu la establece cuando CloudNativePG está activado), y que su rol puede listar `postgresql.cnpg.io/clusters`. Un permiso ausente solo se muestra como una línea `forbidden` en su log. |

## Entrega de comandos {#command-delivery-alerts}

Tres alertas cubren los estados en los que la entrega de comandos informa algo falso mientras nadie
mira. El servicio exporta muchos más contadores, listados en la
[referencia de métricas](./metrics-reference.md#command-delivery), y un panel de Command Delivery
los representa. Los umbrales están razonados en lugar de medidos, y cada uno se comprueba en ambas
direcciones con pruebas unitarias.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `CommandClaimsStranded` | critical | En los últimos 30 minutos, durante 5 minutos, al menos un comando se quedó leyéndose como `SENT` después de que fallaran tanto su publicación como la liberación de vuelta a `QUEUED`. Nunca se entregó. En LwM2M el reconciliador de varados lo rearma en unos diez minutos y se entrega cuando el dispositivo despierta; en MQTT nada lo reintenta, y caduca como `TIMEOUT`, lo que registra el fallo contra el dispositivo aunque el dispositivo nunca recibió nada. | Trata cada `TIMEOUT` de MQTT notificado en esta ventana como sin atribuir, y no envíes ingenieros a inspeccionar los dispositivos nombrados. Busca una caída del broker que coincidiera con una caída de la base de datos: hacen falta ambas para varar una reclamación. En LwM2M, `stranded_recovered_total{disposition="PARKED"}` confirma el rearme, mientras que `CANCELLED` significa que el lote del comando se había cancelado y la fila se limpió. |
| `CommandPresenceReadErrors` | warning | Durante 15 minutos, la pasada de despacho no ha podido leer la proyección de presencia. La puerta de presencia, que retiene los comandos de los dispositivos ausentes, **falla en abierto** por diseño, así que los comandos se están despachando sin la comprobación. Nada más lo muestra: el despacho parece normal y el contador de retenciones cae a cero, lo que se lee como «ningún dispositivo está ausente» y no como «no se está comprobando nada». | Revisa el servicio device-state y la salud de la proyección de presencia. Hasta que se arregle, un panel de retenciones tranquilo no tranquiliza. |
| `CommandBatchReserveRefusals` | warning | Durante 30 minutos, se han rechazado escrituras de flota que habrían cabido en el techo de comandos sin entregar del propio inquilino, y solo las rechazó el margen que la maquinaria de entrega reserva para sí misma. Nada está roto y se avisó a cada llamante; el techo y la reserva no coinciden sobre lo que es una escritura de flota normal. | Sube el techo del inquilino o baja la reserva, de forma deliberada. Los contadores no llevan etiqueta de inquilino, así que el panel muestra qué códigos y qué cota pero no qué inquilino. Encuentra el inquilino en los lotes de comandos registrados: un lote que se expandió parcialmente registra un rechazo `HELD_CEILING_EXCEEDED` por dispositivo, mientras que uno rechazado entero no registra nada. |

## Actualizaciones por aire {#update-alerts}

Cuatro alertas cubren los estados en los que una actualización no llega y nadie lo está mirando: el
dispositivo simplemente no informa, y la primera persona en notarlo es quien pregunta por qué una
flota sigue en la versión anterior. Solo existen en una instancia que ejecuta el área
update-management. Los contadores que las alimentan están en la
[referencia de métricas](./metrics-reference.md#update-management). Ninguno lleva etiqueta de
inquilino, así que cada alerta abarca toda la instancia. Entra en **Actualizaciones → Despliegues**
en la consola de cada inquilino para ver los nombres y estados. Los umbrales están razonados, no medidos, y cada
uno se comprueba en ambas direcciones con pruebas unitarias.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `UpdateDownloadsNotConfigured` | warning | Durante 15 minutos, cada comprobación ha detectado al menos una descarga rechazada en los 15 minutos anteriores por falta de `updates.downloadBaseUrl`. Mientras falte, ningún dispositivo puede descargar la actualización asignada. Las asignaciones se crean pero no avanzan hasta su fecha límite. | En una instancia que solo usa el chart, define `functionalAreas.update-management.config.updates.downloadBaseUrl` con la URL pública por la que los dispositivos llegan a update-management, o déjala sin definir para que Helm la derive del ingress público; solo queda vacía si se fijó una cadena vacía o la instancia no tiene ingress. En una instancia gestionada con `dcctl`, revisa el host público y el ingress declarados de la instancia: `dcctl --values` rechaza una sustitución directa de la URL de descarga. Las asignaciones pendientes continúan en el siguiente reintento de cada dispositivo. Si las descargas están desactivadas a propósito, cancela las asignaciones pendientes. |
| `UpdateReportsMostlyRefused` | warning | Durante 15 minutos, con al menos 20 informes en la ventana, más de una cuarta parte de los informes de progreso de los dispositivos se rechazaron por un motivo distinto de ser duplicados, obsoletos o tardíos: un digest que no es el del objetivo, el componente equivocado, una secuencia que retrocede, un informe en conflicto. Los informes de inventario no cuentan, porque a un dispositivo que se reconecta sin nada asignado se le responde `UNKNOWN_ASSIGNMENT` o `UNCONFIRMED` por diseño. Es un error del lado del dispositivo, normalmente una compilación que informa mal en toda una flota. | Lee `update_reports_total` por `verdict` para ver qué rechazo domina y luego el registro de update-management, que nombra el dispositivo y el intento. Pausa el despliegue que alimenta esa flota mientras investigas. |
| `UpdateRolloutStepsFailing` | warning | Durante 15 minutos, el controlador de despliegues ha estado fallando pasos y dejándolos para la siguiente pasada. Los despliegues de grupo figuran como en curso pero no despachan a dispositivos nuevos, y la pausa por umbral de fallos no ayuda porque cuenta fallos de dispositivos. | Las causas son un error de base de datos durante un paso, un documento de perfiles compatibles ilegible en el artefacto, o que device-management sea inalcanzable o no esté configurado para update-management. La etiqueta `stage` de `update_rollout_step_failures_total` distingue un paso fallido (`step`) de una consulta fallida de los despliegues en curso (`list`); el registro de update-management nombra el paso que falla. |
| `UpdateAttemptsGoingUnknown` | warning | En los últimos 30 minutos, cinco o más intentos pasaron a `UNKNOWN` porque el dispositivo dejó de informar durante la instalación o el reinicio. La actualización puede haberse aplicado o no. Unos pocos son normales; una ráfaga indica que los dispositivos fallan a la vez, a menudo por una imagen defectuosa. El umbral de cinco es un recuento absoluto, no una proporción de la flota; edita la regla según el tamaño de tu flota. | Pausa el despliegue. Comprueba si los dispositivos afectados vuelven a informar, ya que su inventario resuelve el intento; para los que nunca lo hagan, decide con `abandonUnknownUpdate`. |

## Comprobaciones de la audiencia del token {#token-audience-checks}

Cada API comprueba la audiencia del token y el servidor de autorización comprueba el recurso solicitado. Desde `v1.4` ambas comprobaciones siempre se aplican; las series cuentan los rechazos como `rejected`. `enforcement: observe` se rechaza al arrancar, en el esquema del chart y en `dcctl` antes de actualizar. Las métricas y alertas se conservan por compatibilidad con instancias anteriores.

| Serie | Etiquetas | Cómo leerla |
| --- | --- | --- |
| `devicechain_<area>_token_audience_checks_total` | `plane`, `audience`, `verdict` | Una por solicitud autenticada a un servicio (para `graphql_ws`, una por conexión, cuando se autentica). `audience` es aquello a lo que está vinculado el token, visto desde ese servicio: `none`, `own_area`, `mcp`, `other_area`, `external` o `unlisted`. `verdict` es `accepted`, `would_reject` (observe (v1.2/v1.3): se cuenta y se atiende) o `rejected` (enforce: se rechaza con `401`, o cerrando un WebSocket con el código `4401`). `plane` es la superficie que recibió la solicitud: `graphql`, `graphql_ws`, `admin`, `settings`, `upload`, `branding` o `userinfo`; cada servicio informa de las que tiene. |
| `devicechain_usermanagement_oauth_resource_checks_total` | `grant`, `resource`, `verdict` | Una por decisión sobre un recurso en el servidor de autorización. `grant` es `authorization_code`, `refresh_token` o `client_credentials`. `resource` es la clase de lo que se pidió: `none`, `area`, `mcp`, `external`, `unlisted`, `malformed` o `multiple`. También se cuenta aquí una solicitud cuyo `resource` difiere de aquel al que está vinculado su código o token de renovación. |
| `devicechain_usermanagement_oauth_unscoped_client_credentials_total` | `verdict` | Solicitudes autenticadas `client_credentials` rechazadas con `invalid_scope` por indicar un recurso sin ámbito. v2.0 registra `rejected`. Durante una actualización, los pods de v1.x que estén en modo de observación aún pueden registrar `would_reject`. |
| `devicechain_mcp_token_audience_registered` | ninguna | 1 si el resourceUrl de MCP figura en `infrastructure.tokenAudience.mcpResources`; 0 si falta. MCP rechaza el arranque cuando falta. |

En las dos primeras filas, `rejected` indica que se rechaza a un cliente. `would_reject` corresponde a una instancia histórica `v1.2`/`v1.3` con observe.

- **Cuentan solicitudes, no clientes.** Un cliente que sigue enviando el mismo token mueve una serie en cada llamada, y un plano cuenta antes de que se ejecute la autorización de GraphQL. Una serie distinta de cero responde a «¿algún cliente hace esto?», y el registro responde a «¿cuál?». Un token falsificado o caducado nunca mueve un contador de plano, porque la comprobación se hace después de verificar la firma. Los contadores del servidor de autorización se mueven después de que el cliente se haya autenticado, con una excepción: el endpoint de autorización cuenta la solicitud antes de que nadie haya iniciado sesión, con valores que son públicos, así que cualquiera que alcance esa página puede mover su serie.
- En audiencia y recurso, `v1.4` emite `accepted` o `rejected`; `would_reject` se conserva para instancias anteriores.

Antes de actualizar a `v1.4`, corrige los clientes identificados por los contadores `would_reject` de la instancia anterior y quita `enforcement: observe` de los valores, overlays almacenados, valores del release anterior y documentos Secret. Sin definir significa enforce.

`TokenAudienceWouldReject` y `OAuthResourceWouldReject` se conservan por compatibilidad. No pueden activarse en una instancia `v1.4`; solo en una instancia `v1.2`/`v1.3` con observe. Son alertas `info` y requieren una tasa positiva durante una hora sobre la ventana de la última hora.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `TokenAudienceWouldReject` | info | Durante al menos una hora, un servicio ha recibido solicitudes cuyo token de acceso está vinculado a un recurso distinto del que sirve y que no es un recurso MCP registrado. Se atienden solo porque la instancia establece `observe` (v1.2/v1.3). `enforce`, el valor por defecto, las rechaza con `401`. | Encuentre el cliente en el registro del servicio: un aviso limitado en frecuencia, `Token audience is not accepted by this plane`, lleva `client_id`, `tenant`, `plane`, `audience`, `sub_kind` y el `aud` del token. Haz que el cliente pida un token para el recurso al que llama, o ninguno. Cada pod escribe como máximo una línea por minuto para cada plano, audiencia y cliente, y `suppressed` cuenta las retenidas. Un token de primera parte tiene un `client_id` vacío. |
| `OAuthResourceWouldReject` | info | Durante al menos una hora, el servidor de autorización ha recibido solicitudes de token o de autorización que indican un recurso que esta instancia no sirve. Se atienden solo porque la instancia establece `observe` (v1.2/v1.3). `enforce`, el valor por defecto, las rechaza con `invalid_target`, o con `invalid_grant` en una renovación. | Encuentre el cliente en el registro de `user-management`: un aviso limitado en frecuencia, `OAuth resource is not one this instance serves`, lleva `client_id`, `tenant`, `grant`, `resource_class` y el `resource` que se pidió. `sender_authenticated=false` significa que la solicitud llegó al endpoint de autorización antes de iniciar sesión, así que el `client_id` es solo lo que el remitente afirmó. Haz que el cliente omita el recurso o use uno que la instancia sirva. Si el recurso es un servicio suyo, enuméralo en `externalResources`. |

Si una solicitud `client_credentials` autenticada indica un recurso sin ámbito, el servidor devuelve `invalid_scope`.
Usa `devicechain_usermanagement_oauth_unscoped_client_credentials_total{verdict="rejected"}` para contar estos rechazos. No hay alerta. Consulta [Cuentas de servicio](../user-guide/service-accounts.md#binding-a-token-to-a-resource).

## Autorregistro de dispositivos {#self-registration-alerts}

Tres alertas cubren el endpoint por el que los dispositivos se registran solos
(`POST /api/device-management/provisioning/{tenant}/register`). Los contadores en que se basan están
en la [referencia de métricas](./metrics-reference.md#device-management). Los umbrales están razonados,
no medidos, y cada uno se comprueba en ambos sentidos con pruebas unitarias.

| Alerta | Gravedad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `ProvisioningAuthFailuresSustained` | aviso | Durante 15 minutos se ha rechazado más de una solicitud de autorregistro por segundo porque la clave o el secreto de aprovisionamiento no eran válidos. Todas las causas se cuentan juntas y se responden igual, a propósito: un tenant desconocido, una clave desconocida, un secreto incorrecto y un perfil deshabilitado o caducado. Una tasa sostenida es una flota que se registra con un secreto incorrecto o rotado, o alguien que sondea el endpoint. | Revisa el perfil de aprovisionamiento que debería usar la flota: habilitado, sin caducar, secreto vigente (rótalo si se filtró). Mira los orígenes en el registro del ingress. Para un sondeo no hace falta nada más: el secreto son 256 bits aleatorios y no se puede adivinar. |
| `ProvisioningRateLimited` | aviso | Durante 15 minutos se han rechazado solicitudes de autorregistro con `429` a más de una cada diez segundos. La etiqueta `result` indica qué límite: `rate_limited_source` es una dirección de cliente que agotó su cupo, `rate_limited_tenant` son los registros por segundo del tenant en su techo de gobernanza. Los dispositivos esperan el `Retry-After` que se les indica y reintentan. | Para `rate_limited_source`, comprueba que `infrastructure.http.trustedProxies` nombra al controlador de ingress y que este conserva la dirección del cliente. Sin ello, todos los dispositivos comparten un único cupo. Para `rate_limited_tenant`, sube el techo de aprovisionamiento del tenant o reparte la tirada de fábrica. |
| `ProvisioningMisconfigured` | aviso | En los últimos 10 minutos se rechazó al menos una solicitud por un perfil de aprovisionamiento que no puede funcionar: se borró su tipo de dispositivo, su estrategia no es una que la plataforma conozca, o emite un tipo de credencial que esta compilación no admite. Todos los dispositivos que usan ese perfil se rechazan hasta que se corrija. | Localiza el perfil en el registro del servicio (el token se registra con nivel `ERROR`) y corrígelo o recréalo. |
| `ProvisioningSessionKickUnconfirmed` | aviso | Una revocación o un restablecimiento de aprovisionamiento retiró las credenciales de un dispositivo, pero la plataforma no ha podido confirmar durante más de 10 minutos (y se mantuvo 5 minutos) que se cerró la sesión MQTT que el dispositivo tenía abierta. El dispositivo no puede reconectarse, pero una sesión ya abierta puede seguir publicando hasta que caduque su token (12 horas por defecto). | La plataforma reintenta cada 30 segundos, así que el componente que cierra sesiones (event-sources) está caído o inaccesible: comprueba que se está ejecutando y que su callout de autenticación MQTT está sano. Cuando responda, los cierres pendientes se resuelven solos, o repite la revocación o el restablecimiento. |
| `AlarmEventQuarantined` | critical | Un evento almacenado no se puede decodificar o codificar y no se reintenta. | Inspecciona la fila y la carta muerta; repara el payload y establece `quarantined_at` a NULL, o elimina la fila tras registrar su contenido. Consulta el [runbook](./alert-runbook.md#alarmeventquarantined). |
| `AlarmEventRelayStalled` | warning | La edad del evento pendiente más antiguo supera 120 segundos durante 5 minutos; las notificaciones de alarma se retrasan. | Revisa los errores del relay, la conexión y los permisos del broker y la base de datos. Comprueba que la cola se vacíe al recuperarse. |

## Conexiones con certificado {#certificate-alerts}

Cuatro alertas cubren los dispositivos que se conectan con un certificado de cliente (usuario MQTT
`{tenant}:@x509`). El contador de dos de ellas es `callout_x509_total`, con la etiqueta `result`;
todos los resultados existen en cero desde el arranque. Los umbrales son razonados, no medidos, y
cada uno se comprueba en ambos sentidos con pruebas unitarias.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `DeviceX509ChainFailuresSustained` | aviso | Durante 15 minutos se han rechazado más de una conexión por certificado por segundo porque la cadena de un certificado registrado no llega a su ancla de confianza, o ha caducado. Solo cuentan los certificados fijados a una credencial, así que un cliente externo no puede dispararla. Los certificados no registrados, los revocados y los clientes que no enviaron certificado son otros resultados y no se cuentan aquí. | Los dispositivos se rechazan con razón: algo cambió en la cadena. Comprueba lo que presenta un dispositivo con `openssl s_client -connect <broker>:8883 -cert ... -key ...`, que envía los certificados intermedios que lo enlazan con el ancla de confianza, y la caducidad de la hoja, de los intermedios y del ancla. Si se sustituyó la CA, añade la nueva CA como ancla de confianza y fija a ella los certificados de los dispositivos. |
| `DeviceX509JitRefusedSustained` | aviso | Durante 15 minutos se han rechazado intentos de registro de certificados a un ritmo de más de uno cada diez segundos. La etiqueta `result` indica qué límite: `jit_rate_limited` son los registros por segundo del tenant en su techo de gobernanza, `jit_busy` son las plazas de registro de todas las réplicas ocupadas, normalmente por una tirada de fábrica sobre un perfil de aprovisionamiento, cuyos registros se turnan. Los reintentos con un certificado de reemplazo consumen la misma cuota. Cada intento de registro que supera la verificación de la cadena se carga al tenant, incluso si se rechaza después. Consulta la [renovación de certificados en el mismo dispositivo](../guides/device-x509.md#renewal). | Los dispositivos esperan y reintentan solos, así que los registros terminan entrando. Sube el techo de aprovisionamiento del tenant para `jit_rate_limited`, o reparte la tirada de fábrica en ambos casos. |
| `DeviceX509JitMisconfigured` | aviso | En los últimos 10 minutos se ha rechazado al menos un registro con certificado porque el perfil de aprovisionamiento no puede funcionar (se eliminó su tipo de dispositivo, o emite un tipo de credencial que esta versión no admite), o porque el certificado de un dispositivo encadena con el ancla de confianza de más de un perfil habilitado a la misma profundidad y no puede indicar a cuál se refería (un perfil anclado en una intermedia más estrecha gana al anclado en su raíz, de modo que solo empatan los de la misma profundidad). Todo dispositivo afectado es rechazado hasta que se corrija. La etiqueta `result` indica cuál. | Localiza el perfil en el registro del servicio y corrígelo o recréalo. Para `jit_ambiguous`, da a cada perfil de certificado su propia ancla de confianza, o ancla uno en una CA intermedia más estrecha que el otro, o desactiva el perfil que no debe registrar. |
| `DeviceX509IssuerPinUnavailable` | critical | Durante 10 minutos, sin ningún tramo de dos minutos libre de rechazos, se han rechazado dispositivos con certificado porque el [anclaje del emisor](./device-certificates.md#issuer-pin) del callout no tiene una lista utilizable de los servidores activos del broker: su conexión con la cuenta de sistema está caída, o ningún refresco ha tenido éxito en tres periodos de refresco. Se rechaza a todo dispositivo con certificado; los de token y contraseña no se ven afectados. Un reinicio del broker que corta unos segundos la conexión con la cuenta de sistema rechaza un puñado de conexiones y no la activa. | Revisa `callout_issuer_pin_connected` y `callout_issuer_pin_refresh_total{result="error"}`, el registro de device-management sobre la conexión con la cuenta de sistema y que el login de sistema de la configuración de la instancia sea válido. |
| `DeviceCalloutLatencyHigh` | warning | Durante 10 minutos, el percentil 99 del tiempo que tarda el callout de autenticación de dispositivos en decidir una conexión ha superado los 250 ms para el tipo de credencial indicado en la etiqueta `path` (`token`, `password`, `x509`, `x509-jit`, `unparsed`). El tiempo va desde que se recoge la petición hasta que se publica la respuesta, incluidos los rechazos, y lo registra `callout_duration_seconds` por `path` y `result` (`granted`, `refused`, `error`). Permanece en silencio por debajo de una conexión cada veinte segundos, donde un percentil dice poco. El broker deja de esperar la respuesta a los 5 segundos y rechaza al dispositivo, así que un callout tan lento va camino de rechazar dispositivos. | Revisa primero la base de datos que respalda la búsqueda de la credencial (token y contraseña), o el trabajo con anclas de confianza y cadenas (certificados), y después una tormenta de reconexiones que se acumula tras el límite de peticiones simultáneas del callout: compara `callout_in_flight` con su límite y `callout_refused_busy_total`. El resultado `error` es donde caen los fallos del almacén y los tiempos de espera agotados. Los paneles de latencia del callout de inicio de sesión de dispositivos del tablero de ingesta muestran la mediana y el percentil 99. |
| `DeviceTrustAnchorsExpiringSoon` | aviso | Durante una hora, al menos un ancla de confianza habilitada, de cualquier tenant, ya ha caducado o caducará en un plazo máximo de 30 días. El indicador `device_trust_anchors_expiring{window="30d"}` es un único recuento de la instancia, no una serie por ancla. Cuando un ancla caduca, se rechaza a todo dispositivo cuyo certificado encadene con ella. | Lista las anclas con la consulta `deviceTrustAnchors` y lee `notAfter`. Añade la CA sustituta como nueva ancla de confianza y fija a ella el certificado de cada dispositivo antes de esa fecha; después desactiva o elimina el ancla antigua. |

## Bloqueos del segundo factor {#mfa-alerts}

Dos alertas vigilan la [autenticación en dos pasos](../guides/two-factor-authentication.md). Solo quien ya introdujo la contraseña correcta puede intentar adivinar un código, así que estas alertas tratan de contraseñas, no de códigos. Los contadores que las alimentan están en la [referencia de métricas](./metrics-reference.md#user-management).

| Alerta | Gravedad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `MfaIdentityLocked` | critical | El autenticador de una cuenta se bloqueó tras veinte códigos incorrectos, cada uno después de una contraseña correcta. Alguien tiene esa contraseña y intenta adivinar el código. Se dispara con una sola ocurrencia. | Encuentra la cuenta en el registro de auditoría (`mfa_locked`, tras filas `mfa_failed` y `mfa_challenged`) y **restablece su contraseña**; no restablezcas primero su segundo factor, porque entregaría la cuenta a quien intenta adivinar el código. Las direcciones de origen están en los registros del ingress. Consulta los [bloqueos](../guides/two-factor-authentication.md#lockouts). |
| `MfaVerificationFailuresSustained` | warning | Durante quince minutos se han rechazado códigos incorrectos, repetidos o bloqueados a más de uno cada diez segundos. O bien muchas personas se equivocan al escribir en gran número (un problema de reloj en los nodos, o aplicaciones desincronizadas) o alguien usa contraseñas que ha obtenido. | Comprueba que los relojes de los nodos estén sincronizados y busca filas `mfa_failed` agrupadas por cuenta y los registros del ingress. |

## Puertas de seguridad que se apagaron solas {#safety-gates}

Algunos servicios llevan una puerta de seguridad que depende de otro servicio, y cada una arranca
**apagada**, con un único aviso al inicio, cuando falta su configuración. Es una concesión deliberada
de disponibilidad: el plano de dispositivos no debe depender de forma rígida de esos servicios.
También es invisible, porque el trabajo sigue fluyendo y nada da error mientras se reanuda aquello
que la puerta existe para impedir. Una instalación con el chart siempre aporta la configuración, así
que una puerta apagada indica una instalación mal configurada o editada a mano.

| Alerta | Severidad | Qué significa | Qué hacer |
| --- | --- | --- | --- |
| `SafetyGateDisabled` | warning | Durante 5 minutos, un servicio nombrado por la etiqueta `job` ha funcionado con la puerta nombrada por la etiqueta `gate` apagada. Basta una réplica que arrancó sin su configuración, porque ya está apagada para su parte del tráfico. Con `tenant_lifecycle` apagada, se admite trabajo de inquilinos eliminados. Con `presence` apagada, los comandos a dispositivos ausentes se publican y se descartan. Con `rule_validation` apagada, las reglas de detección que no compilan pueden publicarse y se omiten al cargarse. | El servicio registró un aviso al inicio nombrando lo que falta: el secreto del servicio, o la dirección del servicio que consulta la puerta. Restáuralo y reinicia el servicio. |

## Perfilar un servicio {#profiling}

Las métricas muestran cuánto trabajo hace un servicio y cuánto tarda. No muestran en qué se va el
tiempo dentro de él. Para eso, un servicio puede servir los perfiles del runtime de Go: un perfil
de CPU, los perfiles de heap y de asignaciones, un volcado de goroutines y una traza de ejecución.
Los perfiles se sirven en un listener propio del servicio, separado de su puerto HTTP.

### Por qué está desactivado

Los perfiles exponen el interior del servicio, incluidos nombres de funciones, pilas de llamadas y
dónde asigna memoria. Un perfil de CPU o una traza también consumen CPU mientras duran. El listener
es una herramienta de medición, no una fuente de monitoreo, así que permanece desactivado hasta que
lo actives para el servicio que quieras medir.

Cuando está activado, escucha por defecto en la dirección de loopback del pod, `127.0.0.1:6060`.
El listener nunca es un puerto del contenedor, un puerto del Service ni una ruta del ingress. No
tiene autenticación propia. Solo puede alcanzarlo quien tenga permiso del clúster para hacer
port-forward al pod, así que el acceso lo controlan los permisos del clúster, no DeviceChain.

### Activarlo

Se configura por servicio bajo `functionalAreas`. Solo se reinician los pods de ese servicio:

```yaml
functionalAreas:
  device-management:
    profiler:
      enabled: true
```

- **Instalación existente de Helm:** conserva el bloque junto con los demás valores al seguir
  [el procedimiento de actualización con Helm](./releases-and-upgrades.md#chart-only-upgrade).
- **Instalada con `dcctl`:** pon el bloque en un archivo de valores y pásalo con `--values`
  (`dcctl bootstrap` o `dcctl upgrade`). `dcctl` acepta `enabled`, `blockRate` y
  `mutexFraction` bajo `functionalAreas.<area>.profiler`; la `address` del listener no se puede
  ajustar así y se queda en el valor por defecto de loopback. `dcctl` registra los valores con la
  instancia, de modo que las actualizaciones posteriores los conservan hasta que los sustituyas
  con otro archivo `--values` o los borres con `--reset-values`. Desactiva el profiler al terminar
  la ejecución de la misma manera.

La configuración se rechaza al instalar si el servicio no está desplegado, porque no haría nada.
También se rechaza si la dirección usa un puerto que el pod del servicio ya sirve. Una vez en
marcha, el pod registra `Profiling listener is ON` con la dirección.

### Capturar un perfil

Reenvía un puerto local al pod y apunta a él las herramientas de Go. Necesitas una instalación de
Go en tu propia máquina; las imágenes de los servicios no la incluyen.

```bash
kubectl -n dci-<instance> port-forward deploy/device-management 6060:6060

# un perfil de CPU de 30 segundos, abierto en el navegador
go tool pprof -http=:8081 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30'

# el heap, guardado para abrirlo después
curl -o heap.pb.gz http://127.0.0.1:6060/debug/pprof/heap

# una traza de ejecución de 5 segundos
curl -o trace.out 'http://127.0.0.1:6060/debug/pprof/trace?seconds=5'
go tool trace trace.out
```

Un port-forward a un Deployment llega a **uno** de sus pods. Cuando un servicio ejecuta más de una
réplica, reenvía al pod que quieres por su nombre (`kubectl port-forward pod/<name> …`).

| Ruta bajo `/debug/pprof/` | Qué es |
| --- | --- |
| `profile?seconds=N` | Perfil de CPU, de 1 a 60 segundos (30 por defecto) |
| `trace?seconds=N` | Traza de ejecución, de 1 a 60 segundos (1 por defecto) |
| `heap` | Heap vivo, muestreado (`?gc=1` ejecuta antes una recolección) |
| `allocs` | Todas las asignaciones desde que arrancó el proceso, muestreadas |
| `goroutine` | La pila de cada goroutine (`?debug=2` para la forma de texto completa) |
| `threadcreate` | Pilas que crearon hilos del sistema operativo |

`?debug=1` devuelve un perfil instantáneo como texto en lugar del formato binario.

### Qué no sirve, y por qué

- **`block` y `mutex` responden 404 salvo que su muestreo esté activado.** Está desactivado por defecto, así que
  estarían siempre vacíos, y un perfil vacío se leería como "sin contención" cuando no se midió
  nada. Para una sesión de profiling, fija un `functionalAreas.<area>.profiler.blockRate` o
  `.mutexFraction` positivo junto con `profiler.enabled`, y se sirven.
- **Se rechaza un perfil de heap o de asignaciones sobre una ventana de tiempo (`?seconds=` en
  ellos).** Toma dos instantáneas y compáralas con `go tool pprof -base first.pb.gz second.pb.gz`.
- **`cmdline` y `symbol` no se sirven.** Los perfiles llevan sus propios símbolos.
- **Un perfil de CPU y una traza a la vez.** Una segunda petición de cualquiera de ellos responde
  409 hasta que termina la primera.
- **Un perfil en curso cuando el servicio se apaga se abandona**, para que el apagado no lo espere.
  Un perfil de CPU responde 503. A una traza se le corta la conexión, así que tu herramienta
  informa de un error en lugar de guardar una traza que parece completa.
- **Una descarga que deja de leerse se corta.** Un perfil debe llegarte en los 10 segundos
  siguientes al tiempo que pediste (`?seconds=` más 10). A un cliente que se detiene más tiempo,
  como un `kubectl port-forward` atascado o un `curl` suspendido, se le cierra la conexión, así
  que no puede mantener la traza en marcha. Al apagarse, se cierra cualquier conexión que siga
  abierta un segundo después de que el listener empiece a detenerse.
- **Cada perfil se sirve en una conexión propia.** La respuesta cierra su conexión, así que una
  herramienta que reutiliza conexiones abre una nueva para la siguiente petición.

### Otra dirección

`profiler.address` fija dónde escucha el listener. Debe ser una dirección IP y un puerto, por
ejemplo `0.0.0.0:6060` para un perfilador que recoge datos desde otros pods. El servicio se niega a
arrancar con un nombre de host, sin puerto o con su propio puerto 8080 o 8083.

:::warning Cualquier dirección que no sea loopback queda abierta a la red del clúster
El listener no tiene autenticación, y el chart no genera ninguna network policy que limite quién
puede conectarse a un servicio. Así que en una dirección que no sea loopback, cualquier cosa que
alcance la IP del pod puede leer sus perfiles, salvo que añadas tu propia network policy de
entrada. El servicio registra un aviso cuando arranca en una dirección así.
:::

### Desactivarlo

Pon `enabled: false` o quita el bloque, y actualiza la release igual que al activarlo. Solo se
reinician los pods de ese servicio.

## Relacionado

- **[Arrancar una instancia](./bootstrap.md#install)** — `dcctl install`, el comando que
  despliega la pila de monitoreo, y sus indicadores (flags).
- **[Despliegue y operador](./kubernetes-operator.md)** — cómo el chart genera
  las cargas de trabajo por servicio con sus sondas de salud.

:::tip Pruébalo

**Tu primer dispositivo en unos 30 minutos.** Instala DeviceChain en local, conecta un dispositivo simulado y observa cómo llega su telemetría. [Empezar el inicio rápido →](../quickstart/first-device.md)

:::

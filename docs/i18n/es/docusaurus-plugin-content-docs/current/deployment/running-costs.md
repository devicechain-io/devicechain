---
title: Cuánto cuesta operarlo
---

# Cuánto cuesta operarlo {#running-costs}

DeviceChain tiene licencia Apache 2.0, así que no hay cuota de licencia. Pagas las máquinas, los
discos y los servicios en los que funciona. Esta página da la CPU, la memoria y el disco que reclama
una instalación, y qué los hace crecer. No da precios, porque los tuyos dependen de tu proveedor y tu
región.

## Calcula tu propia cifra {#your-own-figure}

Toma los tamaños de abajo y multiplícalos por los precios de tu proveedor:

```text
monthly cost = (nodes × price per node-hour × hours in a month)
             + (GiB of volumes × price per GiB-month)
             + load balancer, network traffic, cluster fee and object storage
             + any paid service you connect, such as an AI model provider
```

Las peticiones de CPU y memoria deciden cuántos nodos necesitas. Un nodo también ejecuta el propio
Kubernetes, así que deja margen sobre los totales de abajo.

## Una prueba en una sola máquina {#trial}

Una instalación local [compacta](./bootstrap.md#--compact) es la forma más pequeña. Las cifras son
para el perfil `default` sin `--ha`.

| Qué | Cifra |
| --- | --- |
| Memoria asignada a Docker | 8 GiB o más |
| CPU | Al menos 2 |
| Disco libre | 40 GiB, para imágenes y volúmenes |
| CPU solicitada por las partes que se listan abajo | Alrededor de 0,7 |
| Memoria solicitada por las partes que se listan abajo | Alrededor de 1,5 GiB |

Una petición (request) es lo que el planificador reserva, no lo que usa un proceso. El modo compacto
baja las peticiones de los servicios de la plataforma y del broker de mensajes a 25m de CPU y 64Mi de
memoria cada uno, y deja sus límites como están. No instala monitorización ni copias de seguridad de
las bases de datos.

En una instancia local compacta en marcha de la versión 2.2.0, `kubectl describe node` mostró estas
mismas peticiones. El nodo entero, con el propio Kubernetes, pedía unas 1,6 CPU y 1,75 GiB.

## Una instancia estándar {#standard}

Es una instancia con el perfil `default`, sin `--compact` ni `--ha`. `dcctl` pide unas 6,4 CPU para
ella y avisa por debajo de 8 GiB de memoria.

| Parte | Petición de CPU | Petición de memoria |
| --- | --- | --- |
| Diez servicios de la plataforma y la consola | 4,2 | 1,3 GiB |
| Broker de mensajes | 0,5 | 768 MiB |
| Base de datos de eventos y su sidecar de copias | 0,15 | 384 MiB |
| **Cada instancia** | **4,9** | **2,4 GiB** |
| Base de datos relacional y su sidecar de copias | 0,15 | 384 MiB |
| Operador de bases de datos | 0,1 | 128 MiB |
| Almacén de objetos para copias | 0,05 | 512 MiB |
| Controlador de ingress | 0,05 | 64 MiB |
| Operador de DeviceChain | 0,02 | 64 MiB |
| Monitorización: Prometheus, Grafana y Alertmanager | 0,35 | 1.000 MiB |
| **Compartido por el clúster** | **0,7** | **2,1 GiB** |
| **Total con una instancia** | **5,6** | **4,5 GiB** |

Los totales no incluyen la gestión de certificados, el plugin de copias de la base de datos, los demás
componentes de monitorización ni el propio Kubernetes, cuyas peticiones DeviceChain no fija. En un
clúster local la monitorización pide menos.

### Cómo se obtienen estos totales {#derivation}

Las cifras son las peticiones del chart y de la configuración de OpenTofu, sumadas.

- Cada servicio de la plataforma pide 100m de CPU y 128Mi de memoria, salvo estas peticiones de CPU:
  `device-management` 450m, `event-management` 900m, `device-state` 950m, `event-sources` 1,
  `event-processing` 400m. La consola pide 25m y 32Mi. Consulta
  [Dimensionamiento de servicios](./bootstrap.md#service-sizing).
- El broker pide 500m y 768Mi. Cada instancia de base de datos pide 100m y 256Mi, y su sidecar de
  copias 50m y 128Mi.
- Las partes compartidas piden: operador de bases de datos 100m y 128Mi, almacén de objetos 50m y
  512Mi, ingress 50m y 64Mi, operador de DeviceChain 20m y 64Mi, Prometheus 250m y 750Mi, Grafana 50m
  y 150Mi, Alertmanager 50m y 100Mi.

Los límites son más altos que las peticiones. Los servicios de la plataforma y la consola pueden usar
juntos 3,3 GiB de memoria antes de llegar a sus límites, y el broker hasta 4 GiB.

## Disco {#disk}

Volúmenes reclamados para una instancia en un clúster que no es local:

| Forma | Clúster | Cada instancia | Total con una instancia |
| --- | --- | --- | --- |
| Compacta sin TLS (sin copias) | 2 GiB | 7 GiB | 9 GiB |
| Estándar | 188 GiB | 48 GiB | 236 GiB |
| `--ha` | 204 GiB | 144 GiB | 348 GiB |

De los 188 GiB del clúster estándar, 160 GiB son el almacén de copias. No se reclama si envías las
copias a un almacenamiento de objetos tuyo con `--backup-credentials-file`; en ese caso pagas ese
almacenamiento. En un clúster local de kind, los volúmenes usan el disco de tu máquina y no están
limitados a estos tamaños. Una instancia local reclama además un volumen de 5 GiB para los archivos
subidos, así que una compacta reclama 14 GiB en total.

## Alta disponibilidad {#high-availability}

`--ha` necesita al menos tres nodos. Ejecuta tres servidores de broker, tres instancias de cada base
de datos, dos pods de `event-management` y dos réplicas del ingress y del operador de bases de datos.
Contada igual que arriba, una instancia pide unas 8,2 CPU y 7,8 GiB, y reclama 348 GiB de disco.

## Qué lo hace crecer {#what-grows}

### Mensajes por segundo {#message-rate}

Más eventos necesitan más CPU, sobre todo para los servicios que los reciben, resuelven y guardan, y
para el broker. Estas son las mediciones publicadas en Google Kubernetes Engine. Cada una es de una
sola configuración, no una garantía.

| Eventos por segundo | Máquinas | Notas |
| --- | --- | --- |
| Unos 6.000 | 3 × `t2d-standard-4` para servicios y 3 × `n2d-standard-4` para bases de datos (24 vCPU) | `--ha`, tráfico mixto HTTP y MQTT con reglas de detección, candidata de la versión v1.0.0 |
| 12.000 | 2 × `t2d-standard-8` para servicios, 2 × `n2d-standard-8` para bases de datos y 1 × `t2d-standard-8` para el broker (40 vCPU) | [`perf-12k`](./sizing.md#perf-12k), sin `--ha`, con sobres de eventos activados |
| 16.000 | Las mismas máquinas | Se sostuvo con un tiempo de confirmación por encima de su objetivo. Los ajustes de [`perf-16k`](./sizing.md#perf-16k) no se han ejecutado tal como están escritos |

Consulta [Rendimiento medido](./bootstrap.md#measured-throughput) y
[Elegir un tamaño](./sizing.md) para las condiciones de cada ejecución.

### Retención {#retention}

El almacén de eventos crece con los eventos que conservas. Calcula 756 bytes por cada evento guardado
con su fila de medición, antes de comprimir. Por defecto `lifecycle.retentionDays` es `0`, lo que
conserva los datos para siempre.

| Eventos por segundo | Por día | Por 30 días |
| --- | --- | --- |
| 1 | 65 MB | 2,0 GB |
| 10 | 650 MB | 20 GB |
| 100 | 6,5 GB | 196 GB |
| 1.000 | 65 GB | 1,96 TB |
| 10.000 | 653 GB | 19,6 TB |

Los eventos por segundo son el número de dispositivos dividido entre los segundos que separan sus
mensajes. Los datos se comprimen a los siete días, en una proporción que depende de tus datos, así que
los días posteriores ocupan menos. El volumen por defecto de 32 GiB, dejando libre una cuarta parte,
aguanta unos cuatro días a 100 eventos por segundo, así que se llena antes de que se comprima nada.
[Dimensiona el volumen](./tuning-an-instance.md#event-store-sizing) o fija un periodo de retención.

El almacén de copias también crece. En un benchmark de una versión, el archivo de registros del
almacén de eventos ocupó unos 0,47 KB por evento guardado; la parte de la base de datos relacional no
se midió. Añade unos 160 GiB de almacén de copias por cada instancia adicional que ingiera de forma
continua. Consulta [Tamaño del almacén de copias](./bootstrap.md#backup-store-size).

### Número de dispositivos {#devices}

`device-management` mantiene la flota en memoria. Su límite por defecto de 768Mi aguanta unos 20.000
dispositivos. Para 60.000 dispositivos con tokens de acceso, la
[guía de memoria](./bootstrap.md#service-sizing) fija el límite en 1.7Gi.

### Partes opcionales {#optional-parts}

- El perfil `full` añade inferencia de IA, conectores salientes, MCP, ingesta de Sparkplug B, ingesta
  de LwM2M y `automation`. Cada uno pide 100m de CPU y 128Mi de memoria, unas 0,6 CPU y 768 MiB en
  total. Los clústeres compactos rechazan el perfil `full`.
- Los perfiles `telemetry` e `ingest-only` ejecutan menos servicios.
- `--no-monitoring` quita la monitorización y su volumen de Prometheus de 20 GiB.
- El borrador con IA llama a un proveedor de modelos que registras tú. Ese proveedor te factura.

## Lo que no se sabe {#not-known}

- Cuánta CPU y memoria usa de verdad una instalación en reposo. Las tablas dan peticiones.
- El coste de `--ha` con los tamaños `perf`, que no se ha medido.
- Los tamaños para nubes distintas de Google Kubernetes Engine.
- Cuánto se comprimen tus datos.

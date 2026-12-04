---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: Listener MQTT 5 en vista previa
---

# Listener MQTT 5 en vista previa

DeviceChain v1.13 ofrece MQTT 5 como vista previa opcional, con su propio Service y puerto. La vista previa está desactivada de forma predeterminada. Los dispositivos MQTT 3.1.1 pueden seguir usando la puerta de enlace de NATS en su punto de conexión habitual, y esa puerta de enlace no cambia cuando la vista previa está activada.

## Habilitar el listener

En esta versión, el chart sigue exigiendo el almacén MQTT de la puerta de enlace en modo de rechazo seguro, así que actívalo con `--mqtt-fail-closed` durante la instalación o actualización. La vista previa no guarda en él sus publicaciones ascendentes. Añade lo siguiente al archivo de valores de la instancia y conserva los demás ajustes.

```yaml
mqtt5Preview:
  enabled: true
```

Pasa el archivo mediante `--values preview-values.yaml` a `dcctl bootstrap <provider> <instance>` para una instancia nueva o a `dcctl upgrade <provider> <instance>` para una en ejecución. La actualización debe aplicar la configuración del broker. dcctl aprovisiona la credencial propia del listener, los permisos del broker para las colas que se describen más abajo y la suscripción de autorización en device-management.

El Service se llama `dc-mqtt5-frontend` y está en el espacio de nombres de la instancia. El puerto interno es **1884** sin TLS y **8884** con TLS. Para exponer el listener fuera del clúster, crea un Secret de TLS de Kubernetes en el espacio de nombres de la instancia con la cadena de certificados y la clave privada del nombre de host al que se conectarán los dispositivos. Define `mqtt5Preview.exposure: loadbalancer` y asigna el nombre del Secret a `mqtt5Preview.tlsSecretName`. El Service público se llama `dc-mqtt5-frontend-public`. Su puerto **8884** solo dirige tráfico a pods con TLS, incluso durante un cambio de exposición. El listener público también requiere TLS con verificación de certificados para conectarse al broker. Configura los clientes para que verifiquen el certificado y el nombre de host. También puedes indicar el Secret para habilitar TLS en el Service interno.

## Cómo se confirma una publicación ascendente de QoS 1

El listener envía un PUBACK de éxito para una publicación ascendente de QoS 1 solo después de que el broker la haya guardado en una de las tres colas de la vista previa: eventos de dispositivos (incluidos los eventos de hijos de una puerta de enlace y las cargas sin procesar), respuestas a comandos e informes de dispositivos. Una publicación guardada permanece en su cola hasta que un proceso de event-sources la escribe en el flujo de la plataforma que le corresponde o registra una decisión definitiva sobre ella, por ejemplo, una carga que ningún decodificador puede leer. Eliminar o volver a crear el lector de un proceso no elimina una publicación guardada. La entrega termina en ese flujo de la plataforma, donde continúa el procesamiento habitual.

La entrega es **al menos una vez**. Un dispositivo puede guardar dos veces la misma publicación si reenvía una cuyo PUBACK nunca recibió, y un proceso puede volver a escribir un registro si se detiene entre la escritura y su confirmación. El flujo de la plataforma descarta una escritura repetida dentro de su ventana de duplicados. Fuera de esa ventana, el registro puede procesarse dos veces.

Lo que protege una publicación "guardada" depende de la replicación del broker, que las colas de la vista previa comparten con los flujos de la plataforma:

- **Tres servidores de broker (replicación 3).** Una cola confirma una publicación solo después de que la mayoría de los servidores la tenga. Perder un servidor no pierde ninguna publicación confirmada.
- **Un servidor de broker (replicación 1).** La publicación está en el volumen de ese servidor. Un reinicio del pod que conserva su volumen no pierde nada. El broker escribe en disco a intervalos, así que una caída del propio nodo, como un corte de energía, puede perder las publicaciones confirmadas justo antes. Es el mismo criterio que el de cualquier otro flujo de la plataforma en un broker de un solo servidor.

Cuando el listener no puede saber si una publicación se guardó, no envía PUBACK. Ocurre, por ejemplo, cuando se pierde la respuesta del broker o no procede de la cola esperada. El listener envía en orden los PUBACK que ya tiene y cierra la conexión. Conserva toda publicación de QoS 1 cuyo PUBACK no hayas recibido y reenvíala después de reconectarte.

## Tamaño de las colas y almacenamiento del broker

Cada una de las tres colas guarda como máximo `mqtt5Preview.queues.maxBytes` bytes (64 MiB de forma predeterminada) y `mqtt5Preview.queues.maxMessages` registros (100 000 de forma predeterminada).

```yaml
mqtt5Preview:
  enabled: true
  queues:
    maxBytes: 134217728
    maxMessages: 200000
```

dcctl reserva tres veces `maxBytes` de almacenamiento de JetStream en cada servidor de broker, junto a los flujos de la plataforma. Si el volumen del broker no puede contener ambos, dcctl rechaza la instalación o la actualización antes de cambiar nada e indica el ajuste que hay que modificar. Un límite mayor se aplica a las colas existentes. Uno menor no, porque una cola guarda publicaciones que los dispositivos ya recibieron como guardadas. Para reducir una cola, vacíala primero como se describe más abajo.

Cuando una cola se llena, por ejemplo durante una interrupción prolongada del flujo de la plataforma que hay detrás, las nuevas publicaciones de QoS 1 para esa cola se rechazan con PUBACK `0x97` (cuota superada). El endpoint de disponibilidad del listener devuelve HTTP 503 y las conexiones nuevas se rechazan con CONNACK `0x88` (servidor no disponible) hasta que vuelva a haber espacio para al menos una publicación en cada cola. Las conexiones establecidas siguen abiertas.

## Deshabilitar la vista previa

Para desactivar el listener cuando sus colas aún pueden contener publicaciones, deshabilítalo con `drain` activado y ejecuta un `dcctl upgrade` completo:

```yaml
mqtt5Preview:
  enabled: false
  drain: true
```

Se eliminan el listener y su credencial del broker. Los procesos de event-sources siguen entregando lo que contienen las colas. Nunca crean una cola y nunca dejan listo un listener. El indicador `devicechain_event_sources_mqtt5_preview_queue_backlog` muestra las publicaciones que aún contiene cada cola. Cuando vale `0` en todas las colas, event-sources registra que las colas están vacías. Después, quita `drain` y ejecuta otra actualización.

Si deshabilitas la vista previa sin `drain`, las publicaciones que quedan en las colas permanecen allí. Se entregan cuando vuelves a habilitar la vista previa o activas `drain`.

## Actualizaciones

El listener acepta conexiones solo mientras respondan por cada cola procesos de event-sources que entiendan las colas de la vista previa, con el mismo ajuste de cargas sin procesar que el listener. Por eso, durante una actualización progresiva, el listener sigue sin estar listo hasta que se ejecuten pods actualizados de event-sources. Los pods de la versión anterior arrancan con normalidad con la configuración nueva. Los límites de las colas y el ajuste `drain` llegan a event-sources como variables de entorno, no como claves de la configuración de la instancia.

## Compatibilidad con el protocolo

Conéctate con un token de acceso existente o con el usuario y la contraseña de MQTT, y usa el ID de cliente asignado al dispositivo. El listener verifica que cada publicación y suscripción esté autorizada. Admite QoS 0 y 1, mensajes descendentes en tiempo real, filtros con comodines dentro de los permisos, No Local e identificadores de suscripción. Respeta los valores Receive Maximum del cliente para las entregas de QoS 1 y Maximum Packet Size. Al enrutar mensajes, reenvía Response Topic, Correlation Data, User Properties, Content Type y Payload Format Indicator.

| Solicitud o condición | Resultado |
| --- | --- |
| Credencial incorrecta, ID de cliente que no coincide o autenticación de dispositivo X.509 | CONNACK `0x87` (no autorizado) |
| ID de cliente vacío | CONNACK `0x85` (ID de cliente no válido) |
| Servicio de autorización no disponible, una cola de la vista previa sin espacio o ningún proceso de event-sources listo | CONNACK `0x88` (servidor no disponible) |
| Se alcanzó el límite de sufijos de sesión del dispositivo o el límite de conexiones de su inquilino | CONNACK `0x97` (cuota superada) |
| Mensaje de última voluntad (Will) | CONNACK `0x83` (error específico de la implementación) |
| Autenticación mejorada | CONNACK o DISCONNECT `0x8C` (método de autenticación no válido) |
| Solicitud de sesión persistente | CONNACK fija Session Expiry Interval a cero. Session Present siempre es falso. |
| PUBLISH con QoS 2, PUBLISH con retención o alias de tema | DISCONNECT `0x9B`, `0x9A` o `0x94`, respectivamente |
| Publicación fuera de los permisos o nombre de tema no válido | PUBACK en QoS 1 o DISCONNECT en QoS 0 con `0x87` o `0x90`, respectivamente |
| Suscripción compartida, filtro fuera de los permisos o filtro no válido | SUBACK por filtro `0x9E`, `0x87` o `0x8F`, respectivamente |
| Publicación ascendente de QoS 1 rechazada porque su cola está llena, el broker no tiene almacenamiento o se superan los límites del inquilino | PUBACK `0x97` (cuota superada). La publicación no se guardó. La conexión sigue abierta. Reenvía la publicación más tarde. |
| Publicación ascendente de QoS 1 cuyo guardado el listener no puede confirmar | Ningún PUBACK para ella ni para las publicaciones enviadas después. El listener envía los PUBACK que ya tiene y cierra la conexión. Reenvía las publicaciones sin confirmar después de reconectarte. |
| Paquete que supera el Maximum Packet Size o el Receive Maximum del listener | DISCONNECT `0x95` (paquete demasiado grande) o `0x93` (máximo de recepción superado), respectivamente |
| CONNECT de MQTT 3.1.1 enviado a este listener | Código de retorno CONNACK de MQTT 3.1.1 `0x01` (versión del protocolo no aceptada) |
| Caducidad de la autorización de conexión o apagado del servidor | DISCONNECT `0xA0` o `0x8B`, respectivamente |

El listener anuncia QoS 1 como máximo y concede hasta QoS 1 en las suscripciones autorizadas. Los mensajes descendentes se entregan en tiempo real y cada conexión empieza sin suscripciones. La autenticación de dispositivos con X.509 sigue disponible en la puerta de enlace MQTT 3.1.1.

La vista previa ejecuta un listener activo por instancia. Cuando se reemplaza un pod, el sucesor puede esperar a que caduque el arrendamiento del broker antes de aceptar conexiones. Para estar listo, el listener necesita el servicio de autorización, las tres colas de la vista previa con espacio para al menos una publicación y procesos de event-sources operativos para cada cola. También limita los sockets sin autenticar, el tiempo para enviar CONNECT, las conexiones nuevas por IP de origen y, por inquilino, los sockets, las suscripciones, la tasa de publicación y los bytes en tránsito.

Las publicaciones ascendentes de QoS 0 se entregan según disponibilidad y carecen de confirmación duradera. El listener las descarta si el broker no está disponible o se agota el presupuesto del inquilino. Las rutas ascendentes incluyen eventos de dispositivos y de hijos asignados a una puerta de enlace, respuestas a comandos e informes de dispositivos. Las cargas sin procesar requieren `--mqtt-device-uplinks`. Las rutas descendentes en tiempo real incluyen los comandos, el estado deseado y los avisos y confirmaciones de aceptación de las puertas de enlace.

Los cambios y las revocaciones de credenciales cierran las sesiones correspondientes de la vista previa. Si una réplica no confirma el cierre, la plataforma informa que la revocación está pendiente de confirmación y vuelve a intentarlo. Una conexión con el mismo ID de cliente toma el control de la sesión actual de la vista previa. El índice compartido de sesiones también aplica el límite de sufijos por dispositivo. Los ID de cliente base autenticados participan en la reconciliación de presencia y en la reactivación de la entrega de comandos.

Los clientes deben confirmar las entregas de QoS 1 en cinco segundos. El listener cierra la conexión si no recibe la confirmación y cuenta las entregas pendientes y en cola que descarta en `devicechain_mqtt5_downlink_ack_dropped_total`. También cuenta la saturación de colas y los errores de consumidores lentos de NATS. Las aplicaciones deben reenviar las entregas en tiempo real que sigan necesitando después de reconectarse.

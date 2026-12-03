---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: Listener MQTT 5 en vista previa
---

# Listener MQTT 5 en vista previa

DeviceChain v1.12 ofrece MQTT 5 como vista previa opcional, con su propio Service y puerto. Los dispositivos MQTT 3.1.1 pueden seguir usando la puerta de enlace de NATS en su punto de conexión habitual.

## Habilitar el listener

Activa el almacén MQTT de la puerta de enlace en modo de rechazo seguro con `--mqtt-fail-closed` durante la instalación o actualización. La vista previa usa ese almacén y los lectores de event-sources. Añade lo siguiente al archivo de valores de la instancia y conserva los demás ajustes.

```yaml
mqtt5Preview:
  enabled: true
```

Pasa el archivo mediante `--values preview-values.yaml` a `dcctl bootstrap <provider> <instance>` para una instancia nueva o a `dcctl upgrade <provider> <instance>` para una en ejecución. La actualización debe aplicar la configuración del broker. dcctl aprovisiona la credencial propia del listener y añade la suscripción de autorización en device-management.

El Service se llama `dc-mqtt5-frontend` y está en el espacio de nombres de la instancia. El puerto interno es **1884** sin TLS y **8884** con TLS. Para exponer el listener fuera del clúster, crea un Secret de TLS de Kubernetes en el espacio de nombres de la instancia con la cadena de certificados y la clave privada del nombre de host al que se conectarán los dispositivos. Define `mqtt5Preview.exposure: loadbalancer` y asigna el nombre del Secret a `mqtt5Preview.tlsSecretName`. El Service público se llama `dc-mqtt5-frontend-public`. Su puerto **8884** solo dirige tráfico a pods con TLS, incluso durante un cambio de exposición. El listener público también requiere TLS con verificación de certificados para conectarse al broker. Configura los clientes para que verifiquen el certificado y el nombre de host. También puedes indicar el Secret para habilitar TLS en el Service interno.

Para deshabilitar la vista previa, establece `mqtt5Preview.enabled: false` en los valores de la instancia y ejecuta un `dcctl upgrade` completo.

## Compatibilidad con el protocolo

Conéctate con un token de acceso existente o con el usuario y la contraseña de MQTT, y usa el ID de cliente asignado al dispositivo. El listener verifica que cada publicación y suscripción esté autorizada. Admite QoS 0 y 1, mensajes descendentes en tiempo real, filtros con comodines dentro de los permisos, No Local e identificadores de suscripción. Respeta los valores Receive Maximum del cliente para las entregas de QoS 1 y Maximum Packet Size. Al enrutar mensajes, reenvía Response Topic, Correlation Data, User Properties, Content Type y Payload Format Indicator. El listener envía un PUBACK de éxito para una publicación ascendente de QoS 1 después de que el flujo la confirme.

| Solicitud o condición | Resultado |
| --- | --- |
| Credencial incorrecta, ID de cliente que no coincide o autenticación de dispositivo X.509 | CONNACK `0x87` (no autorizado) |
| ID de cliente vacío | CONNACK `0x85` (ID de cliente no válido) |
| Servicio de autorización no disponible | CONNACK `0x88` (servidor no disponible) |
| Mensaje de última voluntad (Will) | CONNACK `0x83` (error específico de la implementación) |
| Autenticación mejorada | CONNACK o DISCONNECT `0x8C` (método de autenticación no válido) |
| Solicitud de sesión persistente | CONNACK fija Session Expiry Interval a cero. Session Present siempre es falso. |
| PUBLISH con QoS 2, PUBLISH con retención o alias de tema | DISCONNECT `0x9B`, `0x9A` o `0x94`, respectivamente |
| Publicación fuera de los permisos o nombre de tema no válido | PUBACK en QoS 1 o DISCONNECT en QoS 0 con `0x87` o `0x90`, respectivamente |
| Suscripción compartida, filtro fuera de los permisos o filtro no válido | SUBACK por filtro `0x9E`, `0x87` o `0x8F`, respectivamente |
| Publicación ascendente de QoS 1 rechazada por un almacén lleno o no disponible, o por superar los límites del inquilino | El listener cierra la conexión con los paquetes afectados sin confirmar. Consérvalos y reenvíalos al volver a conectarte. |
| Paquete que supera el Maximum Packet Size o el Receive Maximum del listener | DISCONNECT `0x95` (paquete demasiado grande) o `0x93` (máximo de recepción superado), respectivamente |
| CONNECT de MQTT 3.1.1 enviado a este listener | Código de retorno CONNACK de MQTT 3.1.1 `0x01` (versión del protocolo no aceptada) |
| Caducidad de la autorización de conexión o apagado del servidor | DISCONNECT `0xA0` o `0x8B`, respectivamente |

El listener anuncia QoS 1 como máximo y concede hasta QoS 1 en las suscripciones autorizadas. Los mensajes descendentes se entregan en tiempo real y cada conexión empieza sin suscripciones. La autenticación de dispositivos con X.509 sigue disponible en la puerta de enlace MQTT 3.1.1.

La vista previa ejecuta un listener activo por instancia. Cuando se reemplaza un pod, el sucesor puede esperar a que caduque el arrendamiento del broker antes de aceptar conexiones. Para estar listo, el listener necesita que respondan el servicio de autorización, el flujo en modo de rechazo seguro y sus consumidores duraderos. También limita los sockets sin autenticar, el tiempo para enviar CONNECT, las conexiones nuevas por IP de origen y, por inquilino, los sockets, las suscripciones, la tasa de publicación y los bytes en tránsito.

Las publicaciones ascendentes de QoS 0 se entregan según disponibilidad y carecen de confirmación duradera. El listener las descarta si el broker no está disponible o se agota el presupuesto del inquilino. Las rutas ascendentes incluyen eventos de dispositivos y de hijos asignados a una puerta de enlace, respuestas a comandos e informes de dispositivos. Las cargas sin procesar requieren `--mqtt-device-uplinks`. Las rutas descendentes en tiempo real incluyen los comandos, el estado deseado y los avisos y confirmaciones de aceptación de las puertas de enlace.

Los cambios y las revocaciones de credenciales cierran las sesiones correspondientes de la vista previa. Si una réplica no confirma el cierre, la plataforma informa que la revocación está pendiente de confirmación y vuelve a intentarlo. Una conexión con el mismo ID de cliente toma el control de la sesión actual de la vista previa. El índice compartido de sesiones también aplica el límite de sufijos por dispositivo. Los ID de cliente base autenticados participan en la reconciliación de presencia y en la reactivación de la entrega de comandos.

Los clientes deben confirmar las entregas de QoS 1 en cinco segundos. El listener cierra la conexión si no recibe la confirmación y cuenta las entregas pendientes y en cola que descarta en `devicechain_mqtt5_downlink_ack_dropped_total`. También cuenta la saturación de colas y los errores de consumidores lentos de NATS. Las aplicaciones deben reenviar las entregas en tiempo real que sigan necesitando después de reconectarse.

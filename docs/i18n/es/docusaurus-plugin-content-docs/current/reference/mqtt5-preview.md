---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: Listener MQTT 5 en vista previa
---

# Listener MQTT 5 en vista previa

DeviceChain v1.12 ofrece MQTT 5 como vista previa opcional, con su propio Service y puerto. Los dispositivos MQTT 3.1.1 pueden seguir usando la puerta de enlace de NATS en su punto de conexión habitual.

## Habilitar el listener

Añade lo siguiente al archivo de valores de la instancia y conserva los demás ajustes que ya utilices.

```yaml
mqtt5Preview:
  enabled: true
```

Pasa el archivo mediante `--values preview-values.yaml` a `dcctl bootstrap <provider> <instance>` para una instancia nueva o a `dcctl upgrade <provider> <instance>` para una en ejecución. La actualización debe aplicar la configuración del broker. dcctl aprovisiona la credencial propia del listener y añade la suscripción de autorización en device-management.

El Service se llama `dc-mqtt5-frontend` y está en el espacio de nombres de la instancia. El puerto interno es **1884** sin TLS y **8884** con TLS. Para exponer el listener fuera del clúster, crea un Secret de TLS de Kubernetes en el espacio de nombres de la instancia con la cadena de certificados y la clave privada del nombre de host al que se conectarán los dispositivos. Define `mqtt5Preview.exposure: loadbalancer` y asigna el nombre del Secret a `mqtt5Preview.tlsSecretName`. El listener termina TLS en el puerto **8884**. Configura los clientes para que verifiquen el certificado y el nombre de host. También puedes indicar el Secret para habilitar TLS en el Service interno.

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
| Publicación ascendente de QoS 1 rechazada por un flujo lleno o sin confirmación del flujo por otro motivo | PUBACK `0x97` (cuota excedida) o `0x80` (error no especificado), respectivamente |
| Paquete que supera el Maximum Packet Size o el Receive Maximum del listener | DISCONNECT `0x95` (paquete demasiado grande) o `0x93` (máximo de recepción superado), respectivamente |
| CONNECT de MQTT 3.1.1 enviado a este listener | Código de retorno CONNACK de MQTT 3.1.1 `0x01` (versión del protocolo no aceptada) |
| Caducidad de la autorización de conexión o apagado del servidor | DISCONNECT `0xA0` o `0x8B`, respectivamente |

El listener anuncia QoS 1 como máximo y concede hasta QoS 1 en las suscripciones autorizadas. Los mensajes descendentes se entregan en tiempo real y cada conexión empieza sin suscripciones. La autenticación de dispositivos con X.509 sigue disponible en la puerta de enlace MQTT 3.1.1.

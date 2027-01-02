---
sidebar_position: 4.5
title: SDK de Python para dispositivos
---

# SDK de Python para dispositivos {#python-device-sdk}

:::note Esta función está en versión preliminar
La API del SDK de Python puede cambiar en una versión menor y no está cubierta por la política de versiones.
:::

Usa Python 3.10 o posterior para enviar eventos y responder a comandos desde un dispositivo por MQTT 3.1.1 con TLS.
A partir de la v2.3, instala el SDK desde PyPI. El paquete incluye información de tipos e instala `paho-mqtt`.

```sh
python -m pip install devicechain-device
```

pip solo instala una versión candidata si añades `--pre`. Para instalar desde el código fuente:

```sh
git clone https://github.com/devicechain-io/devicechain.git
python -m pip install ./devicechain/sdks/python
```

## Qué se ha comprobado {#checked}

El SDK se ejecutó contra una instancia predeterminada de DeviceChain v2.2.0 con Python 3.10 y 3.15, una vez
con un token de acceso y otra con un certificado X.509. En cada ejecución se guardó un evento y se completó
un comando con su respuesta, y cada conexión se restableció sola después de eliminar el pod del broker.
Con un token de acceso erróneo o una entidad de certificación errónea no hubo conexión.

## Conexión y envío de eventos {#connect}

Usa un dispositivo de prueba con el canal de comandos `PUBLISH`. Asigna a `DEVICECHAIN_MQTT_HOST`
el nombre de host del certificado del broker y a `DEVICECHAIN_ACCESS_TOKEN` el token de acceso del dispositivo.
Si usas una entidad de certificación privada, indica la ruta de su archivo PEM en `DEVICECHAIN_CA_FILE`.
Sustituye `inst`, `acme` y `sensor-001` por el identificador de tu instancia, el tenant y el token del dispositivo.

Este ejemplo envía tres eventos de prueba, incluida una alerta, y atiende comandos durante un minuto.

```python
import os
from threading import Event

from devicechain import Alert, Command, DeviceClient, Location, Measurements, Outcome


def handle(command: Command) -> Outcome:
    if command.name == "ping":
        return Outcome(True, payload={"status": "online"})
    return Outcome(False, error="unsupported command")


with DeviceClient(
    os.environ["DEVICECHAIN_MQTT_HOST"], "inst", "acme", "sensor-001",
    access_token=os.environ["DEVICECHAIN_ACCESS_TOKEN"],
    ca_file=os.getenv("DEVICECHAIN_CA_FILE"),
    on_command=handle,
) as device:
    device.publish_event(Measurements({"temperature": 21.5}))
    device.publish_event(Location(33.749, -84.388, speed=0))
    device.publish_event(Alert("overheat", level=3, message="hot", source="s1"))
    Event().wait(60)
```

El puerto predeterminado del SDK es `1883`; el Gateway y el LoadBalancer del chart de Helm exponen
MQTT con TLS en `8883`, así que pasa `port=8883` al conectar a través de ellos. El SDK verifica el nombre de host y usa las raíces de confianza
del sistema salvo que indiques `ca_file`. Para un [dispositivo con certificado](../guides/device-x509.md),
sustituye `access_token=...` por `cert_file="device.pem", key_file="device-key.pem"`.
Usa `key_password` si la clave está cifrada.

El identificador de cliente es `instance:tenant:device`. Una segunda conexión con el mismo identificador
desconecta la primera. Para mantener ambas, asigna a la segunda un `discriminator` estable, como `"rx"`.
Todos los clientes de un dispositivo se suscriben al mismo tema de comandos, por lo que un envío puede ejecutar
los manejadores de ambos. Usa el segundo cliente solo para publicar, o haz idempotentes los manejadores.
El SDK envía las credenciales solo al conectarse.

## Entrega de eventos {#events}

`publish_event` acepta `Measurements`, `Location`, `Alert` o `NewRelationship`.
Por ejemplo, `device.publish_event(NewRelationship("member", "group", "building-7-sensors"))`
solicita la incorporación a un grupo existente. El SDK codifica las mediciones y las coordenadas como
cadenas y los niveles de alerta como enteros. Consulta los [campos y límites](./device-protocol.md#device-event).

Cuando `publish_event` termina correctamente, el broker ha confirmado la publicación con QoS 1.
La ingesta aún puede fallar. El SDK genera un `altId` único y una marca de tiempo UTC de forma predeterminada.
Si tu aplicación reintenta el envío, usa los mismos valores de `alt_id` y `occurred_time` con zona horaria
desde el primer intento para que la plataforma detecte duplicados.

La plataforma rechaza una lectura fechada más de 366 días antes de recibirla, cuando el broker ya ha confirmado
la publicación. Por eso `publish_event` lanza `ValueError` si `occurred_time` supera `MAX_EVENT_AGE`
(366 días menos una hora). Vacía las colas sin conexión y las cargas retroactivas antes de ese límite.

## Comandos y reconexión {#commands}

Tanto `connect()` como la entrada en el contexto esperan a que el broker apruebe la suscripción a comandos.
El tiempo de espera predeterminado es de 30 segundos. Si se rechaza la conexión, se lanza `ConnectionError`.
Si no se llega a conectar a tiempo, por ejemplo por una entidad de certificación o un nombre de host erróneos,
`TimeoutError` indica el último intento fallido. Tras una desconexión, el cliente reintenta la conexión
con esperas exponenciales de 1 a 60 segundos. Llama a `wait_ready()` para esperar la nueva aprobación.
Si publicas mientras `ready` es falso, se lanza `ConnectionError`.

El SDK llama a `on_command` para cada comando en serie. Devuelve `Outcome` al terminar la acción.
Una excepción genera una respuesta de fallo. Los números no enteros de `command.payload` llegan como
`decimal.Decimal`, sin perder dígitos; los enteros siguen siendo `int` exactos. Un `payload` de resultado de tipo `str`
se envía como cadena literal. Para devolver datos estructurados, devuelve un `dict`, `list`, número o `bool`.
Un comando ya iniciado cuando se llama a `close()` termina de ejecutarse, pero no se envía su respuesta. El SDK conserva en memoria los últimos 256 resultados por token
de comando. Si vuelve a recibir uno de esos comandos, responde con el resultado guardado y el nuevo `dispatchNonce`.
Si el comando está en cola o en ejecución, el SDK combina ambas entregas y envía una sola respuesta con el `dispatchNonce` más reciente.
Diseña operaciones idempotentes que toleren reinicios. Puedes perder comandos enviados durante una desconexión.

Al salir del contexto se llama a `close()`, se detienen los reintentos de conexión y se descartan los comandos en cola.
Si un comando sigue en ejecución tras cinco segundos, puede continuar sin enviar respuesta.
Para consultar comandos por HTTP o gestionar la configuración, consulta el [protocolo de dispositivos](./device-protocol.md#topics).

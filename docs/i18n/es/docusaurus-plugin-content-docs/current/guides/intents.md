---
title: Consultar intenciones
---

# Consultar intenciones

**Preview.** Consulta intenciones con `dcctl intent list`, `get TOKEN` y `versions TOKEN`. Las intenciones se gestionan mediante GraphQL y `dcctl`, solo por línea de comandos (command line only). Estos comandos consultan intenciones existentes y requieren que el área de automatización esté habilitada. Las intenciones observan e informan de lo que cambiarían y nunca actúan sobre dispositivos en esta entrega.

## Acceso {#access}

Inicia sesión como miembro del tenant con `intent:read`, mediante `--tenant`, `--email` y `--password`; añade `--otp` si se requiere un segundo factor. Se rechazan los miembros limitados a una parte del tenant y los tokens de servicio. Selecciona el host con `--server` y `--tls`, o usa `--instance` para su host y TLS declarados. Se conservan los mensajes y códigos de rechazo del servidor.

## Comandos de consulta {#read-commands}

`list` consulta todas las páginas, de más reciente a más antigua. Su opción `--lifecycle` admite `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` o `RETIRED`. `get` incluye la especificación del borrador y su resumen del servidor. `versions` consulta todas las páginas de versiones publicadas, de más reciente a más antigua, con especificación, resumen, compilador y autor de publicación. Usa `-o table` (predeterminado) o `-o json`.

Establece `PASSWORD` localmente antes de estos ejemplos:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

Los listados JSON contienen `results`, `totalRecords` y `countBasis`; `get` devuelve un objeto de intención. Un listado solo se imprime cuando todas las páginas se han consultado correctamente. `this instance does not serve intents` indica que muestras consecutivas no encontraron la ruta de automatización o un campo necesario; el mensaje distingue ambos casos. `still upgrading; retry` indica soporte mixto o desconocido: espera y reintenta. Se conserva la evidencia previa de soporte aunque después responda un pod antiguo. Estos casos nunca se convierten en un token ausente ni en cero resultados. Se conserva un rechazo real `NOT_FOUND`.

## Previsualizar un documento {#preview-a-document}

La consulta GraphQL `previewIntent` recibe un documento de intención y responde qué contiene su destino en este momento: cuántos dispositivos tiene, esos dispositivos según el tipo de valor que su perfil declara para la clave y cuántos tienen un valor. Los dispositivos cuyo perfil no declara la clave se cuentan en la fila cuyo `declaredValueType` es nulo. Solo se ofrece mediante GraphQL, no almacena nada y requiere `intent:write` y `device:read` a la vez; se rechazan los agentes, los tokens de servicio y los miembros limitados a una parte del tenant.

Su `eligibility` es `ELIGIBLE` o el código de rechazo que daría la publicación sobre el destino, las declaraciones o un solapamiento con otra intención. Elegible no significa que el documento se vaya a publicar: la respuesta es una instantánea, y la publicación comprueba además la cuota de dispositivos observados del tenant, que una previsualización no lee, así que aún puede rechazarse. Se ejecuta una previsualización por tenant a la vez; una segunda se rechaza con `CONFLICT` y puede reintentarse. Cada recuento de la respuesta procede del registro deseado.

## Qué significan los números {#what-the-numbers-mean}

El **registro deseado** es la configuración que DeviceChain mantiene para cada dispositivo, no lo que ha comunicado el dispositivo. Un futuro `drifted: 0` significa que ese registro coincide con la intención; no demuestra que los dispositivos la hayan aplicado. Estos comandos no sirven recuentos de divergencia de dispositivos. Los totales cuentan registros de intenciones o versiones, y los números de versión y epoch identifican revisiones. Las tablas con totales terminan con `Counts are from the desired record, not from device reports.` Los listados JSON incluyen `"countBasis": "desired-record"` en el nivel superior.

Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-intent) y la [política Preview](../deployment/versioning-policy.md#compatibility-surfaces).

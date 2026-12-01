---
title: Consultar y cambiar intenciones
---

# Consultar y cambiar intenciones

**Preview.** Consulta intenciones con `dcctl intent list`, `get TOKEN` y `versions TOKEN`, y cámbialas con `create`, `edit`, `publish`, `rollback`, `suspend`, `resume` y `retire`. Las intenciones se gestionan mediante GraphQL y `dcctl`, solo por línea de comandos (command line only). Estos comandos requieren que el área de automatización esté habilitada. Las intenciones observan e informan de lo que cambiarían y nunca actúan sobre dispositivos en esta entrega.

## Acceso {#access}

Inicia sesión como miembro del tenant con `intent:read` para consultar e `intent:write` para cambiar, mediante `--tenant`, `--email` y `--password`; añade `--otp` si se requiere un segundo factor. Se rechazan los miembros limitados a una parte del tenant y los tokens de servicio. Selecciona el host con `--server` y `--tls`, o usa `--instance` para su host y TLS declarados. Se conservan los mensajes y códigos de rechazo del servidor.

## Comandos de consulta {#read-commands}

`list` consulta todas las páginas, de más reciente a más antigua. Su opción `--lifecycle` admite `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` o `RETIRED`. `get` incluye la especificación del borrador y su resumen del servidor. `versions` consulta todas las páginas de versiones publicadas, de más reciente a más antigua, con especificación, resumen, compilador y autor de publicación. Usa `-o table` (predeterminado) o `-o json`.

Establece `PASSWORD` localmente antes de estos ejemplos:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

Los listados JSON contienen `results`, `totalRecords` y `countBasis`; `get` devuelve un objeto de intención. Un listado solo se imprime cuando todas las páginas se han consultado correctamente. `this instance does not serve intents` indica que muestras consecutivas no encontraron la ruta de automatización o un campo necesario; el mensaje distingue ambos casos. `still upgrading; retry` indica soporte mixto o desconocido: espera y reintenta. Se conserva la evidencia previa de soporte aunque después responda un pod antiguo. Estos casos nunca se convierten en un token ausente ni en cero resultados. Se conserva un rechazo real `NOT_FOUND`.


## Comandos de cambio {#change-commands}

Cambiar una intención requiere `intent:write`. Se rechazan los miembros limitados a una parte del tenant, los agentes y los tokens de servicio. `publish` y `rollback` requieren además `device:read`, y `suspend` se permite con `alarm:write` en lugar de `intent:write`. Cada comando envía un único cambio e imprime la intención tal como la devolvió el servidor, con `-o table` (predeterminado) o `-o json`.

`create -f FILE` y `edit TOKEN -f FILE` leen un archivo de intención, en YAML o JSON:

```yaml
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps hold eco mode
spec:
  target:
    groupToken: quay-lamps
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
```

El archivo se lee de forma estricta. Una clave desconocida, una clave ausente, una clave duplicada, un segundo documento, otro `apiVersion` o `kind`, o una especificación que la plataforma rechaza se descartan antes de enviar nada. `create` crea una intención `DRAFT` de la que eres propietario. `edit` sustituye solo la especificación del borrador: lee la intención e indica el resumen del borrador que leyó, de modo que si el borrador cambió entretanto, el servidor responde `CONFLICT`. El comando lo imprime y no vuelve a intentarlo; consulta de nuevo la intención y decide. Se rechaza un archivo cuyo token, nombre o descripción difiera de los de la intención.

`publish TOKEN` publica el borrador como una versión nueva y pone la intención en `SHADOW`. Añade `--draft-digest` con el resumen que imprimen `get`, `create` o `edit` para publicar exactamente el borrador que leíste; sin esa opción, el comando lee la intención y publica el borrador que exista en ese momento. `rollback TOKEN --version N` vuelve a publicar una versión anterior, como la versión siguiente. `suspend TOKEN` detiene una intención `SHADOW` y registra una nota opcional con `--note`, `resume TOKEN` la devuelve a `SHADOW` y `retire TOKEN` la termina definitivamente: no existe el borrado, y un token retirado no se reutiliza nunca en el tenant.

```bash
dcctl intent create -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent edit harbor-mode -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent publish harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent rollback harbor-mode --version 1 --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent suspend harbor-mode --note "maintenance window" --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent resume harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent retire harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

Un rechazo se imprime con el código y el mensaje del servidor, sin cambios, y no se reintenta nada: por ejemplo `CONFLICT`, `INVALID_SPEC`, `NOT_IN_STATE`, `OVERLAPPING_INTENT`, `QUOTA_EXCEEDED` o `BOUNDARY_NOT_HELD`. `publish` y `rollback` se rechazan con `DEPENDENCY_UNAVAILABLE` siempre que la instancia no pueda comprobar el destino de la intención; en ese caso no se publica nada.

## Previsualizar un documento {#preview-a-document}

La consulta GraphQL `previewIntent` recibe un documento de intención y responde qué contiene su destino en este momento: cuántos dispositivos tiene, esos dispositivos según el tipo de valor que su perfil declara para la clave y cuántos tienen un valor. Los dispositivos cuyo perfil no declara la clave se cuentan en la fila cuyo `declaredValueType` es nulo. No almacena nada y requiere `intent:write` y `device:read` a la vez; se rechazan los agentes, los tokens de servicio y los miembros limitados a una parte del tenant.

Su `eligibility` es `ELIGIBLE` o el código de rechazo que daría la publicación sobre el destino, las declaraciones o un solapamiento con otra intención. Elegible no significa que el documento se vaya a publicar: la respuesta es una instantánea, y la publicación comprueba además la cuota de dispositivos observados del tenant, que una previsualización no lee, así que aún puede rechazarse. Se ejecuta una previsualización por tenant a la vez; una segunda se rechaza con `CONFLICT` y puede reintentarse. Cada recuento de la respuesta procede del registro deseado.

```bash
dcctl intent preview -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent preview -f harbor-mode.yaml --token harbor-mode -o json --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

`dcctl intent preview -f FILE` lee el archivo de intención como `create`, de forma estricta y antes de iniciar sesión, y envía solo su especificación. Añade `--token` cuando el archivo sea un borrador de una intención que ya existe, para que la versión publicada de esa misma intención no se cuente como solapamiento. La forma de tabla enumera los miembros por tipo de valor declarado, con una fila `not declared` para los miembros cuyo perfil no declara la clave. Cuando no se pudo observar el destino, cada recuento y las declaraciones se imprimen como `unknown`, nunca como 0, y `-o json` los imprime como `null`. El veredicto se imprime como elegibilidad para publicar, no como una promesa de que la publicación tendrá éxito. Un documento no elegible es una respuesta: se imprime con su código y el comando termina con normalidad.

## Qué significan los números {#what-the-numbers-mean}

El **registro deseado** es la configuración que DeviceChain mantiene para cada dispositivo, no lo que ha comunicado el dispositivo. Un futuro `drifted: 0` significa que ese registro coincide con la intención; no demuestra que los dispositivos la hayan aplicado. Estos comandos no sirven recuentos de divergencia de dispositivos. Los totales cuentan registros de intenciones o versiones, y los números de versión y epoch identifican revisiones. Las tablas con totales terminan con `Counts are from the desired record, not from device reports.` Los listados JSON incluyen `"countBasis": "desired-record"` en el nivel superior.

Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-intent) y la [política Preview](../deployment/versioning-policy.md#compatibility-surfaces).

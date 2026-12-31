---
title: Exportación a Parquet
---

# Exportación a Parquet

La exportación a Parquet está en vista previa y viene desactivada. Envía las mediciones de tu
inquilino a tu propio bucket compatible con S3. Elige entre cada hora en punto y una vez al día a
medianoche. Ambos horarios usan UTC.

La cobertura empieza cuando inicias la exportación de tu inquilino. Incluye cada medición que se
guarde desde ese momento. El historial anterior queda fuera. Si hoy llega una lectura del mes
pasado y se guarda, entra en la exportación.

## Cuánto cuesta guardar las lecturas {#write-cost}

Si nunca has activado la exportación en la instancia, no se instala nada en la base de datos
para registrar las lecturas que se van a exportar. Guardarlas no tiene coste adicional.
Si luego desactivas la exportación, el mecanismo de registro sigue instalado.

Medimos el impacto en una sola máquina sin réplica. Con la exportación activa en la instancia,
guardar las lecturas de un inquilino que no exportaba fue entre un 3 % y un 4 % más lento.
Con otros 50 inquilinos exportando, fue cerca de un 6 % más lento.

Para un inquilino que exportaba, el peor caso se dio con una sola conexión que escribía sin pausa.
Las escrituras fueron entre un 9 % y un 12 % más lentas. Con la configuración predeterminada de
diez tareas de escritura en paralelo por réplica, el rendimiento bajó menos del 10 %.
Con poca carga, cada inserción tardó unos 0,3 ms más. Se mantuvo el número de lecturas por segundo.

Con las escrituras por lotes, el volumen del registro de la base de datos (WAL) por lectura aumentó
como máximo un 6 % aproximadamente. Cuando cada inserción incluía una sola lectura de un inquilino
que exportaba, el aumento por lectura fue de cerca del 39 %.

## Activa la exportación en la instancia {#enable}

Primero actualiza todos los pods de event-management a una versión que admita Parquet. Omite los
ajustes nuevos durante esa actualización. Haz una segunda actualización con estos
[valores de la instancia](./tuning-an-instance.md). Indica al menos un nombre de host HTTPS exacto.
Incluye el puerto si figura en la dirección del servicio.

```yaml
functionalAreas:
  event-management:
    parquetExport:
      enabled: true
      hosts: [storage.example, storage.example:9443]
```

Si vuelves a poner `enabled` en `false`, los envíos cesan al terminar la actualización.
Se conservan los ajustes, las credenciales y el historial. Las exportaciones activas y en pausa
siguen registrando nuevas lecturas en la base de datos. La política de retención sigue vigente.

## Prepara el bucket {#bucket}

Como administrador del inquilino, indica el endpoint HTTPS, la región, el bucket, el identificador
de la clave de acceso y la clave secreta. Usa una dirección autorizada como
`https://storage.example:9443`. El servicio debe admitir solicitudes S3 con el bucket en la ruta.
Reserva el prefijo generado `exports/<destinationId>/` para DeviceChain.

Permite la creación condicional (`PutObject` con `If-None-Match: *`) y la lectura (`GetObject`)
bajo ese prefijo. Permite listar los objetos (`ListBucket`) dentro del prefijo. La prueba de
conexión crea un objeto en `_probe/` y lo lee enseguida. Intenta sustituirlo con otra escritura
condicional. Comprueba que el servicio la rechace, devuelva los bytes originales e incluya el objeto
en el listado.

Una vez guardada la credencial, ya no puedes consultarla. Para cambiarla, conserva el endpoint,
la región y el bucket. Guarda el nuevo par de claves y repite la prueba. Para iniciar la
exportación, la clave actual debe superar la prueba.

## Lee una exportación completa {#files}

Empieza por el manifiesto. **Nunca selecciones archivos Parquet con un patrón.** Un archivo puede
aparecer antes de que termine la exportación. Una entrega posterior puede añadir archivos a un día
anterior en UTC.

Dentro de `exports/<destinationId>/<exportId>/` encontrarás estas rutas.

```text
manifests/<runId>.manifest
indexes/<runId>/<ordinal>-<sha256>
measurements/v1/day=YYYY-MM-DD/<runId>/<ordinal>-<sha256>.parquet
```

La fecha de la carpeta corresponde a `occurred_time` en UTC. Cada fila contiene una medición.

| Columnas | Tipo | Admite nulos |
| --- | --- | --- |
| `tenant_id`, `device_token`, `name` | UTF-8 | No |
| `occurred_time` | Marca de tiempo UTC en microsegundos | No |
| `payload_id`, `event_id` | Binario | No |
| `event_type` | INT64 | No |
| `value` | DECIMAL(20,8) | Sí |
| `text_value`, `unit`, `data_type` | UTF-8 | Sí |
| `classifier` | INT64 | Sí |

Recorre todas las páginas del listado de `manifests/`. Cada manifiesto JSON corresponde a una
ejecución. Comprueba que `exportId` e `incarnation` coincidan con la exportación que buscas.
Guarda la ruta del manifiesto y su SHA-256 junto con cada importación para evitar repetirla si reintentas.

Empieza por `index.files`. Sigue `index.next` hasta que sea `null`. Cada página añade `files` y tiene
su propio `next`. Cada archivo indica su ruta relativa (`key`), sus filas (`rows`), su tamaño (`bytes`)
y su suma de comprobación (`sha256`).

Este ejemplo en Python verifica un manifiesto V1 de un prefijo de confianza. Usa un objeto de tipo
Bucket de Boto3 como `bucket`. Asigna a `prefix` la carpeta de la exportación con la barra final.
Usa la clave completa `rootKey` de `parquetExport` o de un envío publicado como `manifest_key`.

```python
import json
from hashlib import sha256

m = json.loads(bucket.Object(manifest_key).get()["Body"].read())
if (m["version"], m["schema"]) != (1, 1):
    raise ValueError("V1")
if manifest_key != prefix + f"manifests/{m['runId']}.manifest":
    raise ValueError(manifest_key)
page = m["index"]
files = []
for i in range(1, int(m["pages"]) + 1):
    files.extend(page["files"])
    link = page["next"]
    if int(link["ordinal"]) != i:
        raise ValueError(link)
    key = f"indexes/{m['runId']}/{i}-{link['sha256']}"
    data = bucket.Object(prefix + key).get()["Body"].read()
    if len(data) != int(link["bytes"]) or sha256(data).hexdigest() != link["sha256"]:
        raise ValueError(key)
    page = json.loads(data)
files.extend(page["files"])
if page["next"] is not None or len(files) != int(m["fileCount"]):
    raise ValueError(manifest_key)
for f in files:
    data = bucket.Object(prefix + f["key"]).get()["Body"].read()
    if len(data) != int(f["bytes"]) or sha256(data).hexdigest() != f["sha256"]:
        raise ValueError(f["key"])
print([prefix + f["key"] for f in files], int(m["missing"]))
```

Lee solo los archivos de la lista resultante. Si falla alguna comprobación, descarta la ejecución.
Aunque estén todos los archivos, pueden faltar lecturas. El segundo resultado indica cuántas faltan.

## Trata las lecturas repetidas {#duplicates}

Si un dispositivo reenvía una lectura cuando la política de retención ya ha eliminado la copia
guardada, la misma exportación la omite y conserva el valor que publicó primero. Para comprobarlo lee
los archivos que publicó antes, así que déjalos en su sitio. Si falta alguno, el envío queda retenido.

Una exportación nueva no sabe qué publicó la anterior. Si combinas varias exportaciones de un mismo
inquilino, usa el par `(occurred_time, payload_id)` para contar cada lectura una sola vez.

## Pausa, reanuda o detén la exportación {#pause}

La pausa suspende los envíos y sigue recogiendo lecturas. Al reanudar, se envían las lecturas
pendientes que aún se conservan. La política de retención puede borrar lecturas durante la pausa.

Al detener la exportación, dejas de recoger lecturas de inmediato. Se envía lo que queda y se
cierra la exportación. Al empezar de nuevo se crea otra carpeta. Las lecturas guardadas entre
la parada y el nuevo inicio quedan fuera de ambas exportaciones.

## Resuelve un envío retenido {#hold}

Si un envío está en `HOLD`, revisa `holdReason`, el objeto en conflicto y las lecturas originales.
Usa el último valor de `expected` de `parquetExport` en cada llamada a `setParquetExport`.

- Tras corregir la causa, usa `RESUME` para reintentar el mismo envío. También funciona mientras la exportación se está deteniendo. Si el problema persiste, volverá a quedar retenido.
- Para descartar los envíos pendientes, usa `ABANDON` en `ACTIVE`, `PAUSED` o `DRAINING`. La captura cesa de inmediato. Se conservan los archivos publicados y sus comprobantes. Si se agota el tiempo, reintenta si el estado es `RESTORE_HOLD`. Al cerrarse, usa `ENABLE` para las nuevas lecturas.

## Comprueba si faltan lecturas {#gaps}

Consulta `missing` en cada manifiesto. Cada entrada de `gaps` distinta de `null` indica la hora
más temprana y la más tardía de un grupo de lecturas guardadas juntas. Siguen las cantidades
previstas, recién escritas, ya publicadas y ausentes. El código final `1` indica que las lecturas
ya no estaban en el origen. El intervalo abarca todo el grupo. No permite saber qué lecturas
faltan, sus horas exactas ni por qué desaparecieron.

Conserva las lecturas durante más tiempo que el intervalo entre envíos más la interrupción o pausa
más larga que preveas. Una lectura tardía puede estar a punto de caducar cuando llega.

## Restaura una copia de seguridad {#restore}

Para el primer arranque de recuperación, usa el `dcctl` de la versión que admite la exportación
a Parquet. Antes de iniciar los servicios, `dcctl bootstrap` pone automáticamente en `RESTORE_HOLD`
todas las exportaciones abiertas, incluidas las que estaban en pausa o terminando de enviar lecturas.
Todas dejan de recoger y enviar lecturas. También se borran las credenciales guardadas de cada
destino y se invalida la prueba de conexión.

Como administrador del inquilino con el permiso `event:export`, consulta `parquetExport` y usa el
valor más reciente de `expected` para cada cambio.

1. Si la exportación está en `RESTORE_HOLD`, llama a `setParquetExport` con la acción
   `ABANDON`. Así cierras la exportación y renuncias a enviar las lecturas
   pendientes. Los archivos ya escritos se quedan en el bucket y los
   [manifiestos publicados](#files) siguen siendo válidos. Si se agota el tiempo de espera,
   consulta el estado y vuelve a intentarlo si sigue en `RESTORE_HOLD`.
2. Para volver a exportar, introduce de nuevo las credenciales del bucket con `saveParquetDestination`
   y ejecuta `testParquetDestination`. Si la prueba tiene éxito, usa `ENABLE` para iniciar otra exportación en una
   carpeta nueva. Solo incluirá las lecturas que se guarden a partir de ese momento.

Siempre que puedas, haz un volcado completo y restáuralo. Si cargas solo los datos con inserciones
normales, puedes reenviar el historial o perder el registro de lo que ya enviaste.

Si solo puedes cargar las lecturas:

1. Comprueba que no haya ninguna exportación a Parquet abierta en la base de datos de destino. Si hay
   alguna, ciérrala con `ABANDON`.
2. No copies ninguna tabla `parquet_*`.
3. Copia `measurement_events` con una lista de columnas que no incluya `batch_id`. En una instancia
   con la exportación a Parquet activada, se rechazan las filas que traen un `batch_id`.

   ```sql
   COPY "event-management".measurement_events
     (tenant_id, event_id, payload_id, device_token, event_type, occurred_time,
      name, value, classifier, unit, data_type, text_value)
   FROM STDIN;
   ```

4. Vuelve a calcular el resumen por minutos del periodo que cargaste y después el resumen por horas,
   que se obtiene del primero. Necesitas `force` porque una actualización normal puede omitir un
   periodo que ya se había actualizado. `<from>` y `<to>` deben ser horas en punto.

   ```sql
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups',
     '<from>', '<to>', force => true);
   CALL refresh_continuous_aggregate('"event-management".measurement_rollups_1h',
     '<from>', '<to>', force => true);
   ```

5. Guarda y prueba el destino y después usa `ENABLE` para iniciar una exportación nueva. Solo incluirá
   las lecturas que se guarden a partir de ese momento, no el historial que cargaste.

## Elimina un inquilino {#delete}

Los archivos ya escritos se quedan en el bucket del cliente. Le pertenecen y él decide cuándo borrarlos.

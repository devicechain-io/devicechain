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

## Qué significan los números {#what-the-numbers-mean}

El **registro deseado** es la configuración que DeviceChain mantiene para cada dispositivo, no lo que ha comunicado el dispositivo. Un futuro `drifted: 0` significa que ese registro coincide con la intención; no demuestra que los dispositivos la hayan aplicado. Estos comandos no sirven recuentos de divergencia de dispositivos. Los totales cuentan registros de intenciones o versiones, y los números de versión y epoch identifican revisiones. Las tablas con totales terminan con `Counts are from the desired record, not from device reports.` Los listados JSON incluyen `"countBasis": "desired-record"` en el nivel superior.

## Crear y publicar con GraphQL {#author-and-publish}

Las intenciones se escriben contra el endpoint GraphQL del área de automatización, `/api/automation/graphql`, como una persona con sesión iniciada: toda mutación se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`) y a un miembro limitado a una parte del tenant. `createIntent` requiere `intent:write`; `publishIntent` y `rollbackIntent` requieren además `device:read`. La especificación es un único documento JSON pasado como cadena. Esta pide que los dispositivos de la versión 3 del grupo dinámico publicado `quay-lamps` mantengan el valor de configuración `dim` = `40`:

```json
{
  "target": { "groupToken": "quay-lamps", "groupVersion": 3 },
  "point": { "configKey": "dim" },
  "value": { "valueType": "LONG", "value": "40" },
  "class": "SCHEDULE",
  "ceiling": { "maxDevices": 2000 },
  "reconcile": {
    "minIntervalSeconds": 60,
    "maxLinesPerReconcile": 500,
    "maxActuationsPerDevicePerDay": 4
  }
}
```

```graphql
mutation Create($request: IntentCreateRequest!) {
  createIntent(request: $request) { token lifecycle draftDigest }
}

mutation Publish($token: String!, $digest: String!) {
  publishIntent(token: $token, draftDigest: $digest) { token lifecycle publishedVersion }
}
```

Pasa el documento como la cadena `request.spec`, junto con `token`, `name` y un `description` opcional. `createIntent` devuelve un `DRAFT`; su `draftDigest` es lo que debe indicar `publishIntent`, de modo que un borrador modificado desde tu lectura se rechaza con `CONFLICT` en lugar de publicarse sin que lo veas. Cambia un borrador con `replaceIntentDraft`, indicando en `expectedDraftDigest` el digest que leíste por última vez. El texto del valor es exacto: escríbelo como device-management almacena ese valor, porque se compara tal cual. `target.groupVersion` indica una versión publicada del grupo, y la pertenencia al grupo queda fijada en esa versión.

Publicar crea una versión nueva y pone la intención en `SHADOW`. Publicar de nuevo la misma especificación no cambia nada. `rollbackIntent` vuelve a publicar una versión anterior como la siguiente versión, solo desde `SHADOW`. `suspendIntent` (también permitido con `alarm:write`), `resumeIntent` y `retireIntent` mueven el ciclo de vida; el token de una intención retirada nunca se reutiliza. Lee el resultado con `dcctl intent get`, como se describe arriba.

## Solapamientos {#overlaps}

Dos intenciones activas no pueden mantener la misma clave de configuración con la misma clase para un dispositivo en común. `publishIntent` consulta a device-management y rechaza con `OVERLAPPING_INTENT` cuando otra intención activa con la misma clave y clase comparte un dispositivo con el destino; el rechazo nombra a la otra intención en su extensión `otherIntentToken`. Se resuelve acotando uno de los grupos, eligiendo otra clave o clase, o retirando la otra intención, y volviendo a publicar. `CANDIDATE_TARGET_REJECTED` significa que no se pudo decidir si ambas se solapan porque se rechazó un destino; primero debe cambiar la otra intención o su grupo, y reintentar no sirve.

## Solución de problemas {#troubleshooting}

| Rechazo | Significado y qué hacer |
| --- | --- |
| `INVALID_SPEC` | La especificación no se analiza o no valida: una clave desconocida o duplicada, un campo ausente, un número que no es entero o un valor por encima de un límite. Compárala con los límites que informa `automationInfo`. |
| `CONFLICT` | El borrador cambió desde tu lectura, otra publicación del tenant ocupa el turno, o el token ya se usó alguna vez. Vuelve a leer la intención y reintenta. |
| `NOT_IN_STATE` | La operación no está permitida desde el ciclo de vida de la intención, por ejemplo `rollbackIntent` sobre un `DRAFT`. |
| `TARGET_REJECTED`, `KEY_UNDECLARED`, `DECLARED_TYPE_MISMATCH`, `CEILING_EXCEEDED` | No se puede observar el destino: el grupo o la versión no es utilizable, el perfil de ningún miembro declara la clave, ninguno la declara con el tipo del valor previsto, o el grupo tiene más miembros que `ceiling.maxDevices`. |
| `QUOTA_EXCEEDED` | El tenant está en su límite de intenciones no retiradas, o de dispositivos que sus intenciones observan en conjunto; la extensión `quota` indica cuál. |
| `DEPENDENCY_UNAVAILABLE` | device-management no dio una respuesta utilizable, o venció el plazo de publicación. No se escribió nada. Durante una actualización, vuelve a publicar cuando termine. |
| `BOUNDARY_NOT_HELD` | El área no puede demostrar que el bróker de mensajes rechaza a un cliente anónimo. Toda mutación salvo `suspendIntent` y `retireIntent` se rechaza hasta que pueda. |
| `AGENT_NOT_PERMITTED` | Un agente o un token de servicio intentó cambiar una intención. Inicia sesión como persona. |

Una intención que llega a `SHADOW` no actúa sobre los dispositivos en esta entrega, y `lifecycle` nunca pasa a `ACTIVE`.


Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-intent) y la [política Preview](../deployment/versioning-policy.md#compatibility-surfaces).

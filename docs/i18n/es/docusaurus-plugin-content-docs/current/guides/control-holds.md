---
title: Retenciones de control
---

# Retenciones de control

Una retención de control es la reclamación registrada de una persona sobre un dispositivo, o sobre una versión publicada de un grupo dinámico de dispositivos: *esta persona retiene estos puntos, por este motivo, hasta este momento*. Las operaciones originales de registro de retenciones están cubiertas por la [política de versiones](../deployment/versioning-policy.md#preview-interfaces) desde v1.13. Las retenciones pendientes y la aplicación efectiva siguen en vista previa.

:::warning Una retención registra. En esta versión no rechaza nada.

Ninguna escritura de atributos, comando, cambio masivo ni programación se detiene, se retrasa, se cancela ni se desvía porque exista una retención. Cada reclamación responde `enforced: false`, y ningún ajuste, nivel ni indicador activa la aplicación. No confíes en una retención para proteger equipos o personas: es un registro de supervisión, no un enclavamiento, y nunca sustituye a un bloqueo físico.

:::

Usa las retenciones en esta versión para dejar constancia de quién ha tomado el control de supervisión de qué y por qué, y para tener listas las retenciones, los roles y los procedimientos antes de que una versión posterior empiece a actuar sobre ellas.

## Acceso {#access}

Toda operación sobre retenciones requiere la autoridad `control:hold`. No forma parte de ningún rol integrado; el `*` del administrador del inquilino la satisface, y un rol personalizado puede concederla.

- Solo una **persona que ha iniciado sesión directamente** coloca, renueva o libera una retención. Un agente, una cuenta de servicio y un servicio se rechazan con `INVALID_VALUE`, aunque su token lleve la autoridad.
- Un miembro cuyo acceso está limitado a una parte del inquilino (un cliente, un grupo) retiene, lee, renueva y libera solo las retenciones dentro de esa parte. Un dispositivo o una retención fuera de ella se lee exactamente igual que uno que no existe.
- La liberación sigue al acceso, no a quién colocó la retención: cualquiera con `control:hold` que pueda ver una retención puede renovarla o liberarla. El registro conserva quién la colocó y quién la liberó.

Concede `control:hold` a roles personalizados solo cuando la actualización a v1.11 haya terminado de desplegarse, y retira las concesiones antes de volver a una versión anterior; consulta [roles](../user-guide/members-roles-and-customer-users.md).

## Colocar una retención {#place}

Una retención nombra un ámbito, los puntos que cubre, un motivo y un vencimiento.

Define la variable `expiresAt` con una marca de tiempo RFC 3339 dentro de los próximos siete días. Para una retención de prueba corta, usa una hora a partir del momento en que envías la solicitud.

```graphql
# schema: device-management
mutation PlaceHold($expiresAt: String!) {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: $expiresAt
  }) {
    token
    enforced
    holder
    expiresAt
    latestExpiry
  }
}
```

- **Ámbito.** `DEVICE` con el token del dispositivo, o `GROUP_VERSION` con el token del grupo y una `version` publicada de un grupo dinámico de dispositivos. No se puede retener ningún otro tipo. Un ámbito que no nombra nada se rechaza con `REFERENCE_VIOLATION`.
- **Puntos.** `ALL` solo, o entre uno y sesenta y cuatro puntos `KEY`, cada uno con la clave que nombra.
- **Motivo.** Obligatorio, de 1024 bytes como máximo.
- **Vencimiento.** En el futuro y como máximo siete días después de la colocación. Un inquilino tiene como máximo mil retenciones activas; una más se rechaza con `LIMIT_EXCEEDED`.

Una retención sobre una versión de grupo mantiene resuelta la pertenencia de esa versión mientras la retención no se libere. No impide que el grupo se elimine.

## Renovar y liberar {#renew-release}

`renewControlHold(token, expiresAt)` mueve el vencimiento de una retención activa, antes o después, nunca más allá de `latestExpiry` (siete días desde la colocación). Una retención vencida o liberada no se puede renovar: coloca una nueva.

`releaseControlHold(token)` termina una retención ahora. Liberar una retención ya liberada no cambia nada y la devuelve.

Una retención cuyo vencimiento pasa deja de estar activa en ese momento. Se marca con `releaseReason: EXPIRED` poco después, normalmente en menos de un minuto; hasta entonces sigue sin `releasedAt`, así que juzga si está activa por `expiresAt`, o lista con `liveOnly: true`.

## Leer retenciones {#read}

```graphql
# schema: device-management
query {
  controlClaims(criteria: { pageNumber: 1, pageSize: 50, liveOnly: true }) {
    results {
      token
      enforced
      holder
      reason
      scope { kind deviceToken groupToken groupVersion }
      points { kind key }
      expiresAt
    }
    pagination { totalRecords }
  }
}
```

`controlClaims` lista las reclamaciones de la más reciente a la más antigua y se puede acotar a un `scope`; `controlClaim(token)` lee una, liberada o no, y responde null para un token que no nombra nada que puedas ver. Las reclamaciones nunca se eliminan. `acquiredGeneration` y `releasedGeneration` son cadenas decimales: son contadores de 64 bits que ordenan los cambios de reclamaciones de un inquilino.

El `scopeState` de una reclamación indica si su ámbito se puede resolver a dispositivos en este momento. `RESOLVED` es la respuesta normal. `UNRESOLVED` significa que no se sabe qué dispositivos cubre la reclamación, nunca que no cubre ninguno: una reclamación sobre un dispositivo que ya no existe, o sobre una versión de grupo cuya pertenencia resuelta falta, que la plataforma restaura para una retención activa en aproximadamente un minuto. Leerlo no repara nada. Para un miembro con acceso limitado, un dispositivo o grupo que ya no está dentro de su acceso responde `UNRESOLVED`, exactamente igual que uno que ya no existe.

## Preguntar qué diría la admisión {#admission}

`controlAdmission` responde qué **diría** la admisión de control sobre un efecto en un punto de cada uno de hasta 500 dispositivos. Es solo evidencia: en esta versión no se rechaza nada. Ninguna respuesta detiene, retrasa ni redirige una escritura, un comando o un cambio masivo, `enforced` es siempre `false`, y `WOULD_REFUSE` describe lo que una versión posterior puede hacer, no lo que hizo esta. La consulta es de solo lectura: no toma ningún bloqueo, no cambia nada y no repara nada.

```graphql
# schema: device-management
query {
  controlAdmission(input: {
    deviceTokens: ["pump-17", "pump-18"]
    pointKey: "setpoint"
    effect: { originClass: "MANUAL", kind: DIRECT }
  }) {
    claimGeneration
    observedAt
    enforced
    entries { deviceToken state outcome wouldRefuseCode claimToken }
  }
}
```

Requiere `device:read`. `pointKey` es la clave de atributo o la clave de comando sobre la que actúa el efecto.

**El efecto.** `originClass` es `EMERGENCY`, `SAFETY`, `MANUAL`, `SCHEDULE` u `OPTIMIZATION`; un valor que esta versión no conoce se evalúa como `OPTIMIZATION`, la más baja. `kind` es `DIRECT` para un efecto sobre un dispositivo y `BULK` para un efecto de una operación en abanico. Un servicio de la plataforma describe el efecto que está a punto de realizar y puede indicar cualquier clase y cualquier `writer`. Todos los demás se evalúan como ellos mismos: una persona, un agente o una cuenta de servicio que indique un `writer` distinto del suyo, o una clase superior a la suya, se rechaza con `INVALID_VALUE`. Puedes preguntar qué pasaría si lo hicieras tú; no puedes preguntar en nombre de otro.

**La respuesta.** Cada entrada se evaluó frente a una única observación de las reclamaciones del inquilino: `claimGeneration` (una cadena decimal; `"0"` para un inquilino que nunca ha tenido una reclamación) y `observedAt`, el reloj de la base de datos con el que se evaluaron los vencimientos. Hay una entrada por cada token solicitado, en el orden de la solicitud.

| `state` | Significado | `outcome` |
| --- | --- | --- |
| `EVALUATED` | El efecto se evaluó. | `ADMITTED`, `MANUAL_OVER_HOLD` o `WOULD_REFUSE` |
| `DEVICE_NOT_FOUND` | Ningún dispositivo que puedas ver tiene ese token. | null |
| `UNRESOLVED_SCOPE` | Una reclamación activa que nombra el punto no se pudo resolver a dispositivos, por lo que no se sabe si cubre este dispositivo. | null |
| `UNAVAILABLE` | No se pudo leer una reclamación almacenada que cubre este dispositivo. | null |

- `ADMITTED`: ninguna reclamación activa rechazaría el efecto. También es la respuesta para un dispositivo que nada cubre.
- `MANUAL_OVER_HOLD`: una persona que actúa directamente sobre la retención de otra persona. No es un rechazo; `claimToken` nombra la retención.
- `WOULD_REFUSE`: una reclamación activa rechazaría el efecto cuando las reclamaciones se apliquen. `wouldRefuseCode` es `CONTROL_HOLD` o `CONTROL_CLAIM`, y `claimToken` nombra la reclamación. En esta versión el efecto sigue adelante.

Solo `EVALUATED` es evidencia. Trata los otros tres estados, y cualquier estado o resultado que no reconozcas, como ausencia de evidencia en cualquier sentido, nunca como una admisión.

`claimToken` solo se comunica a quien podría leer esa reclamación mediante `controlClaim`: es null sin `control:hold`, y null para un miembro con acceso limitado cuando la reclamación queda fuera de él. El resultado y el código se comunican igualmente. Un dispositivo fuera del acceso de un miembro limitado responde `DEVICE_NOT_FOUND`, exactamente igual que uno que no existe.

**Sin `control:hold`, a un miembro con acceso limitado solo se le responde a partir de las reclamaciones dentro de su acceso.** Una reclamación fuera de él, resuelta o no, no interviene en las entradas de ese miembro, exactamente como si nunca se hubiera colocado, y `claimGeneration` es null para ese miembro, porque el contador avanza con cada cambio de reclamación del inquilino. A un servicio de la plataforma y a cualquier llamante con `control:hold` se les responde a partir de todas las reclamaciones del inquilino y siempre reciben `claimGeneration`.

**Cuando la evidencia no se puede leer en absoluto**, toda la solicitud falla con el código de error de GraphQL `CONTROL_ADMISSION_UNAVAILABLE` y sin datos; nunca se sirve como entradas. Trata ese error, y cualquier otro fallo de esta consulta, como ausencia de evidencia, y no dejes que decida si tu propia operación continúa.

## Qué registra un comando {#command-evidence}

Desde la v1.11, la entrega de comandos registra evidencia de admisión de control una vez superadas las comprobaciones existentes. Se registra esta evidencia para los comandos individuales, los lotes y sus reintentos, los ciclos de campaña y los comandos de propuestas de agente aprobadas. El campo registrado `originClass` de los comandos y lotes está [cubierto desde v2.0](../deployment/versioning-policy.md#covered-interfaces). La aplicación efectiva de la admisión de control sigue en vista previa.

- **Sobre qué pregunta**: el efecto propio del comando, es decir, la clave del comando, la clase de origen que el comando registra, `DIRECT` para un comando individual y `BULK` para un lote, un reintento o una campaña. Sobre los comandos de una campaña se pregunta como `SCHEDULE`. Sobre una propuesta de agente aprobada se pregunta como `OPTIMIZATION` y como el agente que la propuso, nunca como la persona que la aprobó.
- **Qué guarda**: `ADMITTED`, `MANUAL_OVER_HOLD` o el código de rechazo que daría una versión posterior (`CONTROL_HOLD` o `CONTROL_CLAIM`), junto con la generación de reclamaciones con la que se evaluó la respuesta.
- **Nada actúa en función de ello.** Un comando cuya respuesta registrada es `CONTROL_HOLD` se encola, se despacha y se entrega exactamente igual que uno cuya respuesta es `ADMITTED`. En esta versión una retención no detiene, retrasa ni cancela ningún comando.
- **La falta de respuesta se registra como falta de respuesta.** Cuando la pregunta no se puede responder, el comando se crea como siempre y no guarda nada: la gestión de dispositivos sigue en la versión anterior durante una actualización gradual, no está accesible o va lenta, o responde algo que esta versión no puede leer por completo. Una pregunta sin respuesta nunca se registra como `ADMITTED`. La lectura está acotada a un segundo por pregunta y a cinco segundos para un lote entero. Los comandos creados antes de la actualización, o por un servidor de entrega de comandos de la versión anterior mientras se despliega la actualización, tampoco guardan nada.
- **Un servidor de entrega de comandos puede reutilizar durante un máximo de dos segundos la evidencia de que un inquilino nunca ha tenido una reclamación.** Los dos segundos se cuentan desde el envío de la solicitud de evidencia. Un comando para un dispositivo ya validado aún puede registrar `ADMITTED` con generación `0` a partir de la caché durante los dos segundos posteriores a la creación de la primera reclamación del inquilino. Si la evidencia ya ha vencido al consultar la caché y queda tiempo al encolar el comando, el servidor solicita evidencia actual a la gestión de dispositivos incluso si hay una actualización en segundo plano en curso. Los campos de evidencia quedan vacíos si no hay respuesta dentro de ese plazo o si la evidencia en caché vence antes de registrarse. Una propuesta de agente aprobada siempre requiere una respuesta nueva.

Para un inquilino con una retención activa, se suele enviar a device-management una solicitud de evidencia por cada comando individual y una por cada bloque de hasta 500 dispositivos distintos en un lote. Cada solicitud añadió unos milisegundos en la prueba de rendimiento de encolado. Para los inquilinos que nunca han tenido una reclamación, la prueba admite hasta 1 ms de latencia adicional en el p99 de los comandos individuales y hasta un 5 % en el p50 de los lotes. También informa del p99 de los lotes y presenta por separado la latencia de los inquilinos con retenciones activas. Esas cifras son informativas.

El registro se conserva para que una versión posterior actúe sobre él y todavía no es un campo de la API de GraphQL. Para ver cuánta evidencia se está recogiendo, lee `control_evidence_devices_total{path, outcome}` en la [referencia de métricas](../deployment/metrics-reference.md#command-delivery): una proporción sostenida de `unavailable` una vez terminada la actualización significa que la entrega de comandos no puede leer las respuestas de la gestión de dispositivos, y `shortcircuit` cuenta los dispositivos registrados sin preguntar.

## Registro en modo sombra en v1.13 {#shadow-journal}

En v1.13, todos los inquilinos usan `SHADOW`. Una retención de la misma clase registra `WOULD_REFUSE / CONTROL_HOLD` para los efectos masivos de una persona, incluidos sus propios lotes y reintentos de comandos. Las comprobaciones existentes siguen determinando si los comandos se ponen en cola.

Los operadores de la plataforma pueden consultar el modo solicitado, el efectivo y la revisión con `tenantControlAdmissionPolicy` en el endpoint GraphQL de administración. `setTenantControlAdmissionPolicy` acepta `INHERIT` o `SHADOW`, junto con la revisión actual y un motivo. Los procesos de evidencias actualizan sus copias locales de la política al procesar las observaciones.

El registro guarda por separado la decisión de control y el resultado real de la puesta en cola o de la escritura de atributos confirmada. Solo incluye la generación si se leyó o si se reutilizó desde la caché de dos segundos. Un tiempo de espera agotado registra `UNKNOWN / TIMEOUT`. Si el almacén de reclamaciones no está disponible, se registra `UNKNOWN / CLAIM_STORE_UNAVAILABLE`. El registro cubre la puesta en cola y el observador de atributos posterior a la confirmación. Los pods de versiones anteriores no generan entradas. Una caída del proceso o una interrupción prolongada puede dejar huecos. Los recuentos por hora y los resúmenes de puesta en cola siguen disponibles.

## Comprobar la preparación del inquilino {#control-readiness}

Con un token de identidad de administrador de instancia que tenga `tenant:read`, consulta `tenantControlAdmissionReadiness(tenant: ...)` en el endpoint GraphQL de administración. Usa `effectiveMode` y `blockers` para inspeccionar el estado actual. El resultado de preparación nunca activa el cumplimiento. El cumplimiento está desactivado, por lo que las retenciones se registran de inmediato. Los campos de retenciones pendientes en vista previa aparecen en el esquema, pero todavía no se crean retenciones pendientes. Espera a que termine la actualización de user-management antes de interpretar un resultado transitorio `DATABASE_GUARD_MISSING`.

El inventario opcional de escritores está desactivado de forma predeterminada. Para incluirlo en las comprobaciones de preparación, configura `claimReadinessCensus.enabled: true` en los valores de la instancia y aplícalos con `dcctl upgrade --values`. La identidad de actualización necesita permiso para crear el Role y el RoleBinding del espacio de nombres para inventariar los pods. Cuando `dcctl` proporciona la lista de imágenes verificadas, también necesita permiso para crear el ClusterRole y el vínculo para crear TokenReview de Kubernetes y consultar nodos, además de un Role y un RoleBinding en el espacio de nombres `kube-node-lease` para consultar los leases de los nodos. El Role del espacio de nombres permite consultar el StatefulSet `dc-nats`. Las nuevas réplicas de command-delivery deben verificar su contenedor y nodo con user-management antes de atender solicitudes. Esta comprobación requiere Kubernetes 1.30 o posterior. En un clúster anterior, `dcctl` rechaza `claimReadinessCensus.enabled: true` antes de cambiar nada. Usa el servicio `dc-nats` de la instancia en el puerto 4222. Las imágenes desconocidas y los contenedores sin verificar pueden seguir contando como posibles escritores antiguos. Las compilaciones locales, los registros o etiquetas personalizados y las actualizaciones que conservan imágenes antiguas omiten la lista verificada. El inventario no cambia si una retención bloquea una operación.

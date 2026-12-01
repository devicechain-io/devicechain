---
title: Retenciones de control
---

# Retenciones de control

**Vista previa.** Una retención de control es la reclamación registrada de una persona sobre un dispositivo, o sobre una versión publicada de un grupo dinámico de dispositivos: *esta persona retiene estos puntos, por este motivo, hasta este momento*. Las retenciones se sirven desde v1.11 en la API GraphQL de device-management y pueden cambiar en una versión menor.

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

```graphql
# schema: device-management
mutation {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: "2027-03-01T16:00:00Z"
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

---
title: Aplicar las retenciones de control
---

# Aplicar las retenciones de control

Desde la v2.0, un operador de la plataforma puede cambiar un inquilino de `SHADOW`, donde una [retención de control](./control-holds.md) solo registra, a `ENFORCE`, donde rechaza. La aplicación está en [vista previa](../deployment/versioning-policy.md#preview-interfaces), permanece desactivada para todos los inquilinos hasta que un operador la solicita y se activa inquilino por inquilino. Una actualización nunca la activa.

Mientras un inquilino aplica las retenciones, una retención activa rechaza las escrituras de configuración compartida y los comandos que cubre, con el código `CONTROL_HOLD`. La escritura o el comando directo de una persona sigue adelante. Se rechazan los lotes, los cambios masivos, las campañas, las reglas, los agentes y las cuentas de servicio. Un comando que ya está en cola no se envía mientras lo cubra una retención.

:::warning Una retención no es un enclavamiento físico

Un comando que ya ha llegado al bróker o al dispositivo no se puede retirar, y un dispositivo que ya ha descargado una actualización aún puede instalarla. Nunca uses una retención en lugar de un bloqueo físico.

:::

## A qué renuncia un inquilino {#costs}

Solo los comandos enviados a los dispositivos por MQTT 3.1.1 se comprueban frente a las retenciones hasta el momento del envío. Las demás vías para llegar a un dispositivo se cierran mientras el inquilino aplica las retenciones y se vuelven a abrir cuando regresa a `SHADOW`:

| Ruta cerrada | Qué se detiene |
| --- | --- |
| `MARK_COMMAND_SENT` | Se rechazan los transportes que toman comandos con `markCommandSent`. |
| `CONFIRM_COMMAND_DISPATCH` | Se rechazan los transportes que confirman un envío con `confirmCommandDispatch`. |
| `HTTP_PULL` | Los dispositivos no pueden recoger comandos por HTTP y se rechazan sus confirmaciones. |
| `DESIRED_CONFIGURATION` | La configuración deseada no se envía a los dispositivos. |
| `MQTT5` | Se detienen las conexiones de dispositivos MQTT 5. |
| Actualizaciones de firmware | Las nuevas asignaciones, los pasos de despliegue y las descargas esperan hasta que el inquilino regresa a `SHADOW`. |

Un dispositivo que recoge comandos por HTTP debe ejecutar un comando solo después de que su confirmación reciba un `204`. Si actúa antes, puede ejecutar un comando que la plataforma le rechaza después.

## Antes de empezar {#before}

- **Kubernetes 1.30 o posterior e imágenes de la versión instaladas por `dcctl`.** Las compilaciones locales y los registros o etiquetas personalizados no tienen una lista de imágenes verificadas, y sin ella ningún inquilino puede aplicar las retenciones.
- **El área update-management.** Los perfiles `default` y `full` la incluyen. En un perfil reducido, actívala primero.
- **Ningún receptor MQTT 5.** En una instancia que ejecuta el receptor MQTT 5 en vista previa, los inquilinos permanecen en `SHADOW`. La comprobación de preparación muestra `MQTT5_EXCLUSION_UNPROVEN`.
- **Un inquilino creado en la v2.0 con el censo de escritores activado.** Activa el censo antes de crear los inquilinos que deban aplicar las retenciones más adelante. Un inquilino creado sin él, o antes de la v2.0, nunca podrá aplicarlas, y la solicitud responde `TENANT_CREATION_HISTORY_UNAVAILABLE`. Las retenciones de ese inquilino siguen registrando.
- **Un inquilino cuyos comandos van por MQTT.** Un tipo de dispositivo en el canal de comandos `HTTP_PULL`, o un comando que alguna vez se entregó a un transporte LoRaWAN, LwM2M o Sparkplug, mantiene al inquilino en `SHADOW`.
- **Ninguna actualización de firmware sin terminar.** La ruta de firmware se cierra solo cuando el inquilino no tiene actualizaciones sin terminar ni descargas abiertas. Antes, deja que las actualizaciones terminen o cancélalas, y abandona toda actualización en estado `UNKNOWN`. Hasta entonces, `blockers` muestra `OTA_EXCLUSION_UNPROVEN`.
- **Una pausa en el trabajo automatizado.** Los comandos que estaban en cola antes del cambio se evalúan de nuevo y se pueden rechazar.

## 1. Activar el censo de escritores {#census}

Aplicar las retenciones solo es seguro cuando se conoce cada proceso que puede escribir en el inquilino. El censo permite que user-management consulte los pods de la instancia. La [sustitución de un dispositivo](../user-guide/devices.md) también lo necesita, y funciona con los inquilinos creados antes de activarlo. Añade esto a tu archivo de valores y aplícalo con `dcctl upgrade <provider> <instance> --values <file>`, sin `--skip-infrastructure`:

```yaml
claimReadinessCensus:
  enabled: true
```

`dcctl` comprueba primero la versión de Kubernetes y proporciona él mismo la lista de imágenes. Espera a que user-management, device-management y command-delivery terminen de desplegarse. Para aplicar las retenciones, crea el inquilino después.

Si el censo está activado pero no está listo, la creación de un inquilino se rechaza. Corrige la causa y créalo de nuevo con el mismo ID.

## 2. Poner el inquilino en SHADOW de forma explícita {#shadow}

Usa un token de identidad de administrador de instancia en el endpoint GraphQL de administración de user-management, `/api/user-management/admin/graphql`. Las lecturas requieren `tenant:read` y los cambios, `tenant:write`. Lee la política actual y establece `SHADOW` con su `activationRevision`:

```graphql
query Inspect($tenant: String!) {
  tenantControlAdmissionPolicy(tenant: $tenant) {
    requestedMode effectiveMode activationRevision effectiveRevision
  }
  tenantControlAdmissionReadiness(tenant: $tenant) {
    prepared active blockers { area code subject }
  }
  tenantControlActivation(tenant: $tenant) {
    requestId incarnation epoch phase effectiveMode active fenced blockers { area code subject }
  }
}
```

```graphql
mutation Shadow($tenant: String!, $revision: String!) {
  setTenantControlAdmissionPolicy(
    tenant: $tenant
    requestedMode: "SHADOW"
    expectedRevision: $revision
    reason: "Prepare for enforcement, change 642"
  ) {
    activationRevision effectiveRevision
  }
}
```

## 3. Usar cada vía una vez {#observe}

En los siete días anteriores al cambio, con el inquilino en `SHADOW`, haz una vez cada una de estas acciones:

1. Cambia un atributo compartido de un dispositivo.
2. Cambia un atributo compartido con un cambio masivo.
3. Envía un comando a un dispositivo.
4. Ejecuta una campaña que envíe un comando al menos a un dispositivo.

Usa un dispositivo de prueba que responda o da a los comandos un `expiresAt` corto. Un comando que nadie responde sigue en `SENT` hasta que caduca, a los siete días si no indicas menos, y el paso 4 lo espera. Los comandos deben enviarse de verdad. La comprobación de preparación muestra `PATH_OBSERVATION_MISSING` con la vía que aún falta.

## 4. Solicitar la aplicación {#enforce}

Ejecuta `Inspect` de nuevo. Copia `activationRevision` en `expectedRevision` y `effectiveRevision` en `expectedEffectiveRevision`, y elige un `requestId` nuevo:

```graphql
mutation Enforce($request: ControlActivationRequest!) {
  requestTenantControlEnforcement(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

```json
{
  "request": {
    "tenant": "acme",
    "expectedRevision": "1",
    "expectedEffectiveRevision": "1",
    "requestId": "ops-642-enforce",
    "reason": "Reviewed for change 642",
    "confirmRouteClosures": false
  }
}
```

| `phase` | Qué hacer |
| --- | --- |
| `BLOCKED` | No ha cambiado nada. Corrige lo que indica `blockers` y envía una solicitud nueva. |
| `CONFIRM_ROUTE_CLOSURES` | No ha cambiado nada. Lee qué rutas se cerrarían y qué cuesta cada una, y repite la solicitud con `confirmRouteClosures: true`. |
| `CLOSING_ROUTES` | Una ruta aún está terminando trabajo anterior. El cierre espera hasta que ningún comando del inquilino esté en `SENT`: pausa los envíos automatizados y deja que los comandos enviados terminen o caduquen. Un comando en `SENT` no se puede cancelar. Repite la misma solicitud. |
| `COMPLETE` | El inquilino aplica las retenciones cuando `active` es true y `fenced` es false. |

Si se pierde una respuesta, repite la misma solicitud con los mismos valores. No solicites a la vez la aplicación y el regreso a `SHADOW` para un mismo inquilino: la solicitud puede quedar bloqueada con sus rutas cerradas. Un regreso a `SHADOW` lo repara.

Si una solicitud no avanza, el registro de user-management indica el motivo. Para abandonarla, llama a `abortTenantControlActivation` con su `tenant`, su `requestId`, `incarnation` como `expectedIncarnation`, `epoch` como `expectedEpoch` y un `reason`; la llamada puede tardar hasta un minuto. Un regreso a `SHADOW` solo espera en cola detrás de una solicitud que aún no ha surtido efecto, y las rutas cerradas siguen cerradas hasta que esa solicitud se cancele o se complete.

Después coloca una retención sobre un dispositivo de prueba y envíale un comando en lote. El lote indica que ese dispositivo se rechazó con `CONTROL_HOLD`, y `controlClaims` responde `enforced: true`.

Una retención que cubre un comando en camino hacia el bróker espera a ese comando. En ese caso, `placeControlHold` responde con un error que pide reintentar. Repítelo con el mismo `requestId`. `pendingControlHold` muestra una retención en espera y `cancelPendingControlHold` la retira.

## Regresar a SHADOW {#return}

```graphql
mutation Return($request: ControlActivationRequest!) {
  returnTenantControlToShadow(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

Usa las mismas variables con las revisiones actuales, un `requestId` nuevo y tu motivo. No hace falta superar ninguna comprobación de preparación. El regreso espera con el bloqueo `CLAIMS_UNCONFIRMED` hasta que confirmes que las retenciones del inquilino dejan de tener efecto, aunque no tenga ninguna:

```graphql
query Claims($tenant: String!, $after: String) {
  tenantControlClaims(tenant: $tenant, after: $after) {
    generation live incarnation requestId epoch confirmed nextAfter
  }
}

mutation Confirm($request: ControlClaimsConfirmationRequest!) {
  confirmTenantControlClaims(request: $request) {
    requestId phase active blockers { area code subject }
  }
}
```

Lee todas las páginas de `tenantControlClaims`. Después envía `tenant`, `requestId`, un `reason` y un `incident`, con `incarnation` como `expectedIncarnation`, `epoch` como `expectedEpoch` y `generation` como `claimGeneration`. Si una retención cambia entretanto, vuelve a leer y a confirmar.

El regreso vuelve a abrir todas las rutas que cerró la solicitud. Si `tenantControlActivation` sigue mostrando una ruta cerrada, repite el mismo regreso.

Devuelve a `SHADOW` todos los inquilinos que apliquen las retenciones antes de desactivar el censo.

## Antes de una actualización {#upgrade}

Antes de actualizar la instancia a otra versión:

1. Devuelve a `SHADOW` todos los inquilinos que aplican las retenciones y espera a que cada regreso esté en `COMPLETE`.
2. Actualiza la instancia y espera a que termine el despliegue.
3. Vuelve a solicitar la aplicación para cada inquilino.

Si un inquilino sigue aplicando las retenciones cuando arrancan pods de otra versión, la aplicación se detiene con `RECOVERY_REQUIRED`. A partir de ese momento la plataforma no acepta ni envía comandos de ese inquilino hasta que un operador lo devuelve a `SHADOW`.

Aplicar valores modificados con `dcctl upgrade` en la misma versión no requiere estos pasos, siempre que cada pod reiniciado de user-management, device-management y command-delivery vuelva a estar listo en cinco minutos.

command-delivery solo arranca cuando user-management y device-management le responden. Si todos se reinician a la vez, los comandos de todos los inquilinos se reanudan poco después de que vuelva device-management. Durante cerca de medio minuto después de que arranque un pod nuevo de command-delivery, también en un reinicio gradual con varias réplicas, algunos comandos de un inquilino que aplica las retenciones pueden rechazarse con una respuesta que pide reintentar. Vuelve a enviarlos.

Si un dispositivo ya tiene un comando en espera, por ejemplo porque estaba sin conexión, los comandos siguientes los envía el barrido de entrega, cada 30 segundos de forma predeterminada, hasta que su cola queda vacía. Ocurre igual con todos los inquilinos. Con un flujo constante de comandos hacia un mismo dispositivo, puede durar tanto como el flujo. La espera no repite ningún comando, pero uno que caduca antes de su turno no se envía.

## Cuando un inquilino no se puede cambiar {#blockers}

| Bloqueo | Significado |
| --- | --- |
| `TENANT_CREATION_HISTORY_UNAVAILABLE` | El inquilino se creó antes de la v2.0 o sin el censo. Permanece en `SHADOW`. |
| `PATH_OBSERVATION_MISSING` | Una de las cuatro acciones anteriores no se ha visto en los últimos siete días. |
| `WRITER_UNVERIFIED`, `LIVE_OLD_WRITER` | El pod indicado no se puede verificar o ejecuta una versión anterior. Termina el despliegue o elimina el pod. |
| `USER_MANAGEMENT_RELEASE_UNPROVEN` | El pod de user-management indicado no está en la lista de imágenes verificadas. |
| `ROUTE_CLOSURE_REFUSED` | Una ruta no se puede cerrar. El campo subject indica por qué, por ejemplo un tipo de dispositivo en el canal `HTTP_PULL`. |
| `MQTT5_EXCLUSION_UNPROVEN` | La instancia ejecuta un receptor MQTT 5 o no se puede demostrar su ausencia. |
| `OTA_EXCLUSION_UNPROVEN` | La ruta de firmware sigue abierta, normalmente porque el inquilino tiene una actualización sin terminar. Termínala, cancélala o abandónala y repite la solicitud. |
| `RECOVERY_REQUIRED` | Un servicio de un inquilino que aplica las retenciones dejó de confirmar que las aplica. Devuelve el inquilino a `SHADOW` y solicita la aplicación de nuevo. |
| `ACTIVATION_KEY_MISSING`, `ACTIVATION_KEY_UNREADABLE` | Falta la clave de firma o la clave raíz de la instancia no la abre. Restaura los secretos. |

Un proceso de command-delivery que se detuvo mientras enviaba puede bloquear a todos los inquilinos. `blockedCommandPublishers` muestra esos procesos. Cuando tengas la certeza de que un proceso no puede volver, `assumeCommandPublisherSends` registra que sus envíos pueden haberse entregado. No se envían nunca más y la decisión no se puede deshacer.

---
title: Operar el área de automatización
---

# Operar el área de automatización

El área de automatización contiene las [intenciones declaradas](../guides/intents.md): cada una nombra un valor de configuración que debe mantener un grupo publicado de dispositivos. Una intención se observa y se informa sobre ella, y el área en sí no escribe en los dispositivos. Esta página es para quien opera la instancia: cómo activar el área, qué necesita, cómo comprobar sus controles de seguridad, qué significa la alerta de cambios masivos y cómo apagar y volver a encender el área.

Los recuentos de deriva en sombra comparan la intención con los registros deseados de DeviceChain. Usa `dcctl intent counts TOKEN` o `intentConfigurationCounts` para ver recuentos basados tanto en los registros deseados como en los últimos informes aceptados de los dispositivos. Para ver estos recuentos necesitas `intent:read` y `device:read` en todo el tenant. Usa `dcctl intent status TOKEN --watch` o `intentEvents` para seguir los cambios del ciclo de vida y de la evaluación.

El campo `automationInfo.limits.maxDevicesPerIntent` indica el límite de admisión. La versión 1.12 lo mantiene en 10 000 dispositivos por intención durante y después del despliegue. Una versión posterior podrá elevar el límite una vez que todos los pods de automatización y gestión de dispositivos puedan leer intenciones de mayor alcance.

## Qué hace el área en esta entrega {#what-it-does}

- Almacena intenciones, sus borradores y sus versiones publicadas, y comprueba una intención con device-management cuando se publica.
- Evalúa cada intención publicada en `SHADOW`: cada 15 segundos, cada pod lee de device-management los destinos de las intenciones que toca evaluar, como máximo dos a la vez, y registra lo que cambiaría cada intención en la propia base de datos del área. La [guía de intenciones](../guides/intents.md#shadow-evaluation) describe el estado, los planes y el informe de sombra que ofrece. Un pod que no puede demostrar que el broker rechaza a un cliente anónimo no evalúa nada hasta que puede. El chart incluye cinco alertas de automatización cuando están habilitadas las alertas. La [guía de alertas](./alert-runbook.md) describe `AutomationBrokerAcceptedAnonymousClient`, `IntentReconcilerBoundaryNotHeld`, `IntentEvaluationClaimsLost`, `IntentEvaluationsStalled` e [`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged).
- No escribe en los dispositivos ni crea cambios masivos. Una intención publicada queda en `SHADOW`. Cuando un administrador del tenant permite que [una intención aprobada actúe](../guides/intents.md#acting-intents), una versión preliminar desactivada de forma predeterminada, esta área confirma la aprobación a device-management cada minuto, y es device-management quien decide y crea cada cambio masivo. Solo funciona en un tenant que no aplica las retenciones de control y las reclamaciones.
- La [alerta de más abajo](#canary) avisa de inmediato si un cambio masivo lleva el nombre de una intención sin ese permiso.
- Las intenciones de configuración se gestionan mediante GraphQL y `dcctl intent`, y no desde la consola. Las intenciones de resultado (vista previa) están en la página de la consola **Operar > Intenciones**.

## Activar el área {#enable}

El perfil `full` despliega el área. Los perfiles `default`, `telemetry` e `ingest-only` no la despliegan, y `dcctl enable-area` la añade a cualquiera de ellos:

```bash
dcctl enable-area local my-instance automation --dry-run
dcctl enable-area local my-instance automation
```

Una instancia `full` de v1.18 ya ejecuta esta área, así que actualizar a v2.0 no la añade; cuenta su grupo de conexiones en el almacén relacional compartido al planificar las conexiones del despliegue. La actualización comprueba el presupuesto de conexiones del almacén antes de cambiar nada, y se rechaza, nombrando el área, si no hay espacio. En una instancia gestionada con `dcctl`, aumenta el presupuesto de conexiones de la base de datos del clúster volviendo a ejecutar su comando `dcctl install` original con un `--max-connections` mayor, y reintenta `dcctl upgrade`. Consulta [Añadir un área funcional más adelante](./bootstrap.md#enable-area).

Al activar el área la despliegas sin conceder acceso. Para consultar intenciones necesitas `intent:read` y para la mayoría de los cambios, `intent:write`. Ningún rol concede estos permisos por defecto. Para ver la vista previa de una intención, publicarla o volver a una versión anterior, también necesitas `device:read`. Puedes suspenderla con `intent:write` o `alarm:write`. Concede los permisos que necesites a un rol del tenant antes de usar `dcctl intent`.

El área se niega a ejecutarse con un broker de mensajes que no autentique a sus clientes, y `dcctl` se niega a desplegarla en uno. El motivo está más abajo.

## Qué tiene el área por sí misma {#credentials}

Al área se le da menos que a otras áreas, de forma deliberada:

| Qué | Nombre | Notas |
| --- | --- | --- |
| Inicio de sesión de base de datos | `<id>_automation`, en el Secret `dci-<id>-rdb-automation` | No posee nada y solo puede leer y escribir las filas que usa el área. Los pods inician sesión con él, nunca con el de la instancia. Comprueban sus propios privilegios al arrancar y se niegan a servir si el inicio de sesión puede hacer más. |
| Credencial de emisión | Secret `dci-<id>-mint-automation` | Permite al pod obtener tokens de servicio. Al menos 32 caracteres. |
| Configuración | Secret `dci-<id>-config-automation` | Una copia reducida de la configuración de la instancia sin ninguna credencial compartida. Un pod al que se le da el documento completo de la instancia, o cualquier clave fuera del conjunto reducido, termina al arrancar nombrando las claves. |
| Configuración de migración | Secret `dci-<id>-config-automation-migrate` | Solo la lee el Job de migración. |
| Claves de cursor de eventos de intenciones | Secret `dci-<id>-automation-intent-events` | El Deployment monta `intent-event-keys` si existe. |

`dcctl` gestiona los cinco Secrets. Si los gestionas tú, indica el nombre del Secret de acceso a la base de datos en `instance.areaDatabaseSecrets.automation`. El Secret de emisión se llama `dci-<id>-mint-automation` por defecto. Para usar otro nombre, indícalo en `instance.areaMintSecrets.automation`. Si usas `instance.existingSecret`, proporciona los dos Secrets de configuración reducida y asigna las sumas SHA-256 de sus respectivos documentos `instance` a `instance.areaConfigChecksums.automation` e `instance.areaMigrateConfigChecksums.automation`. Define `instance.areaDatabaseLoginGenerations.automation` con un valor nuevo cada vez que cambie la contraseña del inicio de sesión, para que los pods se reinicien con ella.

El área no tiene credencial de broker. Con `networkPolicy.enabled`, su salida es el DNS del clúster, user-management, device-management y el almacén relacional, además de los rangos de `networkPolicy.additionalAllowedCidrs`.

### El Job de migración {#migration-job}

El esquema del área lo aplica un Job, `<id>-automation-migrate`, que se ejecuta antes de cada instalación y actualización. Inicia sesión con el inicio de sesión de la instancia, crea el esquema y concede al inicio de sesión del área exactamente lo que puede hacer. La release lo espera.

Si falla, la release falla y no se avanza nada; `dcctl` imprime el registro del Job. Corrige lo que indica el registro y vuelve a ejecutar la actualización: el Job solo aplica lo que aún no está aplicado. Su límite de tiempo y sus reintentos son `areaMigration.activeDeadlineSeconds` y `areaMigration.backoffLimit`. Para leerlo tú mismo:

```bash
kubectl -n dci-my-instance get job my-instance-automation-migrate
kubectl -n dci-my-instance logs job/my-instance-automation-migrate
```

## La comprobación de la frontera del broker {#broker-boundary}

El área no tiene credencial de broker, así que su seguridad depende de que el broker autentique a todos los clientes. Al arrancar y cada 60 segundos, el área abre una conexión que no presenta ninguna credencial y la cierra en cuanto el broker responde.

- **Si el broker deja entrar esa conexión al arrancar,** el área no arranca, y su registro indica que se active la autenticación del broker.
- **Si el broker empieza a dejarla entrar más tarde,** el pod sale de los endpoints de su Service (`/readyz` responde 503). El área rechaza los cambios que requieren superar esta comprobación y devuelve `BOUNDARY_NOT_HELD`. Aún puedes suspender o retirar una intención, retirar una intención de resultado, revocar la aprobación o desactivar la actuación. El pod no se reinicia. Lo mismo ocurre cuando una comprobación no puede decidir, por ejemplo por una discrepancia de TLS, o cuando no se ha completado ninguna comprobación en tres minutos.
- Una conexión que la red rechaza antes de que el broker responda, como hace una política de salida, cuenta como rechazada.
- Ambas situaciones se despejan cuando una comprobación posterior vuelve a ser rechazada.

Cada comprobación se cuenta en `devicechain_automation_broker_probe_total`, etiquetada por `result` (`open`, `refused`, `unreachable` o `inconclusive`). Un resultado reciente `refused` o `unreachable` cumple la comprobación del límite. `refused` significa que el broker rechazó la conexión. `unreachable` significa que la red la denegó antes de que el broker respondiera, como puede ocurrir con una política de salida. **Cualquier aumento de `result="open"` significa que el broker admitió a un cliente que no presentó nada.** Activa la autenticación del broker y confirma que el contador deja de subir y que el pod vuelve a los endpoints de su Service.

## La alerta de cambios masivos {#canary}

Un cambio masivo solo puede llevar el nombre de una intención si device-management lo creó para una [intención que actúa](../guides/intents.md#acting-intents). device-management cuenta los demás cambios masivos almacenados cuyo iniciador empieza por `intent:`, en cualquier estado de ejecución y en todos los tenants, en `devicechain_devicemanagement_bulk_change_intent_initiated`. La alerta crítica `BulkChangesIntentInitiated` se activa de inmediato cuando el recuento es mayor que cero. Requiere las reglas de alerta del chart (`metrics.enabled` y `metrics.alerts`).

Trata una alerta activa como un evento de seguridad, no como ruido:

1. **Localiza el cambio masivo.** Lee los cambios masivos de cada tenant y mira el iniciador, que nombra la intención.
2. **Conserva las pruebas.** Deja el cambio masivo tal como está y conserva los registros de los pods de automatización y de device-management.
3. **Pausa cualquier cambio masivo en ejecución implicado,** con los controles descritos en [Cambios masivos](../guides/bulk-changes.md).
4. **Suspende o retira la intención nombrada** con `dcctl intent suspend` o `dcctl intent retire`, y revisa quién creó el cambio masivo y qué acceso tenía.
5. **Saca el área** con `dcctl disable-area`, más abajo, hasta entender la causa. Esto conserva sus datos.

El mismo texto está en la [guía de alertas](./alert-runbook.md#bulkchangesintentinitiated). La alerta no se despeja sola mientras exista un cambio masivo así.

## Apagar el área y volver a encenderla {#disable}

`dcctl disable-area` saca el área de una instancia en marcha y conserva sus datos:

```bash
dcctl disable-area local my-instance automation --dry-run
dcctl disable-area local my-instance automation
```

- Acepta las mismas opciones que `dcctl enable-area`: `--kube-context`, `--dry-run` y `--escrow-file`. Necesita `tofu` y la máquina que guarda el estado de la instancia, y se rechaza cuando tu `dcctl` es de una release distinta a la de la instancia.
- Se rechaza para un área que despliega el perfil de la instancia. En una instancia `full` el área forma parte del perfil, así que el comando lo indica y no cambia nada; usa un perfil que la omita, o déjala encendida y suspende o retira intenciones.
- Quita el Deployment y el Job de migración del área, después los Jobs y pods de migración fallidos conservados para leerlos, el inicio de sesión de base de datos del área y los cinco Secrets anteriores. El inicio de sesión se elimina solo si no posee nada; si posee algún objeto, el comando nombra los objetos y no elimina nada.
- **El esquema y las filas del área no se tocan.** Las intenciones, versiones y eventos siguen ahí, y una purga de tenant sigue borrándolos.
- Mientras el área está apagada, `dcctl intent` informa de que la instancia no sirve intenciones, y las intenciones no se observan ni se cambian.
- La siguiente `dcctl upgrade` no devuelve el área. Ejecuta `dcctl enable-area local my-instance automation` para hacerlo: crea un inicio de sesión y credenciales nuevos sobre los mismos datos.
- Una ejecución interrumpida o rechazada a medias se termina volviendo a ejecutar el comando. Tras una restauración de la base de datos, `dcctl upgrade` vuelve a crear el inicio de sesión y los Secrets del área si sigue habilitada.

Consulta [Quitar un área de nuevo](./bootstrap.md#disable-area) para el comportamiento completo.

## Qué no hay en esta entrega {#not-in-this-release}

Una intención no puede enviar comandos, no puede actuar en un tenant que aplica las retenciones de control y las reclamaciones y no puede actuar sin que una persona la inicie tras una revisión. `ACTIVE` no se usa.

---
title: Fallos de ingesta
sidebar_position: 7
---

# Fallos de ingesta {#ingest-failures}

La página **Fallos de ingesta** lista los eventos que la plataforma rechazó o no pudo almacenar, del más reciente al más antiguo. Ábrela cuando un dispositivo dice que envía y no aparece nada: la página te dice si la plataforma rechazó los eventos y por qué. Este capítulo es para los miembros que gestionan dispositivos.

Es un informe, no una cola. No se reenvía nada y los eventos originales no se guardan en los datos de tu tenant. Corrige la causa y los siguientes eventos del dispositivo se aceptan.

Usa `dcctl events failed --provenance` para ver el tipo de identidad y el dispositivo de destino cuando se hayan registrado. Los fallos registrados antes o durante una actualización gradual pueden carecer de procedencia. Esos registros muestran `unknown` (desconocido) y nunca cumplen los requisitos para la reproducción.

## Quién puede verla {#who}

La página requiere la autorización `device:write`, la que tienen los miembros que gestionan dispositivos y por tanto pueden actuar ante un rechazo. No forma parte de la base de solo lectura que tiene todo miembro y no se ofrece a un miembro cuyo acceso está limitado a algunos clientes. Un miembro sin la autorización que abre la página ve una nota que lo indica, y la página no pide nada a la plataforma.

## Abrir la página {#open}

Elige **Monitor → Fallos de ingesta** en la barra lateral. La página también puede abrirse ya filtrada: la página de detalle de un dispositivo enlaza aquí con ese dispositivo cuando se rechazaron eventos suyos en las últimas 24 horas, y la pestaña **Decodificador** de un perfil de dispositivo enlaza con el motivo **Fallo del decodificador**.

## Leer una fila {#rows}

Cada fila es un evento rechazado.

| Columna | Significado |
| --- | --- |
| **Registrado** | Cuándo registró la plataforma el rechazo. Es el reloj de la plataforma, no el del dispositivo. |
| **Motivo** | Por qué se rechazó el evento. Una fila con el motivo **Otro motivo** muestra además su código de motivo. |
| **Token del dispositivo** | El token que nombró el emisor. Es lo que afirma el emisor, no una prueba de que el dispositivo exista. Una fila que dice **Más registros de este motivo** representa los registros que exceden el límite de avalancha, más abajo. |
| **Lo que indicó la plataforma** | El texto de la propia plataforma, abreviado. Debajo, **El evento original ya no se conserva; solo queda este resumen.** o **El original no se conservó.** indica qué ocurrió con el evento en sí. |
| **Agrupados además** | **+N más**: cuántos registros adicionales del mismo motivo y del mismo dispositivo se contaron en esta fila. |

## Motivos {#reasons}

Las etiquetas sobre la tabla son los motivos. Cada una muestra cuántos registros de ese motivo contó la plataforma en el intervalo elegido, y una ayuda emergente explica qué significa. Elige una etiqueta para ver solo ese motivo; vuelve a elegirla, o elige **Todos los motivos**, para quitar el filtro. Con un motivo elegido, la página también nombra los dispositivos más afectados.

| Motivo | Qué ocurrió |
| --- | --- |
| **Dispositivo desconocido** | Ningún dispositivo tiene el token que nombró el emisor. Registra el dispositivo o corrige el token que envía. |
| **Credencial rechazada** | La credencial que presentó el dispositivo faltaba o era incorrecta. Revisa la credencial del dispositivo. |
| **No es dispositivo de esta pasarela** | Una pasarela publicó para un dispositivo que no tiene asignado o que no existe. |
| **Dispositivo deshabilitado** | El dispositivo existe y se ha deshabilitado. |
| **Mensaje inválido** | No se pudo leer el mensaje, o se rechazó un valor suyo. El texto del error indica cuál. |
| **Error de la plataforma** | No se pudo alcanzar un servicio de la plataforma que el evento necesitaba, o falló el almacenamiento del evento. No puedes corregirlo desde el dispositivo; avisa a tu operador. |
| **Alias de integración cambiado** | El evento de una integración nombró un dispositivo que ya no tiene el alias con el que se asoció. |
| **Fallo del decodificador** | Un decodificador de payload no pudo convertir un uplink en lecturas. El comienzo del error indica por qué. Abre el perfil del tipo de dispositivo, pestaña **Decodificador**, para ver los fallos conservados y probarlos. |
| **Otro motivo** | Un motivo para el que esta versión de la consola no tiene texto. La fila lleva su código de motivo. |

Para saber qué revisar en cada motivo, consulta [Por qué no aparecen los datos de mi dispositivo](../guides/why-isnt-my-data-showing-up.md#reasons).

## Acotar la lista {#filters}

- **Intervalo**: **Última hora**, **Últimas 24 horas** (el predeterminado) o **Últimos 7 días**. La plataforma conserva los registros durante una ventana de retención que fija un operador, siete días por defecto, así que un intervalo más largo muestra simplemente lo que aún se conserva.
- **Motivo**: las etiquetas descritas arriba.
- **Dispositivo**: escribe un token de dispositivo en **Filtrar por token de dispositivo…** para ver solo los rechazos de ese dispositivo.

La lista muestra 25 filas por página. Si nada coincide, la página lo indica y añade que un dispositivo cuyos datos faltan por otra causa no aparece aquí: por ejemplo, los eventos de un dispositivo deshabilitado se descartan y se cuentan, no se listan.

## Por qué una fila puede representar muchos eventos {#flood-bound}

Una flota con una credencial equivocada puede sufrir miles de rechazos por segundo, y una lista que guardara cada uno sería inútil. Por eso la plataforma conserva como máximo 10 registros por hora por dispositivo y motivo, y cuenta el resto en el más reciente (**+N más**). Detalla como máximo 1.000 registros por hora por motivo entre todos los dispositivos; el resto se cuenta en una sola fila marcada **Más registros de este motivo**. Las cifras de las etiquetas de motivo incluyen todo lo agrupado.

## Desde la línea de comandos, y las dead letters {#cli}

`dcctl events failed` lee los mismos registros como miembro del tenant, con el mismo requisito `device:write`, y `--summary` los cuenta por motivo como hacen las etiquetas. Consulta la [referencia de comandos](../reference/dcctl.md#dcctl-events-failed).

Estos registros no son dead letters. Un fallo de ingesta es un evento rechazado en la entrada, y el registro es tuyo para leerlo. Una dead letter es un mensaje del que un servicio de la plataforma desistió después de aceptarlo y se conserva para los operadores; se lee con `dcctl dead-letters` y no aparece aquí.

## Reproducir telemetría recuperable {#replay}

Después de corregir la causa, previsualiza el reintento con el permiso `device:write` para todo el inquilino. La vista previa verifica el archivo conservado y el dispositivo actual sin crear un trabajo ni escribir eventos.

```sh
dcctl events failed replay -t acme --email ops@example.com --password "$DC_PASSWORD" \
  --reason decode-failed --device sensor-17 --since 6h --dry-run
```

Quita `--dry-run` para enviar el trabajo. Cada selector acota el mismo conjunto. Puedes repetir `--id` con los identificadores opacos de `dcctl events failed -o json` o usar `--source-area` para filtrar por el servicio que registró el fallo. Una solicitud GraphQL puede consultar hasta 100 candidatos en total. Cada inquilino puede enviar una solicitud de recuperación por segundo en todo el servicio, con una ráfaga de diez. Las previsualizaciones de solo lectura tienen un límite independiente de hasta una solicitud por segundo por inquilino, con una ráfaga de hasta diez entre todas las réplicas configuradas. El chart reparte ese límite entre las réplicas de event-management. Define el número de réplicas en el chart para actualizar la cuota de todos los pods. En un despliegue personalizado, configura `DC_REPLAY_PREVIEW_REPLICAS` en todos los pods de event-management con el número total de réplicas y reinícialos cuando cambie. Las previsualizaciones admiten hasta diez réplicas. El servicio solo crea un trabajo si la selección contiene elementos pendientes. El trabajador realiza hasta diez intentos por segundo por inquilino, con una ráfaga de diez. Las lecturas recuperadas solo usan lo que la ingesta en directo deja libre del límite de lecturas del inquilino, de modo que la reproducción y la ingesta en directo juntas no lo superan.

La reproducción requiere una credencial directa y que la misma encarnación del dispositivo siga habilitada al guardar el evento. Si el broker o el transporte solo acredita el token del dispositivo, el resultado es `BROKER_ASSERTED`. Un mensaje en cola puede sobrevivir al dispositivo que lo publicó y el token puede reutilizarse. Pide al remitente que reenvíe los datos si recibe este código o si falla la autenticación o la delegación. La reproducción recupera el historial de eventos sin ejecutar las actualizaciones de estado ni las automatizaciones en tiempo real.

- `WOULD_REPLAY` indica que se superaron las comprobaciones de lectura. El archivo puede caducar o el dispositivo puede cambiar antes de la ejecución.
- `REPLAYED` indica que se guardó el evento. `DUPLICATE` indica que ya estaba guardado o recuperado.
- `NOT_REPLAYABLE` incluye un código de rechazo. `STILL_FAILING` incluye el nuevo motivo del fallo.
- `PAYLOAD_GONE` indica que ya no hay una carga útil recuperable. `PENDING` indica que el trabajo espera su ejecución o una dependencia. `UNAVAILABLE` indica que la vista previa no pudo completar las comprobaciones de lectura.

El servicio registra la identidad del solicitante, los selectores y los resultados. La CLI muestra los identificadores del trabajo y de la solicitud. Si se interrumpe, repite el comando con los mismos selectores y `--request-id` para recuperar el trabajo original. Usa fechas absolutas si vas a reutilizar el identificador.

Habilita `instance.config.infrastructure.messaging.failedEventReplay` cuando todos los pods de resolución y persistencia ejecuten la versión con seguimiento de origen y se haya retirado la cuenta compartida transitoria del broker. La reproducción registra como punto de corte la posición actual del broker para cada generación del flujo de origen. Solo se admiten los orígenes posteriores a su punto de corte y los fallos de los últimos 31 días. Volver a crear un flujo de origen establece un nuevo punto de corte. Los dispositivos registrados antes de la primera activación conservan sus claves de evento. Los nuevos dispositivos directos usan claves por encarnación, lo que permite a un dispositivo de reemplazo reutilizar el token y los identificadores alternativos de su predecesor. Device-management sigue protegiendo la habilitación, la inhabilitación y la eliminación de dispositivos al desactivar la vista previa. Si usas un broker externo, aplica los permisos vigentes de cada servicio que genera `dcctl broker permissions --instance-id acme` antes de actualizar device-management, aunque la vista previa siga desactivada. Antes de volver a una versión anterior a esta protección, deja que terminen las réplicas de event-management que ejecutan la reproducción. La reproducción requiere que los bloqueos del broker duren al menos 30 segundos. Si duran menos, la API de reproducción indica el motivo y siguen funcionando las API de dispositivos, la resolución y la persistencia ordinaria. Corrige la duración y reinicia los servicios de reproducción para activar la vista previa. Aplica el cambio al actualizar la infraestructura para que el broker conceda los permisos a las cuentas dedicadas. Si usas un broker externo, genera los permisos con `dcctl broker permissions --instance-id acme --failed-event-replay`.

### Activar la reproducción {#enable-replay}

La reproducción nunca ralentiza ni rechaza la telemetría en directo. Los servicios de ingesta admiten las lecturas nuevas por su cuenta, igual que con la reproducción desactivada, e informan cada segundo de cuántas han admitido. La reproducción solo usa lo que ese tráfico en directo deja libre del límite de lecturas del inquilino. Espera mientras el tráfico en directo ocupa todo el límite, mientras la contención frena al inquilino, mientras aún no se conoce el límite del inquilino o mientras ningún servicio de ingesta ha informado. La ingesta en directo nunca espera a event-management, así que un event-management lento, reiniciándose o ausente le cuesta tiempo a la reproducción, no lecturas.

Activa la reproducción en una actualización propia, cuando todos los pods ejecuten v1.12. `dcctl upgrade` se niega a activarla mientras sigan ejecutándose pods de una versión anterior, y el chart la rechaza en la actualización que mueve event-management desde una versión anterior. Actualiza con la reproducción desactivada, deja que termine el despliegue y después actívala.

La primera actualización que activa la reproducción sustituye los pods de event-management con un despliegue Recreate, así que habrá una breve pausa en la persistencia de eventos. Ningún proceso que escribía eventos antes de activar la reproducción puede seguir en marcha cuando esta empieza. Las actualizaciones, los reinicios y las versiones posteriores son despliegues graduales normales. Desactivar y volver a activar la reproducción también se despliega de forma normal. Device-management siempre se despliega de forma gradual, así que el inicio de sesión de los dispositivos, la renovación de credenciales y el registro en la primera conexión siguen funcionando. Un despliegue que genera el chart sin leer el clúster no puede distinguir el primer despliegue de los siguientes, de modo que recrea event-management en cada despliegue mientras la reproducción esté activada.

Un problema de la reproducción desactiva la reproducción, nunca el servicio. La reproducción queda desactivada en un pod, con el motivo en su registro de errores y en la alerta `FailedEventReplayUnavailable`, cuando:

- la configuración montada y el ajuste `failedEventReplayEnabled` del chart no coinciden. Con `instance.existingSecret`, mantén el mismo valor de `infrastructure.messaging.failedEventReplay` en las entradas `instance` e `instance-runtime` y haz que `failedEventReplayEnabled` coincida. El chart rechaza la actualización cuando puede ver la discrepancia.
- falta una cuenta de reproducción del broker o la clave de capacidad, o el broker las rechaza. Revisa los Secrets de las cuentas de reproducción y, con un broker externo, sus permisos de reproducción.
- el resolutor de reproducción de device-management no responde.
- la reproducción se activó por primera vez sin un despliegue Recreate de event-management (motivo `writer_drain_unproven`). Actualiza una vez con `functionalAreas.event-management.strategy` en `Recreate`, o desactiva la reproducción y vuelve a activarla en dos actualizaciones.

En todos los casos siguen funcionando la persistencia de eventos, las consultas, las API de dispositivos y la ingesta en directo.

## Relacionado {#related}

- [Por qué no aparecen los datos de mi dispositivo](../guides/why-isnt-my-data-showing-up.md): qué revisar en cada motivo, la retención y la alerta que reciben los operadores.
- [Dispositivos](./devices.md): la página de cada dispositivo, que enlaza aquí.
- [La consola de un vistazo](./console-at-a-glance.md): dónde está **Fallos de ingesta** en la barra lateral.

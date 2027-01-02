---
title: Operar DeviceChain como servicio
---

# Operar DeviceChain como servicio

Si operas DeviceChain para varios clientes, cada cliente tiene su propio **inquilino** en tu
instancia. Los inquilinos comparten los servicios de la instancia, y cada uno tiene sus propios
dispositivos, eventos, ajustes y miembros (consulta [Multitenencia](../concepts/multi-tenancy.md)).

Como **operador de la instancia**, decides qué inquilinos admitir, a qué tiene derecho cada uno y
quién puede entrar en él. También puedes exportar un registro diario de lo que usó cada inquilino.

Esta página sigue a un inquilino, `acme`, desde el día en que se incorpora hasta el día en que
termina su servicio. Las pantallas que menciona se describen por completo en
[Administración de la instancia](../user-guide/administering-the-instance.md); esta página las
ordena como las usa un operador y añade el registro de uso y su exportación.

## El ciclo de vida de un vistazo {#the-lifecycle-at-a-glance}

| Etapa | Dónde | Detalles |
| --- | --- | --- |
| Decidir qué ofreces | **Inquilinos → Niveles** | [Niveles](../user-guide/administering-the-instance.md#tiers) |
| Incorporar un inquilino | **Inquilinos → Lista** y luego **Identidades → Lista** | [Crear un inquilino](../user-guide/administering-the-instance.md#crear-un-inquilino) |
| Cambiar su servicio | La página del inquilino | [Los ajustes de un inquilino](../user-guide/administering-the-instance.md#a-tenants-settings) |
| Informar de lo que usó | `dcctl usage export` | [Exportar el uso](#exporting-usage) más abajo |
| Terminar su servicio | La página del inquilino y luego **Inquilinos → Eliminaciones de inquilinos** | [Eliminación de inquilinos](./tenant-deletion.md) |

Inicia sesión como superusuario para llegar a estas pantallas. Entras en la consola de
administración sin elegir un inquilino.

## Decidir qué recibe un inquilino {#deciding-what-a-tenant-gets}

Un **nivel** es un paquete con nombre de límites y derechos, y los niveles los defines tú. Podrías
ofrecer un nivel *Piloto* para evaluaciones y un nivel *Estándar* para clientes en producción.

Un nivel lleva los **límites máximos** por defecto que heredan sus inquilinos: las tasas y ráfagas
de ingesta, de salida y de redacción con IA, el límite de comandos retenidos, los límites de
geocercas y los demás límites de un solo número. Deja un campo en blanco para usar el valor por
defecto de la plataforma, que es un límite real, nunca ilimitado. Un nivel también puede:

- fijar una **Prioridad de reducción**, que decide qué inquilinos siguen funcionando más tiempo
  cuando la plataforma está bajo presión. Es una preferencia, no un límite;
- exigir la autenticación en dos pasos para los inicios de sesión con contraseña, que un inquilino
  del nivel no puede desactivar;
- elegir qué modelos de IA pueden usar sus inquilinos, en una instancia que ejecuta el servicio
  opcional de IA.

El color de un nivel y su posición en la lista son solo de presentación. Definir un nivel no cambia
nada hasta que se crean inquilinos en él o se mueven a él. Consulta
[Niveles de inquilino y empaquetado](../concepts/tenant-tiers.md) y
[Gobernanza y cuotas](../concepts/governance.md).

## Incorporar un inquilino {#bringing-a-tenant-on-board}

Crear un inquilino añade un registro al registro de inquilinos de la instancia. No hay nada que
instalar para cada cliente.

1. Abre **Inquilinos → Lista** y elige **Nuevo inquilino**.
2. Escribe el nombre del cliente. DeviceChain genera el **ID del inquilino** (un UUID), que identifica
   al inquilino en toda la plataforma y no se puede cambiar después; cópialo desde la página del
   inquilino. El resto de esta página llama `acme` al inquilino de ejemplo para facilitar la lectura.
3. Elige su **Nivel**.
4. Deja en blanco los límites individuales siempre que el inquilino deba heredar el valor de su
   nivel.
5. Elige **Crear inquilino**.

Para dar acceso a alguien, abre **Identidades → Lista**, abre una identidad existente o crea una con
**Nueva identidad**, y en **Membresías** elige el inquilino en **Añadir a inquilino**, elige los
roles de inquilino de la persona y elige **Añadir membresía**. Una persona puede pertenecer a varios
inquilinos, con roles distintos en cada uno, y un miembro corriente no necesita ningún rol de
sistema.

A partir de ese momento, los propios administradores del cliente pueden gestionar sus miembros,
invitaciones y roles. Consulta
[Miembros, roles y usuarios de cliente](../user-guide/members-roles-and-customer-users.md).

## Cambiar el servicio de un inquilino {#changing-a-tenants-service}

Abre `acme` en **Inquilinos → Lista**. Su pestaña **Básico** lo mueve a otro nivel. Su pestaña
**Ajustes** hace una excepción solo para este inquilino: por ejemplo, una ráfaga de ingesta mayor
mientras los demás inquilinos del mismo nivel conservan la suya. **Guardar cambios** guarda las dos
pestañas a la vez, y un cambio de nivel se aplica en menos de un minuto, sin reinicio.

Un ajuste se resuelve en este orden:

1. La anulación propia del inquilino.
2. El nivel del inquilino.
3. El valor por defecto de la plataforma.

La pestaña **Ajustes efectivos** muestra, para cada límite, el valor del nivel, la anulación del
inquilino y el valor en vigor. Borra una anulación y guarda para que el inquilino vuelva a heredar.
Cuando cambias un nivel, todo inquilino que hereda ese ajuste recibe el cambio; un inquilino con su
propia anulación la conserva. Un nivel no se puede eliminar mientras haya algún inquilino en él.

Para suspender el acceso sin terminar el servicio, elige **Deshabilitar** en la página del
inquilino. Sus miembros no pueden entrar hasta que elijas **Habilitar**. Un superusuario de la
instancia aún puede entrar en un inquilino deshabilitado, y cada una de esas entradas queda
auditada.

## Leer el uso de un inquilino {#reading-a-tenants-usage}

DeviceChain lleva un registro diario de los eventos que recibió de cada inquilino y de los
dispositivos que los enviaron. Un día va de medianoche a medianoche UTC, y cada cifra de eventos
se cuenta por el momento en que la plataforma **recibió** un evento, no por la fecha del evento: una lectura con
fecha del lunes recibida el martes cuenta para el martes.

El registro se lee con `dcctl usage export` (más abajo), o con la consulta `tenantEventUsage` de la
API de administración de event-management en `/api/event-management/admin/graphql`, que acepta un
token de identidad con la autoridad `usage:read`. Consulta la [API de GraphQL](../reference/graphql-api.md).

Cada día lleva cuatro cifras obtenidas de esos eventos.

| Campo | Qué cuenta |
| --- | --- |
| `eventsIngested` | Eventos recibidos durante el día. Un evento con varias lecturas cuenta una vez, y un duplicado reentregado se almacena una vez y se cuenta una vez. |
| `devicesActive` | Dispositivos distintos que enviaron al menos un evento durante el día. |
| `devicesPeak` | El mayor número de dispositivos distintos con un evento en una sola hora UTC del día. |
| `devicesAvg` | La media de los 24 recuentos horarios de dispositivos distintos del día. Una hora sin eventos, o una que aún no es definitiva, cuenta como cero. |

DeviceChain también registra un evento cada vez que un dispositivo se conecta y cada vez que se
desconecta, y estos cuentan como cualquier otro. Por eso, un dispositivo que solo se conecta es un
dispositivo activo ese día. Un dispositivo registrado que no se conecta ni envía nada no aparece en
ninguna de estas cuatro cifras; sí se cuenta en [`registeredDevices`](#dimensions).

Por ejemplo, si los mismos diez dispositivos permanecen conectados y envían cada uno un evento en cada
hora de un día entero, el día marca 240 eventos, 10 dispositivos activos, un pico de 10 y una media
de 10. Cada conexión o desconexión durante el día añade un evento.

El registro informa y nunca impone: nada en él limita, regula ni factura a nadie.

### Dispositivos registrados y comandos aceptados {#dimensions}

El mismo día tiene además dos cifras que no salen de los eventos. `tenantEventUsage` las devuelve,
`dcctl usage export` las añade con `--include-dimensions` y el
[informe publicado](#publishing-usage) las contiene.

| Campo | Qué cuenta |
| --- | --- |
| `registeredDevices` | Dispositivos registrados en el inquilino al final del día UTC, incluidos los que no envían nada y los deshabilitados. |
| `commandsAccepted` | Comandos aceptados para el inquilino durante el día. Un lote cuenta uno por cada dispositivo que admite; los rechazos, las repeticiones idempotentes y los intentos de entrega no suman nada. |

Una cifra que no está disponible queda vacía (`null` en la API y en JSON), nunca en cero, y
`complete` no dice nada sobre estas dos. `registeredDevices` queda vacía en un día anterior al
comienzo del recuento, o en uno cuya instantánea de medianoche se perdió.

Los comandos aceptados se cuentan desde el primer día UTC completo después de instalar el contador:
el día siguiente a instalar la instancia, o a actualizarla desde una versión sin el contador. El
propio día de la instalación o de la actualización no tiene cifra, así que un proveedor que recopile
tus [informes publicados](#publishing-usage) muestra un día sin datos en ese mes.

Las llamadas de inferencia de IA admitidas y los envíos de conectores intentados se cuentan aparte,
como cotas inferiores (vista previa): `--include-admissions ai,connectors` los añade a una
exportación. No hay ninguna cifra de almacenamiento.

### Cuándo son definitivas las cifras de un día {#complete}

Cada día lleva también `complete`. Compruébalo antes de usar las cifras de eventos del día.

- **`true`** significa que las 24 horas del día son definitivas. Las cifras de eventos de un día
  completo no cambian nunca.
- **`false`** significa que el día sigue en curso o no se ha medido por completo. Un cero en un día
  así significa *aún no medido*, no *nada usado*.

Una hora pasa a ser definitiva diez minutos después de terminar, y la plataforma busca horas listas
para cerrar cada cinco minutos, así que un día en curso va con un retraso de algo más de una hora.
Tras una interrupción, se pone al día unas pocas horas cada vez.

Dos tipos de evento se almacenan y se sirven como cualquier otro, pero quedan fuera del registro:

- un evento almacenado más de diez minutos después de terminar su hora, porque esa hora ya era
  definitiva;
- en una instancia actualizada desde una versión anterior, un evento recibido después de la
  actualización pero con fecha dentro de la parte del almacén de eventos que la versión anterior ya
  había comprimido.

Así que `complete` indica que el recuento ha terminado; no certifica que se contara cada evento
almacenado. Para un extracto mensual, comprueba todos los días del mes y, si el último día aún está
en curso, vuelve a exportar el periodo cuando esté completo.

## Exportar el uso {#exporting-usage}

`dcctl usage export` escribe el registro de todos los inquilinos, o de uno, en CSV o JSON. La
identidad con la que inicias sesión necesita `tenant:read` en user-management y `usage:read` en
event-management.

Indica el primer y el último día como `YYYY-MM-DD`; ambos se incluyen. Una exportación cubre como
máximo 366 días, a partir del 1970-01-01 o después. Para exportar noviembre de todos los inquilinos
registrados, incluidos los deshabilitados:

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --from 2026-11-01 --to 2026-11-30 \
  --output november.csv
```

Añade `--otp` cuando tu inicio de sesión necesite un segundo factor. Para exportar un solo inquilino
en JSON, indica su token exacto con `--tenant`:

```bash
dcctl usage export \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --tenant acme \
  --from 2026-11-01 --to 2026-11-30 \
  --format json --output acme-november.json
```

CSV es el formato por defecto y, sin `--output`, el resultado va a la salida estándar. Hay una fila
por inquilino y día, ordenadas por token de inquilino y luego por día. La cabecera CSV es:

```csv
tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete
```

Con `--include-dimensions`, las columnas `registeredDevices` y `commandsAccepted` van al final,
después de las columnas de admisiones, si las hay. Úsalo cuando todos los pods en servicio estén
actualizados.

:::note ¿Qué nivel aparece en la exportación?

La columna `tier` es el nivel del inquilino cuando el comando lee el registro, no el nivel que tenía
ese día. Si mueves `acme` de Piloto a Estándar y luego exportas el mes pasado, todas las filas dicen
Estándar. Si tus cargos dependen del nivel en vigor un día concreto, anota cuándo cambias el nivel
de un inquilino.

:::

La exportación se publica solo después de leer y comprobar cada inquilino y día seleccionados. Si
la eliminación de un inquilino seleccionado ha empezado, antes o durante la exportación, el comando
falla: sale con estado 1, no escribe nada en la salida estándar y deja intacto un archivo de salida
existente. Una exportación correcta aún puede contener filas con `complete=false`, así que
comprueba esa columna.

Todos los indicadores están en la
[referencia de `dcctl usage export`](../reference/dcctl.md#dcctl-usage-export).

## Terminar el servicio de un inquilino {#ending-a-tenants-service}

**Deshabilita** el inquilino si el cliente puede volver. **Elimínalo** cuando su servicio haya
terminado; la eliminación no se puede deshacer.

:::caution Exporta antes de eliminar

Una eliminación borra el registro de uso del inquilino junto con el resto de sus datos, y
`dcctl usage export` rechaza un inquilino cuya eliminación ha empezado. Exporta y comprueba antes
cada periodo que necesites.

:::

1. Quita las membresías del inquilino: en la página de identidad de cada miembro, en
   **Membresías**, elige **Quitar**, también para una membresía deshabilitada. Un inquilino que aún
   tiene membresías se rechaza. Una membresía gestionada por una conexión de proveedor de identidad
   no se puede quitar mientras esa conexión siga sirviendo al inquilino; primero haz que la conexión
   deje de servirlo.
2. Abre `acme` en **Inquilinos → Lista**, elige **Eliminar** y confirma.

El inquilino queda deshabilitado y marcado como **Eliminando**, y sus miembros ya no pueden iniciar
sesión en él ni renovar sus sesiones. Un token de acceso ya emitido puede seguir siendo válido hasta
que caduque, 15 minutos desde su emisión por defecto. Los datos del inquilino se borran después en
segundo plano, y su token queda retirado de forma permanente. La eliminación termina al menos 12 horas
después con los ajustes por defecto.

### Seguir una eliminación {#following-a-deletion}

La pestaña **Eliminación** del inquilino y **Inquilinos → Eliminaciones de inquilinos** muestran a qué espera la
eliminación y el estado de cada sistema de almacenamiento; consulta
[Eliminar un inquilino](../user-guide/administering-the-instance.md#eliminar-un-inquilino). Dos
hitos importan al cerrar la cuenta de un cliente:

- **Borrado** (*erased*): todos los sistemas de almacenamiento han informado de que están limpios y
  siguen limpios durante la ventana de asentamiento, cinco minutos por defecto. El token sigue
  reservado.
- **Completada** (*complete*): la eliminación ha terminado y el token queda retirado de forma permanente.
  El registro se conserva en **Inquilinos → Eliminaciones de inquilinos**, donde **Completadas** lo filtra.

La misma comprobación se ejecuta desde la línea de comandos, y sale con un estado distinto de cero
salvo que se alcance el objetivo:

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD"
```

Por defecto comprueba el borrado. Para esperar a que termine la eliminación e imprimir el registro en JSON:

```bash
dcctl tenant-deletion status acme \
  --server dc.example.com --tls \
  --email ops@example.com --password "$DC_PASSWORD" \
  --wait --until complete --timeout 24h -o json
```

Puede haber varias eliminaciones antiguas. Cuando el inquilino ya no existe, el comando informa de la
eliminación completada más reciente del token e imprime su época (*epoch*). Pasa `--epoch` para
vincularlo a una eliminación concreta. Consulta [Eliminación de inquilinos](./tenant-deletion.md)
para ver la cronología completa y qué puede dejar una eliminación abierta.

## Permitir que un proveedor recopile el uso (vista previa) {#publishing-usage}

Una instancia puede publicar su uso diario cerrado para un proveedor que se ocupa de varias
instancias. El proveedor no necesita iniciar sesión en DeviceChain en tu instancia. Lee las cifras en
Kubernetes con el acceso de solo lectura que ya tiene para el inventario.

1. Añade esto a tu archivo de valores y aplícalo con `dcctl upgrade --values`. El archivo sustituye al
   archivo de valores anterior de la instancia, así que conserva en él tus demás ajustes.

   ```yaml
   usageReports:
     enabled: true
   ```

2. Permite que la identidad de Kubernetes del proveedor lea los informes. Sustituye el ID de instancia
   `acme` y el nombre de usuario por los tuyos.

   ```bash
   kubectl create rolebinding provider-usage --namespace dci-acme \
     --role dc-acme-usage-reader --user provider@example.com
   ```

Una vez por hora, event-management escribe cada día UTC terminado en uno de los 62 ConfigMaps
llamados `dc-<ID de instancia>-usage-00` a `-61`, de modo que los últimos 62 días siguen siendo
legibles. Un informe contiene el ID de cada inquilino con sus eventos ingeridos, dispositivos
registrados y comandos aceptados. Una cifra que no es definitiva se deja vacía, nunca se escribe como
cero. Un inquilino figura desde el día en que se creó. Las llamadas de IA y los envíos de conectores son cotas inferiores, por lo que no figuran en el
informe.

Cualquiera que pueda leer ConfigMaps en el espacio de nombres de la instancia puede leer los informes.
Un inquilino eliminado desaparece de ellos aproximadamente una hora después de que empiece su
eliminación. Para dejar de publicar, pon `enabled: false` y actualiza de nuevo; esto borra los
ConfigMaps.

Si se borra uno de los ConfigMaps, los demás días se siguen publicando y leyendo, y el proveedor marca
la instancia como `damaged`. Event-management no tiene permiso para crear ConfigMaps. Ejecuta
`dcctl upgrade` con el mismo archivo de valores para restaurar el que falta. El día vuelve a él en la
siguiente ejecución horaria.

Un día con más de 10.000 inquilinos, o que no cabe en un ConfigMap, no se publica. El registro de
event-management indica el día.

## Ver varias instancias (vista previa) {#looking-across-instances-preview}

Si te ocupas de varias instancias de DeviceChain, la vista previa del proveedor de flota ofrece un
inventario de ellas. Desde su consola también puedes actualizar una instancia o cambiar sus áreas,
cuando el propietario de la instancia lo permite. Consulta
[Inventario del proveedor y planificación de adopción](./kubernetes-operator.md#provider-inventory) y
[Cambiar una instancia desde la consola del proveedor](./kubernetes-operator.md#provider-changes).

## Lista de comprobación del operador {#operator-checklist}

1. **Antes de eliminar un inquilino**, exporta y comprueba su uso, y luego quita sus membresías.
2. **Antes de cerrar un periodo de informe**, comprueba `complete` en cada día, comprueba que no esté
   vacía ninguna cifra de dispositivos registrados o de comandos de la que dependas, y comprueba en
   qué nivel estuvo cada inquilino durante el periodo.
3. **Después de cambiar un nivel**, revisa los **Ajustes efectivos** de los inquilinos afectados,
   incluidas las anulaciones.
4. **Para un inquilino de reemplazo**, elige un token nuevo.

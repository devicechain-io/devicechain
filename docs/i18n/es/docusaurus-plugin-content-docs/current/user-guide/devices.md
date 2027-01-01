---
title: Dispositivos
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# Dispositivos

Un dispositivo es una cosa física que se conecta a DeviceChain y envía datos: un termostato, un
contador, un localizador. Este capítulo trata la lista de dispositivos, las formas de añadirlos
(de uno en uno, en masa o desde un archivo CSV), la exportación de la lista, la deshabilitación de
un dispositivo y cada parte de la página de un dispositivo.

Es para los usuarios y administradores del inquilino que registran y cuidan los dispositivos. Todo
dispositivo pertenece a un tipo de dispositivo, así que necesitas al menos un tipo antes de añadir
un dispositivo. Los tipos de dispositivo se tratan en el
[capítulo siguiente](./device-types-and-profiles.md).

## La lista de dispositivos

Abre **Dispositivos** en la barra lateral y luego **Dispositivos** dentro de él.

<GuideShot id="devices-list" alt="La página Dispositivos. Arriba a la derecha están los botones Exportar CSV, Importar, Creación masiva y Nuevo dispositivo. Debajo hay un campo de búsqueda, filtros de estado y de tipo de dispositivo y un botón para más filtros, y luego una tabla con las columnas Estado, Nombre, Tipo, Descripción, Aprovisionamiento y Creado. La primera fila, Boiler room thermostat, muestra un guion como estado; las siguientes muestran En línea. El tipo de todas las filas es Building Pulse Thermostat." />

La lista muestra 20 dispositivos por página. Selecciona una fila para abrir la página de ese
dispositivo. Las columnas son:

- **Estado**: si el dispositivo está conectado ahora mismo. **En línea** significa que está
  conectado o que ha enviado datos hace poco. **Desconectado** significa que su conexión informó
  de que se fue. **Fuera de línea** significa simplemente que hace un tiempo que no se sabe nada de
  él. Un guion significa que aún no se sabe nada: el dispositivo nunca ha enviado datos, o no
  tienes permiso para ver su estado.
- **Nombre**: un nombre legible, con el **ID** del dispositivo debajo. El ID es único en este
  inquilino y no se puede cambiar. La API y `dcctl` lo llaman `token`; es el mismo valor. Un
  dispositivo deshabilitado lleva el distintivo
  **Deshabilitado** junto a su nombre.
- **Tipo**: el tipo de dispositivo, con los colores y el icono que se le dieron.
- **Aprovisionamiento**: el perfil con el que el dispositivo se registró por sí mismo, si lo hizo.
- **Descripción** y **Creado**.

Cómo decide DeviceChain si un dispositivo está en línea se explica en
[Presencia de dispositivo](../concepts/device-presence.md).

## Inventario de eSIM {#esim-inventory}

En la página de un dispositivo, abre **eSIM** para ver el proveedor de conectividad, el perfil activo, el EID, el ICCID, el origen y la fecha de observación. El inventario aparece cuando el dispositivo envía un informe de eSIM por MQTT o un operador lo registra. El EID y el ICCID solo muestran sus cuatro últimos dígitos, salvo que tengas el permiso `device:esim:identifiers:read`.

Si tienes los permisos `device:write` y `device:esim:identifiers:read` para todo el inquilino, elige **Registrar eSIM** e introduce al menos un identificador. Los campos vacíos borran valores de un registro anterior del operador. El informe del dispositivo tiene prioridad, incluso si llega mientras el diálogo está abierto.

En la lista de dispositivos, abre **Más filtros** y configura **Tiene eSIM** o introduce un proveedor de conectividad y elige **Aplicar filtros de eSIM**. El proveedor debe coincidir exactamente con la etiqueta registrada. Si tienes acceso a los identificadores, también puedes buscar un EID o ICCID completo. **Más filtros** muestra cuántos de sus filtros están en uso. Los identificadores exactos se mantienen fuera de la URL y del historial del navegador. **Exportar CSV** usa los filtros aplicados.

Cuando todas las réplicas de user-management se hayan actualizado, concede `device:esim:identifiers:read` a los roles que necesitan los identificadores exactos. Los clientes GraphQL pueden leer `Device.esim` con el acceso normal al dispositivo. Con los mismos permisos que para registrar la eSIM, llama a `seedDeviceEsim` para un dispositivo. Devuelve false cuando no se ha guardado inventario, incluso si el dispositivo ya ha enviado un informe. Las herramientas de dispositivos de MCP leen el inventario de eSIM con las mismas restricciones de identificadores que quien inició sesión. Al sustituir el hardware se borra el inventario de la unidad anterior. Si se rechazan escrituras o filtros exactos, consulta las [comprobaciones de base de datos](../deployment/troubleshooting.md#database-checks-v20).

## Añadir un dispositivo

Elige **Nuevo dispositivo**.

<GuideShot id="devices-new" alt="El panel Nuevo dispositivo abierto sobre la lista. Tiene un campo Nombre, un selector Tipo de dispositivo, un campo ID con un botón para regenerarlo, un campo Descripción, un selector del perfil de aprovisionamiento previsto sin elegir ninguno, una sección Alias con un botón para añadir uno y un botón Crear dispositivo." />

1. Elige el **Tipo de dispositivo**.
2. Escribe un **Nombre** y, si quieres, una **Descripción**.
3. El **ID** se rellena a partir del nombre, según el patrón de tu instalación. Puedes escribir
   el tuyo, o usar el botón junto al campo para obtener otro.
4. Si el dispositivo informa a través de un servidor de red LoRaWAN u otro remitente en lugar de
   conectarse por sí mismo, añade sus [alias](#aliases).
5. Elige **Crear dispositivo**.

Un dispositivo nuevo que se conecta por sí mismo no puede enviar nada hasta que tenga una credencial.
Añádela desde su sección [Credenciales](#credentials). Un dispositivo que informa a través de una
[integración de entrada](../guides/inbound-integrations.md) necesita un alias en su lugar.

### Alias {#aliases}

Un **alias** es el nombre con el que otro sistema conoce al dispositivo, como su DevEUI de LoRaWAN. El
campo **Alias** del formulario del dispositivo admite hasta 8, un valor por esquema:

1. Elige **Añadir alias**.
2. Escoge el esquema: **DevEUI de LoRaWAN** (16 dígitos hexadecimales), **Id de dispositivo del
   servidor de red** (el id del dispositivo en The Things Stack) o **Esquema propio** (un nombre tuyo y
   un valor).
3. Escribe el valor. Un DevEUI se guarda en mayúsculas, lo escribas como lo escribas.

Un alias pertenece a un solo dispositivo del inquilino. Una integración de entrada encuentra el
dispositivo al que se refiere un mensaje por su alias. Consulta
[Integraciones de entrada](../guides/inbound-integrations.md#aliases).

## Crear muchos dispositivos a la vez

**Creación masiva** crea un lote de dispositivos del mismo tipo, numerados en secuencia.

<GuideShot id="devices-bulk" alt="El panel Crear dispositivos en masa. Tiene un selector Tipo de dispositivo, Cantidad con el valor 10 (1–1000) e Índice inicial con el valor 1, una Plantilla de ID device-{n:04d}, una Plantilla de nombre 'Device {n}' y una Plantilla de ID externo vacía con el ejemplo VIN-{random}. Un recuadro de Vista previa enumera de device-0001 Device 1 a device-0003 Device 3, unos puntos suspensivos y device-0010 Device 10. El botón Crear 10 dispositivos está desactivado, con la nota de que hay que elegir un tipo de dispositivo." />

- **Tipo de dispositivo**: todos los dispositivos del lote reciben este tipo.
- **Cantidad**: cuántos dispositivos crear, de 1 a 1000.
- **Índice inicial**: el primer número que se usa.
- **Plantilla de ID**: debe incluir `{n}`, o `{n:0Wd}` para rellenar el número con ceros
  hasta el ancho W. `device-{n:04d}` da `device-0001`, `device-0002`, etc.
- **Plantilla de nombre** (opcional): puede usar `{n}` o `{n:0Wd}`.
- **Plantilla de ID externo** (opcional): tu propio identificador de negocio para cada
  dispositivo. También puede usar `{random}` para un identificador aleatorio por dispositivo.
  Cuando creas más de un dispositivo, debe incluir `{n}`, `{n:0Wd}` o `{random}` para que cada uno
  reciba un identificador distinto.

El recuadro **Vista previa** muestra los primeros y el último de los ID y nombres que recibirá
el lote. Revísalo y elige **Crear N dispositivos**.

## Importar dispositivos desde un archivo CSV

**Importar** crea dispositivos a partir de un archivo CSV. Úsalo para cargar una flota que ya
tienes en una hoja de cálculo, o un archivo que te entregó el fabricante.

<GuideShot id="devices-import" alt="El panel Importar dispositivos desde CSV. Un control Credenciales ofrece Ninguna (seleccionada) y Credenciales de fábrica, con una indicación de que solo se crean los dispositivos. Debajo están los límites del archivo (5 MiB y 10000 filas, con fila de cabecera, UTF-8, separado por comas, punto y coma o tabulaciones), un botón Elegir un archivo CSV, un cuadro 'O pega las filas' con una cabecera y una fila de ejemplo, y un botón Usar las filas pegadas." />

1. En **Credenciales**, elige **Ninguna** para crear solo los dispositivos, o
   **Credenciales de fábrica** para crear cada dispositivo junto con la credencial que tu fábrica
   le asignó.
2. Elige un archivo con **Elegir un archivo CSV**, o pega las filas y elige
   **Usar las filas pegadas**. El archivo necesita una fila de cabecera y puede tener hasta
   10.000 filas y 5 MiB.
3. En **Asigna las columnas**, comprueba qué columna de tu archivo alimenta cada campo. La columna
   del ID debe estar asignada, y cada fila necesita un tipo de dispositivo: asigna una columna
   de tipo o elige un **Tipo de dispositivo para todo el archivo**. Con
   **Credenciales de fábrica**, también deben estar asignadas las columnas del tipo y del id de la
   credencial. Una vista previa muestra las primeras filas tal
   como se enviarán.
4. Elige **Comprobar el archivo**. Es un ensayo: el servidor decide cada fila exactamente como lo
   haría la importación real, y no crea nada.
5. Lee **Lo que haría una importación**. Cada fila tiene un resultado: **Creado**, **Ya existe**,
   **Conflicto**, **No válido** o **Rechazado**, con detalles para lo que no se crearía. Puedes
   filtrar las filas por resultado.
6. Elige **Importar N dispositivos**, donde N es el número de filas que, según la comprobación,
   se crearían. Una barra de progreso muestra cuánto lleva.
   **Detener tras este lote** se detiene limpiamente entre lotes. Si vuelves a importar el mismo
   archivo, continúa donde se detuvo.
7. Al terminar, el resumen dice cuántos dispositivos se crearon, cuántos ya existían y cuántos
   requieren atención. **Descargar resultados** guarda el resultado de cada fila y
   **Descargar filas fallidas** guarda solo las filas que hay que corregir. Corrígelas e importa
   ese archivo. Los dispositivos ya creados aparecen como existentes y no se tocan.

Con **Credenciales de fábrica**, el archivo contiene secretos. La consola los envía tanto al comprobar
el archivo como al importarlo. Nunca los muestra ni los incluye en los resultados y los borra de la página
al terminar la importación. El archivo en sí queda bajo tu responsabilidad.

Las columnas, los modos de credenciales y todos los resultados se describen en detalle en
[Importar dispositivos desde CSV](../guides/importing-devices.md).

## Exportar la lista

**Exportar CSV** descarga todos los dispositivos de la lista en un archivo CSV. El archivo
contiene el ID, el nombre, el tipo, el ID del tipo, la descripción y la fecha de creación de
cada dispositivo, con las horas en formato ISO-8601. No incluye el estado en vivo. Las cabeceras
coinciden con lo que espera **Importar**, así que un archivo exportado se puede volver a importar
tal cual.

Mientras se exporta, el botón muestra cuántas filas lleva reunidas, junto a un botón
**Cancelar exportación**. Un mensaje confirma cuántas filas se exportaron. Una exportación se
detiene en 10.000 filas; si llega a ese límite, la consola te avisa de que el archivo contiene
solo las primeras 10.000.

## Deshabilitar y habilitar un dispositivo {#disabling-and-enabling-a-device}

Deshabilitar un dispositivo lo deja fuera sin eliminarlo. Úsalo para poner en cuarentena un
dispositivo que se comporta mal o que puede estar comprometido, y vuelve a habilitarlo cuando esté
corregido.

Abre el dispositivo y elige **Deshabilitar** arriba a la derecha. La consola te pide confirmación.
Mientras el dispositivo está deshabilitado:

- sus eventos se descartan en lugar de almacenarse, y no se recuperan al volver a habilitarlo;
- no puede abrir una conexión nueva, y una conexión que ya tenga se cierra (si la plataforma no
  puede confirmarlo, la deshabilitación queda guardada y se te indica que la repitas). Cuando esa conexión termina, el dispositivo aparece como desconectado;
- los comandos nuevos que se le envían se rechazan;
- los comandos que ya estaban en cola para él quedan **retenidos**: ni se envían ni se cancelan.

Sus datos, credenciales y configuración se conservan. Un dispositivo deshabilitado lleva el
distintivo **Deshabilitado** en su página y en la lista de dispositivos.

Cuando hay comandos retenidos, la pestaña **Comandos** del dispositivo indica cuántos, por ejemplo
«2 comandos en cola retenidos mientras este dispositivo está deshabilitado». Pueden salir después de
que habilites el dispositivo, o caducar a su propia hora de vencimiento. Si no deben enviarse nunca,
elige **Cancelar todos**. Un comando que ya se envió no se puede recuperar.

Para recuperar el dispositivo, elige **Habilitar**. Sus eventos vuelven a almacenarse y puede
conectarse y recibir comandos.

La lista completa de lo que hace la deshabilitación, incluidas la configuración y las alarmas,
está en [Deshabilitar un dispositivo](../guides/device-credentials.md#disabling-a-device).

## Qué hace la eliminación de un dispositivo {#deleting-a-device}

La eliminación de un dispositivo no se puede deshacer. El dispositivo, sus credenciales, alias,
atributos, pertenencias a grupos y relaciones se eliminan de inmediato. Su ID sigue reservado un tiempo;
consulta [cuándo se puede reutilizar el ID](#reusing-a-deleted-device-token). Un dispositivo nuevo con el mismo ID no hereda ninguno de los
registros del anterior:

- **El estado en vivo, las últimas lecturas y la posición** se eliminan. Los miembros del
  propietario del dispositivo nuevo no ven la última posición ni las lecturas del anterior.
- **Los comandos** que la plataforma aún tenía para el dispositivo anterior (en cola, retenidos o
  aparcados) se cancelan. Un comando creado para el dispositivo anterior nunca se envía al nuevo,
  ni siquiera uno ya entregado a un transporte y aún no confirmado. Los comandos que envíes al
  dispositivo nuevo salen con normalidad.
- **Las asignaciones de actualización** pendientes del dispositivo anterior terminan, y sus
  objetivos de despliegue se muestran como cancelados. Al dispositivo nuevo no se le ofrecen ni
  puede descargar sus artefactos.
- **Las alarmas** del dispositivo anterior se eliminan, y sus reglas de detección olvidan su
  estado, de modo que la primera lectura del dispositivo nuevo que cumpla una regla genera una
  alarma nueva. Cada alarma que seguía activa termina con un despeje que indica que se eliminó el
  dispositivo, así que sus notificaciones dejan de escalar.
- **El historial de eventos** se conserva. Los eventos que la plataforma recibió del dispositivo
  anterior siguen almacenados, pero dejan de aparecer bajo el cliente, el área o el activo al que
  pertenecía. Los eventos que envía el dispositivo nuevo aparecen con normalidad, aunque los
  informe con una hora anterior a la eliminación.

Los servicios se enteran de una eliminación a través del broker de mensajes. Si el broker no está
disponible, la eliminación se completa igualmente y los demás servicios se ponen al día cuando
vuelve. Hasta entonces, los registros del dispositivo anterior pueden seguir visibles.

También se tratan los registros que dejaron eliminaciones anteriores a esta versión. Una
comprobación periódica elimina el estado en vivo de los dispositivos que ya no existen, y una
asignación de actualización hecha para un dispositivo anterior con el mismo ID no se ofrece al
dispositivo que lo tiene ahora. Los comandos se cancelan para las eliminaciones que el broker de
mensajes aún conserva cuando el servicio actualizado arranca por primera vez, lo que cubre los
últimos días. Un comando en espera de una eliminación más antigua se cancela en lugar de enviarse
si es anterior al dispositivo que ahora tiene su ID.

### Cuándo se puede reutilizar el ID {#reusing-a-deleted-device-token}

Después de eliminar un dispositivo, su ID puede volver a usarse de forma habitual en el mismo
tenant cuando una pasada de limpieza elimina el registro de eliminación. La creación, la importación,
la creación masiva y el registro automático devuelven `TOKEN_QUARANTINED` mientras exista ese registro.
La limpieza espera a que terminen las sesiones y verifica el plazo con la configuración de retención
vigente de los flujos de ingesta. El plazo puede durar hasta unos 21 días con los valores predeterminados.
Con la entrega MQTT estricta, empieza cuando el broker confirma que se ha vaciado la cola MQTT.
La hora de reintento que se muestre es una estimación a partir de la retención en caché. El rechazo
puede omitir esa estimación.

Usa un ID distinto para crear de inmediato. Si quieres reutilizar ese mismo ID antes de
tiempo, un operador con `device:write` puede consultar `deletionGeneration` en
`deviceTokenQuarantine` y pasarlo a `createDevice` con `overrideQuarantine: true`. Con dcctl,
ejecuta `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`
con las opciones de sesión de la instancia y del tenant. La anulación se registra en la auditoría y
espera a que terminen las sesiones y, si la entrega MQTT estricta lo exige, a que se vacíe la cola. Para un dispositivo con certificado
eliminado, consulta [la recuperación de certificados](../concepts/device-certificates.md#certificate-reset-and-recovery).

### Límites {#deleting-a-device-limits}

- **Limitación conocida.** Tras una recuperación explícita del token, un informe de inventario
  que el dispositivo eliminado envió antes de su eliminación aún puede actualizar el inventario
  OTA del dispositivo nuevo. Recupera el ID solo cuando el dispositivo anterior haya dejado
  de enviar informes.
- Una lectura que la plataforma aceptó antes de la eliminación pero procesó después puede
  recuperar brevemente el estado en vivo del dispositivo anterior. Si ningún dispositivo tiene el
  ID, la comprobación periódica lo elimina. Si se creó un dispositivo nuevo con ese ID, su
  primera lectura lo sustituye, y una lectura del dispositivo anterior nunca se aplica al nuevo.
- Antes de volver a enviar una notificación de una alarma, la plataforma comprueba que la alarma
  sigue existiendo. Si esa comprobación falla, la notificación se envía igualmente, para que una
  caída no silencie una alarma real. Consulta
  [Alarmas de un dispositivo eliminado](../guides/notification-channels.md#deleted-originator).
- Durante una actualización, mientras conviven versiones antiguas y nuevas de los servicios, una
  eliminación que atiende una versión antigua sigue el comportamiento anterior hasta que esa
  versión se sustituye. Consulta
  [Versiones y actualizaciones](../deployment/releases-and-upgrades.md#v170-upgrade).

## La página del dispositivo

Selecciona un dispositivo en la lista para abrir su página. La cabecera muestra el nombre del
dispositivo, su ID (con un botón para copiarlo), su tipo y, si está deshabilitado, el
distintivo **Deshabilitado**. También muestra si el dispositivo está en línea y desde cuándo, su último
informe, y su cliente y su área. La estrella añade el dispositivo a tus favoritos. A la derecha están
**Iniciar mantenimiento**, **Deshabilitar** (o **Habilitar**) y **Eliminar**. Eliminar un dispositivo no se puede deshacer.

La página tiene seis pestañas. Una pestaña con varias secciones las muestra una debajo de otra: selecciona el título de una
sección para abrirla o cerrarla. Una sección se carga al abrirla por primera vez y conserva lo que escribiste mientras está cerrada.

| Pestaña | Secciones |
| --- | --- |
| **Resumen** | Lo que requiere atención ahora |
| **Lecturas y eventos** | El historial de eventos almacenado |
| **Alarmas** | Las alarmas generadas en el dispositivo |
| **Comandos** | **Comandos**, **Configuración**, **Actualizaciones** |
| **Conexión** | **Conectividad**, **Credenciales**, **Enviar datos**, **Pasarela**, **eSIM**, **Sustitución** |
| **Detalles** | **Básico**, **Asignación**, **Facetas** |

Puede que no las veas todas: **Credenciales**, **Enviar datos** y
**Sustitución** requieren permiso para modificar dispositivos, y **Actualizaciones** solo aparece
cuando tu instalación ejecuta el servicio de actualizaciones y tienes permiso para verlas. **Alarmas**
requiere `alarm:read`. Los miembros limitados a una parte del inquilino no ven **Asignación**,
**Pasarela**, **Facetas** ni **Configuración**.

### Resumen {#device-overview}

Abre un dispositivo con `device:read`. **Resumen** muestra su estado de conexión, últimas lecturas, alarmas activas, ubicación, tareas pendientes y actividad reciente según tu rol. Las lecturas requieren `state:read` y su historial requiere `event:read`. Los comandos requieren `command:read`, la configuración requiere `device:read` en todo el inquilino y las actualizaciones requieren `artifact:read` y el área de actualizaciones. Las ubicaciones informadas requieren `location:read`. Puedes ver la posición de instalación con `location:read` o `location:installed:read`.

Al principio se muestran cuatro lecturas y hasta seis elementos de actividad reciente. Cada parte enlaza a su pestaña para ver más detalles. Con `alarm:read` puedes ver las alarmas activas. Con `alarm:write` también puedes elegir **Reconocer** en una alarma sin reconocer.

<GuideShot id="device-detail-overview" alt="La pestaña Resumen de Lobby thermostat. Lecturas actuales muestra tarjetas de co2, humidity, setpoint y temperature, cada una con su valor, su antigüedad y una línea de tendencia de las últimas 6 horas. Al lado, Alarmas activas dice que no hay ninguna, y Tareas pendientes enumera una configuración pendiente de confirmación y una actualización de firmware en cola. Debajo están la Ubicación, Building 1, y la Actividad reciente con las últimas mediciones." />

#### ¿Por qué no informa este dispositivo? {#device-silence}

Mientras un dispositivo está sin conexión o nunca ha informado, **Resumen** empieza con **¿Por qué no informa este dispositivo?** Sigue una lectura desde el dispositivo hasta el valor guardado y se detiene en el primer problema, con un enlace al lugar donde se resuelve:

1. el dispositivo está habilitado;
2. tiene una credencial válida;
3. está conectado;
4. no se rechazó ninguno de sus eventos desde su última lectura guardada, como máximo en los últimos 7 días, o en las últimas 24 horas si no hay ninguna guardada;
5. no se descartó ninguna de sus claves de métrica después de su última lectura guardada.

Un dispositivo conectado muestra la sección solo cuando lleva diez minutos sin que se guarde una lectura suya y sus eventos se rechazan. No la muestra un dispositivo que ha estado activo en los últimos diez minutos y nunca ha tenido una lectura guardada, como un rastreador que solo envía posiciones. Una credencial que falta o ha caducado es solo un posible motivo, porque quizá una integración envía por el dispositivo; por eso las comprobaciones siguientes también se hacen. Si la consola no puede hacer una comprobación, dice **Sin comprobar** y el motivo. Por ejemplo, un dispositivo detrás de una pasarela usa la credencial de la pasarela, y una conexión que no avisa de su final no se puede dar por perdida. Las comprobaciones de la credencial y de los eventos rechazados requieren `device:write`. Si no encuentra ningún problema en las comprobaciones que pudo hacer, nombra las que no pudo y ofrece **Reintentar** para las que fallaron. Entonces mira del lado del dispositivo: su alimentación, su red o la dirección a la que envía.

<GuideShot id="device-silence" alt="La pestaña Resumen de Boiler room thermostat, que nunca ha enviado datos. La sección ¿Por qué no informa este dispositivo? enumera cinco comprobaciones: está habilitado, tiene una credencial válida, su conexión no se pudo comprobar, no se rechazó ningún evento suyo en las últimas 24 horas y sus claves de métrica no se pudieron comprobar. La conclusión propone revisar la alimentación, la red y la dirección a la que envía, y enlaza a cómo enviar datos." />

### Básico

**Básico** contiene el tipo, el ID, el nombre y la descripción del dispositivo.

<GuideShot id="device-detail-basic" alt="La página del dispositivo Lobby thermostat, ID bp-therm-001, de tipo Building Pulse Thermostat. La cabecera muestra que está En línea y desde cuándo, su último informe, su cliente y su área. Arriba a la derecha están una estrella rellena y los botones Iniciar mantenimiento, Deshabilitar y Eliminar. Las pestañas son Resumen, Lecturas y eventos, Alarmas, Comandos, Conexión y Detalles. En Detalles está abierta la sección Básico, con Nombre, el Tipo de dispositivo, un campo ID atenuado, Descripción, Alias y un botón Guardar cambios." />

Puedes cambiar el tipo, el nombre y la descripción y elegir **Guardar cambios**. El ID no se
puede cambiar.

### Asignación

**Asignación** vincula el dispositivo con el cliente, el área o el activo al que sirve. Organiza
los datos del dispositivo, pero no decide si puede enviar datos: un dispositivo sin asignación
sigue enviándolos.

<GuideShot id="device-detail-assignment" alt="La sección Asignación. Arriba hay un selector Tipo de destino con el valor Cliente, un selector Destino vacío y un botón Asignar. Debajo, una tabla enumera tres asignaciones, cada una con un botón Desasignar: el activo bp-hvac-01, el cliente bp-acme y el área bp-bldg-01." />

Elige un **Tipo de destino** (**Cliente**, **Área** o **Activo**), selecciona el **Destino** y
elige **Asignar**. Un dispositivo puede tener varias asignaciones a la vez. **Desasignar** quita
una. Los eventos que el dispositivo ya envió conservan las asignaciones con las que se
registraron.

Consulta [Gestión de asignaciones de dispositivos](../guides/managing-assignments.md).

### Pasarela {#gateway}

**Pasarela** muestra la pasarela detrás de la que está este dispositivo y los dispositivos que están
detrás de él. Con permiso para modificar dispositivos, introduce un **ID del dispositivo pasarela**
y elige **Asignar pasarela**, o **Mover** para cambiar una pasarela existente. **Quitar pasarela**
elimina la relación; la siguiente publicación de la antigua pasarela para este dispositivo se rechaza.
Una pasarela no puede estar a su vez detrás de otra pasarela.

### Facetas {#facets}

**Facetas** contiene los valores que describen el dispositivo, como la zona o la planta en la que
está. **Explorar** y los grupos dinámicos encuentran dispositivos por estos valores.

<GuideShot id="device-detail-facets" alt="La sección Facetas. En 'Valores de faceta' hay dos facetas, Zone (STRING) con el valor lobby y Floor (LONG) con el valor 1, cada una con los botones Guardar y Limpiar. Bajo Zone, una nota indica que cambiar el valor mueve la entidad dentro o fuera del grupo Rooftop units. Debajo, 'Otros atributos' enumera schedule (SHARED, STRING, weekday-standard) y setpoint (SHARED, DOUBLE, 22.5), cada uno con un botón Eliminar, y un botón Añadir atributo." />

- **Valores de faceta** enumera las facetas que tu inquilino ha declarado. Escribe un valor y
  elige **Guardar**, o **Limpiar** para quitarlo. Cuando un valor decide la pertenencia a un grupo
  dinámico, la sección te dice de qué grupos entraría o saldría el dispositivo con el cambio.
- **Otros atributos** enumera todo lo demás que se guarda en el dispositivo. Puedes añadir un
  atributo compartido con **Añadir atributo** y eliminarlo. Los valores que informa el
  dispositivo (**CLIENT**) o que fija la plataforma (**SERVER**) se muestran solo como
  referencia. Los atributos compartidos son también donde viven los valores de la
  [configuración](#configuration) del dispositivo.

Las facetas y Explorar tienen su propio capítulo.

### Conectividad

**Conectividad** muestra si el dispositivo está conectado y sus lecturas más recientes.

<GuideShot id="device-detail-connectivity" alt="La sección Conectividad. Muestra el distintivo En línea, el Origen de la presencia 'Inferido a partir de la actividad' y las filas Último informe de presencia, Última conexión, Última actividad y Última desconexión, cuyas horas están ocultas en esta captura. La Cronología de presencia dice que no se ha informado ninguna conexión ni desconexión de este dispositivo. Últimas lecturas enumera las mediciones co2, humidity, setpoint y temperature, con sus valores y horas ocultos." />

- El distintivo dice **En línea**, **Desconectado** o **Fuera de línea**.
- **Origen de la presencia** indica cómo se sabe. **Reportado por el transporte** significa que la
  propia conexión se lo comunicó a DeviceChain. **Inferido a partir de la actividad** significa que
  DeviceChain lo dedujo de lo reciente que es el último envío del dispositivo.
- **Última conexión**, **Última actividad** y **Última desconexión** dan las horas.
- **Últimas lecturas** enumera el último valor de cada medición y cuándo llegó.

Cuando un dispositivo inferido se queda callado, la sección añade la nota «Sin actividad
reciente»: hace un tiempo que no envía nada, algo que también puede parecer un dispositivo sano
con un intervalo de envío lento.

Un dispositivo cuyo perfil declara una posición, o que ya ha informado de una, tiene además una
sección **Última posición conocida**, con su latitud, longitud y, cuando se informan, la
elevación, la precisión, la velocidad y el rumbo. El termostato de la captura no cumple ninguna de
las dos condiciones, así que la sección no aparece.

### Lecturas y eventos {#events}

**Lecturas y eventos** es el historial de eventos almacenados del dispositivo, del más reciente al más
antiguo, 25 por página. Encima de la tabla puedes acotarlo:

- **Intervalo de tiempo**: la última hora, las últimas 24 horas, 7 días o 30 días, todo, o un
  intervalo personalizado. Un intervalo personalizado incluye ambos extremos, y su **Hasta** abarca
  todo el minuto que indica. Las horas están en tu zona horaria.
- **Tipos de evento**: selecciona uno o más tipos, como **Alerta** o **Ubicación**. **Todos los
  tipos** borra la selección.
- **Registrados en**: elige **Activo**, **Área**, **Cliente** o **Grupo** e introduce su ID para
  ver solo los eventos registrados mientras el dispositivo estaba asignado a esa entidad.

Las páginas se leen hasta el momento en que elegiste el intervalo, de modo que los eventos nuevos no
desplazan las filas mientras paginas. Selecciona **Actualizar** para incluir los que llegaron
después. Cambiar cualquier filtro vuelve a la primera página.

<GuideShot id="device-detail-events" alt="La pestaña Lecturas y eventos. Arriba están el intervalo de tiempo, con todo el historial seleccionado, y un botón para actualizar, después los tipos de evento, con todos seleccionados, y el filtro de la entidad a la que se registraron, sin restricción. Debajo, una tabla con las columnas Ocurrió, Tipo y Origen. Cada fila muestra el tipo Medición y el origen http1, con las horas ocultas en esta captura." />

Cada fila muestra cuándo ocurrió el evento, su tipo (por ejemplo, una medición) y el origen por el
que llegó. **Supervisión → Historial de eventos** busca de la misma forma en todos los
dispositivos que puedes leer, con un filtro para un dispositivo.

### Alarmas {#alarms}

**Alarmas** enumera las alarmas generadas en este dispositivo, 10 por página, y se actualiza cada
30 segundos. Con `alarm:write`, puedes reconocer aquí una alarma activa que aún no se haya reconocido.
El enlace situado sobre la tabla abre la lista de alarmas del inquilino para las demás acciones.

### Comandos {#commands}

**Comandos** es donde envías un comando a este dispositivo concreto y sigues los comandos que ya
se le enviaron.

<GuideShot id="device-detail-commands" alt="La sección Comandos de la pestaña Comandos, con Configuración y Actualizaciones cerradas debajo. Un selector Comando vacío, con la indicación de que ofrece los comandos que declara el perfil publicado del dispositivo, y un botón Emitir comando desactivado. Debajo, una tabla con las columnas En cola, Nombre, Estado y Resultado muestra un comando, set-setpoint, con el estado Enviado y todavía sin resultado." />

El selector **Comando** ofrece los comandos que declara el perfil del dispositivo. Elige uno y la
consola muestra un formulario para sus parámetros.

<GuideShot id="device-commands-parameter-form" alt="La sección Comandos con 'Set temperature setpoint (set-setpoint)' elegido. Aparecen dos campos de parámetro: setpoint, marcado como obligatorio, con la indicación 'Target temperature · in Cel · 10–30', y mode, un selector con la indicación 'Operating mode'. El botón Emitir comando ya está activado." />

Rellena los parámetros y elige **Emitir comando**. El formulario comprueba cada valor con el
perfil, por ejemplo el rango permitido, antes de enviar nada. Si el perfil no declara comandos,
puedes escribir cualquier nombre de comando y, opcionalmente, una carga útil.

La tabla de abajo enumera los comandos del dispositivo con su estado, como **En cola**, **Enviado** o
**Exitoso**, y el resultado que informó el dispositivo. Un comando que aún no ha llegado al dispositivo
(**En cola**, **Retenido** o **En espera**) tiene un botón **Cancelar**. Un comando ya enviado no se puede cancelar.

Qué significa cada estado se explica en [Comandos](../concepts/commands.md#command-lifecycle), y
[Enviar un comando](../guides/sending-commands.md) cubre cómo enviar uno y seguirlo. Para enviar un
comando a muchos dispositivos a la vez, usa un lote de comandos.

### Configuración {#configuration}

**Configuración** muestra los ajustes que DeviceChain guarda para que el dispositivo los aplique,
y si el dispositivo ya los aplicó.

<GuideShot id="device-detail-configuration" alt="La sección Configuración. Un distintivo Pendiente y el texto de que la revisión #3 espera a aplicarse y el dispositivo no ha informado de ninguna revisión. Debajo están la Revisión deseada #3 con su resumen sha256, la Revisión informada 'Nunca ha informado' y guiones en Estado del informe, Informado y Última sincronización. Una tabla de Claves declaradas enumera setpoint (DOUBLE), schedule (STRING) y reportIntervalSeconds (LONG) con sus descripciones. 'Atributos compartidos no declarados' muestra floor y zone. Siguen el Documento deseado, una línea de JSON con schedule y setpoint, el selector para copiar desde otro dispositivo y el historial de revisiones." />

La configuración de un dispositivo es un pequeño documento construido a partir de sus atributos
compartidos. Solo se incluyen las claves que declara su perfil. Cada cambio crea una nueva
**revisión** numerada, que se envía al dispositivo.

- El distintivo de arriba dice si el dispositivo está al día. **Sincronizado** significa que
  aplicó la última revisión. **Pendiente** significa que hay una revisión esperando a aplicarse.
  **Desactualizado** significa que los valores cambiaron desde la última revisión. Se crea una
  revisión nueva la próxima vez que se escribe una clave declarada o que el dispositivo se
  sincroniza. **Sin revisión todavía** significa que aún no se creó ninguna.
- **Revisión deseada** es la última, y **Revisión informada** es la que el dispositivo dijo tener
  por última vez. **Estado del informe** es lo que hizo el dispositivo con ella: **Recibida**,
  **Aplicada** o **Rechazada**. Cuando el dispositivo rechaza una configuración, se enumeran sus
  motivos.
- **Claves declaradas** enumera las claves que declara el perfil, tomadas de su versión publicada
  activa. Sus valores se cambian como atributos compartidos en la sección [Facetas](#facets).
- **Atributos compartidos no declarados** son atributos compartidos que el perfil no nombra.
  Nunca se envían al dispositivo.
- **Documento deseado** es el documento exacto que se envía al dispositivo.
- **Historial de revisiones** enumera las revisiones del dispositivo, de la más reciente a la más
  antigua, y quién hizo cada una.

Puedes devolver un dispositivo a una configuración anterior o darle la de otro dispositivo. En los
dos casos la consola muestra primero una vista previa, y nada cambia hasta que eliges
**Aplicar**.

Para restaurar una revisión anterior, elige **Restaurar** en su fila del
**Historial de revisiones**.

<GuideShot id="device-configuration-restore" alt="La sección Configuración desplazada hacia abajo. Una vista previa 'Restaurar revisión #2' indica que se cambia 1 clave, que se crea una revisión nueva que se envía al dispositivo y que las revisiones anteriores no se modifican. Su tabla tiene las columnas Clave, Actual, Después y Cambio: schedule sigue en weekday-standard, y setpoint pasa de 22.5 a 21, marcado como Cambiada. Siguen los botones Aplicar y Cancelar. Debajo está el Historial de revisiones con las revisiones #3 y #2, sus resúmenes, sus horas de creación y quién las cambió, y un botón Restaurar en la #2." />

Para copiar la configuración de otro dispositivo, elígelo en **Copiar de otro dispositivo** y
elige **Previsualizar cambios**. La copia toma la última revisión de ese dispositivo.

<GuideShot id="device-configuration-copy" alt="La sección Copiar de otro dispositivo con Rooftop AHU 1 return air elegido. Una vista previa titulada con la copia de la configuración de bp-therm-002 indica que se cambian 3 claves. Su tabla muestra reportIntervalSeconds añadida con 300, schedule eliminada y setpoint cambiada de 22.5 a 19.5. Siguen los botones Aplicar y Cancelar." />

La vista previa enumera cada clave con su valor **Actual**, el valor que tendrá **Después** y si
queda **Añadida**, **Cambiada** o **Eliminada**. Al aplicar se crea una revisión nueva y se envía
al dispositivo. Las revisiones anteriores no se modifican. El cambio se rechaza si el perfil de
este dispositivo no declara todas las claves que lleva la configuración.

Cómo recibe un dispositivo su configuración y cómo informa de ella se describe en
[Restaurar o copiar una configuración](../guides/connecting-a-device.md#restore-copy-configuration).

### Actualizaciones

**Actualizaciones** muestra la actualización remota (OTA) asignada al dispositivo y su historial de
actualizaciones. Se trata en el capítulo de actualizaciones remotas.

### Credenciales {#credentials}

**Credenciales** contiene lo que usa el dispositivo para demostrar quién es al conectarse.

<GuideShot id="device-detail-credentials" alt="La sección Credenciales de Rooftop AHU 2 return air. Arriba, un formulario con un selector Tipo con el valor Token de acceso, un campo Token de acceso con un botón Generar y un botón Agregar credencial. Debajo, una tabla enumera dos credenciales, ambas habilitadas: Contraseña MQTT, con el id rooftop-ahu-2 y la nota de que la contraseña está establecida y no se puede mostrar, con los botones Establecer nueva contraseña y Eliminar; y Token de acceso, con la nota de que está establecido y no se puede mostrar, con botones para establecer uno nuevo y eliminarlo." />

Hay tres tipos:

- **Token de acceso** (`ACCESS_TOKEN` en la API): el dispositivo presenta un token. Pega el tuyo o elige
  **Generar**. **Establecer nuevo token** lo sustituye más adelante.
- **Contraseña MQTT** (`MQTT_BASIC`): el dispositivo se conecta con un usuario y una contraseña.
- **Certificado X.509** (`X509_CERTIFICATE`): el dispositivo presenta un certificado de cliente. Registras el certificado y nombras el ancla de confianza con la que debe encadenar (consulta [Aprovisionamiento y anclas de confianza](./provisioning-and-trust-anchors.md)).

Elige el **Tipo**, rellena los campos y elige **Agregar credencial**. Un dispositivo puede tener
más de una credencial. **Eliminar** quita una, y después el dispositivo ya no puede autenticarse
con ella.

Una contraseña MQTT solo se muestra una vez: justo después de añadir la credencial, o después de
elegir **Establecer nueva contraseña** para cambiarla. La plataforma solo guarda un resumen de un
solo sentido, así que nunca puede volver a mostrar la contraseña.

<GuideShot id="device-credentials-shown-once" alt="La sección Credenciales con un recuadro destacado titulado 'Nueva contraseña establecida'. Pide copiarla ahora porque no se volverá a ver y la anterior ya no funciona; muestra el usuario rooftop-ahu-2 y la nueva contraseña, oculta en esta captura, con un botón para copiarla, y un botón Listo." />

Copia la contraseña, dásela al dispositivo y elige **Listo**. Cuando estableces una contraseña
nueva, la anterior deja de funcionar en cuanto guardas.

Consulta [Credenciales de dispositivo](../guides/device-credentials.md).

### Enviar datos {#send-data}

**Enviar datos** construye un comando listo para ejecutar que envía la primera medición del
dispositivo: un `mosquitto_pub` para MQTT o un `curl` para HTTP. Elige el transporte, y la
credencial si el dispositivo tiene más de una, y copia el comando con el botón de copiar.

El comando usa el token y la credencial del dispositivo (para un token de acceso muestra `<access-token>` en lugar del token, que la consola no puede leer de nuevo: pega el que emitiste, o sustituye el token si lo perdiste), y las métricas de la versión
**publicada** de su perfil, con valores de ejemplo que el perfil acepta. Una métrica que solo
existe en el borrador no se usa, porque la plataforma comprueba las lecturas contra la versión
publicada. Cuando la versión publicada no tiene ninguna métrica que el ejemplo pueda usar, el
comando envía en su lugar una lectura no declarada, que se almacena siempre que su valor sea un
número. Se incluyen como máximo ocho métricas.

Los comandos están escritos para un shell POSIX como bash o zsh. En Windows, ejecútalos en WSL o
Git Bash: PowerShell y `cmd.exe` interpretan de otra forma las comillas y los saltos de línea, así
que el comando no enviaría lo que muestra.

La consola no puede conocer algunos valores, así que el comando deja un marcador para cada uno:

| Marcador | Sustitúyelo por |
| --- | --- |
| `<instance-id>` | El id de instancia elegido al instalar la instancia. Es el espacio de nombres de Kubernetes de la instancia sin el prefijo `dci-`. |
| `<mqtt-host>` | El host en el que se expone el listener MQTT. El listener usa TLS, así que guarda el certificado de la CA de la instancia como `instance-ca.crt`. |
| `<ingest-host>` | El host del listener de ingesta HTTP, puerto 8081. Una instalación predeterminada no lo expone fuera del clúster, salvo el webhook de integración entrante en `/api/integrations/{tenant}/{integration}` de la dirección HTTPS de la instancia; consulta [Tu primer dispositivo](../quickstart/first-device.md#5-open-a-path-to-the-ingest-endpoint). |
| `<password>` | La contraseña de una credencial `MQTT_BASIC`. Solo se muestra una vez, al establecerla. Si la has perdido, establece una nueva en la sección **Credenciales**. |

La sección no ofrece ningún comando cuando el comando no podría funcionar, y en su lugar indica
qué corregir:

- El dispositivo está **deshabilitado**. Los eventos de un dispositivo deshabilitado se descartan
  al llegar.
- El dispositivo necesita un **Token de acceso** o una **Contraseña MQTT** en **Credenciales**.
  Comprueba que la credencial esté habilitada y vigente. Los ejemplos no admiten certificados X.509.

Un dispositivo que no está asignado a nada puede enviar datos; sus eventos se almacenan.

Como **Credenciales**, la sección requiere permiso para modificar dispositivos.

Un `202` de HTTP, o un acuse de recibo MQTT, significa que el evento se recibió, no que se
almacenó. Búscalo en la pestaña **Lecturas y eventos**.

Consulta [Conectar un dispositivo](../guides/connecting-a-device.md).

### Sustitución

**Sustitución** sirve para cambiar el hardware: una unidad falló y otra ocupa su lugar. El
dispositivo conserva su identidad, su historial, sus alarmas, sus asignaciones y su pertenencia a
grupos. Cambian dos cosas: se deshabilitan todas las credenciales que podía usar la unidad anterior
y se emite una nueva para la unidad nueva, y se borra el [inventario eSIM](#esim-inventory) de la
unidad anterior hasta que la unidad nueva informe el suyo o un operador lo registre.

Escribe un motivo y, si lo tienes, el número de serie de la unidad nueva, y selecciona **Sustituir
unidad**. La credencial nueva se muestra una sola vez, así que cópiala antes de salir de la página.
Antes de que la unidad nueva tome el relevo, la plataforma cierra los comandos y las actualizaciones
de firmware destinados a la unidad anterior y termina su conexión. Esto puede tardar unos minutos.

- **Si la página te pide que aceptes algo**, lee el mensaje. En un inquilino que no aplica las
  reclamaciones (claims), la plataforma no puede descartar todo lo destinado a la unidad anterior,
  por ejemplo un comando que obtuvo por HTTP antes de la sustitución. Escribe un motivo, marca la
  casilla y vuelve a seleccionar **Sustituir unidad**. El historial registra que lo confirmaste. Si el
  mensaje enumera mensajes de firmware sin terminar, espera e inténtalo de nuevo. Si no puedes esperar,
  detén antes el nodo de cada pod que nombra el mensaje y elimina el pod: de lo contrario, el firmware
  destinado a la unidad anterior todavía puede llegar a la nueva. Después, confirma mediante la API
  todos los tickets de la lista. Un ticket no se acepta mientras su pod siga existiendo.
- **Si una sustitución se detiene a medias**, el dispositivo no recibe comandos ni actualizaciones
  hasta que se termine. Abre la sección y vuelve a seleccionar **Sustituir unidad**. Puede hacerlo
  cualquiera que tenga permiso para modificar dispositivos. Durante unos dos minutos después de reiniciar
  device-management, la plataforma puede rechazarlo; pasado ese tiempo, inténtalo de nuevo.
- **Quita primero la unidad anterior de su adaptador LwM2M o Sparkplug**, si usa uno. De lo contrario,
  sus lecturas seguirán llegando como las de este dispositivo.
- **Un dispositivo sustituido antes de v2.0 no se puede sustituir de nuevo.** Registra el hardware
  nuevo como un dispositivo nuevo.
- **La sustitución necesita update-management**, que la instalación predeterminada incluye, y el
  broker MQTT propio de la plataforma con autenticación de dispositivos.
- **La sustitución también necesita el censo de escritores**, que está desactivado por defecto. Sin él,
  la plataforma rechaza toda sustitución, también una confirmada, y no cambia nada. Un operador de la
  plataforma [activa el censo](../guides/enforcing-control-holds.md#census). Requiere Kubernetes 1.30 o
  posterior y las imágenes de la versión que instala `dcctl`.

No coloques hardware nuevo detrás de un dispositivo existente emitiéndole credenciales nuevas por
tu cuenta. Eso omite el cierre que realiza una sustitución: los comandos y las actualizaciones
destinados a la unidad anterior todavía pueden llegar a la nueva, y el inventario eSIM de la unidad
anterior permanece en el dispositivo. Para aislar una unidad averiada o perdida, elige **Deshabilitar**
en su página y confirma. La plataforma bloquea las conexiones nuevas, descarta los eventos entrantes y retiene
los comandos en cola. Pueden enviarse cuando vuelvas a habilitar el dispositivo.

Tras una sustitución, una lectura que la unidad anterior envió con QoS 2, o que tu propio broker
retuvo, todavía puede activar una regla para la unidad nueva.

<GuideShot id="device-detail-replacement" alt="La sección Sustitución de Boiler room thermostat. Un formulario pide un motivo y el identificador de la unidad nueva sobre el botón Sustituir unidad. Debajo, el historial indica que no hay sustituciones registradas." />

La tabla enumera las sustituciones anteriores: cuándo, quién, por qué, la unidad nueva y cuántas
credenciales se retiraron.

## Relacionado

- [Tipos y perfiles de dispositivo](./device-types-and-profiles.md)
- [Modelo de dominio](../concepts/domain-model.md)
- [Presencia de dispositivo](../concepts/device-presence.md)
- [Comandos](../concepts/commands.md)
- [Importar dispositivos desde CSV](../guides/importing-devices.md)
- [Credenciales de dispositivo](../guides/device-credentials.md)
- [Gestión de asignaciones de dispositivos](../guides/managing-assignments.md)
- [Conexión de un dispositivo](../guides/connecting-a-device.md)
- [Integraciones de entrada](../guides/inbound-integrations.md)

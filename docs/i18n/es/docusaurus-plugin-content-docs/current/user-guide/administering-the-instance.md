---
title: Administración de la instancia
sidebar_position: 15
---

import GuideShot from '@site/src/components/GuideShot';

# Administración de la instancia

Este capítulo es para los **operadores de la instancia**: los superusuarios que gestionan una
instalación de DeviceChain para todos los que la usan. Si trabajas dentro de un inquilino, no verás
estas pantallas y puedes saltarte el capítulo.

En la consola de administración creas y eliminas inquilinos, decides con qué empaquetado cuenta cada
uno, gestionas a las personas que inician sesión y los roles que tienen, conectas proveedores de
identidad externos, revisas lo que se ha cambiado en toda la instancia y fijas los valores
predeterminados para toda la instancia.

## Abrir la consola de administración

Un superusuario que inicia sesión llega directamente a la consola de administración, sin elegir
inquilino. Desde la consola del inquilino, el menú de usuario también ofrece **Consola de
administración** ([el menú de usuario](./signing-in.md#the-user-menu)). La consola de administración
solo se abre para un superusuario; a cualquier otra persona se la devuelve a la página de inicio de
sesión.

La barra lateral muestra **Consola de administración** bajo el logotipo, y una insignia **Admin**
aparece a la derecha de la cabecera. Sus entradas, bajo **Plataforma**, son:

- **Inquilinos**, con **Lista**, **Niveles** y **Eliminaciones de inquilinos**.
- **Identidades**, con **Lista**, **Roles** y **Proveedores de identidad**.
- **Proveedores de IA**, **Auditoría** y **Configuración**.

## Inquilinos

**Inquilinos → Lista** es el registro de inquilinos de la instancia. Un inquilino es un registro que
la plataforma guarda, no algo que aprovisiona: crear uno surte efecto al instante, sin servidores ni
servicios nuevos.

<GuideShot id="admin-tenants" alt="La lista de inquilinos con tres filas. Harbor View pilot, con ID harbor-view-pilot, está en el nivel pilot y muestra una insignia Deshabilitado y una insignia roja de eliminación en curso con su fecha de inicio. Acme Properties, con ID sim-acme, y Widget Lab, con ID sim-widgets, están en el nivel silver y habilitados. La columna de configuración está vacía en las tres. Arriba a la derecha hay un botón Nuevo inquilino." />

Abre un inquilino por su nombre. Usa el botón de copiar de la columna **ID del inquilino**
para distinguir a los que tienen el mismo nombre. Si un inquilino no tiene nombre, su ID sirve de
enlace. La página de detalle y su barra superior también muestran el nombre. Mientras se elimina un
inquilino, su fila lleva la etiqueta **Eliminando** y la fecha de inicio.

### Crear un inquilino

Elige **Nuevo inquilino**. El formulario pide:

- El **ID del inquilino** es su identificador fijo en toda la plataforma. DeviceChain genera un UUID
  y lo muestra con un botón para copiarlo. Al recargar la pestaña se restauran el ID y todos los
  ajustes del primer envío.
- El **Nombre** es lo que ven las personas y es obligatorio. Si ya existe un inquilino con el mismo
  nombre, el formulario te avisa salvo que ese inquilino esté en proceso de eliminación. Aun así,
  puedes crearlo.
- **Nivel**: el empaquetado al que se sujeta el inquilino (consulta [Niveles](#tiers)). Todo
  inquilino tiene uno.
- **Configuración (JSON)**: un objeto JSON libre y opcional.
- Los límites propios del inquilino, descritos más abajo en [Ajustes](#a-tenants-settings).
  Déjalos en blanco para heredarlos.

Después elige **Crear inquilino**.

Si se pierde la respuesta, vuelve a intentarlo en la misma pestaña para conservar el ID. Si el ID
corresponde a un inquilino activo y todos sus ajustes coinciden con los del primer envío, la
consola confirma la creación. Si entretanto editaste el formulario, la consola muestra el nombre
del inquilino y un enlace a su página para que hagas los cambios allí. Si el ID corresponde a otro
inquilino o a uno eliminado, **Iniciar un nuevo intento** genera un ID nuevo.

<GuideShot id="admin-tenant-new" alt="El formulario Nuevo inquilino. El campo ID del inquilino muestra un UUID generado con un botón de copiar. Debajo están Nombre (ejemplo: Acme Corp), un selector de nivel que muestra «Selecciona un nivel…», Configuración (JSON), la tasa y la ráfaga de ingesta y la tasa y la ráfaga de salida, todas con el valor predeterminado, y el principio de los límites de autorregistro." />

Con una identidad de operador que tenga `tenant:write`, ejecuta `dcctl tenant create --name "Acme Manufacturing" --tier silver --email ops@example.com --password "$DC_PASSWORD"` y selecciona la instancia con `--instance` o `--server`. La CLI guarda el nombre, el nivel y el UUIDv4 generado antes de enviar la solicitud. Usa `--id` para proporcionar un ID. Si se pierde la respuesta, repite las opciones de destino y de inicio de sesión con `dcctl tenant create --resume` para reenviar la misma solicitud. Si el servidor responde con un rechazo, por ejemplo un nivel mal escrito, no se creó nada y la solicitud guardada se elimina para que la siguiente ejecución empiece limpia; la excepción es `--resume`, que la conserva cuando no se puede leer el registro o este ya muestra ese ID. Un conflicto queda sin resolver salvo que `tenant:read` confirme un inquilino habilitado y activo con ese ID, nombre y nivel. Se permiten los nombres duplicados y se muestra un aviso cuando son visibles.

Usa `--tenant "Acme Manufacturing"` para cambios masivos, intenciones, consultas de credenciales o de cuarentena de tokens de dispositivo y los comandos que inician sesión por su cuenta: `attr`, `events` (incluida la repetición), `presence`, `product`, `relationship`, `rule test` y la recuperación de tokens de dispositivo. Un ID exacto tiene prioridad sobre un nombre visible. Si dos inquilinos comparten nombre, dcctl muestra sus IDs para que elijas uno. Cuando coincide un nombre, dcctl escribe el nombre y el ID en la salida de error estándar. Sin terminal, los comandos que cambian el estado o exportan evidencias requieren el ID exacto. La verificación de evidencias sin conexión también usa el ID. Usa el ID al volver a ejecutar un comando, ya que el nombre puede cambiar o reutilizarse.

### La página de un inquilino

Abre un inquilino para editarlo. Su página muestra el nombre con el ID al lado, las insignias de
nivel y de estado, y dos acciones: **Deshabilitar** (o **Habilitar**) y **Eliminar**. Un inquilino
deshabilitado no admite a ninguno de sus miembros hasta que lo vuelvas a habilitar (un superusuario de la instancia aún puede entrar, como acceso de emergencia, y cada entrada queda auditada).

En la pestaña **Seguridad**, el panel **Inicio de sesión único** indica si las personas del inquilino deben
iniciar sesión mediante inicio de sesión único. **Exigir SSO** te pide confirmación, porque las
sesiones con contraseña del inquilino terminan en su siguiente renovación. Se rechaza si ninguna
conexión de proveedor de identidad habilitada atiende al inquilino. Los superusuarios nunca están
sujetos a ello, así que una caída del proveedor de identidad no puede dejarte fuera. Consulta
[Exigir el inicio de sesión único en un inquilino](../concepts/single-sign-on.md#require-sso).

La pestaña **Básico** edita el nombre, el nivel y la configuración. El ID se muestra, pero no se
puede cambiar. Un cambio de nivel se aplica en menos de un minuto.

<GuideShot id="admin-tenant-basic" alt="La página del inquilino Acme Properties, con ID sim-acme, insignias de nivel silver y Habilitado, y botones Deshabilitar y Eliminar. Las pestañas son Básico, Seguridad, Ajustes, Ajustes efectivos y Modelos de IA. Básico está abierta: el ID sim-acme en gris, el nombre Acme Properties, el nivel Silver, un campo de configuración JSON vacío y un botón para guardar los cambios." />

La pestaña **Seguridad** también tiene un panel **Autenticación en dos pasos** con **Exigir dos pasos** (o **Dejar de exigir**). Exige un segundo factor a los inicios de sesión con contraseña del inquilino, y el botón no está disponible cuando el nivel del inquilino ya lo exige. Los superusuarios están exentos, y el inicio de sesión único sigue los requisitos de su propia conexión. Consulta [Autenticación en dos pasos](/guides/two-factor-authentication#require).

### Los ajustes de un inquilino {#a-tenants-settings}

La pestaña **Ajustes** contiene los límites de este inquilino concreto, cuando deben diferir de los de
su nivel. Un campo que dejes en blanco se hereda: primero el valor del nivel y, si no hay, el valor
predeterminado de la plataforma. Los campos son la tasa y la ráfaga de ingesta, la
tasa y la ráfaga de salida de los conectores de salida, la tasa y la ráfaga de autorregistro, el **Enrutamiento externo de IA** (el
consentimiento del inquilino para enviar descripciones de reglas a un modelo de IA externo,
desactivado de forma predeterminada), la tasa y la ráfaga de redacción de IA, el **Límite de comandos
retenidos**, la **Prioridad de reducción** y tres límites de geocercas: **Número de geocercas**,
**Puntos por geocerca** y **Presupuesto de puntos de geocercas**. Cada campo lleva una breve
explicación en la consola. **Guardar cambios** guarda a la vez las pestañas Básico y Ajustes.

<GuideShot id="admin-tenant-settings" alt="La pestaña Ajustes de Acme Properties: la tasa de ingesta (lecturas/s) y su ráfaga, la tasa de salida (llamadas/s) y su ráfaga y la tasa de autorregistro (registros/s) y su ráfaga, todas con el valor predeterminado; en Enrutamiento externo de IA, la casilla «Permitir que una IA externa redacte reglas para este inquilino» sin marcar; la tasa de redacción de IA (solicitudes/min) y su ráfaga; y el principio del límite de comandos retenidos." />

La pestaña **Ajustes efectivos** es de solo lectura. Muestra el resultado para las tasas y ráfagas de
ingesta, de salida, de autorregistro y de redacción de IA: el valor del nivel, la anulación de este inquilino y el valor
vigente, con una insignia que indica de dónde procede. Los ajustes de un solo número (el límite de comandos retenidos, la prioridad
de reducción, los límites de geocercas y similares) se resuelven igual y aparecen a continuación en la misma tabla. Un ajuste recurre primero a su propia anulación, luego al nivel y después al valor
predeterminado de la plataforma, que es un límite real, nunca «ilimitado». Cuando el valor procede
del propio valor predeterminado de un servicio, la consola muestra **Establecido por el servicio**. El
nombre del nivel en la explicación enlaza con el nivel.

<GuideShot id="admin-tenant-effective" alt="La pestaña Ajustes efectivos de Acme Properties. La explicación nombra el nivel Silver como enlace. Una tabla lista las tasas y ráfagas de ingesta, de salida, de redacción de IA y de autorregistro y el límite de comandos retenidos, cada una con un guion en las columnas de nivel y de anulación y con un valor efectivo que establece el servicio, con una insignia de valor predeterminado de la plataforma. La prioridad de reducción muestra 60 en el nivel y como valor efectivo, con una insignia de nivel." />

La pestaña **Modelos de IA** elige qué modelo de IA usa el inquilino para cada función de IA.
Necesita el servicio opcional de IA; en una instancia sin él, la pestaña indica que el área no está
desplegada. Para saber cómo funcionan los límites y los derechos de uso, consulta
[Niveles de inquilino y empaquetado](../concepts/tenant-tiers.md) y
[Gobernanza y cuotas](../concepts/governance.md).

### Eliminar un inquilino

**Eliminar** abre una confirmación con el nombre y el ID del inquilino. Comprueba el ID antes de
confirmar, especialmente si varios inquilinos tienen el mismo nombre. El acceso se revoca de
inmediato y la eliminación no se puede deshacer. El borrado de dispositivos, paneles e historial se
realiza en segundo plano y tarda al menos 12 horas. El ID se retira para siempre.

Mientras dura una eliminación, la página del inquilino pierde los botones **Deshabilitar** y
**Eliminar** y el panel de inicio de sesión único, y gana una pestaña **Eliminación**. La pestaña
empieza con una línea de estado que indica qué espera la eliminación. Por orden:

1. **Esperando a** uno o varios sistemas de almacenamiento que aún guardan datos del inquilino.
2. Todos los sistemas de almacenamiento informan que están limpios, y la eliminación espera un poco
   más para confirmar que no llega nada más.
3. El borrado de datos ha terminado. La eliminación espera a que acabe la cuarentena, unas 12 horas por defecto.
4. Todas las comprobaciones han pasado, y la eliminación se completa en la próxima pasada.

Debajo del estado, una tabla tiene una fila por cada sistema de almacenamiento
en el que el inquilino tenía datos, con su estado:

- **Limpio**: no queda nada del inquilino ahí.
- **Retiene datos**: todavía hay datos, y seguirán ahí hasta que alguien cambie algo. Cuando la
  consola conoce la solución, indica qué hacer bajo la fila.
- **Reintentando**: un intento falló, y la siguiente pasada lo vuelve a intentar sola.

Cada fila muestra también cuántos registros se borraron y cuándo se comprobó por última vez. La
columna **Detalle** recoge las notas del propio sistema de almacenamiento. Algunas son explicaciones
internas largas, en inglés, de lo que un sistema deja a propósito sin tocar, como registros de inicio
de sesión de vida corta; una nota en una fila **Limpio** es una aclaración, no un problema que
resolver. La pestaña se actualiza sola mientras la eliminación está en curso, y si aparece vacía justo
después de eliminar, es que la primera comprobación aún no se ha hecho; empieza en menos de un minuto.

### La lista de eliminaciones

**Inquilinos → Eliminaciones de inquilinos** lista todas las eliminaciones de inquilinos de la instancia, de la más
reciente a la más antigua. Usa los botones **Todas**, **En curso** y **Completadas** para filtrarla.
Cada fila muestra el ID, cuándo se solicitó la eliminación, su estado con el mismo resumen de una
línea que la pestaña Eliminación del inquilino, el número de registros borrados y cuántos sistemas de
almacenamiento están limpios o aún retienen datos.

Esta lista es el registro permanente. Cuando una eliminación termina, la fila y la página del
inquilino desaparecen, así que una eliminación terminada solo aparece aquí. Ábrela cuando alguien te
pida demostrar que se borraron los datos de un cliente. Para el calendario completo, consulta
[Eliminación de inquilinos](../deployment/tenant-deletion.md).

## Niveles {#tiers}

Un nivel es el empaquetado que se le vende a un inquilino: los límites predeterminados a los que se
sujeta todo inquilino de ese nivel y qué modelos de IA pueden usar esos inquilinos. **Inquilinos →
Niveles** los lista, cada uno con su etiqueta de color, su nombre, su descripción y cuántos inquilinos
lo tienen.

Usa `dcctl usage export` para exportar el uso diario de eventos junto con el nivel actual de cada inquilino; consulta la [referencia de comandos](../reference/dcctl.md#dcctl-usage-export). Exporta el historial de facturación antes de purgar un inquilino, porque la purga borra su uso.

<GuideShot id="admin-tiers" alt="La lista de niveles con cuatro filas, cada una con un asa para arrastrar: bronze (Bronze, empaquetado de entrada: el primero en reducirse bajo contención y un conjunto reducido de modelos de IA, entre otras cosas), gold (Gold, empaquetado premium: el último en reducirse bajo contención y el conjunto más amplio de modelos de IA, entre otras cosas), pilot (Pilot, para evaluaciones con plazo: un límite de ingesta pequeño y el primero en reducirse bajo carga) y silver (Silver, empaquetado estándar: límites máximos y derechos de uso predeterminados de la plataforma), este último con 2 inquilinos y el resto con 0. Cada etiqueta de nivel tiene su propio color. Arriba a la derecha hay un botón Nuevo nivel." />

Arrastra una fila por su asa para cambiar el orden en que se listan los niveles. El orden es solo de
presentación: no es una clasificación, y nada se calcula a partir de él. **Nuevo nivel** crea uno.
Definir un nivel no cambia nada por sí solo; surte efecto cuando se crean inquilinos en él o se pasan
a él.

La página de un nivel tiene tres pestañas. **Básico** contiene el ID, que no se puede cambiar, el
nombre, una descripción para los operadores y el **Color** de su etiqueta. El color es solo de
presentación.

<GuideShot id="admin-tier-basic" alt="La página del nivel Pilot, con ID pilot, una etiqueta pilot, 0 inquilinos y un botón Eliminar. La pestaña Básico muestra el ID pilot en gris, el nombre Pilot, la descripción del nivel (evaluaciones con plazo: un límite de ingesta pequeño y el primero en reducirse bajo carga), una fila de muestras de color con una verde azulada seleccionada junto a una etiqueta de vista previa, y un botón para guardar los cambios." />

**Ajustes** contiene los **Límites máximos** del nivel: las tasas y ráfagas de ingesta, de salida, de
redacción de IA y de autorregistro. Deja un campo en blanco para usar el valor predeterminado de la plataforma. Un
inquilino concreto puede seguir teniendo su propia anulación en su pestaña Ajustes. Si hay inquilinos
en el nivel, guardar cambia sus límites en menos de un minuto, sin reiniciar nada.

Un nivel también puede llevar un límite de comandos retenidos, una prioridad de reducción, los tres
límites de geocercas y los demás topes de un solo número, que los inquilinos del nivel heredan de la
misma forma. La misma pestaña tiene un campo para cada uno, debajo de las tasas; déjalo vacío para el
valor predeterminado de la plataforma. El valor propio de un inquilino en su pestaña Ajustes sigue
teniendo prioridad sobre el del nivel.

<GuideShot id="admin-tier-settings" alt="La pestaña Ajustes del nivel Pilot, bajo el encabezado de límites máximos: tasa de ingesta 50, ráfaga de ingesta 100, tasa de salida 5, ráfaga de salida 10 y prioridad de reducción 10. La redacción de IA, el autorregistro, el límite de comandos retenidos, el número de geocercas y los puntos por geocerca muestran el valor predeterminado de la plataforma." />

**Modelos de IA** elige qué modelos de IA concede el nivel, y necesita el servicio opcional de IA. Un
nivel no se puede eliminar mientras algún inquilino lo tenga. Consulta
[Niveles de inquilino y empaquetado](../concepts/tenant-tiers.md).

La pestaña **Ajustes** de un nivel también tiene **Exigir autenticación en dos pasos**. Si se marca, todos los inquilinos del nivel deben usar un segundo factor en los inicios de sesión con contraseña, y un inquilino no puede desactivarlo. Consulta [Autenticación en dos pasos](/guides/two-factor-authentication#tier-floor).

## Identidades

**Identidades → Lista** es el directorio de personas de la instancia. Una persona es una identidad,
identificada por su dirección de correo, que puede ser miembro de muchos inquilinos. La lista muestra
el correo, el nombre, el estado, los roles de sistema y en cuántos inquilinos está cada identidad.

<GuideShot id="admin-identities" alt="La lista de identidades: dana.okafor, jonas.weber y maria.chen de acme-properties.example, habilitadas; lee.park de acme-properties.example, deshabilitada; superuser@devicechain.local, sin nombre, habilitada, con el rol de sistema superuser y 0 inquilinos; y sam.rivera@widgetlab.example, habilitada. Cada una de las personas pertenece a 1 inquilino. Arriba a la derecha hay un botón Nueva identidad." />

**Nueva identidad** pide un correo electrónico, una contraseña, el nombre y el apellido, y los
**Roles de sistema** que correspondan. Los roles de sistema dan acceso a la consola de administración
y a su API; déjalos vacíos para una persona normal. Las membresías en inquilinos se añaden cuando la
identidad ya existe.

<GuideShot id="admin-identity-new" alt="El formulario Nueva identidad, descrito como una persona que puede iniciar sesión, conocida por su correo, a la que se da acceso a los inquilinos después de crearla. Campos: correo electrónico, contraseña, nombre, apellido y un selector de roles de sistema, con los botones Crear identidad (desactivado hasta rellenar el formulario) y Cancelar." />

La página de una identidad tiene **Deshabilitar** y **Eliminar** arriba. Una identidad deshabilitada
no puede iniciar sesión, y sus sesiones terminan en su siguiente renovación. Eliminarla borra la identidad y todas sus
membresías.

- **Acceso** fija los **Roles de sistema** de la identidad (y después **Guardar**) y sustituye su
  contraseña con **Establecer contraseña**.
- **Membresías** lista los inquilinos a los que pertenece, cada uno con su estado y sus roles de
  inquilino. Cambia los roles y elige **Guardar roles**, o **Deshabilitar** o **Quitar** la membresía.
  Una membresía deshabilitada impide a la persona entrar en ese inquilino concreto. Para añadir una,
  elige un inquilino y unos roles en **Añadir a inquilino** y pulsa **Añadir membresía**.
  Una membresía que gestiona una conexión de [proveedor de identidad](#identity-providers) no se puede
  cambiar aquí mientras esa conexión exista y siga atendiendo al inquilino: **Guardar roles**,
  **Deshabilitar** y **Quitar** se rechazan con `MANAGED_BY_IDP`, porque el siguiente inicio de sesión
  de la persona a través del proveedor desharía el cambio. Para revocar el acceso de esa persona,
  deshabilita la identidad, quítala de los grupos del proveedor o haz que la conexión deje de atender
  al inquilino. Cuando la conexión se elimina o deja de atender al inquilino, la membresía se puede
  editar como cualquier otra.

<GuideShot id="admin-identity-detail" alt="La página de Maria Chen, maria.chen@acme-properties.example, habilitada, con botones Deshabilitar y Eliminar. El panel Acceso tiene un selector de roles de sistema con Guardar y un campo Establecer contraseña con el botón Establecer. El panel de autenticación de dos factores indica que está desactivada. El panel Membresías muestra Acme Properties, con ID sim-acme, habilitada, con el rol Facilities viewer y los botones Guardar roles, Deshabilitar y Quitar. Debajo, los selectores para añadir a un inquilino con roles y el botón Añadir membresía." />

La lista tiene una columna **Dos pasos**. En la página de una identidad, la sección **Autenticación en dos pasos** muestra si está activada y tiene **Restablecer dos pasos** para una persona que perdió el teléfono: elimina el autenticador y los códigos de recuperación y termina todas las sesiones. Si la identidad ha tenido códigos incorrectos desde el último correcto, es posible que otra persona conozca su contraseña, así que el restablecimiento también pide una contraseña nueva. Consulta [Autenticación en dos pasos](/guides/two-factor-authentication#reset) y, para un operador que no puede iniciar sesión, [break-glass](/guides/two-factor-authentication#break-glass). El `clearPassword` de la API de administración también elimina el segundo factor de la persona, porque sin contraseña ya no queda nada que proteger.

## Roles

**Identidades → Roles** es el catálogo de roles de toda la instancia. Un rol de **sistema** da acceso
a la consola de administración y a su API; un rol de **inquilino** determina lo que un miembro puede
hacer dentro de un inquilino. Cada rol lista sus permisos. `*` lo concede todo dentro del ámbito del
rol.

<GuideShot id="admin-roles" alt="La lista de roles. superuser es un rol de sistema con el permiso *. facilities-viewer, Facilities viewer, es un rol de inquilino con device:read, state:read, event:read, alarm:read, alarm:write, dashboard:read y location:read. tenant-admin, Tenant Administrator, es un rol de inquilino con *. viewer, Viewer, es un rol de inquilino con device:read, event:read, state:read, command:read, alarm:read y dashboard:read. Arriba a la derecha hay un botón Nuevo rol." />

Abre un rol para cambiar su nombre, su descripción y sus **Permisos**, y después guarda los cambios.
El ámbito y el ID quedan fijados una vez que el rol existe. **Nuevo rol** crea uno; **Eliminar**
quita un rol a todas las personas que lo tienen.

Los administradores de cada inquilino asignan estos roles de inquilino a sus miembros, y también
pueden definir roles propios, que solo existen en ese inquilino y solo llevan permisos del inquilino.
Gestionan sus miembros, invitaciones y roles por sí mismos, sin la consola de administración;
consulta [Miembros, roles y usuarios de cliente](/user-guide/members-roles-and-customer-users).

<GuideShot id="admin-role-detail" alt="La página del rol de inquilino Facilities viewer, con su nombre como título y su ID al lado. El ámbito muestra inquilino seleccionado y sistema no disponible. El ID facilities-viewer en gris, el nombre Facilities viewer y una descripción que dice que lee dispositivos, estado en vivo, telemetría y alarmas, y reconoce alarmas. No modifica nada más. Los permisos son device:read, state:read, event:read, alarm:read, alarm:write, dashboard:read y location:read. Un botón para guardar los cambios y otro Eliminar." />

Los nombres y descripciones de los roles son datos que escribió quien los creó, así que aparecen tal
como se escribieron.

## Proveedores de identidad {#identity-providers}

**Identidades → Proveedores de identidad** conecta proveedores OpenID Connect externos, como Google
Workspace o Microsoft Entra ID, con los que las personas inician sesión. La lista muestra el nombre,
el tipo, el emisor, los dominios de correo que representa, si sus endpoints están aprobados y el
estado de cada conexión. Una conexión se crea deshabilitada, y no puede habilitarse hasta que alguien
apruebe los endpoints del proveedor.

<GuideShot id="admin-identity-providers" alt="La página Proveedores de identidad con una conexión: Acme Google Workspace, de tipo inquilino, emisor https://accounts.google.com, dominio acme-properties.example, endpoints aprobados y estado deshabilitado. Debajo, el panel Solicitudes de vinculación explica los inicios de sesión rechazados e indica que ninguno espera una decisión. Arriba a la derecha hay un botón Nueva conexión." />

Debajo de la lista, **Solicitudes de vinculación** reúne los inicios de sesión rechazados porque
coincidían con una identidad existente que no tiene vínculo con ese proveedor. Una solicitud no
concede nada hasta que eliges **Aprobar**; **Rechazar** la borra.

**Nueva conexión** abre un formulario. El **Tipo** decide para quién es la conexión:

- **Inquilino**: un proveedor para las personas de uno o varios inquilinos. Sus inicios de sesión solo
  pueden entrar en los inquilinos que atiende, y nunca llegan a una identidad con un rol de sistema.
- **Instancia**: el proveedor de tus propios operadores. Solo se vincula a identidades mediante una
  acción explícita, y debe exigir un método de autenticación, como `mfa`, o quedar confirmado como un
  proveedor que impone el inicio de sesión multifactor. No atiende a ningún inquilino, y solo entra
  en un inquilino como superusuario.

El formulario también pide un ID, un nombre, el **Emisor** del proveedor, el **ID de cliente** y el
**Secreto de cliente** que te dio, y, de forma opcional, los ámbitos, el claim de correo y los métodos
de autenticación y claims que debe llevar todo inicio de sesión. El ID y el emisor no se pueden
cambiar después. El secreto de cliente es de solo escritura: no se vuelve a mostrar. Si el proveedor
está dentro de tu red y su certificado TLS lo firmó tu propia autoridad de certificación, pega ese
certificado de CA (PEM) en **Certificados de CA privada**, o elige el archivo.

<GuideShot id="admin-identity-provider-new" alt="El panel Nuevo proveedor de identidad. El tipo tiene Inquilino seleccionado, con Instancia como alternativa, y explica que los inicios de sesión de un proveedor de inquilino solo pueden entrar en sus inquilinos. Campos: ID, nombre, emisor (ejemplo: https://login.example.com), ID de cliente, secreto de cliente (de solo escritura), ámbitos (ejemplo: openid email profile) y claim de correo (ejemplo: email), cada uno con una breve explicación." />

La página de una conexión tiene cuatro pestañas, con **Habilitar** (o **Deshabilitar**) y
**Eliminar** arriba.

**Endpoints** muestra la instantánea de descubrimiento: los endpoints de autorización, de token, de
claves de firma y de cierre de sesión del proveedor tal como se obtuvieron por última vez, con una
huella y la aprobación. Los inicios de sesión solo usan los endpoints aprobados aquí. Mientras no
estén aprobados, la pestaña ofrece **Aprobar endpoints**, y **Habilitar** no está disponible.
**Actualizar desde el proveedor** los vuelve a obtener; si cambiaron, la aprobación se retira, los
inicios de sesión con la conexión se rechazan, y tienes que revisar y aprobar los nuevos endpoints
para reanudarlos.

<GuideShot id="admin-identity-provider-discovery" alt="La conexión Acme Google Workspace, con ID acme-google, deshabilitada y de tipo inquilino, con botones Habilitar y Eliminar. La pestaña Endpoints muestra la instantánea de descubrimiento: los endpoints de autorización, de token y de claves de firma de Google, ninguno de cierre de sesión, la fecha de obtención, una huella y la aprobación de superuser@devicechain.local con su fecha. Un botón Actualizar desde el proveedor." />

**Configuración** edita la conexión. Su sección **General** muestra el emisor, que es fijo, y la
**Dirección de callback**, que registras en el proveedor como URI de redirección; después vienen el
nombre, el ID de cliente, los ámbitos, el claim de correo y los métodos de autenticación exigidos.
Otras secciones gestionan el secreto de cliente, los claims exigidos, la CA privada y si al cerrar
sesión también se cierra la sesión en el proveedor.

La sección **CA privada** es para un proveedor dentro de tu red cuyo certificado TLS firmó tu propia
autoridad de certificación. Los certificados que añadas solo se confían para este proveedor, además de
las raíces de confianza del sistema, y solo se aceptan certificados, nunca una clave privada.
**Verificar y guardar el paquete** primero contacta con el proveedor usando el paquete nuevo, y no
guarda nada si su certificado no encadena con él. Si después el proveedor indica endpoints distintos,
la aprobación se retira y los revisas de nuevo. **Quitar el paquete** vuelve a usar solo las raíces
del sistema.

<GuideShot id="admin-identity-provider-settings" alt="La pestaña Configuración de Acme Google Workspace. En General: el emisor https://accounts.google.com, fijado al crear la conexión; la dirección de callback http://localhost/api/user-management/sso/callback/acme-google con un botón para copiarla; el nombre Acme Google Workspace; un ID de cliente terminado en apps.googleusercontent.com; los ámbitos openid email profile; el claim de correo email; y el principio de los métodos de autenticación exigidos." />

**Inquilinos** indica exactamente en qué inquilinos pueden entrar los inicios de sesión de esta
conexión, y en ningún otro. Elige **Guardar inquilinos** después de cambiar la lista.

<GuideShot id="admin-identity-provider-tenants" alt="La pestaña Inquilinos de Acme Google Workspace. Bajo Inquilinos atendidos, el selector contiene Acme Properties (sim-acme). El botón Guardar inquilinos está en gris porque no ha cambiado nada." />

**Dominios** lista los dominios de correo que representa esta conexión, quién afirmó cada uno y
cuándo. Añade uno en **Añadir un dominio**, o quítalo con **Quitar**. Los proveedores de correo gratuito y los
sufijos públicos se rechazan, y un dominio pertenece a una sola conexión.

<GuideShot id="admin-identity-provider-domains" alt="La pestaña Dominios de Acme Google Workspace. Bajo Dominios verificados, una fila: acme-properties.example, afirmado por superuser@devicechain.local con su fecha, y un botón Quitar. Debajo, un campo para añadir un dominio (ejemplo: example.com) y un botón Añadir dominio." />

La conexión de estas capturas está aprobada pero sigue deshabilitada, así que todavía nadie puede
iniciar sesión con ella. Para la configuración completa, paso a paso, consulta
[Configurar el inicio de sesión único](../guides/configuring-sso.md), y para su funcionamiento,
[Inicio de sesión único](../concepts/single-sign-on.md).

## Proveedores de IA

**Proveedores de IA** registra los modelos de IA que la instancia puede usar para redactar reglas de
detección en lenguaje natural. Cada proveedor tiene un tipo, un modelo, una clave de API y, cuando
hace falta, un endpoint. La clave es de solo escritura: no se vuelve a mostrar. La página de un
proveedor tiene las pestañas **Básico**, **Conexión** y **Prueba**, y **Probar proveedor** ejecuta una
instrucción con él para comprobar la conexión. Registrar un proveedor no lo ofrece a nadie: lo
concedes a un nivel, en **Empaquetado**, para que aparezca en el menú de esos inquilinos.

Las pantallas de proveedores de IA necesitan el servicio opcional de IA. La instancia de estas
capturas no lo ejecuta, así que la página indica que el área no está desplegada:

<GuideShot id="console-area-unavailable" alt="La página Proveedores de IA de la consola de administración con un estado vacío titulado 'No desplegado'. El texto explica que la instancia se desplegó sin el servicio ai-inference, por lo que la función no está disponible, que no hay ningún problema con la sesión y que un administrador decide qué servicios ejecuta cada instancia." />

Consulta [Proveedores de IA](../concepts/ai-authoring.md#ai-providers-are-operator-configuration).

## Auditoría de la instancia

**Auditoría** es el diario de toda la instancia. Registra los inicios de sesión, los inicios de sesión
fallidos y las renovaciones de sesión (la categoría **Autenticación**), y los cambios en identidades,
roles, inquilinos y proveedores de identidad (la categoría **Mutación**), en todos los inquilinos.
Cada fila muestra la hora, la categoría, el actor, la operación, el inquilino y el objetivo.

Filtra con **Todos los inquilinos** (también aparece un inquilino cuya eliminación ya terminó, con la
fecha, para que su diario siga siendo accesible), **Todas las categorías** y **Filtrar por actor…**. **Exportar CSV** descarga todo lo que
coincide, igual que la exportación de la [Auditoría](./audit.md#exportar) del inquilino.

Los selectores de membresías y proveedores de identidad muestran el nombre y el ID del inquilino, al igual que el filtro de inquilinos y las filas de auditoría de inquilinos activos. Las eliminaciones completadas y las filas de auditoría conservadas muestran el ID y la marca temporal de la solicitud de eliminación.

<GuideShot id="admin-audit" alt="La página Auditoría filtrada por la categoría Mutación y el actor superuser@devicechain.local. Cada fila es una mutación de superuser@devicechain.local: una creación en iam_tenant_purges, una creación y una actualización de iam_tenants harbor-view-pilot, creaciones y una actualización de la conexión de proveedor de identidad acme-google y sus inquilinos y dominios, y creaciones en iam_memberships, iam_membership_tenant_roles e iam_identities. La columna Inquilino muestra un guion. Arriba a la derecha hay un botón Exportar CSV." />

La captura está filtrada a los cambios del propio operador. Sin filtros, el diario son sobre todo
inicios de sesión.

## Configuración

**Configuración** contiene los ajustes de toda la instancia, cada uno en su pestaña. Los valores
predeterminados viven en el código de la plataforma y solo se guardan tus anulaciones, así
que cada ajuste muestra una insignia **Predeterminado** o **Anulado**. **Guardar anulación** guarda tu
valor; **Restablecer al valor predeterminado** lo elimina. La última pestaña, **Áreas
funcionales**, es de solo lectura: enumera las áreas que ejecuta esta instancia y cómo activar las demás.

**Marca** fija el título de la aplicación, los colores, la altura del logotipo y el logotipo
predeterminados que recibe cada inquilino si no fija los suyos, con una vista previa en vivo. Aquí el
logotipo es una dirección https, y se guarda con el resto mediante **Guardar anulación**.
Consulta [Marca blanca e identidad de marca](../concepts/white-labeling.md).

<GuideShot id="admin-settings" alt="La página Ajustes del sistema en la pestaña Marca, con las pestañas Máscaras de token, Marca, Mapa, Idioma y Áreas funcionales. El ajuste branding.default lleva la insignia Predeterminado. Campos: el título de la aplicación DeviceChain; los colores primario, de acento, de fondo y de primer plano de la barra lateral, todos heredados; la altura máxima del logotipo, 28; y un campo de logotipo con el marcador https://. Una tarjeta de vista previa muestra DeviceChain, un botón principal y texto de ejemplo." />

**Máscaras de token** fija cómo genera la consola los tokens de los registros nuevos. Una máscara es
texto literal más marcadores: `{slug}` (a partir del nombre del registro), `{uuid}`,
`{alphanumeric-N}` y `{numeric-N}`. La entrada `default` se aplica a cualquier tipo sin máscara
propia, y cada fila muestra un token de ejemplo. **Añadir una máscara** añade una fila para un tipo de
entidad. Consulta [Máscaras de token](../concepts/system-settings.md#token-masks).

<GuideShot id="admin-settings-token-masks" alt="La pestaña Máscaras de token. El ajuste entity.token_masks lleva la insignia Predeterminado. Una explicación de los marcadores y una fila: el tipo de entidad default, la máscara {slug} y el ejemplo sample-name, con un icono para borrarla. Botones Añadir una máscara, Guardar anulación y Restablecer al valor predeterminado." />

**Mapa** fija el mapa base con el que empieza cada inquilino ([Mapas base](../concepts/basemaps.md)),
e **Idioma** fija el idioma en que se abre la consola cuando un inquilino no ha fijado ninguno
([Idioma predeterminado](../concepts/system-settings.md#locale-default)). Los administradores de un
inquilino pueden anular la marca, el mapa y el idioma para su propio inquilino; consulta
[Configuración del inquilino](./tenant-settings.md).

## Relacionado

- [Multitenencia](../concepts/multi-tenancy.md): cómo se mantienen separados los inquilinos en una
  misma instalación compartida.
- [Niveles de inquilino y empaquetado](../concepts/tenant-tiers.md) y
  [Gobernanza y cuotas](../concepts/governance.md): qué empaqueta un nivel y cómo se resuelven los
  límites.
- [Eliminación de inquilinos](../deployment/tenant-deletion.md): qué borra una eliminación, qué
  conserva y cuánto tarda.
- [Inicio de sesión único](../concepts/single-sign-on.md) y
  [Configurar el inicio de sesión único](../guides/configuring-sso.md).
- [Ajustes del sistema](../concepts/system-settings.md): los valores predeterminados de la instancia.

Cambiar el `kind` o `endpoint` efectivo de un proveedor con una clave almacenada requiere `secret` en la misma solicitud `updateAiProvider`; omitirlo devuelve `SECRET_RESUPPLY_REQUIRED`. Vuelve a enviar la clave o bórrala con `secret: null`. Los cambios de nombre, modelo y habilitación conservan la clave, al igual que enviar explícitamente el endpoint predeterminado del tipo.

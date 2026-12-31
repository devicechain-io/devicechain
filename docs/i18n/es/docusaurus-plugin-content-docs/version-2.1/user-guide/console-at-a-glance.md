---
title: La consola de un vistazo
sidebar_position: 2
---

import GuideShot from '@site/src/components/GuideShot';

# La consola de un vistazo

Este capítulo es un breve recorrido por las partes de la consola que ves en todas las páginas:
la página de inicio, la barra lateral, la cabecera de página con su distintivo de inquilino, y el
mensaje que aparece cuando una parte de la consola no está disponible en tu instalación.

Es para cualquier persona que empiece con la consola. Léelo una vez y los capítulos siguientes
tendrán más sentido.

## La página de inicio

Después de iniciar sesión llegas a la página de inicio. Te da la bienvenida por tu nombre y
muestra cuántos **Dispositivos** tiene tu inquilino. Con `state:read`, también muestra cuántos están
**En línea** y **Fuera de línea**; los dispositivos que nunca han enviado datos no cuentan en ninguno.
Con `alarm:read`, muestra el número de alarmas activas de cada severidad. Selecciona un recuento para
abrir la lista correspondiente.

Debajo de los recuentos están los paneles **Alarmas activas**, **Desconexiones recientes**, **Paneles**,
**Cambios masivos en curso** y **Despliegues de actualizaciones**. Ves los que tu rol puede leer.

<GuideShot id="console-home" alt="La página de inicio de la consola. La barra lateral está a la izquierda. La cabecera dice Inicio, con el distintivo de inquilino 'Acme Properties' arriba a la derecha. La página da la bienvenida a Dana Okafor. Una fila de recuentos muestra 13 dispositivos, 12 en línea, 0 fuera de línea y las alarmas activas por severidad. Debajo están los paneles Alarmas activas, Desconexiones recientes, Paneles, Cambios masivos en curso y Despliegues de actualizaciones." />

La entrada **Inicio**, arriba del todo en la barra lateral, siempre te trae de vuelta aquí. No es
lo mismo que **Paneles**, que contiene los paneles que crea tu equipo.

Las desconexiones recientes requieren `state:read` y `event:read` y muestran los dispositivos cuya desconexión se registró en las últimas 24 horas y que siguen sin conexión. Con `device:read`, la lista muestra el nombre de cada dispositivo cuando está disponible. Un guion en los totales de presencia indica que el recuento no está disponible.

Los cambios masivos requieren `device:read` en todo el inquilino. Los despliegues de actualizaciones requieren `artifact:read` en todo el inquilino y el área de actualizaciones. Las aprobaciones de alarmas y comandos aparecen si las aprobaciones de agentes están activadas y tienes el acceso correspondiente. Con `dashboard:read`, puedes abrir un panel desde Inicio. Si el registro está vacío, verás los pasos para conectar el primer dispositivo si tienes `device:read` en todo el inquilino.

### Demostración en vivo {#live-demo}

En un inquilino vacío, elige **Iniciar demostración en vivo** y después **Abrir panel de demostración** para ver cómo 12 sensores de cámaras frigoríficas envían lecturas de temperatura y puertas y generan una alarma. Usa una cuenta sin restricciones con `device:read`, `device:write`, `dashboard:read`, `dashboard:write`, `alarm:read` y `event:read`. Las áreas device-management, event-sources, event-management, event-processing y dashboard-management deben estar disponibles.

La demostración se ejecuta en la pestaña del navegador durante un máximo de 20 minutos. Después de recargar, elige **Reanudar** si queda tiempo. **Eliminar datos de demostración** detiene la demostración y elimina sus recursos. Las lecturas guardadas siguen la política de retención habitual.

## Búsqueda y pantallas estrechas {#search-and-narrow-screens}

Abre el botón de búsqueda de la cabecera o pulsa Ctrl+K o ⌘K. Busca una página o un recurso por nombre o ID. Usa las flechas y pulsa Intro para abrir un resultado. La búsqueda respeta tu acceso y devuelve hasta cuatro resultados por tipo de recurso. También permite cambiar de tema y ofrece atajos de creación si tienes el permiso de escritura correspondiente.

En un teléfono, usa el botón de filtros de la lista para ver los filtros activos y el menú de acciones del panel para acceder a sus acciones. Las tablas anchas pueden desplazarse dentro de la página.

## La barra lateral

La barra lateral de la izquierda es la forma de moverte por la consola. Enumera las áreas de tu
inquilino en un orden fijo.

<GuideShot id="console-sidebar" alt="La barra lateral de la consola. Bajo el logotipo de DeviceChain y las palabras Consola de gestión enumera Inicio y Favoritos y siete secciones plegables: Supervisión, Dispositivos, Operar, Conectar, Organización, Acceso y Configuración. Supervisión, Dispositivos y Operar están abiertas. El encabezado de cada sección lleva una flecha que indica que se abre y se cierra. El nombre y el correo de la persona que inició sesión están al pie." />

**Inicio** es una sola página y **Favoritos** abre tu propia lista. Cada una de las demás entradas es una **sección plegable** que agrupa
páginas relacionadas. Selecciona el encabezado de una sección para abrirla o cerrarla, y selecciona
una página dentro de ella para ir allí.

| Entrada | Qué contiene |
| --- | --- |
| **Inicio** | La página de inicio. |
| **Favoritos** (vista previa) | Las páginas, los dispositivos y los paneles que has fijado; consulta [Favoritos](#favourites). |
| **Supervisión** | **Aprobaciones** (vista previa) para todo lo que espera tu aprobación, los **Paneles** que crea tu equipo, los **Informes de paneles** (vista previa) que envían un panel por correo, las **Alarmas** que han generado tus reglas, el **Historial de eventos** para buscar eventos almacenados, los **Fallos de ingesta** para eventos rechazados, las **Políticas de notificación** para el enrutamiento de alarmas y las horas de silencio, y los **Canales de notificación** para los destinos de entrega. |
| **Dispositivos** | **Dispositivos**, **Tipos de dispositivo**, **Perfiles de dispositivo** (que contienen las reglas, métricas y comandos del perfil) y **Grupos de dispositivos**. |
| **Operar** | Actuar sobre muchos dispositivos: **Cambios masivos**, **Lotes de comandos**, **Actualizaciones** (**Artefactos**, **Despliegues** y **Firmantes** para las actualizaciones remotas, OTA), **Ventanas de mantenimiento** para los comandos que interrumpen, y **Mantenimiento de alarmas**, los momentos en que las alarmas no avisan a nadie. |
| **Conectar** | Cómo llegan al inquilino los dispositivos y otros sistemas: **Perfiles de aprovisionamiento**, **Anclas de confianza**, **Integraciones** y **Conectores** (conexiones salientes con otros sistemas). |
| **Organización** | **Activos**, **Clientes** y **Áreas** (incluidas las **Geocercas**); **Facetas**, las claves con las que describes y filtras entidades; y **Explorar**, un generador de consultas para encontrar entidades por sus facetas. |
| **Acceso** | **Miembros**, **Cuentas de servicio**, **Roles**, **Seguridad de inicio de sesión** y **Auditoría**, el registro del inquilino de quién cambió qué. |
| **Configuración** | **Marca**, **Mapa** e **Idioma**. |

**Aprobaciones** (vista previa) aparece cuando puedes aprobar algo en el inquilino completo; consulta [Aprobaciones](approvals.md). Para revisar propuestas de agentes, el operador también debe haber habilitado las acciones de agentes.

Solo ves las entradas que tu rol permite. Si tu rol no puede leer alarmas, por ejemplo,
**Alarmas** no aparece en tu barra lateral. **Actualizaciones** solo aparece cuando tu instalación ejecuta el servicio
de actualizaciones. Las secciones **Acceso** y **Configuración** son sobre todo para los administradores del
inquilino; cada entrada aparece según tus propios permisos.

Si tu acceso está limitado a algunos de los clientes del inquilino, la barra lateral contiene solo
**Inicio**, **Favoritos**, **Paneles**, **Alarmas**, **Historial de eventos**, **Dispositivos** y **Mantenimiento de alarmas**. Consulta
[Qué ve un usuario de cliente](/user-guide/members-roles-and-customer-users#what-a-customer-user-sees).

Tu nombre y tu correo aparecen al pie de la barra lateral. Abren el menú de usuario, que se
describe en [Iniciar sesión](./signing-in.md#the-user-menu).

Para dejar más espacio a la página, usa el botón de la izquierda de la cabecera para contraer la
barra lateral en una franja estrecha de iconos. Vuelve a usarlo para expandirla.

### Favoritos (vista previa) {#favourites}

Elige la estrella junto al título de una página, un dispositivo o un panel para fijarlo. La estrella está
rellena mientras la página está fijada; elígela de nuevo para quitarla. Se fija la página en sí, sin los
filtros ni la pestaña que tenías abiertos. Puedes fijar las páginas a las que llegas desde la barra
lateral y cualquier dispositivo o panel que puedas abrir.

**Favoritos**, debajo de **Inicio**, muestra lo que has fijado, empezando por lo más reciente. Elige una
entrada para ir allí, o la cruz que tiene al lado para quitarla. Puedes fijar hasta 10; para añadir otro,
quita uno primero.

La lista es solo tuya y pertenece al inquilino en el que has iniciado sesión. Es la misma en todos los
navegadores. Un dispositivo o un panel aparece con su nombre actual. Si se eliminó, o si tu acceso ya no lo
incluye, la entrada dice **No disponible** y solo se puede quitar; vuelve a aparecer si recuperas el acceso.

<GuideShot id="favourites-list" alt="La página de inicio con la lista de Favoritos abierta junto a la barra lateral. Contiene el panel Lobby climate, el dispositivo Lobby thermostat con su ID y la página Alarmas, cada uno con un icono de su tipo y una cruz para quitarlo." />

## La cabecera de página y el distintivo de inquilino

Todas las páginas tienen una barra de cabecera. A la izquierda indica dónde estás: la sección,
la lista y, en una página de detalle, el registro abierto. El nombre de la lista te lleva de vuelta a ella.

En el extremo derecho, el distintivo muestra el nombre del inquilino actual. Selecciona el ID que aparece debajo para copiarlo. Si el inquilino no tiene nombre, el distintivo muestra su ID, que puedes copiar.

<GuideShot id="console-tenant-chip" alt="El distintivo de inquilino: una pequeña tarjeta con un icono de edificio, el nombre del inquilino 'Acme Properties' y, debajo, el ID 'sim-acme' en letra monoespaciada con un icono para copiarlo." />

Si tu inquilino ha subido un logotipo, el distintivo muestra el logotipo en lugar del icono de
edificio.
Si tu acceso está limitado a algunos de los clientes del inquilino, el distintivo también muestra esos clientes y tu rol, por ejemplo **Acme · viewer**.
Todo lo que ves y cambias en la consola pertenece a este inquilino. Para trabajar en
otro inquilino, cierra sesión y elígelo al volver a iniciarla.

## Cuando un área no está disponible

DeviceChain se compone de varios servicios, y quien lo instala decide cuáles ejecutar. Algunos son
opcionales, como el servicio de IA o el de conectores salientes. Si una página necesita un
servicio que tu instalación no ejecuta, la página muestra **No desplegado** en lugar de su
contenido habitual.

<GuideShot id="console-area-unavailable" alt="La página Proveedores de IA de la consola de administración con un estado vacío titulado 'No desplegado'. El texto explica que la instancia se desplegó sin el servicio ai-inference, por lo que la función no está disponible, que no hay ningún problema con la sesión y que un administrador decide qué servicios ejecuta cada instancia." />

El mensaje nombra el servicio que falta. No hay ningún problema con tu sesión ni con tu cuenta.
Si necesitas la función, pídesela a tu administrador indicando el nombre del servicio que aparece
en el mensaje.

La captura muestra una página de administración de la instancia, pero las páginas del inquilino se
comportan igual. Por ejemplo, **Conectores** muestra este mensaje cuando el servicio de conectores
salientes no está en ejecución.

## Relacionado

- [Arquitectura](../concepts/architecture.md): los servicios que componen DeviceChain
- [Multitenencia](../concepts/multi-tenancy.md)
- [Iniciar sesión](./signing-in.md)

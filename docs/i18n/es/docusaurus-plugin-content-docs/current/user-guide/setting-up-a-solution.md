---
title: Configurar una solución
sidebar_position: 3.9
---

# Configurar una solución

**Configurar una solución** crea de una sola vez un perfil de dispositivo, un tipo de dispositivo,
alarmas y un panel, de modo que una nueva clase de dispositivo queda lista para conectarse. Partes
de una plantilla, cambias lo que no encaje, ves cada alarma probada y apruebas exactamente lo que
se creará. Esta página es una Preview: puede cambiar en una versión menor.

Abre **Dispositivos** en la barra lateral y después **Configurar una solución**. Necesitas permiso
para modificar dispositivos y paneles (`device:write` y `dashboard:write`).

## 1. Elige un punto de partida {#choose}

| Plantilla | Con qué empieza |
|---|---|
| **Cámara frigorífica** | Temperatura y batería, una alarma si la cámara permanece demasiado caliente, una alarma de batería baja y un panel de vista general. |
| **Detalle del dispositivo** | Temperatura y humedad, una alarma si permanece demasiado caliente y un panel que muestra un dispositivo de cerca. |
| **Vigilancia de alarmas** | Temperatura y si la máquina está en marcha, alarmas de sobrecalentamiento y de parada, y un panel con todas las alarmas activas. |

## 2. Rellénala {#configure}

- **Qué es**: un nombre, un ID y con qué panel empezar. El ID se usa para el perfil de
  dispositivo, el tipo de dispositivo y el panel.
- **Lecturas**: lo que envía cada dispositivo. La **clave** debe ser el nombre que el dispositivo
  usa en sus mensajes. Una configuración admite hasta ocho lecturas.
- **Alarmas**: qué lectura vigilar, el límite, cuánto tiempo debe permanecer la lectura más allá de
  él y la gravedad de la alarma. Una configuración admite hasta ocho alarmas. Una alarma se borra
  sola cuando la lectura vuelve.

## 3. Prueba y revisa {#review}

**Probar y revisar** no cambia nada. Muestra:

- cada recurso que se creará, con **Mostrar el contenido exacto** para ver los propios documentos;
- lo que hizo cada alarma al probarla con un valor a cada lado de su límite. No se activa ninguna
  alarma real. Si una alarma no se comporta como se espera, la configuración no se puede crear;
- el panel, dibujado con valores de muestra inventados.

Si el ID ya está en uso, elige otro. Vuelve atrás para cambiar cualquier cosa; el plan se prueba
entonces de nuevo.

## 4. Aprueba y crea {#create}

**Aprobar y crear** crea lo que has visto y nada más. El perfil de dispositivo y el panel son
borradores: nada se ejecuta hasta que los publiques.

Si el navegador se cierra o se corta la conexión mientras tanto, abre la página de nuevo en el
mismo navegador. Muestra la configuración sin terminar, y **Terminar de crear** crea solo lo que
falta. Nunca crea nada dos veces ni sobrescribe un panel que otra persona haya creado con el mismo
ID.

## 5. Ponla en marcha {#next}

1. Publica el [perfil de dispositivo](./device-types-and-profiles.md). Sus alarmas empiezan a
   funcionar entonces.
2. Añade [dispositivos](./devices.md) del nuevo tipo de dispositivo.
3. Abre el [panel](./dashboards.md), elige un dispositivo para él y publícalo.

A partir de aquí son recursos normales: cámbialos en sus propias páginas. Configurar una solución
solo crea recursos nuevos; nunca cambia los existentes.

## Desde la API {#api}

La página usa dos operaciones que también son Preview. `compileSolution`, en la API de
event-processing, convierte una receta en un paquete de dispositivo y prueba sus alarmas, y
`stageSolutionDevices`, en la API de device-management, crea ese paquete. Si se pierde la
respuesta, envía `stageSolutionDevices` de nuevo con el mismo `requestId` y el mismo paquete:
devuelve lo que creó la primera llamada.

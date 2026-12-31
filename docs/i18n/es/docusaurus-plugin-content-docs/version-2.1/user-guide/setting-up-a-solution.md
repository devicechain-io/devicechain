---
title: Configurar una solución
sidebar_position: 3.9
---

import GuideShot from '@site/src/components/GuideShot';

# Configurar una solución

**Configurar una solución** crea de una sola vez un perfil de dispositivo, un tipo de dispositivo,
alarmas y un panel, de modo que una nueva clase de dispositivo queda lista para conectarse. Partes
de una plantilla o de una descripción con tus propias palabras, cambias lo que no encaje, ves cada alarma probada y apruebas exactamente lo que
se creará. Esta página es una Preview: puede cambiar en una versión menor.

Abre **Dispositivos** en la barra lateral y después **Configurar una solución**. Necesitas permiso
para modificar dispositivos y paneles (`device:write` y `dashboard:write`).

## 1. Elige un punto de partida {#choose}

| Plantilla | Con qué empieza |
|---|---|
| **Cámara frigorífica** | Temperatura y batería, una alarma si la cámara permanece demasiado caliente, una alarma de batería baja y un panel de vista general. |
| **Detalle del dispositivo** | Temperatura y humedad, una alarma si permanece demasiado caliente y un panel que muestra un dispositivo de cerca. |
| **Vigilancia de alarmas** | Temperatura y si la máquina está en marcha, alarmas de sobrecalentamiento y de parada, y un panel con todas las alarmas activas. |

<GuideShot id="solution-setup-choose" alt="La página Configurar una solución. La elección del punto de partida ofrece tres tarjetas, cada una con una vista previa de su panel: cámara frigorífica, detalle del dispositivo y vigilancia de alarmas, con una línea sobre para qué sirve cada una." />

### O descríbela {#describe}

Si el servicio de IA está instalado, puedes escribir qué miden los dispositivos y cuándo debe
activarse una alarma, por ejemplo: *«Congeladores que informan de la temperatura en °C. Alarma
crítica cuando uno permanece por encima de -15 °C durante 10 minutos.»* **Redactar con IA** rellena
el mismo formulario que una plantilla. La IA no crea nada: sigues revisando el formulario,
probándolo y aprobándolo.

- **No adivina los límites.** Si el texto no dice con qué valor se activa una alarma, se te pide.
- **Su trabajo está acotado.** Un borrador que no supera las comprobaciones vuelve al modelo con los
  motivos. Tras tres intentos o 45 segundos se detiene y te lo indica. El texto puede tener hasta
  1200 bytes.
- **Solo se envía tu texto.** El modelo no ve tus dispositivos, lecturas ni otros recursos.
- **Necesita a un administrador.** El inquilino debe tener permitida la IA externa y tener un modelo,
  igual que para [redactar una regla de detección](../concepts/ai-authoring.md). El administrador
  puede elegir un modelo distinto para redactar soluciones. Sin esto, la página indica que la
  redacción con IA no está disponible, y las plantillas funcionan como siempre.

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

<GuideShot id="solution-setup-review" alt="La revisión de la configuración de una cámara frigorífica. Lo que se creará enumera el perfil de dispositivo, las lecturas de temperatura y de batería, las alarmas por exceso de temperatura y por batería baja con sus límites, el tipo de dispositivo y el panel, con la opción de mostrar el contenido exacto. El comportamiento de las alarmas enumera lo que ocurrió con un valor a cada lado de cada límite, cada línea con una marca verde." />

## 4. Aprueba y crea {#create}

**Aprobar y crear** crea lo que has visto y nada más. El perfil de dispositivo y el panel son
borradores: nada se ejecuta hasta que los publiques.

Si el navegador se cierra o se corta la conexión mientras tanto, abre la página de nuevo en el
mismo navegador. Muestra la configuración sin terminar, y **Terminar de crear** crea solo lo que
falta. Nunca crea nada dos veces ni sobrescribe un panel que otra persona haya creado con el mismo
ID. Si el perfil de dispositivo, el tipo de dispositivo o una alarma ya no existe, se detiene y lo
indica. Los demás cambios que alguien haya hecho en ellos mientras tanto se conservan, así que revisa
los borradores antes de publicar.

## 5. Ponla en marcha {#next}

1. Publica el [perfil de dispositivo](./device-types-and-profiles.md). Sus alarmas empiezan a
   funcionar entonces.
2. Añade [dispositivos](./devices.md) del nuevo tipo de dispositivo.
3. Abre el [panel](./dashboards.md), elige un dispositivo para él y publícalo. El diseño **Alarmas**
   abarca todos tus dispositivos, así que no necesita ninguno.

A partir de aquí son recursos normales: cámbialos en sus propias páginas. Configurar una solución
solo crea recursos nuevos; nunca cambia los existentes.

## Desde la API {#api}

La página usa dos operaciones que también son Preview. `compileSolution`, en la API de
event-processing, convierte una receta en un paquete de dispositivo y prueba sus alarmas, y
`stageSolutionDevices`, en la API de device-management, crea ese paquete. Si se pierde la
respuesta, envía `stageSolutionDevices` de nuevo con el mismo `requestId` y el mismo paquete:
devuelve lo que creó la primera llamada.

`draftSolutionFromText`, en la API de event-processing y también Preview, redacta una receta a partir
de una descripción. Su `status` indica qué ocurrió, y la receta que devuelve tiene el `token` vacío
para que lo rellenes antes de pasarla a `compileSolution`.

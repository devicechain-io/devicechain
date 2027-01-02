---
title: Configurar una solución
sidebar_position: 3.9
---

import GuideShot from '@site/src/components/GuideShot';

# Configurar una solución

**Configurar una solución** crea de una sola vez un perfil de dispositivo, un tipo de dispositivo,
alarmas y un panel, de modo que una nueva clase de dispositivo queda lista para conectarse. Partes
de una plantilla o de una descripción con tus propias palabras, cambias lo que no encaje, ves cada alarma probada y apruebas exactamente lo que
se creará. Esta página es una vista previa: puede cambiar en una versión menor.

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
  él y la gravedad de la alarma. Una configuración admite hasta ocho alarmas. Una alarma se resuelve
  sola cuando la lectura vuelve a la normalidad.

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

## Importa reglas de alarma desde un archivo {#import}

Puedes llevar reglas de alarma que funcionan bien en un perfil de dispositivo a otro, también en otro
inquilino u otra instalación. Las reglas viajan en un pequeño archivo de texto. Es una función en vista previa
y está desactivada hasta que un operador [la active](../deployment/tuning-an-instance.md).

### Exportar {#export}

Necesitas permiso para leer dispositivos (`device:read`) en todo el inquilino. Sin él, la acción no se
ofrece.

1. Abre el perfil de dispositivo, después **Versiones**, y elige **Exportar reglas de alarma** junto
   a una versión publicada.
2. Selecciona hasta ocho reglas. Si una regla no se puede exportar, se indica el motivo. Un archivo
   puede contener reglas que comparan una lectura medida con un límite fijo, con o sin tiempo de
   espera, y activan una alarma.
3. Pon un nombre al contenido y elige **Mostrar el archivo**. Lo que ves es exactamente lo que sale:
   ni el inquilino, ni el perfil, ni lecturas de tus dispositivos. Sí contiene los nombres de las
   reglas que elegiste, para que una regla importada se llame igual. Después, descárgalo.

### Importar {#import-file}

Necesitas permiso para leer y modificar dispositivos y para leer eventos (`device:read`,
`device:write` y `event:read`) en todo el inquilino. El perfil de destino debe estar publicado y
[exigir una revisión de cambios aprobada](../concepts/automation-change-review.md). Además, su borrador debe
coincidir con la versión activa ahora y no puede haber pendiente ningún cambio de su protección: antes
publica o deshaz tus propios cambios.

1. Abre **Dispositivos**, después **Configurar una solución** e **Importar desde un archivo**, y
   elige el archivo.
2. Elige el perfil de dispositivo e indica a cuál de sus lecturas corresponde cada lectura del
   archivo. Solo se rellena sola la que tiene la misma clave, el mismo tipo y la misma unidad. Las
   unidades nunca se convierten.
3. **Comparar con este perfil** no cambia nada. Para cada alarma muestra el límite, el tiempo de
   espera, la gravedad y si es nueva, ya está presente o entra en conflicto con una regla que ya tienes.
   Una regla que nada bloquea muestra además cómo se comportó en la prueba; una bloqueada muestra el
   motivo. La regla existente se muestra junto a la del archivo; una importación nunca la cambia.
4. **Añadir al borrador** añade una regla. Se guarda habilitada, pero no hace nada hasta que se
   publique el borrador. A partir de entonces, sus alarmas pueden activar las
   [notificaciones](./notification-policies.md) propias del inquilino.
5. Sigue el enlace a la revisión de cambios, haz que se apruebe el cambio y publica el perfil.
   Después vuelve para la siguiente regla. Tus elecciones se conservan hasta que recargues la página
   o cierres sesión.

Si alguien cambia el perfil después de tu comparación, no se añade nada y ves el resultado nuevo. Si
se corta la conexión mientras se añade una regla, elige **Enviar de nuevo**: la regla nunca se añade
dos veces.

<GuideShot id="solution-import-compare" alt="Importar reglas de alarma después de Comparar con este perfil. Cada lectura del archivo está asociada a una lectura del perfil. La primera regla se muestra junto a una regla que el perfil ya tiene, con el límite distinto en negrita: 30 C en el archivo y 35 C en el perfil. Cada regla muestra cómo se comportó al probarla y tiene un botón Añadir al borrador." />

## Desde la API {#api}

La página usa dos operaciones que también están en vista previa. `compileSolution`, en la API de
event-processing, convierte una receta en un paquete de dispositivo y prueba sus alarmas, y
`stageSolutionDevices`, en la API de device-management, crea ese paquete. Si se pierde la
respuesta, envía `stageSolutionDevices` de nuevo con el mismo `requestId` y el mismo paquete:
devuelve lo que creó la primera llamada.

`draftSolutionFromText`, en la API de event-processing y también en vista previa, redacta una receta a partir
de una descripción. Su `status` indica qué ocurrió, y la receta que devuelve tiene el `token` vacío
para que lo rellenes antes de pasarla a `compileSolution`.

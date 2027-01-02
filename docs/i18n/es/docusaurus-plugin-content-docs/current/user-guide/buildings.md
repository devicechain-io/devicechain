---
title: Edificios
sidebar_position: 10.5
---

import GuideShot from '@site/src/components/GuideShot';

# Edificios

Un **plano de edificio** es un dibujo a escala de las plantas de un edificio, con tus dispositivos donde
están. Muestra lo último que envió cada dispositivo y sus alarmas activas. El plano lo haces tú: subes una
imagen de una planta, por ejemplo un plano escaneado, y trazas las salas sobre ella.

Un plano tiene dos partes que cambian por separado:

- **El dibujo**: plantas, imágenes y salas. Lo cambias en un borrador. Los demás solo lo ven cuando lo
  [publicas](#publish) como versión nueva.
- **Los dispositivos** de las salas. Los [colocas](#devices) en el plano publicado, y cada cambio se aplica
  de inmediato.

:::note Vista previa
Los planos de edificios están en el [nivel de vista previa](../deployment/versioning-policy.md#preview-interfaces):
pueden cambiar en una versión menor. Están desactivados hasta que un operador los [activa](#enable).
:::

Abre **Organización → Áreas → Edificios** en la barra lateral. Si la página dice que los edificios no
están activados, pregunta a tu operador.

## Ver un edificio {#view}

La lista muestra todos los edificios y qué versión de su plano está en vigor. Abre uno para ver:

- **El dibujo.** Cada dispositivo tiene una marca. Si hay sitio, al lado aparece una lectura: aquella a la
  que se refiere su alarma más grave o, si no tiene alarma, la primera por nombre. Un cuadrado con «!» es
  una alarma crítica o mayor, un «!» redondo es una menos grave, un punto es un dispositivo que ha enviado
  lecturas y un «?» con borde discontinuo es un dispositivo sin lectura.
- **La lista de salas y dispositivos.** Dice lo mismo como texto. Elige una sala para resaltarla en el
  dibujo, o un dispositivo para ver todas sus lecturas y alarmas.
- **Los botones de planta.** Un edificio con varias plantas tiene un botón por planta, de la más baja a la
  más alta. Una marca en un botón indica que hay dispositivos con alarma en esa planta. La lista abarca
  siempre todas las plantas, con las alarmas activas primero. Elige en ella un dispositivo o una alarma
  para ir a su planta.

Las lecturas y las alarmas se vuelven a leer cada minuto. En un edificio con más de 200 dispositivos solo
ves las lecturas de la planta que se muestra. Si esa planta también tiene más de 200 dispositivos, o es la
única, elige una sala para ver sus lecturas.

Los dispositivos que se mueven también pueden aparecer donde comunican que están, y no solo donde los colocaste. En
el plano en 2D, un **rombo discontinuo** con un número marca esa **posición comunicada**, con su antigüedad al lado
si hay sitio; la lista **Posiciones comunicadas** tiene el mismo número con la sala, la antigüedad y la precisión.
Una posición de hace más de 5 minutos ya no indica dónde está el dispositivo: si llega a esa antigüedad mientras
miras, el rombo pasa a ser de puntos y su etiqueta dice *antigua*, y con la siguiente lectura el dispositivo sale
del plano y figura en **Posición demasiado antigua**. Solo se indica una planta cuando el dispositivo comunica su
altura y una precisión vertical que quepa dentro de una sola planta. Si no, el dispositivo no se dibuja y la lista
dice por qué. La página consulta como máximo 500 dispositivos, primero los del plano, y avisa cuando otros quedan
fuera. Para ver las posiciones comunicadas necesitas `location:read`.

<GuideShot id="buildings-plan" alt="El edificio Northwind headquarters con su planta baja como plano en 2D sobre la imagen del plano. Las salas con una alarma activa están sombreadas, cada dispositivo está marcado con una lectura y la sala de máquinas muestra un tanque, una bomba, una válvula y un ventilador unidos por tuberías. Junto al plano, Salas y dispositivos enumera las alarmas activas y después cada sala con sus dispositivos y lecturas." />

## Vista en 2D, apilada y en 3D {#stacked}

Los botones sobre el dibujo cambian la vista. La planta, la sala y el dispositivo que elegiste se mantienen.

- **Plano en 2D** muestra una planta desde arriba, sobre su imagen.
- **Plantas apiladas** muestra todas las plantas a la vez, separadas entre sí. Las alarmas de cada planta
  tienen un marcador. Un edificio con una sola planta no tiene esta vista.
- **3D con paredes** muestra las plantas a su altura real, sin las que están encima de la elegida, y los
  dispositivos de la planta elegida. Las paredes siguen los contornos de las salas. No se muestran puertas,
  ventanas ni el grosor real de las paredes.

Arrastra para girar el edificio y haz clic en una planta, una sala o un dispositivo para elegirlo. Las
teclas se indican debajo de la imagen. Si un edificio tiene más alarmas que marcadores admite la vista,
una línea debajo de la imagen dice cuántas faltan; la lista siempre las tiene todas. Las vistas en 3D
necesitan un navegador con WebGL 2. Sin él, se mantiene el plano en 2D.

<GuideShot id="buildings-stacked" alt="El mismo edificio en la vista Plantas apiladas: la primera planta y la planta baja dibujadas separadas en 3D, marcadores de alarma con sus lecturas en las salas con alarma y el tanque, la bomba y el ventilador en la sala de máquinas." />

## Crear un edificio {#create}

1. Comprueba que existe un [marco local](../concepts/geofencing.md#local-frames) para el sitio. Indica
   dónde está el edificio en el mapa y hacia dónde es adelante.
2. Elige **Nuevo edificio**, escribe un nombre y un ID y elige el marco local. Ninguno de los tres se puede
   cambiar después. El edificio conserva el marco local tal como era en ese momento, así que mover el marco
   más tarde no mueve el edificio, salvo que [lo aceptes](#moved-frame).
3. Se abre el editor. Lo que dibujas va a un borrador. No está en el plano en vigor hasta que lo publicas.

:::warning Un edificio publicado no se puede eliminar
Solo puedes eliminar un edificio mientras no se haya publicado nunca. Después se queda, y también su marco
local. Haz primero tus pruebas en un borrador.
:::

## Imagen y escala {#picture}

En **Imagen y escala**, elige un PNG o JPEG de la planta, de hasta 20 MB y 20 millones de píxeles. Solo
se guarda la imagen. El lugar donde se hizo una foto y otros datos del archivo se descartan. Una foto con
mucho detalle puede guardarse a un tamaño menor.

Después indica el tamaño real de la imagen:

1. Marca el **punto cero**, por ejemplo una esquina del edificio. Todos los lugares se miden desde él.
2. Marca un **segundo punto** cuya distancia al primero conozcas, como el otro extremo de una pared larga.
3. Escribe la **distancia real** en metros. Si la parte superior de la imagen no es adelante, escribe
   también la dirección hacia el segundo punto: 0 es adelante y 90 es a la derecha.
4. Elige **Usar esta escala**.

Puedes cambiar la imagen o su escala más tarde. Las salas ya dibujadas conservan su tamaño y su lugar en
metros y solo se mueve la imagen de debajo, así que comprueba que siguen coincidiendo con sus paredes.

## Salas {#rooms}

Elige **Dibujar una sala** y haz clic en sus esquinas, una tras otra. Para terminar, haz clic de nuevo en
la primera esquina o elige **Cerrar sala**, y ponle un nombre. Las esquinas se ajustan a las paredes de
las salas vecinas. También puedes usar las flechas e Intro, o escribir las esquinas en metros.

También puedes tomar las salas [de un archivo IFC](#ifc) del edificio.

Las salas pueden compartir una pared, pero no superponerse, y las paredes de una sala no pueden cruzarse.
Una sala que hay que corregir queda marcada, y el plano no se puede guardar ni publicar hasta corregirla.

### Vincular una sala a un área {#areas}

Con el campo **Área** puedes vincular una sala a una de tus [áreas](./assets-customers-areas.md). Hazlo
cuando los miembros [limitados a algunos clientes](#customers) deban ver la sala: solo la ven a través de
su área. El vínculo no asigna al área los dispositivos de la sala. Eso lo haces
[en cada dispositivo](../guides/managing-assignments.md#assign-a-device-console).

Un área no se puede eliminar mientras el plano en vigor o el borrador vinculen una sala a ella. Si el ID de
un área ha cambiado, elige el área de nuevo o quita el vínculo.

## Varias plantas {#floors}

Si la instancia permite varias plantas, **Imagen y escala** tiene los botones **Añadir planta encima** y
**Añadir planta debajo**. Si no ves los botones, consulta [Activar la función](#enable).

- **Nombre y elevación.** Cada planta tiene un nombre, un nombre corto para su botón, una altura y una
  elevación, que se mide en metros desde la planta baja y es negativa por debajo de ella. La planta baja
  está siempre a 0 y no se puede quitar. Puede haber un espacio entre dos plantas, pero una planta no puede
  empezar por debajo del techo de la inferior.
- **Imagen y escala.** Cada planta tiene su propia imagen y su propia escala. Usa el mismo punto cero y la
  misma dirección en todas, por ejemplo una esquina o un hueco que las atraviese. Las salas de una planta
  vecina se ven como líneas discontinuas para que puedas comprobarlo. Todas las plantas necesitan una
  imagen antes de publicar.
- **Salas y dispositivos.** Elige la planta con su botón y después dibuja sus salas o coloca sus
  dispositivos.
- **Quitar planta.** La planta y sus salas salen del borrador. Al publicar, sus dispositivos figuran en
  **Necesita un lugar**.

Al guardar y publicar se incluye siempre el edificio completo, con todas sus plantas.

## Salas de un archivo IFC {#ifc}

Si tienes el edificio como archivo IFC, por ejemplo del estudio de arquitectura, puedes tomar sus salas de ahí
sin tener que calcarlas. La consola lee el archivo en tu navegador. El archivo nunca se sube.

Necesitas un archivo IFC2x3 o IFC4 con la extensión `.ifc`, de hasta 25 MB, en el que las salas figuren como
espacios (`IfcSpace`) de una planta. Cada sala necesita una sola forma vertical con paredes rectas. Las
puertas, las paredes, los muebles y los dispositivos del archivo no se leen. La lectura se detiene a los 30
segundos; si ocurre, exporta una parte más pequeña del edificio.

### Llevar salas al borrador {#ifc-import}

1. Abre **Imagen y escala** con la planta baja elegida. En **Salas de un archivo del edificio**, elige
   **Elegir un archivo IFC**. Si acabas de elegir otra imagen de la planta, fija antes su escala.
2. Elige qué planta del archivo es la planta baja.
3. Si la instancia permite [varias plantas](#floors), marca en **Llevar también otras plantas** cuáles más
   quieres. Cada una se convierte en una planta nueva o va a la planta que indica la página.
4. Si el plano ya tiene una imagen o salas, fija dos **puntos de referencia**: lugares que encuentras tanto en
   el archivo como en el plano, lejos uno del otro, como dos esquinas exteriores. Haz clic en ellos en los dos
   dibujos o escríbelos en metros. Deciden dónde quedan las salas. En un plano vacío no hacen falta.
5. Comprueba qué entra y qué queda fuera. Cada sala que queda fuera lleva su motivo, como un hueco, una pared
   curva u otra sala en el mismo lugar. No se repara ni se adivina nada.
6. Elige el botón que añade las salas al borrador. Revísalas en **Salas** y después elige **Guardar**. Hasta
   que guardes no se almacena nada, y solo al [publicar](#publish) cambia el plano en vigor.

Las plantas entran todas juntas o no entra ninguna. Si alguna aún no está lista, la página dice cuál. Todas las
plantas siguen necesitando una [imagen](#picture) para poder publicar.

### Cuando hay un archivo más reciente {#ifc-again}

Elige el archivo nuevo de la misma manera, con los puntos de referencia en los mismos lugares que la última vez. La
consola reconoce las salas por su ID en el archivo, no por su nombre, y muestra las diferencias:

- **Las salas nuevas** entran cuando las añades.
- **Las salas que difieren del archivo** conservan tu nombre y tu contorno si no marcas los del archivo. El
  vínculo con un [área](#areas) siempre se conserva.
- **Las salas que ya no están en el archivo** se quedan si no marcas que se quiten.
- **Las salas que dibujaste tú** y las del archivo de otro edificio no se tocan.

Una sala que ahora está en otra planta se queda donde está. Para moverla, quítala en **Salas** e importa el
archivo de nuevo. Pierde su vínculo con un área, y hay que volver a colocar sus dispositivos.

### Sobre el lector {#ifc-reader}

La consola lee los archivos IFC con [web-ifc](https://github.com/ThatOpen/engine_web-ifc) 0.0.79, que tiene la
Mozilla Public License 2.0. DeviceChain lo ha modificado: algunas de sus funciones de geometría se sustituyen por
funciones propias, con la misma licencia, y se ha quitado una que nada usaba. El resto de web-ifc no cambia.
Tu consola ofrece el aviso completo en `/building-import/web-ifc-notice.txt`, con la lista de cambios, dónde
obtener su código fuente y las licencias de las bibliotecas que contiene.

## Guardar, publicar y volver atrás {#publish}

**Guardar** almacena el borrador. **Publicar** lo convierte en una versión nueva que reciben de inmediato
todas las personas que pueden ver el edificio. Un plano necesita al menos una sala para poder publicarse.
Antes de publicar, la consola muestra qué dispositivos pierden su lugar.

- **Otra persona guardó mientras tanto.** No se sobrescribe nada. Tu dibujo se conserva y tú eliges:
  **Conservar mi dibujo**, y al guardar de nuevo sustituyes sus cambios, o **Cargar el otro plano**.
- **Salir con cambios sin guardar.** La consola pregunta antes. Los cambios sin guardar solo están en esta
  pestaña del navegador. Desaparecen al cerrarla, recargar la página o cerrar sesión.
- **Volver atrás.** **Versiones** muestra las 50 versiones más recientes, con la hora y la persona que
  publicó cada una. **Copiar al borrador** pone una versión anterior en el borrador. El plano en vigor solo
  cambia cuando publicas el borrador, y eso crea otra versión nueva. No se puede copiar una versión que
  vincula una sala a un área eliminada o cuyo ID ha cambiado.
- **Un dispositivo cuya sala ya no existe.** Si una versión nueva elimina una sala, o la cambia de modo que
  un dispositivo queda fuera, el dispositivo sigue en el edificio, pero ya no aparece en el dibujo. Figura en
  **Necesita un lugar** hasta que alguien lo coloque de nuevo. Volver a una versión anterior tampoco lo
  coloca de nuevo.

## Colocar dispositivos {#devices}

En **Dispositivos** colocas dispositivos en el plano en vigor, así que publica antes el plano. Elige un
dispositivo, haz clic donde está dentro de una sala, escribe su altura sobre el suelo y elige **Colocar
aquí**. **Mover aquí** y **Quitar del plano** lo cambian después. Un dispositivo solo puede estar en el
plano de un edificio. Para pasarlo a otro edificio, quítalo primero de un plano y después colócalo en el
otro.

Un dispositivo que no tiene posición de instalación propia recibe también esta, y la posición lo sigue
cuando lo mueves en el plano. Al quitar el dispositivo del plano, esa posición se borra. Una posición que
alguien introdujo para el propio dispositivo no se cambia nunca.

## Alarmas para una sala {#room-alarms}

Una [regla de detección](./detection-rules.md) puede generar una alarma cuando un dispositivo entra en una sala o
sale de ella, por ejemplo cuando la tarjeta de un visitante está en la cámara fría. Usa la posición que comunica el
dispositivo, no el lugar que le diste en el plano. Por eso el dispositivo debe enviar su posición con su altura
(`elevation`). Una posición sin altura no cuenta ni como dentro ni como fuera.

Si no ves la lista que se describe aquí, publica antes el plano o consulta [Activar la función](#enable).

### Usar una sala en reglas {#room-alarms-use}

1. En el editor, abre la pestaña **Salas** y elige la planta. La lista **Salas en reglas de alarma** tiene las
   salas tal como están publicadas, no como las acabas de dibujar.
2. Elige **Usar en reglas** junto a la sala. La consola muestra el espacio desde el suelo hasta el techo. Compruébalo
   y elige **Usar en reglas** otra vez. Necesitas un [segundo factor](./signing-in.md#two-factor) que hayas usado
   en los últimos cinco minutos.
3. La sala queda marcada como **Disponible en reglas**, pero todavía nada la vigila. Copia el ID de su geocerca,
   que empieza por `room-`, con el botón junto a la sala. **Geocerca** abre la página de la geocerca.
4. En el perfil de los dispositivos, crea una regla de detección con una condición avanzada y la acción de generar
   una alarma, y después publica el perfil:

| La alarma está activa mientras el dispositivo está | Condición |
|---|---|
| en la sala | `geo.inFence("room-0123456789abcdef")` |
| en cualquier otro sitio, también en otra planta o fuera del edificio | `!geo.inFence("room-0123456789abcdef")` |

**Crear regla**, junto a la sala, hace lo primero por ti: elige el perfil de dispositivo y se abre el formulario
con la condición y la clave de alarma ya rellenas. Guarda la regla y después publica el perfil.

Una regla así solo puede generar alarmas. Si además envía un comando o llama a otro sistema, se rechaza.

La página de la geocerca dice *Esta geocerca pertenece a*, con la sala, la planta y el edificio. Allí no puedes
cambiarla ni eliminarla, porque sigue al plano. **Abrir el edificio** te lleva al plano.

### Cuando publicas una sala cambiada {#room-alarms-publish}

Mientras dibujas, las reglas siguen vigilando la sala publicada. Si el borrador cambia el contorno, el nivel del
suelo o la altura de una sala usada en reglas, **Publicar** muestra cada una de esas salas como es ahora y como
será, con el lugar donde el marco local la sitúa antes y después. De una sala que conserva su forma y solo se mueve
con su marco se dice que cambia de lugar. Marca todas las salas que estén bien y después publica. Desde ese momento
sus reglas usan la nueva forma o el nuevo lugar, y no tienes que cambiarlas. Si no estás de acuerdo, elige
**Cancelar**: no se publica nada.

Una sala usada en reglas no puede desaparecer del plano. Si desapareciera, sus reglas no tendrían nada que vigilar
y se quedarían en silencio. Por eso no se publica un borrador sin la sala. Antes,
[deja de usar la sala](#room-alarms-stop) o copia al borrador una versión anterior que la tenga.

### El marco local se ha movido {#moved-frame}

Mover el [marco local](../concepts/geofencing.md#local-frames) de un sitio no mueve sus edificios. La consola solo
pregunta por ello cuando publicas un cambio en una sala usada en reglas, o cuando eliges **Usar en reglas** para otra
sala, porque las reglas comparan la sala con posiciones reales en el mapa y necesitan saber dónde está ahora el
edificio.

- **Tomar la nueva ubicación**, si el marco se corrigió y el edificio está donde el marco indica ahora. Todo el
  borrador se mueve con él: cada planta, sala y dispositivo conserva su lugar dentro del edificio. Para los
  demás no cambia nada hasta que publicas. Si estabas publicando, la consola muestra antes las salas otra vez. Si
  querías usar una sala en reglas, publica el plano y después elige **Usar en reglas** de nuevo.
- **Cancelar**, si el marco está mal. Corrige primero el marco e inténtalo de nuevo. La consola pregunta otra vez,
  porque el marco ha vuelto a cambiar.

### Dejar de usar una sala {#room-alarms-stop}

Primero quita la geocerca de todas las reglas y publica los perfiles, o deshabilita esas reglas y publica. Después
elige **Dejar de usar** en la lista y confirma. Mientras una regla publicada siga usando la geocerca, se rechaza. El
mensaje no dice qué regla es, así que busca el ID de la geocerca en tus reglas.

La sala sigue en el plano. Su geocerca se retira para siempre: si vuelves a usar la sala en reglas, recibe un ID
nuevo.

También puedes dejar de usar una sala cuando tu operador ha desactivado esta función. La lista muestra entonces solo
las salas que siguen en uso. Si tampoco se puede cambiar el dibujo, la encuentras en **Dispositivos**.

## Equipos {#equipment}

Un plano publicado también puede tener bombas, ventiladores, válvulas y tanques, y las tuberías entre ellos.
Cada uno se puede vincular a una métrica de un dispositivo y muestra lo que significa su última lectura:

- una bomba o un ventilador está en marcha o parado, y una válvula está abierta o cerrada;
- un tanque muestra cuánto está lleno, si el plano tiene las lecturas de vacío y de lleno;
- una tubería muestra si hay flujo y en qué sentido;
- una lectura en un rango de severidad mayor o crítica marca cualquiera de ellos con un fallo, y una alarma activa del dispositivo
  vinculado añade la misma marca que en un dispositivo.

Los ves en el plano en 2D, en la vista apilada y en la vista en 3D, y también en la lista junto al dibujo.
Elige uno en la lista o en el dibujo para ver su lectura y un enlace a su dispositivo. Si no se conoce su
estado, aparece en gris y el texto dice por qué: no hay dispositivo vinculado, el dispositivo vinculado se
eliminó, no hay ningún número que leer o la última lectura es demasiado antigua. Un dispositivo nuevo con el
ID de uno eliminado no queda vinculado por sí solo.

**Qué necesitas.** Con `device:read` ves los equipos y las tuberías en la lista, con su sala. Para
ver dónde están, y por tanto todo lo que aparece en el dibujo, necesitas `location:installed:read` o
`location:read`. El estado necesita `state:read` y las alarmas necesitan `alarm:read`. Los
[miembros limitados a algunos clientes](#customers) y el [widget de los paneles](#dashboard) no reciben los
equipos.

**Cómo dibujarlos.** En la pestaña **Equipos** del editor colocas los equipos, los unes con tuberías y los
vinculas a dispositivos. Los planos con equipos tienen para eso su propio interruptor, distinto del de varias
plantas y desactivado por defecto. Mientras está desactivado, un plano con equipos no se puede guardar ni
publicar; si ya estaba publicado, se sigue viendo. Para ver o cambiar un borrador así también necesitas
`location:installed:read` o `location:read`.

<GuideShot id="buildings-equipment" alt="La pestaña Equipos del editor de edificios. Unos botones colocan una bomba, un ventilador, una válvula, un tanque o una tubería. El plano muestra en la sala de máquinas un tanque, una bomba de circulación, una válvula de suministro y un extractor, con dos tuberías con flechas de dirección, y una lista a la derecha nombra cada equipo y tubería." />

## Un edificio en un panel {#dashboard}

El widget **Edificio** (también en vista previa) muestra un edificio en un [panel](./dashboards.md):

1. Abre el panel, elige **Editar**, después **Añadir widget**, y elige **Edificio** en el grupo **Ubicación**.
2. En **Edificio**, dentro de sus ajustes, elige el edificio. Si la lista no se puede leer, puedes escribir el
   ID del edificio.
3. Guarda y publica el panel. Los miembros limitados a algunos clientes solo lo ven si además lo
   [compartes con ellos](./dashboards.md#sharing-with-customers).

El panel guarda el título que le das al widget y el ID del edificio, y nada más del edificio. El nombre, las
salas y los dispositivos se leen para cada persona que abre el panel, con sus propios permisos. Por eso dos
personas pueden ver salas distintas en el mismo panel. Un panel exportado conserva el ID. En otro inquilino,
elige de nuevo el edificio.

**Qué muestra.** Cada sala se dibuja por separado, vista desde arriba, con sus dispositivos, y al lado o debajo
de los dibujos hay una lista de salas y dispositivos. Las marcas son las de la [página del edificio](#view), y
las lecturas no llevan unidades. Un edificio con varias plantas tiene un botón por planta. Para todos, también
para quien ve el edificio entero, una sala lleva el nombre de su área o, si no tiene, *Sala 1*, *Sala 2*, etc.,
y las plantas se numeran desde 1. El widget no tiene la imagen de la planta ni las vistas apilada y en 3D, y en
él no puedes cambiar el edificio.

**Qué momento muestra.** El estado actual. No puede mostrar el pasado: con un
[intervalo personalizado](./viewing-dashboards-in-dash.md#custom-range) no muestra las lecturas de ese tiempo, y
lo dice. Tanto **Pausar** como un intervalo personalizado retienen las lecturas y las alarmas que el widget muestra
en ese momento, hasta que vuelves al panel en vivo. Mientras tanto, tampoco se vuelven a leer las salas ni el lugar
de los dispositivos. La regla para más de 200 dispositivos es la misma que en la página del edificio.

**Permisos.** Quien mira el panel necesita `device:read`, `state:read` para las lecturas, `alarm:read` para las
alarmas, y `location:installed:read` o `location:read` para las marcas del dibujo. Si falta uno de los tres
últimos, el widget dice qué no se muestra. Sin `device:read` dice que no puedes ver edificios.

Si el widget no muestra ningún edificio, dice por qué:

| Texto | Qué significa |
|---|---|
| Elige un edificio en los ajustes del widget. | Todavía no hay ningún edificio elegido. |
| Este edificio no está disponible. | El edificio ya no existe, no está publicado o no tiene ninguna sala que esta persona pueda ver. |
| Los edificios no están activados en esta instalación. | Consulta [Activar la función](#enable). |
| Este servidor aún se está actualizando. | El edificio aparece cuando termina la actualización. |
| No se pudo leer el edificio. | Falló la lectura. El widget lo intenta de nuevo cada minuto. |

Un miembro limitado a algunos clientes ve *Este edificio no está disponible* también cuando los edificios están
desactivados. El widget no le dice cuál es el motivo.

**Dónde no se muestra.** La vista previa con datos sintéticos y la reproducción de una grabación muestran un
texto breve en lugar del edificio. Un panel con este widget no puede tener un
[enlace público](./dashboards.md#public-dashboard-share-links), tampoco cuando el widget está solo en una vista
de detalle que se puede abrir desde el panel.

## Qué ve un miembro limitado a algunos clientes {#customers}

Un miembro [limitado a clientes o a grupos de dispositivos](./members-roles-and-customer-users.md#customer-users)
no tiene la entrada **Edificios** en la barra lateral. Envíale la dirección del edificio, que termina en
`/buildings/` y el ID del edificio, o comparte un [panel que lo muestre](#dashboard). Puede mirar, pero no
cambiar nada.

Ve:

- **Las salas** del plano en vigor vinculadas a un área a la que está asignado ahora al menos un dispositivo
  que puede ver.
- **Los dispositivos** de esas salas, pero solo los suyos, con las lecturas y alarmas que su rol le permite
  leer.
- **El nombre del edificio** y los nombres de esas áreas. No pongas datos confidenciales en ellos.

No ve:

- la imagen de la planta, los nombres de las salas y plantas, ni cuántas salas y plantas más hay. Una sala
  lleva el nombre de su área, y las plantas se numeran desde 1 entre las que puede ver;
- dónde están las salas en el edificio. Cada sala se dibuja por separado;
- las vistas apilada y en 3D.

Con `location:installed:read` puede comparar las posiciones de sus propios dispositivos y calcular así a qué
distancia están dos de sus salas.

Si no puede ver ninguna sala, la página dice que el edificio no está disponible. Comprueba estas tres cosas:
que el plano esté publicado, que la sala esté vinculada a un área y que uno de sus dispositivos esté asignado
a esa área.

## Quién puede hacer qué {#permissions}

| Para hacer esto | Necesitas |
|---|---|
| Ver edificios, salas y en qué sala está un dispositivo | `device:read`. Un miembro limitado a algunos clientes solo ve [su parte](#customers). |
| Ver la imagen de la planta y dónde están los dispositivos y los equipos | además, `location:installed:read` o `location:read` |
| Ver lecturas y alarmas | `state:read` para las lecturas, `alarm:read` para las alarmas |
| Crear y dibujar edificios, guardar borradores, copiar una versión al borrador y eliminar un edificio que nunca se publicó | `device:read` y `device:write`, para todo el inquilino |
| Publicar, colocar dispositivos y abrir o cambiar un borrador con equipos | lo mismo, y `location:installed:read` o `location:read` |
| Usar una sala en reglas de alarma, dejar de usarla y publicar un plano que cambia una sala así | `device:read`, `device:write` y `location:read`, para todo el inquilino, y un segundo factor usado en los últimos cinco minutos |

Sin el permiso para leer posiciones ves en qué sala está cada dispositivo, pero no la imagen ni las marcas
del dibujo. En el editor puedes entonces escribir las esquinas como números y guardar, pero no publicar.

Solo una persona que ha iniciado sesión puede cambiar un edificio. Las cuentas de servicio no pueden.

## Límites {#limits}

| Qué | Límite |
|---|---|
| Edificios de un inquilino | 10 000 |
| Plantas de un edificio | 60 |
| Salas de un edificio, sumando todas las plantas | 2000 |
| Esquinas de una sala | de 3 a 64 |
| Salas usadas en reglas de alarma | Cada una cuenta como una geocerca; consulta las [reglas de los límites](../concepts/geofencing.md#what-a-boundary-may-be) |
| Dispositivos de un edificio, con los que necesitan un lugar | 2000 |
| Equipos de un edificio | 200, y 100 tuberías con 1000 tramos rectos en total |
| Altura de una planta | de 0,1 a 10 000 metros |
| Archivo IFC | 25 MB, 200 plantas, 10 000 salas |
| Archivo de imagen | PNG o JPEG, 20 MB, 20 millones de píxeles, lado más largo de 16 384 píxeles |
| Imágenes guardadas de todos los edificios de un inquilino | 256 MiB |
| Tamaño del dibujo, sin sus imágenes | 1 MiB |
| Versiones que se conservan de un edificio | 1000; después se borra la más antigua |

Las imágenes se guardan como PNG, así que una foto puede ocupar más que su archivo. Una imagen cuenta
mientras la use el borrador o una versión conservada. Sustituirla en el borrador no libera su espacio
mientras una versión publicada la siga mostrando. Si se elimina un edificio con los planos de edificios
desactivados, los archivos de sus imágenes pueden quedar en el almacenamiento hasta que los planos vuelvan a
estar activados y se elimine otro edificio o una subida encuentre el espacio lleno.

## Activar la función {#enable}

Esta parte es para operadores. Los planos de edificios tienen cuatro interruptores, todos desactivados por
defecto:

| Ajuste | Qué hace |
|---|---|
| `buildingsPreview.enabled` | Ofrece planos de edificios con una planta y sus imágenes. Antes de aceptar cambios, el servicio comprueba los pods de device-management. |
| `buildingsPreview.v2Writes` | Permite además guardar y publicar planos con varias plantas. Necesita `buildingsPreview.enabled`. |
| `buildingsPreview.v3Writes` | Permite además guardar y publicar planos con equipos. Necesita `buildingsPreview.v2Writes`. |
| `buildingsPreview.roomFences` | Permite además [usar salas en reglas de alarma](#room-alarms). Necesita `buildingsPreview.v3Writes`, también para planos sin equipos, y `zones3dPreview.enabled`; sin ellos, la actualización se rechaza. |

Importar [salas de un archivo IFC](#ifc) no tiene un ajuste propio: está disponible cuando los planos de edificios están
activados, y se pueden llevar otras plantas cuando `buildingsPreview.v2Writes` está activado.

Antes de empezar:

- **Termina primero la actualización de versión.** Todos los pods deben ejecutar una versión que tenga los
  planos de edificios. No los actives en la misma actualización que trae esa versión.
- **Ten un almacén de objetos.** Las imágenes de planta se guardan en el
  [almacén de objetos de la instancia](../deployment/bootstrap.md#object-store). Sin él no se puede guardar
  ninguna imagen, y un plano sin imagen no se puede publicar. Un almacén en un volumen `ReadWriteOnce`
  necesita en un solo nodo todos los pods que lo usan, y device-management pasa a ser uno de ellos.
- **Comprueba los permisos de los pods.** Al activar los edificios, device-management obtiene permiso para listar los pods del espacio de nombres de la instancia. Para aceptar cambios, todos los pods de device-management deben ejecutar la misma imagen con los edificios activados. La vista previa de [cambios masivos por instantánea](../guides/bulk-changes.md) tiene su propio interruptor, `fleetSnapshotScalePreview.enabled`.

Después:

1. Añade los ajustes a tu archivo de valores, junto a lo que ya contiene, y aplícalo con
   `dcctl upgrade <provider> <instance> --values tuning.yaml`. El archivo sustituye al que diste antes.

   ```yaml title="tuning.yaml"
   buildingsPreview:
     enabled: true
   ```

2. Espera a que se sustituyan todos los pods de device-management. Aproximadamente medio minuto después ya
   se pueden cambiar los planos.
3. Para tener varias plantas, activa `buildingsPreview.v2Writes: true` en otra actualización independiente.
   Hazlo solo cuando todos los pods, y todos los `dcctl` con los que restauras copias de seguridad, tengan
   una versión que conozca los planos con varias plantas.
4. Para los equipos, activa `buildingsPreview.v3Writes: true` en una actualización posterior, con el mismo cuidado.
5. Para usar salas en reglas de alarma, activa primero `zones3dPreview.enabled: true` en una actualización
   independiente. Cuando termine, activa `buildingsPreview.roomFences: true` en otra. Antes de cada una, todos los
   pods, y sobre todo los de device-management y event-processing, deben ejecutar una versión que tenga esta función.

Durante cada actualización posterior, los planos se pueden ver pero no cambiar hasta que todos los pods de
device-management vuelvan a ejecutar la misma imagen. La consola dice entonces que el servidor todavía se
está actualizando.

Desactivar no borra nada. Sin `buildingsPreview.v2Writes`, los planos con varias plantas se pueden seguir
viendo y se pueden colocar dispositivos en ellos, pero el dibujo no se puede cambiar. Sin
`buildingsPreview.roomFences`, las salas que ya se usan en reglas siguen generando alarmas. Puedes dejar de usarlas,
pero no añadir otras, y no se puede publicar un plano que cambie una sala así. Desactívalo antes que
`buildingsPreview.v3Writes` o `zones3dPreview.enabled`, o a la vez. Sin
`buildingsPreview.enabled` no se muestra ningún plano hasta que lo actives de nuevo. Las salas que ya se usan en
reglas siguen generando alarmas también entonces. Para terminarlo, quita la geocerca de la regla y publica el perfil.

Antes de desactivar `buildingsPreview.enabled`, elimina los edificios que nunca se publicaron y que no quieras
conservar. Mientras los planos de edificios están activados, al eliminar un edificio también se borran sus imágenes. Un
edificio que se queda mantiene en uso su marco local y las áreas vinculadas. Para limpiar más tarde, vuelve a activar
los planos de edificios, elimina esos edificios y desactiva los planos de nuevo.

Una copia de seguridad de la base de datos no contiene las imágenes. Haz también una copia del
[almacén de objetos](../deployment/disaster-recovery.md#object-store-backup). Para saber cómo funciona un
archivo de valores, consulta [Ajustar una instancia](../deployment/tuning-an-instance.md).

## Relacionado

- [Marcos locales](../concepts/geofencing.md#local-frames)
- [Paneles](./dashboards.md)
- [Dispositivos](./devices.md)
- [Reglas de detección](./detection-rules.md)
- [Geocercas](./geofences.md)
- [Activos, clientes y áreas](./assets-customers-areas.md)
- [Miembros, roles y usuarios de cliente](./members-roles-and-customer-users.md)

---
title: Edificios
sidebar_position: 10.5
---

# Edificios

**Edificios** muestra una planta de un edificio como dibujo, con tus dispositivos donde están, lo último
que enviaron y sus alarmas activas. Dibujas las salas sobre una imagen de la planta, por ejemplo un
plano escaneado. La planta se ve desde arriba, o el edificio entero [en 3D](#stacked). Un edificio puede tener [varias plantas](#floors) si un
operador lo ha permitido. Esta página es una Preview: puede cambiar en una versión menor.

Abre **Organización → Áreas → Edificios** en la barra lateral. Si la página dice que los edificios no
están activados, consulta [Activar la función](#enable).

## Ver un edificio {#view}

La lista muestra todos los edificios y qué versión de su plano está en vigor. Abre uno para ver:

- **El dibujo.** Cada dispositivo tiene una marca, con su primera lectura al lado si hay sitio. Un
  cuadrado con «!» es una alarma crítica o mayor, un «!» redondo es una menos grave y un «?» con borde
  discontinuo es un dispositivo sin lectura.
- **La lista de salas y dispositivos.** Dice lo mismo como texto. Elige una sala para ver solo sus
  dispositivos, o un dispositivo para ver todas sus lecturas y alarmas.
- **Los botones de planta.** Un edificio con varias plantas tiene un botón por planta, de la más baja a la
  más alta. Una marca en un botón indica que hay dispositivos con alarma en esa planta. La lista abarca
  siempre todas las plantas, con las alarmas activas primero. Elige en ella un dispositivo o una alarma
  para ir a su planta.

Las lecturas y las alarmas se vuelven a leer cada minuto. En una planta con más de 200 dispositivos,
elige una sala para ver las lecturas.

## Verlo en 3D {#stacked}

Los botones sobre el dibujo cambian la vista. La planta, la sala y el dispositivo que elegiste se mantienen.

- **Plano en 2D** muestra una planta desde arriba, sobre su imagen.
- **Plantas apiladas** muestra todas las plantas a la vez, separadas entre sí. Las alarmas de cada planta
  tienen un marcador.
- **3D con paredes** muestra las plantas a su altura real, sin las que están encima de la elegida. Las
  paredes siguen los contornos de las salas; no se muestran puertas ni ventanas.

Arrastra para girar el edificio y haz clic en una planta, una sala o un dispositivo para elegirlo. Las
teclas se indican debajo de la imagen. Si un edificio tiene más alarmas que marcadores admite la vista,
una línea debajo de la imagen dice cuántas faltan; la lista siempre las tiene todas. Si tu navegador no
puede mostrar 3D, se mantiene el plano en 2D.

## Crear un edificio {#create}

1. Comprueba que existe un [marco local](../concepts/geofencing.md#local-frames) para el sitio. Indica
   dónde está el edificio en el mapa y hacia dónde es adelante.
2. Elige **Nuevo edificio**, escribe un nombre y un ID y elige el marco local. El ID no se puede cambiar
   después.
3. Se abre el editor. Lo que dibujas va a un borrador. No está en el plano en vigor hasta que lo publicas.

Un edificio solo se puede eliminar mientras no se haya publicado nunca.

## Imagen y escala {#picture}

En **Imagen y escala**, elige un PNG o JPEG de la planta, de hasta 20 MB y 20 millones de píxeles. Solo
se guarda la imagen. El lugar donde se hizo una foto y otros datos del archivo se descartan.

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

Las salas pueden compartir una pared, pero no superponerse, y las paredes de una sala no pueden cruzarse.
Una sala que hay que corregir queda marcada, y el plano no se puede guardar ni publicar hasta corregirla.

Con el campo **Área** puedes vincular una sala a una de tus [áreas](./assets-customers-areas.md). Los
clientes ven una sala solo a través de su área, así que una sala sin área queda oculta para ellos. El vínculo
no añade al área los dispositivos de la sala. Si el área se elimina o cambia de ID, elige otra o quita el
vínculo.

## Varias plantas {#floors}

Si la instancia permite varias plantas, **Imagen y escala** tiene los botones **Añadir planta encima** y
**Añadir planta debajo**. Un edificio puede tener hasta 60 plantas. Si no ves los botones, consulta
[Activar la función](#enable).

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

## Guardar y publicar {#publish}

**Guardar** almacena el borrador. **Publicar** lo convierte en una versión nueva que reciben de inmediato
todas las personas que pueden ver el edificio.

- **Otra persona guardó mientras tanto.** No se sobrescribe nada. Tu dibujo se conserva y tú eliges:
  **Conservar mi dibujo**, y al guardar de nuevo sustituyes sus cambios, o **Cargar el otro plano**.
- **Salir con cambios sin guardar.** La consola pregunta antes. Los cambios sin guardar solo están en esta
  pestaña del navegador. Desaparecen al cerrarla, recargar la página o cerrar sesión.
- **Volver atrás.** En **Versiones**, **Copiar al borrador** pone una versión anterior en el borrador. El
  plano en vigor solo cambia cuando lo publicas.
- **Un dispositivo cuya sala ya no existe.** Si una versión nueva elimina una sala, o la cambia de modo que
  un dispositivo queda fuera, el dispositivo sigue en el edificio, pero ya no aparece en el dibujo. Figura en
  **Necesita un lugar** hasta que alguien lo coloque de nuevo.

## Colocar dispositivos {#devices}

En **Dispositivos** colocas dispositivos en el plano en vigor. Elige un dispositivo, haz clic donde está
dentro de una sala, escribe su altura sobre el suelo y elige **Colocar aquí**. **Mover aquí** y **Quitar del
plano** lo cambian después. A diferencia del dibujo, cada uno de estos cambios se aplica de inmediato. Un
dispositivo que no tiene posición de instalación propia recibe también esta.

## Quién puede hacer qué {#permissions}

| Para hacer esto | Necesitas |
|---|---|
| Ver edificios, salas y en qué sala está un dispositivo | `device:read` para todos los dispositivos del inquilino. Los miembros limitados a algunos clientes no ven los edificios. |
| Ver la imagen de la planta y dónde están los dispositivos | además, `location:installed:read` o `location:read` |
| Ver lecturas y alarmas | `state:read` para las lecturas, `alarm:read` para las alarmas |
| Crear y dibujar edificios, y guardar borradores | además, `device:write` |
| Publicar y colocar dispositivos | `device:write`, y `location:installed:read` o `location:read` |

Sin el permiso para leer posiciones ves en qué sala está cada dispositivo, pero no la imagen ni las marcas
del dibujo. En el editor puedes entonces escribir las esquinas como números y guardar, pero no publicar.

## Activar la función {#enable}

Los edificios están desactivados por defecto. Un operador activa `buildingsPreview.enabled` y
`fleetSnapshotScalePreview.enabled` en una actualización independiente, cuando todos los pods ejecutan una
versión que los incluye. Para tener varias plantas, activa también `buildingsPreview.v2Writes` en otra
actualización posterior. Las imágenes de planta van al almacén de objetos de la instancia. Consulta
[Ajustar una instancia](../deployment/tuning-an-instance.md).

## Relacionado

- [Marcos locales](../concepts/geofencing.md#local-frames)
- [Dispositivos](./devices.md)
- [Activos, clientes y áreas](./assets-customers-areas.md)

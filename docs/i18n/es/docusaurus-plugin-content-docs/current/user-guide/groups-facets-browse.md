---
title: Grupos, facetas y Explorar
sidebar_position: 11
---

import GuideShot from '@site/src/components/GuideShot';

# Grupos, facetas y Explorar

Cuando una flota crece, necesitas formas de quedarte con los dispositivos (o activos, áreas,
clientes) que te interesan: las unidades de la azotea, los sensores de la planta 3. DeviceChain te
da tres herramientas para ello, y este capítulo las cubre todas:

- **Grupos**: colecciones con nombre de una familia, ya sea una lista que mantienes a mano o un
  filtro guardado.
- **Facetas**: claves de clasificación, como `zone` o `floor`, que declaras una vez y luego asignas a
  cada entidad.
- **Explorar**: una pantalla que filtra una familia por sus facetas, muestra las coincidencias en vivo
  y guarda el filtro como un **grupo dinámico** cuyos miembros se mantienen al día solos.

Es para los usuarios y administradores de un inquilino que organizan una flota. Para el modelo que
hay detrás, consulta [facetas y grupos dinámicos](../concepts/domain-model.md#facets-and-dynamic-groups).

## Grupos

Cada familia tiene su propia pantalla de grupos: **Dispositivos → Grupos de dispositivos**,
**Organización → Activos → Grupos de activos**, **Organización → Clientes → Grupos de clientes** y **Organización → Áreas → Grupos de áreas**. Un
grupo solo contiene miembros de una familia. La lista muestra el nombre con el ID, la descripción y la
fecha de creación de cada grupo.

<GuideShot id="device-groups-list" alt="La lista Grupos de dispositivos, bajo el menú Dispositivos, con un grupo, rooftop-units, llamado Rooftop units y descrito como todos los termostatos de la azotea. Arriba a la derecha está el botón Nuevo grupo de dispositivos." />

Hay dos clases de grupo:

- Un grupo **estático** contiene una lista explícita de miembros. Créalo con **Nuevo grupo de
  dispositivos** (o el botón equivalente de la familia), ábrelo y usa su pestaña **Miembros** para
  añadir y quitar miembros.
- Un grupo **dinámico** contiene un filtro guardado en lugar de una lista. Sus miembros se calculan
  cada vez que se lee el grupo, así que siempre reflejan los valores de faceta actuales de las
  entidades. Se crea en la pantalla [Explorar](#browse). Los grupos dinámicos también aparecen en la
  lista de grupos de la familia; el grupo `rooftop-units` de arriba es uno de ellos. Para ver los
  miembros actuales de un grupo dinámico, usa su botón **Miembros** en **Grupos dinámicos guardados**, en la pantalla Explorar, que los
  calcula a partir del filtro.
  La pestaña **Miembros** de la página del propio grupo gestiona una lista mantenida a mano, así que
  no muestra los miembros que coinciden con el filtro.

## Facetas

Una **faceta** es una clave de atributo que declaras como eje de clasificación para una familia, como
`zone` para los dispositivos. Declarar una faceta hace dos cosas: la ofrece como filtro en la pantalla
Explorar y le da un campo de valor en la pestaña **Facetas** de cada entidad.

Los valores en sí viven en las entidades, no en esta pantalla. Una faceta declarada que no tiene
valor en ninguna entidad no coincide con nada.

Abre **Organización → Facetas** en la barra lateral. Los chips de arriba filtran la lista por familia de miembros:
**Todas**, **Dispositivo**, **Activo**, **Área** o **Cliente**. Cada fila muestra la familia, la clave,
el tipo de valor, los valores sugeridos y la etiqueta.

<GuideShot id="facets-list" alt="La pantalla Facetas, filtrada por Todas. Dos facetas de dispositivo: zone, de tipo STRING, con los valores lobby, rooftop, offices, amenities, technical y circulation y la etiqueta Zone; y floor, de tipo LONG, sin lista de valores y con la etiqueta Floor. Cada fila tiene la acción Eliminar." />

### Declarar una faceta

Declarar o eliminar una faceta, y guardar un grupo dinámico, requieren el permiso `device:write`;
sin él, esos botones no aparecen.

Haz clic en **Nueva faceta**. El panel pide:

- **Familia de miembros**: Dispositivo, Activo, Área o Cliente.
- **Clave de atributo**: la clave bajo la que se guardan los valores, por ejemplo `clima`.
- **Tipo de valor**: `STRING`, `LONG`, `DOUBLE`, `BOOLEAN` o `JSON`. Los valores que se introduzcan
  para la faceta se comprueban contra él.
- **Valores**: opcional. Una lista separada por comas de valores sugeridos, que se ofrecen mientras
  escribes. Déjalo en blanco para valores libres.
- **Etiqueta**: opcional. El nombre que se muestra para la faceta; por defecto es la clave.

<GuideShot id="facets-new" alt="El panel Nueva faceta con los campos Familia de miembros en Dispositivo, Clave de atributo, Tipo de valor en STRING, Valores con la sugerencia árido, templado, tropical, y Etiqueta, seguidos del botón Guardar faceta." />

Haz clic en **Guardar faceta**. No hay una pantalla de edición aparte: para cambiar el tipo, los
valores o la etiqueta de una faceta, vuelve a declararla con la misma familia y la misma clave, y la
nueva declaración sustituye a la anterior. El cambio de **tipo** es la excepción: se rechaza mientras
haya atributos compartidos que aún guarden valores del tipo anterior para esa familia y esa clave,
así que antes borra esos valores o mígralos al nuevo tipo. Cambiar solo los valores o la etiqueta
no se ve afectado.

**Eliminar** solo quita la declaración. Los valores guardados en las entidades no se tocan, y
cualquier grupo dinámico guardado que use la faceta sigue funcionando.

### Asignar valores de faceta

Para dar un valor de faceta a una entidad, ábrela y ve a su pestaña **Facetas**. Cada faceta declarada
para esa familia aparece con su valor actual, o **Sin valor**. Escribe un valor y haz clic en
**Guardar**, o haz clic en **Borrar** para quitarlo. Si hay grupos dinámicos que dependen de la
faceta, la pestaña te dice en qué grupos entraría o de cuáles saldría la entidad con el cambio. La
pestaña se describe en [Activos, clientes y áreas](./assets-customers-areas.md#facets); los
dispositivos tienen la misma pestaña.

Para asignar valores desde un script, usa `dcctl attr`. Direcciona una entidad por tipo (`device`,
`asset`, `area` o `customer`) y ID, inicia sesión con la identidad que le indiques y escribe el
mismo valor que la pestaña Facetas:

```bash
dcctl attr set device meter-0042 floor 3 --tenant acme --email you@example.com --password <password>
dcctl attr get device meter-0042 --tenant acme --email you@example.com --password <password>
dcctl attr unset device meter-0042 floor --tenant acme --email you@example.com --password <password>
```

Los valores se escriben en el ámbito compartido, el único que leen las facetas, y toman el tipo que
declara la faceta, así que el `3` de arriba se almacena como `LONG` para una faceta `LONG`. Un
`--type` que contradiga la declaración se rechaza en lugar de guardarse. Además, un valor debe coincidir exactamente, en ortografía y
mayúsculas, con el vocabulario declarado: `Arid` no coincide con `arid`. Un número negativo parece una
opción, así que ponlo después de `--`, como en `dcctl attr set device m1 offset -- -5` (con las demás
opciones antes). En un dispositivo, el ámbito compartido es también de donde sale su configuración:
escribir o quitar una clave que el perfil del dispositivo declara como configuración crea una nueva
revisión de configuración. `get` también lista los
atributos de los demás ámbitos, lo que explica una faceta que figura como asignada pero no coincide
con nada. El servidor decide si tu identidad puede escribir, igual que en la consola. Consulta la
[referencia de comandos](../reference/dcctl.md#dcctl-attr).

## Explorar {#browse}

**Explorar** convierte las facetas en un filtro. Elige una familia con los chips de arriba
(**Dispositivo**, **Activo**, **Área** o **Cliente**). El panel **Ejes de facetas** lista todas las
facetas declaradas para esa familia, cada una con un operador:

- **— (ignorar)**: la faceta no interviene en el filtro. Es el valor por defecto.
- **es** y **no es**: comparan con un valor. En una faceta de texto con valores sugeridos, **es** te
  deja elegir varios valores, y la entidad coincide con cualquiera de ellos.
- **tiene algún valor**: la entidad tiene algún valor para la faceta. Es el único operador para una
  faceta `JSON`.
- En las facetas `LONG` y `DOUBLE` se ofrecen además las comparaciones `<`, `≤`, `>` y `≥`.

A medida que defines condiciones, el panel **Coincidencias** muestra el **Selector** que ha compuesto
la consola, el número de miembros que coinciden y una muestra de ellos. El recuento se actualiza
cuando dejas de escribir.

<GuideShot id="browse-filter" alt="La pantalla Explorar con la familia Dispositivo seleccionada. En Facetas, Zone está en es rooftop y Floor se ignora. El panel Coincidencias muestra el selector attr zone igual a rooftop, 2 miembros coinciden, y lista Rooftop AHU 1 return air y Rooftop AHU 2 return air, cada uno con su ID debajo del nombre, con el botón Guardar como grupo. Debajo, Grupos dinámicos guardados lista Rooftop units con la insignia dinámico, su selector y un botón Miembros." />

El selector se muestra tal como se guardará. Está escrito en CEL, el mismo lenguaje de expresiones que
usan las reglas de detección.

### Guardar un grupo dinámico

Cuando el filtro coincide con lo que buscas, haz clic en **Guardar como grupo**. El panel vuelve a
mostrar el selector y pide un **ID** (el botón de al lado genera uno) y un **Nombre** opcional. Haz
clic en **Guardar grupo**.

<GuideShot id="browse-save-group" alt="El panel Guardar como grupo dinámico, con el selector attr zone igual a offices, un campo Nombre opcional, un campo ID con un botón para generarlo y el botón Guardar grupo." />

La plataforma vuelve a comprobar el selector al guardar y rechaza uno que no puede ejecutar de forma
eficiente. Una vez guardado, el grupo aparece en **Grupos dinámicos guardados** de esa familia, con su
ID, su nombre y su selector. Haz clic en **Miembros** para ver quién pertenece a él ahora mismo; la
lista se calcula a partir del selector cada vez que la abres.

Un selector negado como `!("retired" in attr)` incluye las entidades sin atributos desde el momento en que se crean, incluida su incorporación cuando el grupo se usa en una regla de detección o como ámbito de acceso.

## Relacionado

- [Facetas y grupos dinámicos](../concepts/domain-model.md#facets-and-dynamic-groups)
- [Activos, clientes y áreas](./assets-customers-areas.md)
- [Comandar una flota](../guides/commanding-a-fleet.md): enviar un comando a todos los dispositivos
  de un grupo.

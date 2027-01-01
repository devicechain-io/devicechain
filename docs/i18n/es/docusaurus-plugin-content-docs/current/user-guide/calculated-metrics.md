---
title: Métricas calculadas
sidebar_position: 5
---

import GuideShot from '@site/src/components/GuideShot';

# Métricas calculadas

Una **métrica calculada** es una métrica de un perfil de dispositivo cuyo valor se obtiene de una
fórmula en lugar de ser enviado por el dispositivo. Un contador que envía `voltage` y `current`
puede tener una `power_kw` calculada con `voltage * current / 1000`, y desde ese momento `power_kw`
se almacena, se grafica, genera alarmas y se muestra en el dispositivo como cualquier medición que
este hubiera enviado. Este capítulo es para quienes crean perfiles de dispositivo. Explica qué es
una métrica calculada, cómo escribir una, el lenguaje de las fórmulas y qué ocurre cuando una
fórmula no puede producir un valor.

Las métricas calculadas están **activadas por defecto**: un perfil puede publicar hasta 8. El operador
de tu instancia puede cambiar ese número para el nivel de tu inquilino, o desactivarlas. Consulta
[Cuántas puede publicar un perfil](#turning-calculated-metrics-on).

## Qué es una métrica calculada {#what-a-calculated-metric-is}

- Una fórmula lee las métricas de **una lectura**: los valores **medidos** que un dispositivo envía
  juntos en una sola medición, otras métricas **calculadas** del mismo perfil (consulta [Encadenar
  métricas calculadas](#chaining-calculated-metrics)) y, opcionalmente, números que lleva el
  **propio dispositivo**, como un factor de calibración (consulta [Constantes del
  dispositivo](#device-constants)). Nunca lee una lectura anterior, otro dispositivo ni el reloj. La
  única excepción es una vista previa: consulta
  [Promedios en una ventana de tiempo](#time-window-averages).
- Una **lectura** (una muestra) son todas las mediciones que un mensaje trae para el mismo instante,
  sin importar cómo las haya dividido el dispositivo en entradas. Un dispositivo que envía una
  métrica por entrada, como los dispositivos Sparkplug y LwM2M, también obtiene el cálculo de una
  fórmula sobre dos de esas métricas, siempre que compartan instante. El instante debe coincidir
  exactamente: las métricas a las que un dispositivo pone marca de tiempo una por una, aunque sea
  con un milisegundo de diferencia, son muestras separadas, y una fórmula nunca lee entre ellas.
  Una fórmula además solo lee las métricas que trae ese mensaje, así que un dispositivo que informa
  solo lo que cambió (como suelen hacer los nodos Sparkplug) obtiene un valor solo cuando todas las
  entradas llegan juntas. Si la misma métrica aparece dos veces en un instante, la fórmula usa el
  primero de los dos; ambos valores se siguen almacenando tal como se enviaron.
- El resultado se **calcula una sola vez, cuando llega la lectura** (o más tarde mediante un
  [relleno](#backfilling-history), para las lecturas que no tienen valor), y se almacena como una
  medición normal junto a los valores que envió el dispositivo. Los paneles, el historial, las
  exportaciones, los últimos valores del dispositivo y las reglas de detección la leen como
  cualquier otra métrica, por su clave. Un valor rellenado aparece solo en los paneles, el
  historial y las exportaciones; no cambia los últimos valores y las reglas de detección nunca
  lo evalúan.
- **Los valores almacenados nunca se cambian.** Editar una fórmula y publicar el perfil cambia lo
  que se calcula para las lecturas que lleguen después; los valores ya almacenados conservan la
  fórmula que estaba activa cuando se calcularon. Un relleno solo añade valores a lecturas pasadas
  que no tienen ninguno.
- Que una métrica sea medida o calculada **se fija al crearla**. Puedes editar la fórmula de una
  métrica calculada, pero no puedes convertir una métrica medida en calculada ni al revés. En ese
  caso, elimínala y crea una nueva.
- Un dispositivo no puede sobrescribir un valor calculado. Si un dispositivo envía un valor con la
  clave de una métrica calculada, ese valor se descarta y se conserva el calculado.
- Al enlazar un widget de panel a un dispositivo, el campo **Mediciones** del widget lista las métricas que declara el perfil publicado del dispositivo y marca las calculadas con la insignia **Calculada**. Selecciona una métrica para añadirla al widget o quitarla. Sigues pudiendo escribir cualquier clave a mano.

## Crear una métrica calculada

Abre un perfil de dispositivo y elige la pestaña **Métricas** (consulta
[Métricas](device-types-and-profiles.md#metrics)). Elige **Nueva métrica**.

1. Establece **Tipo** en **Calculada**. La elección es definitiva, por lo que queda bloqueada al
   editar una métrica.
2. Rellena la **Clave de la métrica**, el **ID** y el **Tipo de datos**: **Double**,
   **Integer** o **Boolean**. La fórmula debe producir exactamente ese tipo (consulta
   [Tipos](#types)). Las métricas calculadas no pueden ser cadenas de texto.
3. De forma opcional, define una **Unidad**, y un **Mín.** y un **Máx.** Un resultado fuera de ese
   rango se omite y no se almacena.
4. Escribe la **Fórmula**.
5. Elige **Crear métrica**.

Las métricas calculadas llevan una insignia **Calculada** en la lista de métricas.

Como cualquier edición de un perfil, una fórmula nueva o modificada se aplica a los dispositivos
solo después de que
[publiques una versión](device-types-and-profiles.md#publishing-a-version).

### Comprobar una fórmula mientras escribes

El cuadro de la fórmula pide al servidor que la compruebe mientras escribes, con el mismo
compilador que la comprueba al publicar y que la calcula con las lecturas reales. Debajo del cuadro
ves:

- el **error de compilación**, explicado con palabras, si la fórmula no es válida;
- el **coste estimado** frente al límite de 100. Una fórmula con un coste estimado superior a 100
  se rechaza;
- **advertencias**, que nunca impiden publicar. Por ejemplo, que la versión publicada declara esta
  clave como una métrica medida (de modo que los dispositivos pueden estar enviándola y esos
  valores se descartarán), que un resultado de magnitud 1e12 o mayor no se puede almacenar, o que
  las unidades no se convierten.

Cuando la fórmula compila, un panel de **muestra** enumera las métricas medidas que lee la fórmula.
Escribe un valor para cada una y el panel muestra el **valor** que produciría la fórmula o el
**motivo** por el que no produciría ninguno. Si la fórmula lee otras métricas calculadas, el panel
muestra también la **cadena** en la que se apoya y pide las métricas medidas que lee toda la
cadena: las calculadas se obtienen de tu muestra, en orden, exactamente como cuando llega una
lectura. Si la fórmula lee [constantes del
dispositivo](#device-constants), un grupo **Constantes del dispositivo** las enumera también:
escribe el número que contendrían los metadatos del dispositivo para cada una, o deja una en blanco
para ver qué obtiene un dispositivo que no la tiene. La muestra se escribe a mano y no se almacena
nada.

### Probar una fórmula con el historial reciente

Debajo de la muestra, **Probar con el historial reciente** ejecuta la fórmula sobre las lecturas
almacenadas de un dispositivo. Escribe un **ID del dispositivo**, elige una ventana (las últimas
1, 24 o 168 horas) y elige **Ejecutar sobre el historial**. El panel muestra cuántas muestras
evaluó, cuántas produjeron un valor, cuántas se omitieron y por qué, y las 50 muestras más recientes
con las entradas que leyó la fórmula y lo que dio. Una muestra son las lecturas que un mensaje
transportó para un instante, que es exactamente lo que ve una fórmula cuando llegan las lecturas. No
se almacena nada.

- Las entradas son los valores **almacenados**, que conservan 8 decimales (consulta
  [Almacenamiento y precisión](#almacenamiento-y-precisión)). El valor que se calcula cuando llega
  una lectura usa el valor del dispositivo con precisión completa, así que ambos pueden diferir para
  una entrada con más decimales: una corriente de `0.000000015` A se almacena como `0.00000002`. El
  panel lo indica en cada resultado, y lo que muestra es una vista previa, no el valor que se
  almacenará.
- Solo se muestran las métricas que lee la fórmula, y un mensaje que no llevaba ninguna de ellas no
  es una muestra. Una métrica calculada que lee la fórmula se toma del valor **almacenado** para
  ella cuando llegó cada lectura, con la fórmula publicada entonces, no se recalcula con el
  borrador.
- Si la fórmula lee [constantes del dispositivo](#device-constants), el panel usa para ellas los
  metadatos **actuales** del dispositivo indicado, en todas las muestras: no los valores que tenía
  el dispositivo cuando se registró cada lectura. Lo indica bajo el resultado. Una constante que no
  tienen los metadatos del dispositivo deja sus muestras en `missing_input`.
- Una ventana abarca como máximo 7 días. Una con más de 50.000 muestras, o más de 250.000 valores
  de entrada, se rechaza en lugar de recortarse. Elige una ventana más corta.
- Necesita permiso para leer los eventos del dispositivo. Un miembro limitado a algunos clientes ve
  solo las lecturas registradas mientras el dispositivo pertenecía a uno de ellos.

### Qué rechaza la comprobación al publicar

Al publicar un perfil se comprueban todas las métricas calculadas y se informa de todos los
problemas a la vez. Se rechaza un perfil cuando:

- una fórmula no compila o no produce el tipo declarado;
- una fórmula lee una clave que no es una métrica declarada del mismo perfil;
- unas métricas calculadas se leen entre sí en un ciclo (el mensaje lo nombra, por ejemplo
  `a -> b -> a`), o una métrica se lee a sí misma;
- una cadena de métricas calculadas tiene más de 4 eslabones (el mensaje nombra la cadena);
- una fórmula no lee ninguna métrica (una constante del dispositivo no es una métrica);
- una fórmula lee más de 8 constantes del dispositivo, o las fórmulas de un mismo perfil leen juntas
  más de 32;
- una fórmula supera los 1024 bytes, su coste estimado es superior a 100, o las fórmulas de un
  mismo perfil cuestan juntas más de 1000. Las fórmulas de una cadena se evalúan todas en cada
  lectura, así que una cadena cuesta la suma de sus fórmulas;
- el Mín. de una métrica calculada es mayor que su Máx., declara valores permitidos, o su tipo de
  datos no es Double, Integer ni Boolean;
- una clave está declarada dos veces;
- el perfil tiene más métricas calculadas de las que permite el nivel de tu inquilino;
- una fórmula calcula un promedio [en una ventana de tiempo](#time-window-averages) y tu operador no
  ha activado esa vista previa.

## Métricas calculadas en la vista previa de una regla

Cuando previsualizas una regla de detección (**Vista previa contra el historial**, en el formulario
de una regla o en el lienzo de automatización), la vista previa usa las métricas calculadas del
**borrador** del perfil. A cada lectura reproducida se le recalculan sus métricas calculadas a partir
de sus valores medidos con las fórmulas del borrador, que sustituyen a los valores almacenados
cuando llegó. Un [promedio en una ventana de tiempo](#time-window-averages) lee además las lecturas de
hasta una ventana antes del periodo previsualizado; si ya no están almacenadas, el promedio se omite y
el resultado lo indica. La vista previa no sabe lo cerca que estaba tu inquilino de sus
[límites](#once-it-is-published), así que puede mostrar un promedio que en vivo se omitió. Por eso, una regla sobre una métrica calculada que acabas de añadir o editar se
previsualiza con los valores que tendrá esa métrica cuando publiques, y una métrica calculada que el
borrador ya no tiene no da ningún valor en la vista previa. La vista previa indica cuántas lecturas
se recalcularon y cuántos resultados de fórmula no produjeron valor. Las métricas calculadas que se
leen entre sí se recalculan en orden de dependencia, como cuando llega una lectura.

Una fórmula que lee [constantes del dispositivo](#device-constants) se recalcula con los
metadatos **actuales** de cada dispositivo, leídos cuando ejecutas la vista previa. Una lectura
almacenada con un valor anterior se previsualiza, por tanto, con el de hoy, y puede diferir del
valor que se almacenó entonces. Un dispositivo cuyos metadatos no tienen una constante no obtiene
ningún valor para sus lecturas. Si no se pueden leer las constantes, o el perfil tiene más de
10.000 dispositivos, el resultado lo dice en lugar de calcular con valores por defecto.

El recálculo lee los valores de cada lectura tal como los envió el dispositivo, con precisión
completa, así que da el mismo valor que calcularía la fórmula publicada para esa lectura. Hay dos
cosas que no puede reconstruir: un valor que se descartó cuando llegó la lectura (por ejemplo, uno
que un dispositivo envió con una clave que en ese momento era una métrica calculada) y los cambios
en las definiciones de las métricas medidas. Solo se recalculan los valores calculados. Nada de lo
que calcula una vista previa se almacena ni llega a las reglas activas.

## El lenguaje de las fórmulas

Las fórmulas se escriben en un lenguaje de expresiones pequeño. No tiene bucles, cadenas de texto
ni estado, de modo que cada fórmula se ejecuta en un tiempo pequeño y acotado.

### Entradas

Cada métrica medida del perfil es una variable con el nombre de su clave, como `voltage` o `temp`,
y también lo es cada métrica calculada que puede leer (consulta [Encadenar métricas
calculadas](#chaining-calculated-metrics)). Una clave que no es un identificador simple, como
`flow-rate`, se lee como `m["flow-rate"]`, envuelta en la conversión de su tipo:
`double(m["flow-rate"])`, `int(m["count"])` o `bool(m["door"])`.

### Operadores

| Tipo | Operadores |
| --- | --- |
| Aritméticos | `+` `-` `*` `/` `%` y el `-` unario |
| Comparación | `==` `!=` `<` `<=` `>` `>=` |
| Lógicos | `&&` `\|\|` `!` |
| Condicional | `condición ? a : b` |

### Funciones matemáticas

`math.abs(x)`, `math.floor(x)`, `math.ceil(x)`, `math.round(x)` (las mitades se redondean alejándose
de cero), `math.sqrt(x)`, `math.pow(x, n)`, `math.min(a, b)`, `math.max(a, b)` y
`math.clamp(x, bajo, alto)`.

`math.pow` acepta solo un **exponente entero**: `math.pow(x, 2)` funciona y `math.pow(x, 0.5)` no.
Las potencias fraccionarias pueden diferir en la última cifra entre arquitecturas de procesador, y
un valor almacenado no debe depender de qué máquina lo calculó. Para una raíz cuadrada, usa
`math.sqrt`.

### Presencia

`has(m.fan)` y `"fan" in m` comprueban si una lectura trae un valor para `fan`. Así le das un valor
por defecto explícito a una entrada ausente: `has(m.fan) ? fan : 0.0`.

### Encadenar métricas calculadas {#chaining-calculated-metrics}

Una fórmula puede leer otra métrica calculada del mismo perfil, por su clave, exactamente como lee
una medida. La potencia real, la potencia aparente y el factor de potencia forman una cadena de
tres:

| Clave | Fórmula |
| --- | --- |
| `kva` | `voltage * current / 1000.0` |
| `kw` | `kva * pf_in` |
| `pf` | `kw / kva` |

- **Una cadena tiene como máximo 4 métricas calculadas.** Una fórmula que solo lee métricas medidas
  es una cadena de una, `kw` arriba es de dos y `pf` de tres. Al publicar se rechaza una cadena más
  larga y se nombra. Las métricas calculadas tampoco pueden leerse entre sí en un ciclo, directamente
  o a través de otras, y al publicar se nombra el ciclo.
- **Se evalúan en orden de dependencia**, una vez por lectura, sea cual sea el orden en que las
  declaraste. Cada fórmula se ejecuta después de todo lo que lee.
- **Una fórmula posterior lee el valor que registra la lectura.** El resultado de `kva` se formatea
  con su tipo de datos antes de que lo lea `kw`, de modo que una métrica Integer es un número entero
  y un Boolean es `1` o `0`, y `kw` lee exactamente el valor que `kva` recibe en la lectura: el mismo
  que ven las reglas de detección y las vistas en vivo. Después, el almacenamiento lo redondea a 8
  decimales (consulta [Almacenamiento y precisión](#almacenamiento-y-precisión)), así que, para un valor con más
  decimales, el historial muestra un `kva` menos preciso que aquel con el que se calculó `kw`.
- **Si una métrica anterior no produce valor, tampoco lo producen las fórmulas que la leen.** Si
  `kva` se omite, `kw` se omite como `missing_input`, y también `pf` a través de ella. Para dar a
  una fórmula así un valor alternativo, comprueba la métrica como cualquier entrada:
  `has(m.kva) ? kva : 0.0`.
- **Un dispositivo no puede aportar un eslabón.** Un valor que un dispositivo envía bajo la clave de
  una métrica calculada se descarta, así que nunca llega a las fórmulas que leen esa clave.
- La identidad de una lectura no cambia: los valores calculados, encadenados o no, no forman parte
  de ella, así que una lectura reenviada se sigue reconociendo como la misma.
- Un valor encadenado se calcula a partir de la lectura y de la versión del perfil que estaba activa,
  como cualquier otro, así que la misma lectura da los mismos valores en todas las réplicas y en
  todas las vistas previas.

### Constantes del dispositivo {#device-constants}

Una fórmula puede leer un número que pertenece a un **dispositivo** y no a una lectura, como un
factor de calibración o la relación de un transformador de corriente. Se escribe como `device.`
seguido del nombre: `voltage * device.calibration`. Para un nombre que no sea un identificador
simple, escribe `device["ct-ratio"]`. El nombre `device` está reservado para esto: una métrica
medida cuya clave sea `device` se lee a través de `m`, envuelta en la conversión de su tipo, como
`double(m["device"])`.

El número procede de los **metadatos del dispositivo**. Pon la constante en los
metadatos del dispositivo como un número JSON con el mismo nombre, mediante el campo `metadata` de
`updateDevice` en la API (el formulario de dispositivo de la consola no edita los metadatos):

```json
{ "site": "north plant", "calibration": 1.02 }
```

- **Nombrar una constante la declara.** No hay nada más que configurar en el perfil. Al publicar no
  se puede saber qué dispositivos llevan qué constantes; se comprueba que la fórmula compile y que
  use las constantes como números.
- Toda constante es un **double**. Un número entero es un double sin parte decimal, y
  `int(device.step)` lo lee como entero. Una fórmula que lee constantes pero ninguna métrica medida
  se rechaza.
- Una fórmula lee como máximo 8 constantes, y las fórmulas de un mismo perfil, como máximo 32 en
  conjunto.
- Una constante debe ser un **número JSON**. Un número escrito como texto (`"1.02"`), un booleano,
  `null`, un objeto o una lista no es un número y nunca se convierte.
- Como una entrada medida, una constante es **obligatoria** salvo que la fórmula la compruebe. Un
  dispositivo cuyos metadatos no la tienen se omite como `missing_input`, y uno que contiene algo
  que no es un número finito se omite como `invalid_input`. Para un valor por defecto,
  compruébala: `has(device.calibration) ? device.calibration : 1.0`, o
  `"calibration" in device`.
- **El valor queda fijado en el resultado.** La constante se lee cuando llega la lectura, y el valor
  calculado se almacena como cualquier otro. Editar los metadatos del dispositivo después cambia lo
  que se calcula para las lecturas que llegan tras el cambio (un servicio puede tardar unos
  segundos en verlo) y nunca cambia un valor ya almacenado.
- Cada dispositivo tiene sus propias constantes, así que dos dispositivos del mismo tipo pueden
  tener valores distintos, y la misma fórmula da a cada uno su propio resultado.

### Promedios en una ventana de tiempo (vista previa) {#time-window-averages}

:::note Vista previa
Siempre puedes escribir una fórmula así, guardarla como borrador y probarla con lecturas almacenadas.
Un perfil que la tenga solo se puede publicar después de que tu operador active
[`liveAveragesPreview.enabled`](../deployment/tuning-an-instance.md), desactivado por defecto. Esto
puede cambiar en una versión menor.
:::

`window.avg(temp, "15m")` es el promedio de `temp` en los 15 minutos que terminan en la lectura
actual, incluida esta. Todas las lecturas cuentan igual. Una lectura con exactamente 15 minutos de
antigüedad ya no cuenta:

| Hora | `temp` | `window.avg(temp, "15m")` |
| --- | --- | --- |
| 10:00 | 20 | 20 |
| 10:05 | 40 | 30 |
| 10:10 | 30 | 30 |
| 10:15 | 50 | 40 |

A las 10:15 la lectura de las 10:00 ya salió de la ventana, así que el promedio es el de 40, 30 y 50.

- El primer argumento es **un número medido** del perfil. Para una clave que no es un identificador
  simple, escribe `window.avg(m["flow-rate"], "1h")`.
- El segundo es una duración en minutos u horas enteros, de `"1m"` a `"24h"`.
- Puedes hacer cálculos con el resultado, como en `temp - window.avg(temp, "1h")`. El resultado es un
  double.
- Una fórmula tiene como máximo un promedio y no lee [constantes del dispositivo](#device-constants)
  junto a él. Ninguna otra métrica calculada puede leer una métrica que lo use. Un perfil tiene como
  máximo 8 ventanas distintas.

En el editor de fórmulas, **Promedio en el tiempo…** escribe la llamada por ti: elige la métrica
medida y la duración, y pulsa **Insertar**.

#### Cuando está publicada {#once-it-is-published}

Cada lectura que llega da un promedio nuevo, que se almacena junto a ella como cualquier otro valor
calculado, así que los gráficos, el historial, las exportaciones, los últimos valores, las reglas y
las alarmas pueden usarlo por su clave.

- **Las alarmas usan el promedio nuevo de inmediato.** Los gráficos, el historial y los últimos
  valores pueden mostrarlo unos 10 segundos después.
- **Al volver a publicar, el promedio puede incluir lecturas anteriores.** Se puede usar la misma ventana
  si se mantienen el dispositivo, la métrica de entrada, su unidad y la duración. Si cambias la unidad
  de entrada o sustituyes el dispositivo, empieza una ventana nueva. Hasta que se llena, el promedio
  usa las lecturas recibidas hasta ese momento.
- **Una lectura tardía**, más antigua que la más reciente de esa métrica, no recibe promedio propio.
  Cuenta en los promedios siguientes y nunca cambia un promedio almacenado ni una alarma. Una
  lectura que llega una duración completa o más después de tomarse no da promedio, así que una carga
  de lecturas antiguas no activa ninguna alarma sobre él.
- **Un promedio que sería incorrecto se omite.** Si se perdieron lecturas, por ejemplo tras una
  interrupción larga de la plataforma, no hay promedio hasta que llegue de nuevo una ventana completa
  de lecturas.
- **Como máximo 1024 lecturas en una ventana.** Un dispositivo que envía más a menudo no recibe
  promedio: para `"15m"`, es aproximadamente una lectura por segundo. Usa una duración más corta.
- **Cada inquilino también tiene un límite**: 262 144 lecturas y 32 768 ventanas (un dispositivo, una
  métrica y una duración) en cada partición de procesamiento. El editor de fórmulas muestra cuánto usa
  tu inquilino y cuántas lecturas se omitieron por un límite.

Si tu operador vuelve a desactivar la vista previa, los promedios ya publicados siguen funcionando,
pero se rechaza la siguiente versión que tenga uno.

#### Probar una con lecturas almacenadas {#trying-one-on-stored-readings}

Para probarla, usa «Probar con el historial reciente», como se explica en [Probar una fórmula con el
historial reciente](#probar-una-fórmula-con-el-historial-reciente). No hay muestra escrita a mano,
porque una sola muestra no tiene lecturas anteriores. El panel lee hasta una ventana antes del
intervalo elegido, para que los primeros puntos tengan su promedio completo, y esas lecturas cuentan
para sus límites. Los promedios son una **estimación**: las lecturas se toman en el orden en que
ocurrieron y pueden incluir lecturas reparadas después. El panel deja fuera un punto, sin contarlo
como omitido, cuando:

- el historial leído no cubre la ventana completa anterior, como al principio de un intervalo de 168
  horas;
- la métrica promediada falta en esa lectura o no tiene un valor válido;
- su ventana contiene más de 1024 lecturas. Usa una ventana más corta para un dispositivo que envía
  lecturas con frecuencia.

Un [relleno](#backfilling-history) nunca rellena un promedio. Mientras la vista previa está
desactivada, una métrica guardada lleva la insignia **Solo historial** en la lista de métricas,
**Crear panel** y las sugerencias de reglas la dejan fuera, y `dcctl product apply`
[rechaza publicarla](../guides/product-as-code.md#apply).

<GuideShot id="profile-formula-average" alt="El panel de métrica nueva con la fórmula window.avg(temperature, &quot;15m&quot;). Indica que la fórmula compila, con un aviso de vista previa sobre los promedios en una ventana de tiempo. En Probar con el historial reciente, una ejecución sobre las últimas 24 horas del dispositivo bp-therm-001 enumera cada temperatura almacenada y el promedio que da." />

### Fuera de lo habitual (Vista previa) {#unlike-its-own-past}

Puedes generar una alarma cuando una lectura está lejos de la media reciente del propio dispositivo,
por encima o por debajo, sin escribir una fórmula. Solo se ofrece donde tu operador ha activado los
[promedios en una ventana de tiempo](#time-window-averages).

En la pestaña **Reglas de detección** de un perfil, empieza una regla nueva y elige el preajuste
**Fuera de lo habitual (Vista previa)**. Escoge un número medido, la duración de la media y a qué
distancia de ella algo se considera inusual, en las unidades de la métrica. La consola te lleva
entonces por dos formularios normales, y no guarda nada hasta que tú lo haces:

1. Una métrica calculada que guarda la distancia. Revísala y selecciona **Crear métrica**.
2. Una regla de umbral sobre esa métrica con una acción de alarma. Revísala y créala.

Si la regla no se guarda, la métrica se queda en el borrador del perfil. Elige otra vez el preajuste y
selecciona **Usar una guardada**. Publica el perfil para que ambas surtan efecto.

Para una temperatura `temp`, una ventana de 15 minutos y una distancia de 5, la métrica es

```
math.abs(double(m["temp"]) - window.avg(m["temp"], "15m"))
```

y la regla genera la alarma cuando es mayor que 5. Con una lectura por minuto:

| Lectura | Media | Distancia | Alarma |
| --- | --- | --- | --- |
| 20 | 20 | 0 | no |
| 20 | 20 | 0 | no |
| 32 | 24 | 8 | generada |
| 20 | 23 | 3 | resuelta |

Una distancia de exactamente 5 no genera la alarma. En el editor de fórmulas, **Distancia a la
media…** escribe la misma fórmula en una fórmula Double vacía.

Qué puedes esperar:

- **La media incluye la propia lectura**, así que un pico parece menor de lo que es.
- **Una ventana con una sola lectura tiene distancia cero**, como la primera lectura tras un periodo
  sin datos. Con dos lecturas la regla ya puede activarse.
- **Un cambio que se mantiene pasa a ser lo normal**, y una deriva lenta se sigue, no se notifica.
- **Un dispositivo en silencio conserva su alarma abierta** hasta que llega una lectura válida. Para
  el silencio en sí, usa el preajuste **Dispositivo en silencio**.
- No aprende patrones diarios, así que una subida y bajada habitual puede dar falsas alarmas, y no
  puede saber que un sensor siempre ha medido mal.

Antes de publicar, prueba la métrica con lecturas almacenadas y usa en la regla **Preview against
history** (vista previa con el historial), con un pico y con un día normal.

### Tipos {#types}

Una fórmula se comprueba contra el tipo de datos de la métrica, y las comprobaciones son estrictas:

- Un **entero** y un **double** se pueden mezclar en `+ - * /` y en las comparaciones de orden (el
  entero se promociona). No se pueden mezclar en `==` ni `!=`, ni en las dos ramas de
  `condición ? a : b`: escribe `80.0`, no `80`, al comparar con un double.
- Una fórmula para una métrica **Double** debe producir un double. Una fórmula que produce un
  entero necesita `double(...)`.
- Una fórmula para una métrica **Integer** debe producir un entero. Convierte un double con
  `int(...)`. `math.sqrt` y `math.pow` devuelven doubles, así que envuélvelas en `int()` para una
  métrica Integer.
- Una fórmula para una métrica **Boolean** debe producir un booleano, como
  `temp > 80.0 && fan == 0`. Los booleanos se almacenan como `1` y `0`.

### No disponible

Cadenas de texto (salvo como clave en `m["clave"]` y como duración de una ventana de tiempo),
listas, mapas, tiempo y duraciones, aleatoriedad, comprensiones, expresiones regulares y cualquier
otra cosa que mire fuera de la lectura.

## Cuando una fórmula no produce valor {#when-a-formula-produces-no-value}

Si una fórmula no puede producir un valor para una lectura, esa métrica se **omite** para esa
lectura. El resto de la lectura se almacena con normalidad y nunca se sustituye nada: no hay valor
por defecto ni cero. Los motivos son:

| Motivo | Significado |
| --- | --- |
| `missing_input` | Una entrada que lee la fórmula no estaba en la lectura, o una constante del dispositivo que lee no está en los metadatos del dispositivo. Una entrada o constante es obligatoria salvo que la fórmula la compruebe con `has()` o `in`. |
| `invalid_input` | Una entrada estaba presente pero no es un valor válido para su tipo, o una constante del dispositivo está presente pero no es un número. |
| `non_finite` | Un número no era finito: una entrada o constante del dispositivo que no era un número finito, una división entre cero, un resultado demasiado grande para un double o la raíz cuadrada de un número negativo. |
| `div_zero` | Una división o un resto de enteros entre cero. |
| `overflow` | Un resultado o una conversión de enteros desbordó los 64 bits. |
| `range` | El resultado queda fuera del Mín. y el Máx. de la métrica. |
| `unstorable` | El resultado tiene una magnitud de 1e12 o mayor, con la que no se pueden almacenar las mediciones. |
| `eval_error` | Cualquier otro fallo, como `math.clamp` con sus límites invertidos. |

**Una lectura que no trae ninguna de las entradas de una fórmula no es una omisión.** Los dispositivos suelen enviar sus métricas en mensajes separados (una temperatura cada segundo, el nivel de batería una vez por hora). Una fórmula se evalúa solo para una lectura que trae al menos una de las métricas medidas de las que depende, directamente o a través de las métricas calculadas que lee; una lectura sin ninguna de ellas simplemente no es la lectura de esa fórmula, y ni se calcula ni se cuenta en `devicechain_devicemanagement_calcmetric_skipped_total`. Por eso `missing_input` significa que una lectura traía **algunas** de las entradas de una fórmula y le faltaba una obligatoria. Una fórmula que comprueba con `has()` todas las entradas que lee, o cuyas entradas sin comprobar son solo métricas calculadas que lo hacen, se evalúa para cada lectura como antes.

Una entrada ausente se detecta sea cual sea el orden de los operandos. `temp > 80.0 || fan > 1` se
omite en una lectura sin `fan`, aunque una lectura caliente hiciera verdadera la primera mitad. Si
quieres que la fórmula funcione sin `fan`, compruébala con `has()`.

## Comprobar que una métrica se está calculando {#checking-that-a-metric-is-computed}

Una fórmula puede compilar, publicarse y aun así no producir nunca un valor, por ejemplo cuando sus entradas llegan con un nombre distinto del que lee. En la pestaña **Versiones** del perfil, el bloque **Métricas calculadas en uso** muestra, para cada métrica calculada de la versión **activa**, si se están almacenando valores. Es para el personal con acceso de lectura a dispositivos y eventos; un usuario limitado a clientes no lo ve, porque los recuentos abarcan todo el tenant. Una versión sustituida no tiene bloque, porque ningún dispositivo la resuelve.

El bloque se **cuenta a partir de las lecturas almacenadas**. Un valor calculado se almacena como cualquier lectura, así que para cada métrica compara cuántos valores se almacenaron con su clave con cuántas lecturas tienen sus entradas (las métricas medidas que lee la fórmula, también a través de las métricas calculadas que encadena). Elige **Últimas 24 h** o **Últimas 168 h** (7 días) para cambiar la ventana. No se muestrea ni se estima nada.

| Estado | Significado |
| --- | --- |
| **Calculando** | Se almacenaron valores de la métrica en la ventana. |
| **Sin confirmar** | Se almacenaron valores con la clave de la métrica, pero otro perfil también declara una métrica con esa clave, así que podrían ser todos de ese perfil (ver más abajo). |
| **No se calcula** | Las entradas tienen lecturas almacenadas en la ventana y no se almacenó ningún valor de la métrica. Usa **¿Por qué?** para averiguarlo. |
| **Sin lecturas de entrada** | Ni la métrica ni sus entradas tienen lecturas en la ventana, así que no había de dónde calcular. |
| **Entradas desconocidas** | La fórmula de la versión activa no puede ejecutarse en esta versión de la plataforma (no compila, o su tipo de datos no se puede calcular), así que no calcula nada y no se pueden leer sus entradas. No se muestran recuentos de la métrica. |

Qué tener en cuenta al leer los recuentos:

- **Los recuentos empiezan cuando la versión se activó.** Una lectura almacenada antes no pudo calcularla esta versión, así que se excluye, y la línea sobre la tabla indica desde cuándo. Para una versión activada antes de que se registraran las horas de activación, la hora se lee del historial de versiones del perfil; puede ser anterior a la activación real, nunca posterior, así que los recuentos pueden incluir algunas lecturas de justo antes.
- **Los mensajes separados no son un problema.** Un dispositivo que envía una métrica cada segundo y otra cada hora no está "omitiendo" la fórmula en los segundos en que no envía la segunda. El bloque nunca compara con el número de mensajes, solo valores almacenados con lecturas de entrada.
- **Los recuentos son por el momento en que ocurrió la lectura**, así que una ráfaga de lecturas antiguas reenviadas tarde cae en las horas que describe. Solo llegan hasta donde alcance la retención de mediciones de tu tenant.
- **Un nombre compartido con otro perfil.** Si otro perfil del tenant también declara una métrica con la misma clave, los recuentos incluyen las lecturas de ese perfil y no demuestran que esta fórmula funcione. La fila lo indica; usa **¿Por qué?** en un dispositivo de este perfil.

### Preguntar por qué {#asking-why}

**¿Por qué?** abre la misma vista "Probar con el historial reciente" que se usa al crear, con la fórmula de la métrica en la versión activa y las entradas que esa versión lee (el borrador puede ser distinto). Introduce el ID de un dispositivo que informe las entradas de la fórmula y ejecútala: evalúa la fórmula sobre las lecturas almacenadas de ese dispositivo y cuenta, por motivo, las lecturas que no produjeron valor (consulta [Cuando una fórmula no produce valor](#when-a-formula-produces-no-value)). No se almacena nada.

## Rellenar el historial {#backfilling-history}

Una métrica calculada se calcula cuando llega una lectura. Las lecturas almacenadas antes de que se
publicara la versión que la define no tienen valor para ella, y una gráfica de ese tiempo muestra
un hueco. Un **relleno** calcula la métrica para esas lecturas almacenadas y añade los valores que
faltan, de modo que las gráficas y las exportaciones del pasado también la muestren.

### Iniciar un relleno

Abre el perfil, elige la pestaña **Versiones** y, en **Rellenar el historial**, elige **Rellenar
historial**. Iniciar y cancelar un relleno requiere el permiso `device:write`, y un usuario limitado
a un cliente nunca ve nada de esto. Después de publicar una versión que añade una métrica calculada,
la consola pregunta una sola vez si quieres rellenar el historial de esa métrica.

1. **Versión.** La versión publicada cuyas fórmulas se usan. Se abre en la versión activa. No se
   puede rellenar un borrador.
2. **Métricas a rellenar.** Se seleccionan las métricas **nuevas en la versión elegida** (la versión
   publicada anterior no las calculaba). También puedes seleccionar una métrica cuya fórmula cambió
   desde una versión anterior. Se marca, porque entonces el relleno añade valores con la fórmula de
   esta versión a las lecturas que no tienen ninguno, mientras que las lecturas almacenadas con la
   fórmula anterior conservan la suya. Una métrica que lee otra métrica calculada que no
   seleccionaste también recibe una advertencia: esa otra métrica puede contener valores de una
   fórmula anterior, y los valores nuevos se calcularían a partir de ellos.
3. **Desde y Hasta.** El intervalo a rellenar. Se abre en los 30 días anteriores a la activación de
   la versión, que es donde empieza el cálculo en vivo. Un intervalo dura como máximo **90 días**;
   rellena un historial más largo con varios rellenos.
4. **Dispositivos.** Opcional. Indica hasta 1000 dispositivos por su ID, o déjalo vacío para
   rellenar todos los dispositivos del perfil.

#### Probar primero con un dispositivo

Antes de rellenar toda una flota, usa **Probar primero con un dispositivo**: escribe el ID de un
dispositivo e inicia. Ejecuta el mismo relleno solo en ese dispositivo. Es seguro ejecutarlo y
repetirlo, porque un relleno nunca cambia un valor almacenado. Abre la gráfica de ese dispositivo,
revisa los valores y luego inicia el resto. Los dispositivos ya rellenados se cuentan como que ya
tenían un valor y no se vuelven a escribir.

### Qué hace un relleno

- **Solo añade valores.** Una lectura que ya tiene un valor para la métrica lo conserva y se cuenta
  como *ya presente*. Los valores almacenados nunca se cambian.
- **Lee lo almacenado.** Las entradas son las lecturas almacenadas, que conservan 8 decimales, y las
  constantes del dispositivo se leen tal como las tiene su metadato cuando el relleno llega a ese
  dispositivo. Por eso un valor rellenado puede diferir en los últimos dígitos del que se habría
  calculado al llegar la lectura. El trabajo lo indica ("8 decimal places").
- **Es silencioso.** Un valor rellenado aparece en paneles, historial y exportaciones. No cambia los
  últimos valores del dispositivo y las reglas de detección nunca lo ven, así que un relleno no
  genera ninguna alarma por una lectura pasada.
- **Las gráficas de rango largo se ponen al día al terminar el trabajo.** Las gráficas que leen
  datos preagregados (rangos largos) muestran los valores rellenados cuando el trabajo ha
  actualizado esos datos, lo que hace como último paso.
- **No llega a antes de que existiera el dispositivo.** Las lecturas con fecha anterior a la
  creación del dispositivo no se rellenan, de modo que un ID reutilizado nunca recibe valores de
  un dispositivo anterior.

### Límites

| Límite | Valor |
| --- | --- |
| Intervalo | Como máximo 90 días, que terminen como tarde ahora. |
| Retención | El intervalo no puede empezar antes de lo que permite la retención de mediciones de tu inquilino; esa solicitud se rechaza en lugar de acortarse. Los tramos que caducan mientras el trabajo se ejecuta se omiten. |
| Historial comprimido | El historial que el almacén de eventos ha comprimido (de más de 7 días por defecto) se **omite** en esta versión y se cuenta en el trabajo. |
| Dispositivos | Hasta 1000 dispositivos indicados, o todos los dispositivos del perfil. |
| Concurrencia | Un relleno activo (en cola o en curso) por inquilino. Iniciar un segundo se rechaza e indica cuál es el activo. |

### Leer un trabajo

El panel de trabajos lista cada relleno con su estado (en cola, en curso, terminado, cancelado o
fallido), los dispositivos terminados sobre el total, los valores escritos, las lecturas revisadas y
cuántas ya tenían valor, y lo que no se calculó, por motivo. Los motivos son los de [Cuando una
fórmula no produce valor](#when-a-formula-produces-no-value), más estos:

| Motivo | Significado |
| --- | --- |
| `ambiguous` | Una lectura almacenada contiene la misma entrada dos veces con valores distintos, así que no se puede elegir un único valor. No se escribe nada para esa lectura. |

El panel también cuenta los tramos de historial comprimido y los tramos fuera de la retención que se
omitieron. **Cancelar** detiene de inmediato un trabajo en cola y, en un trabajo en curso, en su
siguiente lote; los valores ya escritos se conservan. Un trabajo fallido indica por qué; inicia un
nuevo relleno para continuar, que omite lo ya rellenado.

Un relleno agrupa las lecturas almacenadas exactamente como el cálculo en vivo: una lectura es
cada medición de un mensaje en el mismo instante (consulta [Qué es una métrica calculada](#what-a-calculated-metric-is)). Por
eso, una fórmula sobre dos métricas que un dispositivo Sparkplug o LwM2M envía en entradas
separadas se rellena cuando comparten exactamente el mismo instante, igual que se calcula en vivo.
No obtiene valor, ni en vivo ni rellenada, cuando el dispositivo les pone marcas de tiempo
distintas, aunque sea por un milisegundo, o cuando el mensaje no trajo todas las entradas, como en
un dispositivo que solo informa de lo que cambió.

### Cuando el control está desactivado

El botón **Rellenar historial** está desactivado, y al lado dice por qué, cuando el perfil no tiene
nada publicado o cuando la versión activa no tiene métricas calculadas. Cuando la instancia no puede
ejecutar rellenos (por ejemplo, porque el operador ha apagado el trabajador de relleno), la consola
pregunta a la instancia al abrir la página, y el botón y el diálogo quedan desactivados desde el
principio, diciendo por qué. Si esa pregunta no pudo responderse y un inicio se rechaza, quedan
desactivados y dicen por qué desde entonces, hasta que salgas de la página. Por esos motivos nunca
se oculta.

## Almacenamiento y precisión

- Las mediciones se almacenan con un máximo de 12 dígitos antes del punto decimal y **8 decimales**.
  Un valor calculado se redondea a 8 decimales al almacenarse, y un resultado de magnitud 1e12 o
  mayor se omite como `unstorable`. Definir un Mín. y un Máx. dentro de más o menos
  999 999 999 999 le indica al editor que conoces el rango y elimina esa advertencia.
- Un valor calculado se almacena como cualquier medición, así que sigue la retención de mediciones
  de tu inquilino.
- Las unidades no se convierten ni se comprueban. Una fórmula lee sus entradas como números
  simples, y el resultado lleva solo la unidad que declares en la métrica calculada.
- Un valor calculado se identifica por su lectura, el nombre de su métrica y su instante, no por su
  valor. Si un mismo mensaje trae dos muestras para el mismo instante, producen una sola fila
  calculada por nombre de métrica, y se conserva el primer valor escrito.

## Cuántas puede publicar un perfil {#turning-calculated-metrics-on}

El operador de la instancia define por **nivel** cuántas métricas calculadas puede publicar un
perfil, como **Métricas calculadas por perfil** en **Consola de administración → Inquilinos → Niveles**,
en la pestaña **Ajustes** del nivel. Un nivel que lo deja en blanco
recibe el valor por defecto de la plataforma, `8`. Un nivel con `0` tiene las métricas calculadas
desactivadas: puedes escribir fórmulas y probarlas, pero publicar un perfil que tenga una se rechaza
con:

> cannot publish device profile: it has N calculated metric(s), and calculated metrics are not
> enabled for this tenant's tier

Bajar el número cambia lo que se puede publicar después; una versión ya publicada sigue calculando.

Cuando el límite es mayor que cero pero inferior al número que tiene el perfil, el mensaje indica
cuántas permite el nivel por perfil. El máximo que puede conceder un nivel es 32. Pide a tu
operador que suba el límite si necesitas más. Cada métrica calculada almacena una medición más por cada
lectura a la que se aplica; consulta el [dimensionamiento del almacén de
eventos](../deployment/tuning-an-instance.md#event-store-sizing).

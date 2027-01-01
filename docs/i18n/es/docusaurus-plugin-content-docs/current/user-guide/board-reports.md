---
title: Informes de paneles
sidebar_position: 18.5
---

import GuideShot from '@site/src/components/GuideShot';

# Informes de paneles {#board-reports}

Un **informe de panel** es un panel publicado que se envía por correo electrónico según una programación: cada lunes por la mañana, el primer día del mes, cada día al final de un turno. Este capítulo muestra cómo configurar uno, cómo detener uno que ya no quieres y cómo averiguar por qué alguien no lo recibió. Los informes de paneles son una vista previa y pueden cambiar en una versión menor.

El correo abarca las tarjetas de último valor, los indicadores y los gráficos de series temporales del panel que muestran un solo dispositivo. Enumera cada una de sus mediciones, con su valor mínimo, medio y máximo en el periodo y el cambio respecto al periodo anterior. Lleva adjunto un PDF que dibuja la evolución de cada una en el periodo, para imprimir o archivar. Los demás widgets con datos, como los mapas, las tablas y los mapas de calor, quedan fuera y el correo los nombra. Un informe abarca como máximo 50 mediciones, y como máximo 20 en un widget; un widget que supera uno de esos límites también queda fuera y se nombra.

El PDF dibuja texto latino, griego, cirílico y chino. Si un nombre del informe usa otros caracteres, como los árabes o los coreanos, el informe se envía sin el PDF y lo indica. Lo mismo ocurre en el caso poco frecuente de que un informe mezcle chino con letras que la fuente china no tiene, como la *Ł* polaca.

## Antes de empezar {#before}

- **El operador de la plataforma habilita los informes de paneles para el inquilino.** Hasta entonces la página lo indica y no se puede crear ningún informe.
- **El inquilino necesita un canal SMTP** con conexión cifrada. Consulta [Configurar canales de notificación](../guides/notification-channels.md#crear-un-canal-smtp).
- **Tu rol necesita `report:write`** para crear un informe. Para elegir un canal de una lista también necesita `notification:read`, y para enviar el informe a alguien más que a ti necesita `member:read`.

Un miembro cuyo acceso está limitado a algunos clientes o grupos no puede crear ni recibir informes de paneles.

## La lista {#list}

Elige **Supervisión → Informes de paneles**. Ves los informes que has configurado y los que recibes. Un miembro con `member:write` y `report:write` los ve todos.

| Columna | Significado |
| --- | --- |
| **Propietario** | La persona con cuyos permisos se lee el informe. |
| **Programación** | Cuándo se envía, en la zona horaria del propio informe. |
| **Próximo envío** | La próxima vez que se envía, en tu zona horaria. Un guion significa que no hay nada previsto. |
| **Estado** | **Activo**, **En pausa**, **En pausa por un administrador** o **Hay que guardarlo de nuevo** (consulta [más abajo](#renew)). **Detenido para ti** significa que no lo recibes. |

<GuideShot id="board-reports-list" alt="La página Informes de paneles con un informe, Lobby climate, weekly, del panel lobby-climate. Muestra la dirección del propietario, la programación de los lunes a las 07:00 (America/Chicago), el próximo envío y una insignia de activo, con un botón de menú al final de la fila. Arriba a la derecha hay un botón para crear un informe." />

## Crear un informe {#create}

1. Elige **Nuevo informe** y dale un nombre y un ID.
2. Elige el panel. Solo se ofrecen paneles publicados, y cada envío usa la versión publicada en ese momento.
3. Elige la repetición: **Diaria**, **Semanal**, **Mensual** o **Personalizada** para una expresión cron. Un informe se envía como máximo una vez al día.
4. Indica la hora y la zona horaria. Un informe mensual fijado en el día 29, 30 o 31 no se envía en los meses que no tienen ese día.
5. Comprueba el periodo que abarca: 1 día, 7 días o 31 días. Al elegir **Diaria**, **Semanal** o **Mensual** se fija el que corresponde, y puedes elegir otro.
6. Elige el canal de correo y los destinatarios, 20 como máximo. Marca **Adjuntar archivos CSV (vista previa)** si además deben recibir [archivos CSV](#csv-files).
7. Elige **Crear informe** y después **Enviarme una prueba** en el menú del informe para verlo tal como quedará. La prueba te llega solo a ti, como máximo cinco veces por hora.

<GuideShot id="board-report-new" alt="El panel para crear un informe, ya rellenado: el nombre Lobby climate, monthly, el ID que se obtiene de él, el panel Lobby climate, la repetición semanal, la hora 7:00, el lunes como día de la semana, una zona horaria, un período cubierto de 7 días y el canal de correo Facilities mail. Debajo están la dirección del destinatario, una nota de que todas las personas de la lista reciben el mismo informe y el botón para crearlo." />

:::warning Los destinatarios ven lo que tú puedes ver
El informe se lee con **tus** permisos en el momento del envío, y todas las personas de la lista reciben el mismo correo. No añadas a nadie que no deba ver esas lecturas.
:::

Un destinatario recibe el informe solo mientras sea un miembro habilitado que pueda ver todo el inquilino. La prueba te dice quién de la lista no recibiría nada.

## Archivos CSV {#csv-files}

Marca **Adjuntar archivos CSV (vista previa)** en un informe para que cada envío, y cada prueba, lleve las cifras en archivos que puedes abrir en una hoja de cálculo. La casilla no está marcada si no la marcas tú. La lista muestra **Archivos CSV** junto a la programación de un informe que la tiene activada.

Un archivo CSV contiene **un valor por intervalo de tiempo, no cada lectura**: de cada intervalo, el valor mínimo (`min`), medio (`mean`) y máximo (`max`), y cuántas lecturas hubo (`count`). El intervalo es de 15 minutos para un periodo de 1 día, de 2 horas para 7 días y de 6 horas para 31 días. El primer y el último intervalo se recortan al periodo que abarca el informe.

**Todos los destinatarios reciben los mismos archivos**, leídos con los permisos del propietario, como el resto del correo.

Hay un archivo por cada widget que tiene cifras, con un nombre como `widget-003-2027-01-01.csv`: la posición del widget en el panel y el último día del periodo en la zona horaria del informe. El archivo está en UTF-8, separado por comas, y las horas indican su desfase. El texto que una hoja de cálculo podría ejecutar como fórmula empieza con un apóstrofo. Las primeras filas son así:

```text
widget,device,measurement,unit,start,end,min,mean,max,count
Lobby temperature,lobby-1,temperature,°C,2027-01-01T00:00:00-06:00,2027-01-01T02:00:00-06:00,20.5,21.25,22,24
Lobby temperature,lobby-1,temperature,°C,2027-01-01T02:00:00-06:00,2027-01-01T04:00:00-06:00,20,20.75,21.5,24
```

Lo que los archivos no incluyen:

- cada lectura por separado, ni las mediciones que contienen texto;
- los widgets que el correo deja fuera, ni las vistas de detalle del panel;
- los widgets sin cifras en el periodo.

Los archivos se adjuntan todos o ninguno. No se adjunta ninguno, y el correo explica por qué, cuando no hay cifras en el periodo o cuando superarían uno de estos límites: 20 archivos, 10 000 filas en total, 1 MiB por archivo, 2 MiB entre todos, o 10 MiB para el correo completo. El correo y el PDF se envían igualmente.

Cada vez que guardas se mantiene la casilla como la ves, así que cambiar los destinatarios no desactiva los archivos. Al marcarla se aplica a los envíos posteriores a ese guardado. Durante una actualización la opción puede faltar un rato, y guardar un informe entonces desactiva los archivos.

## Cambiar, pausar o eliminar un informe {#change}

Elige el nombre del informe para cambiarlo. Al guardarlo pasas a ser su propietario, así que si guardas el informe de un compañero, este muestra a partir de entonces lo que *tú* puedes ver.

**Pausar para todos** detiene el informe hasta que se guarde de nuevo, y **Eliminar** lo borra junto con su historial. Puedes hacer ambas cosas con tus propios informes incluso después de perder `report:write`. Para el informe de otra persona necesitas `member:write` y `report:write`.

## Dejar de recibir un informe {#stop}

Elige **Dejar de enviármelo** en el menú del informe. Los demás lo siguen recibiendo. Solo tú puedes deshacerlo, con **Volver a enviármelo**: el propietario no puede, ni siquiera quitándote de la lista y añadiéndote de nuevo.

## Guardarlo de nuevo cuando se pida {#renew}

Un informe funciona con el permiso de su propietario, que dura 180 días desde la última vez que se guardó. En los últimos 14 días la lista muestra **Guardar de nuevo antes del** con la fecha. Abre el informe y guárdalo para renovar el permiso. Si ha terminado, no se envía nada hasta que lo hagas.

## Por qué alguien no lo recibió {#history}

Si eres el propietario del informe o tienes tanto `member:write` como `report:write`, puedes elegir **Historial** en el menú del informe. Muestra los envíos de los últimos 90 días, qué ocurrió con cada uno y una línea por destinatario. Tras una interrupción se añaden los envíos que no se hicieron, como máximo los de los últimos 31 días, y solo el más reciente tiene líneas de destinatarios.

| Estado | Qué ocurrió |
| --- | --- |
| **Enviado** | El servidor de correo aceptó el mensaje. Si rebota después, el rebote llega a la dirección From del canal. |
| **Enviado en parte** | Algunas personas no lo recibieron por un fallo. Las líneas dicen quién y por qué. |
| **Fallido** | Fallaron cuatro intentos en aproximadamente una hora. |
| **Sin confirmar** | La conexión con el servidor de correo terminó antes de que respondiera. El correo puede haber llegado, así que no se vuelve a enviar. |
| **No enviado** | No había que enviarlo a esa persona, o a nadie. Se indica el motivo si tu rol puede verlo. |
| **Omitido por retraso** | El informe no se pudo enviar en las 12 horas siguientes a su hora, por ejemplo durante una interrupción. |

## Relacionado {#related}

- [Paneles](./dashboards.md): crear un panel y publicarlo.
- [Miembros, roles y usuarios de cliente](./members-roles-and-customer-users.md): dar `report:write` a un rol.
- [Configurar canales de notificación](../guides/notification-channels.md): el canal SMTP por el que se envía un informe.

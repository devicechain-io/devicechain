---
sidebar_position: 6
title: Cómo obtener ayuda
---

# Cómo obtener ayuda

DeviceChain se desarrolla de forma abierta. Si algo no funcionó, o
una página no te dijo lo que necesitabas, cuéntanoslo. Un informe temprano e incompleto vale más
que uno pulido y tardío, porque la hoja de ruta y esta documentación cambian en respuesta a lo que la gente
se encuentra.

Para incidentes operativos, empieza por [Solución de problemas y operaciones habituales](./deployment/troubleshooting.md)
para encontrar las comprobaciones y el procedimiento de recuperación según el síntoma.

## Adónde acudir

| Lo que tienes | Adónde va |
| --- | --- |
| Una pregunta, o algo que te resultó confuso | [Discusiones](https://github.com/devicechain-io/devicechain/discussions) |
| Una idea o solicitud de funcionalidad | [Discusiones → Ideas](https://github.com/devicechain-io/devicechain/discussions/categories/ideas) |
| Algo no funciona | [Abre una incidencia](https://github.com/devicechain-io/devicechain/issues/new/choose) |
| Una vulnerabilidad de seguridad | [Infórmala en privado en GitHub](https://github.com/devicechain-io/devicechain/security/advisories/new), o escribe a **admin@devicechain.io** si no puedes usar GitHub. Por favor, no la publiques |

No necesitas estar seguro de que es un error para comentarlo. Si no pudiste saber si el
comportamiento que viste era el previsto, esa ambigüedad ya merece reportarse.

## Cómo redactar una buena incidencia

Los formularios de incidencia piden lo que, de otro modo, tendríamos que volver a solicitarte. Dos
respuestas son las que más tiempo ahorran:

- **Qué versión.** Ejecuta `dcctl version`, o indica la etiqueta del chart o de la imagen que
  instalaste.
- **Dónde se detuvo.** No la historia completa: el último paso que funcionó y el primero que no.
  Si los datos nunca llegan, indica si el dispositivo se conectó, si se registraron eventos y si la
  consola mostró algo, en ese orden.

En los problemas de instalación, el entorno importa más de lo habitual. La puesta en marcha es la
parte que menos podemos reproducir, porque solo tenemos nuestras propias máquinas. Incluye:

- tu distribución y versión de Kubernetes
- el sistema operativo y la arquitectura de CPU del host
- la salida de `kubectl get pods -A`

`dcctl preflight` detecta por sí solo muchos problemas de entorno. Pega su salida incluso cuando no
reporte fallos.

:::caution Oculta los datos sensibles antes de pegarlos
Los registros y la salida de los comandos pueden contener tokens, cadenas de conexión y nombres de
host internos. Las incidencias y las discusiones son públicas.
:::

## Telemetría que falta: tres causas comunes {#things-that-silently-swallow-data}

Si falta telemetría, estas tres causas explican la mayoría de los informes. Descartarlas primero
suele ser más rápido que esperar una respuesta.

- **El token del dispositivo no está registrado, o su credencial es rechazada.** Que el dispositivo
  esté sin asignar *no* es el problema: los eventos de un dispositivo sin asignar se almacenan y se
  proyectan, solo que no llevan ningún cliente, área o activo al que atribuirse. El problema es un
  token que la plataforma no conoce o una credencial que rechaza. MQTT puede rechazar la conexión.
  HTTP puede devolver `401` de inmediato. Si la comprobación no es concluyente, HTTP puede devolver
  `202` y device-management aún puede rechazar el evento después. Revisa sus registros y el
  flujo `failed-events` tras los reintentos.
- **La medición no está en el perfil, y su valor no es un número.** La plataforma trata las mediciones sin declarar como números:
  - Una medición sin declarar con valor numérico se almacena tal cual, sin ninguna advertencia.
    Las excepciones son `NaN`, `Inf` y cualquier valor de magnitud igual o superior a
    1.000.000.000.000, que el almacén no puede guardar: se descarta solo esa entrada, con una
    advertencia en los registros de device-management.
  - Una medición sin declarar con valor no numérico se descarta —solo esa entrada— con una
    advertencia en los registros de device-management. Esto incluye un valor de texto como `"ok"` y
    un booleano escrito como `true` o `false`: la conversión de `true` a 1 y de `false` a 0 se aplica
    solo a una métrica declarada con el tipo de dato booleano. Las demás lecturas del mismo mensaje se
    almacenan y el dispositivo recibe la confirmación habitual, de modo que quien envía no ve el
    descarte. Cada entrada descartada se cuenta en `devicechain_devicemanagement_resolve_measurement_dropped_total`, por motivo; la
    advertencia indica el tenant, el dispositivo, la métrica y el motivo. Cada proceso avisa una vez por combinación mientras la tenga en caché.

    El mismo dato aparece en la página del dispositivo en la consola: cuando un dispositivo pierde
    claves, un aviso sobre las pestañas indica cuántas. En Conectividad puedes ver la clave,
    el motivo, hasta 64 bytes del último valor descartado, el número de descartes y la hora del último.
    También puedes consultar `droppedMeasurements` en el endpoint GraphQL de device-state.
    La lista guarda hasta 32 pares de clave y motivo por dispositivo. Puedes verla si tienes acceso a las últimas lecturas del dispositivo.
  - Si el valor no cumple el tipo declarado, el evento completo pasa a la cola de mensajes no entregados.
    Para las métricas numéricas, esto incluye `NaN`, el infinito y los valores de magnitud igual o
    superior a 1.000.000.000.000. Si una cadena `STRING` supera los 4096 bytes o contiene un byte NUL,
    solo se descarta esa medición.

  Declarar la métrica en el perfil como `BOOLEAN` resuelve el booleano. Un texto como `"ok"` solo
  se almacena cuando la clave está declarada como métrica `STRING` en el perfil; el texto no declarado
  se descarta. Si declaras la métrica como numérica, un valor fuera de rango hace que se rechace
  todo el evento. Una métrica `STRING` puede guardar las mismas cifras como texto.
- **Estás consultando un inquilino distinto** de aquel al que reporta el dispositivo.

## Qué esperar

DeviceChain lo mantiene un equipo pequeño, así que una respuesta puede tardar unos días. Una
incidencia que pasa un tiempo sin respuesta no ha sido ignorada. Los informes que incluyen una
versión y un punto de detención claro se resuelven antes, porque nadie necesita una ida y vuelta
antes de empezar a revisarlos.

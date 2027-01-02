---
title: Gobernanza y cuotas
---

# Gobernanza y cuotas

DeviceChain ejecuta [un único conjunto compartido de servicios para todos los inquilinos](./multi-tenancy.md). El aislamiento de inquilinos en esa instancia compartida trata sobre la **corrección**: un inquilino nunca puede ver los datos de otro. La gobernanza trata sobre la **equidad**. Las cuotas por inquilino impiden que la ráfaga, la tormenta de reconexiones o la regla mal configurada de un inquilino agoten la capacidad que comparten todos. Aislar los datos sin repartir los recursos con equidad seguiría permitiendo que una flota degradara a todos los demás, y la gobernanza cierra esa brecha.

Los límites se aplican en los bordes, antes de que el tráfico llegue a la infraestructura compartida:

- **Ingesta.** Todos los transportes de dispositivo (HTTP, MQTT, LwM2M y Sparkplug) aplican un límite de tasa por inquilino **contado en lecturas**, un valor almacenado cada una, antes de publicar el tráfico de dispositivos en el pipeline interno. En HTTP, MQTT y LwM2M cada mensaje también cuenta una vez antes de decodificarlo, con el mismo límite numérico. El exceso de un inquilino que supera el límite se descarta en la puerta de entrada en lugar de acumularse en el stream compartido. Consulta [qué permite el valor por defecto](#ingest-default).
- **Egreso.** El volumen saliente de las [acciones](./outbound-connectors.md#governance) tiene un límite de tasa por inquilino en ambos extremos del salto. Los comandos que envía una regla tienen un presupuesto separado del mismo tamaño que el de las llamadas a conectores en el motor de detección, con la misma configuración de salida y los mismos límites propios del inquilino. Agotar un presupuesto deja disponible el otro. El motor de detección descarta las emisiones que exceden el presupuesto antes del despacho, y el servicio outbound-connectors admite tráfico hacia los destinos dentro de un presupuesto acotado. Ambos extremos miden una acción según el momento en que llegó a la plataforma la telemetría que la desencadenó, de modo que las acciones acumuladas que se procesan tras un reinicio se contabilizan según la hora de llegada de la telemetría que las desencadenó.
- **Inferencia de IA.** El servicio de IA opcional aplica un límite de tasa por inquilino, para que las sesiones de autoría de un inquilino no puedan monopolizar la vía de inferencia compartida. Puedes observar el gasto de inferencia: los tokens de entrada y salida que reporta el proveedor se contabilizan como métricas de toda la instancia que un operador puede vigilar y sobre las que puede alertar. El gasto no se registra por inquilino y no se aplica ningún presupuesto sobre él. El techo de tasa es lo único que acota a un inquilino aquí.
- **Comandos no entregados.** Un techo por inquilino limita cuántos comandos pueden estar esperando a salir a la vez, y se aplica al encolar el comando. Este **rechaza** en lugar de descartar. Los límites de ingesta y de salida descartan el exceso de tráfico de un inquilino (una solicitud de IA que supera su límite recibe en cambio un error visible y reintentable, `INFERENCE_RATE_LIMITED`, porque hay una persona esperando); este devuelve un rechazo que quien llama puede ver y reintentar, porque un comando es una actuación física y descartarlo en silencio no es una opción. Consulta [cuánta acumulación puede retener un inquilino](./commands.md#held-command-ceiling).

Todos los puntos de aplicación resuelven los límites a través de una única biblioteca de gobernanza compartida en el núcleo de la plataforma, un único obtenedor y resolutor de límites por inquilino. Así, cada dimensión responde de la misma manera a la pregunta "¿qué se le permite a este inquilino?".

## La regla de seguridad ante fallos

Esta es la propiedad de seguridad de la que depende el resto de la gobernanza:

> Si falta la tasa o la ráfaga, o si vale cero, se aplica el **valor predeterminado de la plataforma**. Nunca significa que no haya límite.

Los límites de cantidad tienen sus propias reglas. Un nivel puede fijar en cero las integraciones de entrada por inquilino, las métricas calculadas por perfil de dispositivo o las reglas de detección activas por inquilino. Cero significa que no se permite ninguna. Es un ajuste deliberado, no «sin límite». El [alcance de datos del inquilino](./multi-tenancy.md#isolation) rechaza las consultas cuando falta el inquilino.

### Antes de conocer el techo de un inquilino {#unresolved-ceilings}

Un servicio obtiene los techos de un inquilino del plano de control y los guarda en caché. Hasta que los ha leído, mide a ese inquilino con su **valor por defecto de la plataforma**. Eso ocurre la primera vez que ve a un inquilino después de arrancar, y mientras el plano de control no sea alcanzable. El valor por defecto sigue siendo un techo, nunca ilimitado. Pero para un inquilino cuyo nivel fija uno más bajo, admite más de lo que el nivel permite hasta que la lectura tiene éxito. Un inquilino cuyos techos ya se leyeron conserva sus últimos valores conocidos durante una caída.

Cada servicio que aplica límites cuenta el tráfico que admitió de esta forma en `devicechain_<service>_governance_unresolved_admissions_total`, etiquetado por dimensión y causa:

- `unreachable`: no se pudo consultar al plano de control;
- `unknown-tenant`: respondió que no existe tal inquilino;
- `pending`: todavía no hay respuesta.

La alerta `TenantsMeteredAtPlatformDefault` se dispara si durante 15 minutos el aumento de `unreachable` en los 10 minutos anteriores se mantiene por encima de cero. Los aumentos intermitentes pueden activarla.

### Nombres de inquilino que no se pueden confirmar {#unconfirmed-tenants}

En el endpoint HTTP habitual (`/events`), el servicio descuenta las lecturas de la cuota del inquilino indicado en la ruta antes de comprobar la credencial del cuerpo. La ruta opcional `/devices/{token}/uplink` comprueba la credencial de las cabeceras antes de descontar las lecturas. La ingesta HTTP tiene una asignación propia para cada inquilino, separada de la que consume el tráfico MQTT, NATS y de presencia del broker de ese inquilino. Las peticiones HTTP que nombran a un inquilino no pueden agotar el tráfico de sus dispositivos.

Aun así, cualquiera que pueda acceder al endpoint HTTP habitual (`/events`) y conozca el nombre de un inquilino puede agotar la asignación HTTP de ese inquilino, porque la credencial del dispositivo solo se comprueba después de admitir la petición. La asignación se cuenta en lecturas, y las lecturas de una petición se contabilizan antes de comprobar su credencial, así que bastan pocas peticiones: con el valor por defecto de la plataforma, unas cuatro peticiones por segundo de 256 lecturas cada una son suficientes. Dentro de la asignación HTTP, un nombre de inquilino obtiene una asignación propia solo si el plano de control lo ha confirmado, o de un conjunto fijo de 1024. Pasado ese conjunto, todos esos nombres comparten una única asignación con el valor por defecto de la plataforma, y se dispara la alerta `RateLimiterOverflowInUse`.

Los nombres de inquilino sin confirmar en HTTP pueden usar hasta 1024 depósitos individuales más uno compartido para los nombres que excedan ese límite. Cada depósito tiene la cuota predeterminada de la plataforma.

El tráfico MQTT, NATS y LwM2M procede de un origen autenticado o en el que el operador decidió confiar, y siempre obtiene su propia asignación:

- el broker de la plataforma autentica cada dispositivo;
- LwM2M comprueba la clave del dispositivo;
- un origen de broker MQTT externo es de confianza porque el operador lo configuró.

## Dónde viven los límites

Los límites de gobernanza son configuración del operador y del inquilino, no entrada del cliente:

- Se declaran en el **registro del plano de control** del inquilino y se editan a través de la consola de administración y la API del plano de control.
- **Nunca son un claim del token.** El JWT de quien llama identifica al inquilino, y luego el servicio que aplica el límite resuelve los límites de ese inquilino desde la configuración. Nada que envíe un cliente (encabezados, claims, payloads) puede elevar su propio techo.

## Los niveles suministran los techos

Los techos de gobernanza de un inquilino provienen de su **[nivel (tier)](./tenant-tiers.md)**, la entidad de empaquetado definida por el operador que responde "¿qué tipo de cliente es este?". El nivel es donde un operador empaqueta el *cuánto*: los techos por defecto que hereda una clase de inquilinos. La resolución sigue una cascada de tres niveles:

**anulación por inquilino → configuración del nivel → valor por defecto de la plataforma**

Las anulaciones por inquilino son excepciones auditadas, no el mecanismo principal. El nivel lleva la respuesta empaquetada, y el valor por defecto de la plataforma es el piso que garantiza la regla de seguridad ante fallos.

La misma cascada gobierna el derecho de uso de modelos de IA: una asignación de modelo por inquilino y, después, el modelo que el nivel del inquilino marca como su valor por defecto. Así, "¿en qué nivel está este inquilino?" responde una misma pregunta coherente en gobernanza y en IA. El branding del inquilino también sigue una cascada, pero sin escalón de nivel: la anulación del inquilino, luego la configuración de sistema `branding.default` del operador y, por último, el valor por defecto de fábrica.

## ¿Qué techos se aplican por réplica? {#per-replica}

Cada réplica de `event-sources` y de `outbound-connectors` mide el tráfico por separado. Dos réplicas que se reparten el tráfico de un inquilino pueden admitir hasta el doble de su techo, incluso durante una actualización progresiva. El perfil predeterminado ejecuta una réplica de `event-sources` y omite `outbound-connectors` y `ai-inference`.

Añadir réplicas no aumenta estos límites:

- todas las réplicas de `ai-inference` comparten un único límite de tasa por inquilino;
- el techo de comandos no entregados es un recuento que se lleva en la base de datos;
- el recuento de integraciones de entrada también sale de la base de datos, bajo un bloqueo por inquilino, de modo que se respeta en todas las réplicas;
- solo la réplica que detecta descuenta la acción de la cuota de salida del motor de detección.

Al fijar los techos que se aplican por réplica, ten en cuenta cuántas réplicas ejecutas.

### Cuándo la ingesta puede admitir a un inquilino por encima de su techo {#ingest-above-ceiling}

Las asignaciones siguientes describen la medición `legacy` predeterminada. Para conocer la opción `lagCredit`, su asignación compartida para tráfico reciente y sus límites, consulta [Ingest metering](../deployment/tuning-an-instance.md#ingest-metering).

Dentro de una réplica de `event-sources`, el techo de ingesta de un inquilino se aplica por separado a cada una de cuatro asignaciones, no al inquilino en su conjunto:

- **Tráfico en vivo**: lo que los dispositivos del inquilino envían ahora por MQTT y NATS, incluida la presencia del broker.
- **Atraso (backlog)**: mensajes que el broker de la plataforma guardó mientras `event-sources` estaba caído o retrasado, medidos según cuándo se enviaron a medida que se drenan. Un mensaje cuenta como atraso cuando lleva más retraso que el tiempo que cubre la ráfaga del inquilino (la ráfaga dividida por la tasa: 2 segundos por defecto, y nunca más de 5 segundos), de modo que una parada breve de la plataforma se mide en la línea de tiempo en la que los dispositivos enviaron, y un inquilino que envía dentro de su techo no pierde nada por ella. Un inquilino que drena un atraso tras una caída mientras también envía en vivo puede ser admitido hasta al doble de su techo hasta que el drenaje se pone al día.
- **Ingesta HTTP**: se mide por separado, así que un inquilino que envía por HTTP y por MQTT a la vez puede ser admitido hasta su techo en cada uno.
- **Integraciones de entrada**: el tráfico de las [integraciones](../guides/inbound-integrations.md#limits) (un servidor de red LoRaWAN o un webhook) tiene una asignación propia, así que nunca gasta lo que gasta el tráfico MQTT del inquilino. Un arreglo de N uplinks consume N unidades de la cuota. Por encima de esta asignación, la ruta responde `202` y descarta el mensaje, en lugar de `429`.

Dentro de `event-sources`, un inquilino puede ser admitido por tanto hasta cuatro veces su techo en cada réplica, multiplicado por el número de réplicas como se indica arriba. LwM2M y Sparkplug miden cada uno al inquilino con una asignación propia, así que con ambos en marcha el peor caso es seis veces su techo.

### Qué permite el valor por defecto {#ingest-default}

El valor por defecto de la plataforma es de 1000 lecturas por segundo por inquilino, con una ráfaga de 2000. Una lectura es un valor almacenado: una clave de una entrada de medición, una ubicación o una alerta. Un mensaje que lleva 256 lecturas cuesta 256.

Se midió que una instalación de alta disponibilidad por defecto, en un clúster de tres nodos de base de datos dedicados de 4 vCPU/16 GB y tres nodos de servicios de 4 vCPU/8 GB, con una réplica de `event-sources`, almacenaba 6000 lecturas por segundo durante 10 minutos, con `event-management` en dos pods. Con el valor por defecto, los dispositivos de un solo inquilino se admiten como máximo a seis veces 1000, es decir, 6000 lecturas por segundo, incluso con un atraso vaciándose, integraciones enviando y ambos servicios de borde en marcha, que es la tasa que esa instalación almacenó en la medición, sin margen. Sin atraso ni servicios de borde son 3000.

No es una garantía en todas las configuraciones:

- Un clúster más pequeño almacena menos. Baja ahí el valor por defecto.
- Más de una réplica de `event-sources`, y una actualización progresiva mientras corren a la vez el pod antiguo y el nuevo, multiplican el límite.
- Un inquilino cuyo nivel eleva su techo puede enviar más.
- Varios inquilinos juntos sí pueden superar lo que almacena la instalación. Cuando lo hacen, la compuerta de contrapresión compartida rechaza a todos.
- La ingesta HTTP nombra a su inquilino antes de comprobar ninguna credencial, así que un remitente puede publicar con nombres que no son inquilinos. Cada uno de esos nombres se mide con el valor por defecto de la plataforma por sí mismo, y muchos juntos aún pueden cerrar la compuerta.

### La parte de un dispositivo en el límite {#device-share}

En el broker MQTT y NATS de la plataforma, cada dispositivo queda además sujeto a una parte del límite de su inquilino, de modo que un dispositivo que envía mucho más rápido que los demás no puede agotar toda la asignación y dejar que se descarte el tráfico de los otros dispositivos del inquilino. Por defecto, un dispositivo puede usar la mitad del límite de su inquilino (500 lecturas por segundo, con una ráfaga de 1000, con el valor por defecto de la plataforma). El tráfico que supera la parte de un dispositivo se descarta y se cuenta solo contra ese dispositivo; el resto de los dispositivos del inquilino conserva la otra mitad. Un dispositivo que envía dentro de su parte se mide exactamente igual que antes.

- La parte se aplica a los mensajes antes de decodificarlos y a las lecturas que contienen. Un único mensaje de un dispositivo siempre cabe en su parte cuando ha estado inactivo, por pequeña que sea la parte.
- Se mide según el momento en que el broker almacenó cada mensaje, como el propio límite del inquilino, por lo que un atraso que un dispositivo envió dentro de su parte se admite por completo cuando se vacía.
- Cada dispositivo hijo detrás de una pasarela tiene su propia parte, contada para esa pasarela. Una réplica sigue hasta 10.000 hijos de una misma pasarela a la vez; por encima de esa cifra, los demás hijos de la pasarela se miden juntos en una única parte compartida.
- Configura `ingestRateLimit.deviceShare` en la configuración de `event-sources` para cambiar la fracción: cualquier valor mayor que 0 y hasta 1. `1` permite que un solo dispositivo use todo el límite de su inquilino, como antes de que existiera esta parte. Cualquier otro valor detiene el servicio al arrancar.
- Los mensajes descartados por la parte de un dispositivo se cuentan en `total_msg_device_share_limited`, por etapa (`message` o `reading`). La métrica no nombra el dispositivo; el servicio registra en el log el dispositivo descartado, como mucho una vez cada 10 segundos. Una sola réplica sigue hasta 100.000 dispositivos que consumen su parte a la vez. Más allá de eso, un dispositivo adicional se mide solo contra el límite de su inquilino, y cada uno de esos mensajes se cuenta en `total_device_share_untracked`.

## Observar la gobernanza {#seeing-it-work}

El volumen descartado se expone como una métrica operativa. Un operador ve a un inquilino que ha alcanzado un techo, o una regla que ha empezado a emitir en exceso, antes de que se convierta en un ticket de soporte. La gobernanza está pensada para mostrarse como presión observable, no como pérdida silenciosa.

:::note Estado
**Aplicado hoy:** limitación de tasa de ingesta por inquilino (event-sources), gobernanza de egreso en ambos extremos del salto de la acción (event-processing y outbound-connectors), limitación de tasa de inferencia de IA por inquilino con observabilidad del gasto, el techo de comandos no entregados por inquilino (command-delivery) y la tasa por inquilino de [autorregistros de dispositivos](../guides/device-self-registration.md#operating) (device-management; por defecto una ráfaga de 500 y 20 registros por segundo, fijada mediante el nivel o una anulación del inquilino como `provisioningBurst` y `provisioningRegistrationsPerSecond`). Todos siguen la regla de seguridad ante fallos descrita arriba.

**Planeado bajo el mismo modelo:** gobernanza de API/consultas por inquilino, límites de stream por inquilino en el bus interno y un techo de expansión (fan-out) de relaciones.
:::

## Relacionado

- **[Multitenencia](./multi-tenancy.md)**: la mitad de la corrección, un aislamiento de datos que rechaza las consultas sin alcance en la misma instancia compartida.
- **[Conectores salientes](./outbound-connectors.md#governance)**: cómo se aplica la gobernanza de egreso a los webhooks y las publicaciones a brokers.
- **[Niveles de inquilino](./tenant-tiers.md)**: la entidad de empaquetado que suministra los techos por defecto de un inquilino.

:::tip Pruébalo

**Tu primer dispositivo en unos 30 minutos.** Instala DeviceChain en local, conecta un dispositivo simulado y observa cómo llega su telemetría. [Empezar el inicio rápido →](../quickstart/first-device.md)

:::

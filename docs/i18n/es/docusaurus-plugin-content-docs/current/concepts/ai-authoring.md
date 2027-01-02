---
title: Autoría Asistida por IA
---

# Autoría Asistida por IA

En DeviceChain puedes crear una regla de detección de tres maneras: un **formulario** tipado, un **lienzo de automatización** visual y, con el servicio de IA habilitado, una puerta **"Describir"** en lenguaje sencillo. Con la puerta Describir escribes *"levanta una alarma alta cuando la temperatura de un congelador se mantenga por encima de -15°C durante más de diez minutos"*, y la plataforma redacta una regla. El borrador se abre en el formulario de reglas, donde lo revisas y ajustas, y luego lo guardas en el borrador del perfil de dispositivo. Como cualquier regla, empieza a ejecutarse solo cuando publicas el perfil.

Las tres puertas convergen en el **mismo esquema de reglas estructurado** y pasan por el **mismo compilador**. La IA es una puerta de entrada más hacia un único backend determinista. Nunca es un segundo motor, y nunca forma parte de la ruta de eventos en vivo.

:::note Estado
**Disponible hoy:** un servicio `ai-inference` opcional (en el perfil de despliegue `full`); un registro de **proveedores de IA** registrados por el operador con manejadores de clave de solo escritura; la puerta **"Describir"** en lenguaje natural en la superficie de autoría de reglas del perfil de dispositivo, respaldada por la mutación `draftDetectionRuleFromText`; consentimiento de aceptación por inquilino; y limitación de tasa de IA por inquilino con métricas de gasto. Un [asistente](#assistant) de solo lectura que responde preguntas en la consola está en vista previa y desactivado por defecto.

**Planeado:** un **presupuesto de gasto** de IA duradero por inquilino (un tope de costo estricto — la limitación de tasa y la observabilidad del gasto ya están disponibles hoy). Este repositorio es la fuente de verdad de lo que actualmente se construye.
:::

La mutación `draftDetectionRuleFromText` llama al servicio de IA y ejecuta un ciclo acotado de compilación y reparación. Reside en la API que posee el **compilador** de reglas, no en la que las almacena, porque redactar un borrador es una operación de tiempo de compilación. El borrador que devuelve lo guardas después por la API ordinaria de creación de reglas.

## Cómo se verifica una regla redactada {#ai-proposes-the-compiler-disposes}

Cada superficie de autoría produce una regla candidata. Después, el **compilador CEL** la analiza, verifica sus tipos y le aplica límites de costo. La consola hace esa comprobación mientras redactas, y la plataforma la repite al publicar el perfil: una regla mal formada, con tipos incorrectos o que supere el tope de costo de la plataforma es **rechazada al publicar, antes de llegar a ejecutarse**. La puerta de IA no es la excepción: el modelo propone una candidata, y el compilador la acepta o la rechaza exactamente igual que una regla dibujada a mano en el lienzo.

Este es el **límite de determinismo**, y es una línea firme:

- La IA (y el lienzo) se sitúan **únicamente** en el lado de la autoría. Te ayudan a escribir una regla.
- Lo que se ejecuta es la **regla compilada** — CEL determinista sobre el motor de streaming con clave. Por construcción, produce los mismos disparos cuando se reprocesan los eventos ([replay-correct](./event-processing.md)).
- **Ni el modelo ni el lienzo se sitúan jamás en la ruta de detección replay-correct.** Un reinicio vuelve a derivar disparos idénticos a partir de la regla compilada; el modelo que ayudó a redactarla no está en ningún punto de ese ciclo.
- **Una salvedad se aplica a lo anterior:** una regla cuyo umbral lee un **atributo de dispositivo** se evalúa con el valor *actual* del atributo al reprocesar, así que un reprocesamiento puede perder un disparo o añadir uno. Las reglas con umbral fijo no se ven afectadas. Ve [qué cuesta un reinicio](../deployment/detection-engine.md#what-a-restart-costs).

Cuando usas la puerta Describir, el servicio ejecuta un **ciclo acotado de compilación y reparación**. Redacta una candidata y la compila. Si el compilador la rechaza, el servicio le devuelve el error para un número limitado de intentos de reparación. Lo que recibes es una candidata que ya compila. Tú sigues revisándola en el formulario y guardándola en el borrador del perfil por tu cuenta, y solo se ejecuta cuando publicas el perfil; nada queda activado en tu nombre.

## Proveedores de IA {#ai-providers-are-operator-configuration}

La IA es configuración **registrada por el operador, con alcance de instancia**, no algo que aporte un inquilino. Un operador registra uno o más **proveedores de IA** en el plano de administración (`/admin/ai-providers`), cada uno con un tipo, un endpoint, un modelo y una **clave de API**.

La clave de API es un **manejador de secreto de solo escritura** ([almacén de secretos](./architecture.md)). Se sella al escribirla, se resuelve internamente en el servidor en el momento de la inferencia y **nunca se devuelve**. El lado de lectura de un proveedor solo expone si hay una clave configurada (`hasSecret`), nunca su valor. La vista de detalle del proveedor tiene las pestañas **Básico / Conexión / Prueba**, y una acción de **Prueba** verifica la conectividad sin exponer la clave.

El uso de modelos externos requiere **aceptación por inquilino**, y ante la duda se rechaza en lugar de recurrir a una alternativa. Un inquilino debe dar su consentimiento antes de que se ejecute cualquier inferencia externa en su nombre. Cualquier vacío en la cadena — sin consentimiento, sin proveedor, un proveedor deshabilitado o sin clave — se resuelve en "sin inferencia", nunca en un respaldo silencioso.

## Derecho de uso de modelos por nivel {#ai-is-a-tiered-entitlement}

El [**nivel de inquilino (tenant tier)**](./tenant-tiers.md) determina qué modelo ejecuta realmente un inquilino, y las reglas son deliberadamente estrictas:

- Un operador concede proveedores/modelos a **niveles** y (opcionalmente) a inquilinos individuales.
- El modelo en uso para una capacidad dada es una **asignación `(inquilino, función) → modelo`** que recae en el **valor predeterminado del nivel**.
- En **Empaquetado de IA**, el operador puede elegir un modelo predeterminado para el nivel o seleccionar **Sin predeterminado**. El modelo predeterminado solo se usa si el inquilino no tiene una asignación para esa función y el modelo figura en el menú del inquilino.
- Una asignación que apunta **fuera** del menú vigente se resuelve en **NINGUNO**, nunca en una sustitución silenciosa.

Los usuarios **no** eligen un modelo por tarea. La elección de modelo es configuración del operador, establecida una vez por función en la configuración del inquilino, no un parámetro de ninguna solicitud. Hay tres funciones de IA: la **redacción de reglas**; la **redacción de soluciones** (vista previa), que rellena [Configurar una solución](../user-guide/setting-up-a-solution.md#describe) a partir de una descripción; y el [**asistente**](#assistant) (vista previa). Un inquilino sin asignación para una función usa la predeterminada de su nivel. El mecanismo se generaliza a futuras funciones sin cambiar el contrato.

## En la consola {#where-it-lives-in-the-console}

- **Puerta Describir** — en la superficie de autoría de reglas de detección del perfil de dispositivo, junto al constructor de formularios y el lienzo de automatización. Se ofrece al **crear** una regla nueva; una regla existente la editas en el formulario o en el lienzo. Escribe una descripción, revisa la regla redactada en el formulario y guárdala en el borrador del perfil. Se ejecuta cuando publicas el perfil.
- **Asistente** (vista previa) — el botón **Asistente** de la barra superior, una vez [activado](#assistant).
- **Proveedores de IA** — `/admin/ai-providers` (plano de administración): registra proveedores, configura claves y prueba la conectividad.
- **Empaquetado de IA** — la matriz de concesiones entre niveles que define qué modelos puede usar cada nivel.
- **Modelo por inquilino** — se configura en la página de detalle del inquilino, por función, a partir del menú derivado del nivel.

## El asistente (vista previa) {#assistant}

El asistente responde preguntas sobre tu inquilino en un panel lateral de la consola, como *"¿qué alarmas están activas?"* o *"¿cómo está el dispositivo pump-1?"*. No cambia nada. Si un operador lo permite, puedes [proponer reconocer una alarma](#assistant-propose) desde una respuesta, y otra persona decide.

**Qué puede consultar:** un dispositivo con su conexión, sus últimas lecturas y sus alarmas activas; dispositivos por una parte del nombre o del ID, o por tipo; alarmas activas; y reglas de detección tal como están en borrador. Todavía no puede responder a "¿qué dispositivos están desconectados?", y no tiene historial, tendencias ni consejos. Cada pregunta es independiente.

**Qué sale del inquilino:** el proveedor del modelo recibe tu pregunta, incluido todo lo que escribas en ella, además del idioma de la consola e instrucciones fijas. Solo elige qué consultar; lo que la plataforma lee después con tus propios permisos nunca se le envía.

**Cómo leer una respuesta:**

- **Desconocido.** significa que algo no se pudo leer, porque te falta el permiso o un servicio no respondió. Nunca significa "ninguno".
- Un icono junto a un texto indica **Puede venir de un dispositivo** o **De la configuración del inquilino**. Ese texto se muestra sin formato, y nada de su contenido se convierte en enlace.
- Una respuesta no dice si se avisó a alguien de una alarma ni si una regla se está ejecutando.

**Para activarlo** hace falta todo esto:

1. El servicio opcional `ai-inference` está desplegado, y un operador configura `consoleAssistantPreview.enabled` en la instancia.
2. El inquilino tiene un modelo utilizable para el asistente, que puede ser el predeterminado de su nivel, y un operador ha activado la IA externa para el inquilino.
3. Un administrador del inquilino con `ai:assistant-policy` activa **Los miembros pueden usar el asistente** en **Acceso → Seguridad de inicio de sesión**.
4. El miembro tiene `ai:assistant` y acceso a todo el inquilino. Los miembros limitados a algunos clientes no pueden usarlo en esta versión.

**Límites:** los miembros de un inquilino pueden hacer entre todos 100 preguntas al día, contadas desde las 00:00 UTC. Una pregunta cuenta en cuanto se acepta, aunque no llegue respuesta. La tasa por minuto del inquilino se comparte con la redacción de reglas y de soluciones.

**Qué se conserva:** las preguntas y respuestas se quedan en la pestaña del navegador. Se borran al cerrar sesión, cambiar de inquilino, recargar la página o pasar 15 minutos sin usar el asistente. De cada pregunta aceptada, la plataforma intenta registrar quién preguntó, cuándo terminó y el resultado, nunca la pregunta ni la respuesta. Una limpieza cada hora elimina estos registros a los 30 días y los totales diarios del inquilino a los 35 días. Lo que conserva tu proveedor del modelo depende de tu acuerdo con él.

### Proponer reconocer una alarma {#assistant-propose}

Una alarma activa de una respuesta que nadie ha reconocido puede llevar un botón **Proponer reconocerla**. Este vuelve a comprobar la alarma y muestra la alarma, su dispositivo, cuándo se activó, su severidad y cuántas aprobaciones hacen falta. No se guarda nada hasta que seleccionas **Proponer**.

- **Solo es una propuesta.** Queda pendiente en **Aprobaciones**, y otra persona debe aprobarla. Nunca puedes aprobar lo que propusiste mediante el asistente, ni siquiera donde la política de agentes permite confirmar las propuestas de los agentes propios.
- **Qué hace la aprobación:** la alarma se reconoce y su escalado se detiene. Lo que la causó puede seguir activo.
- **Si se pierde la respuesta,** selecciona **Intentar de nuevo**. Se envía la misma propuesta, así que nunca habrá una segunda.
- **Si la alarma cambió después de la comprobación,** la propuesta no se acepta. Compruébala de nuevo.

El proveedor del modelo no recibe nada de esto: ni el clic, ni la alarma, ni el nombre del dispositivo.

**Para activarlo** hace falta, además del propio asistente:

1. Un operador configura `consoleAssistantProposalsPreview.enabled`, en una actualización independiente y solo cuando todos los pods de user-management y device-management ejecuten una versión que lo incluya. Hasta entonces las propuestas siguen desactivadas y las respuestas funcionan.
2. Las acciones de agentes están activadas en la instancia y en el inquilino, y la política de agentes publicada del inquilino permite reconocer alarmas al cliente `devicechain-console-assistant`.
3. El miembro tiene `alarm:read` y `alarm:write` además de `ai:assistant`, y otra persona puede aprobar.

## Límites y fronteras {#limits-and-boundaries}

### Lo que la IA nunca toca

- Nunca se ejecuta en la ruta en vivo de [detección y acciones](./event-processing.md). Esa ruta es CEL determinista, replay-correct para las reglas con umbral fijo (ve la [salvedad del reprocesamiento](../deployment/detection-engine.md#what-a-restart-costs) para las basadas en atributos) y sin modelo.
- Nunca ve los datos de otro inquilino, y no es una puerta trasera privilegiada. Esto es distinto de la [superficie MCP](./mcp.md), donde un *agente* de IA opera la plataforma bajo el propio token con alcance de inquilino de un usuario.
- Los datos de negocio del inquilino (nombres de dispositivos, valores de atributos) y los secretos no son del modelo para exponer; las claves permanecen de solo escritura en el almacén de secretos.
- **Tú decides si guardas la regla.** Revisa el borrador y guárdalo por la vía habitual con tu propio token. Cuando el servicio llama a un proveedor, pone en cola un registro de uso con el inquilino, un ID aleatorio y una marca de tiempo.

### No se admiten claves propias del inquilino (BYOK) {#bring-your-own-key-is-not-supported-and-will-not-be}

Un inquilino no puede aportar su propia clave de proveedor, y esto no va a cambiar. Los proveedores son **configuración del operador a nivel de instancia**: un operador los registra, custodia las claves y decide qué niveles e inquilinos pueden usar qué modelos. El operador puede asignar un modelo por inquilino y función. El inquilino puede consultar su consentimiento para la inferencia externa, pero solo el operador puede cambiarlo.

Esto es una decisión, no una carencia. Un cliente que necesite ejecutarse con su propia clave y su propia cuenta necesita una instancia dedicada, que es donde acaba también cualquier otra petición de infraestructura por inquilino. Una clave por inquilino dentro de una instancia compartida sería la única pieza de ese aislamiento ofrecida sin el resto.

### Cotas

- **Hoy se incluyen dos tipos de proveedor: `anthropic` y `openai-compatible`.**
  - `anthropic` enruta a la API Claude de Anthropic. Su endpoint es una sobrescritura opcional de la URL base incorporada.
  - `openai-compatible` enruta a cualquier endpoint que hable la API de chat-completions de OpenAI — vLLM, Ollama, DeepSeek, el servidor de llama.cpp o una pasarela delante de ellos. Este tipo se define por su dirección y no por un fabricante, así que su endpoint es **obligatorio**. Un proveedor escrito sin él se rechaza en lugar de almacenarse inutilizable.
  - Ambos tipos cuentan como **externos** para la compuerta de consentimiento. El mismo protocolo de red sirve a un pod de vLLM dentro del clúster y a una API pública, y el tipo por sí solo no puede distinguirlos, así que un modelo `openai-compatible` autoalojado sigue necesitando la aceptación del inquilino.
  - La entidad de proveedor está diseñada para admitir otros tipos, pero estos se rechazan al escribir hasta que llegue su implementación, en lugar de aceptarse y quedar inertes.
- **El ciclo de reparación está acotado.** Una candidata que el compilador rechaza se le devuelve al modelo, con el propio error del compilador, un número fijo y pequeño de veces. Si para entonces ninguna candidata compila, el borrador vuelve sin éxito, con los motivos del compilador y el último intento del modelo para que veas qué probó. El ciclo nunca relaja el compilador para que un borrador encaje.
- **Cada llamada de inquilino está limitada del lado del servidor**: tamaño del prompt, longitud de la salida, tiempo de espera y una tasa de peticiones por inquilino. Ninguno de estos valores lo aporta quien llama, y ninguno es ilimitado.
- **Una lista fija de funciones.** La redacción de reglas, la redacción de soluciones (vista previa) y el asistente (vista previa) son las tres únicas, y el servidor decide cuál usa cada llamada. Quien llama no puede elegir su propia función, porque elegir una función sería elegir un derecho de uso.

### Excepción: pruebas de conectividad de proveedores {#one-deliberate-exception-to-the-consent-gate}

Cuando un operador prueba la conectividad de un proveedor desde la consola de administración, la llamada llega al proveedor sin el indicador de consentimiento de ningún inquilino y **sin el límite de tasa por inquilino**. Esa ruta resuelve el proveedor por token, así que no le aplica ninguna de las dos compuertas. La excepción es deliberada: la llamada es el prompt de un operador contra la configuración de un operador, ningún dato de inquilino cruza la frontera, y la clave debe resolverse igualmente. Toda ruta que transporte entrada de un inquilino pasa por ambas compuertas.

## Ver también

- [Procesamiento de Eventos y Alarmas](./event-processing.md) — el compilador y el motor contra los que redacta la IA.
- [Niveles y Empaquetado de Inquilinos](./tenant-tiers.md) — cómo se empaqueta el derecho de uso de modelos de IA.
- [Acceso de IA (MCP)](./mcp.md) — la superficie separada para que los agentes de IA lean la plataforma y, cuando `agentActuation.enabled` está activado en el área mcp, usen [herramientas de propuestas en vista previa](./mcp.md#agent-proposals). Las personas aprueban en la consola; MCP no ejecuta nada.

Cambiar el `kind` o `endpoint` efectivo de un proveedor con una clave almacenada requiere `secret` en la misma solicitud `updateAiProvider`; omitirlo devuelve `SECRET_RESUPPLY_REQUIRED`. Vuelve a enviar la clave o bórrala con `secret: null`. Los cambios de nombre, modelo y habilitación conservan la clave, al igual que enviar explícitamente el endpoint predeterminado del tipo.

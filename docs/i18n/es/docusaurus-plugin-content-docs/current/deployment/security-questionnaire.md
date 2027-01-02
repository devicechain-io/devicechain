---
sidebar_position: 16
title: Cuestionario de seguridad
---

# Cuestionario de seguridad {#security-questionnaire}

Esta página responde a las preguntas que un equipo de seguridad o de compras suele hacer sobre un
producto. Las respuestas incluyen lo que DeviceChain no hace y lo que debes hacer tú como operador. Describen la
versión actual con su configuración por defecto, salvo que la respuesta diga otra cosa.

## Antes de leer {#before-you-read}

DeviceChain es software de código abierto con licencia Apache 2.0. Lo instalas en tu propio clúster de
Kubernetes. El proyecto no lo aloja por ti y no tiene acceso a tu instancia. Por eso, muchas preguntas de un
cuestionario para servicios en la nube se refieren a **ti**, o a la empresa que opera DeviceChain por ti, y no al proyecto.

## Empresa y garantías {#assurance}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 1 | ¿Hay un certificado, como ISO 27001 o SOC 2? | **No.** No hay ningún certificado ni informe de auditoría del proyecto ni del producto. La [correspondencia de controles](./security-control-mapping.md) muestra qué funciones pueden apoyar tu propia certificación. |
| 2 | ¿Hay un informe de una prueba de penetración externa? | **No.** No se ha publicado ninguno. Consulta [Lo que aún no se hace cumplir](../concepts/security-model.md#accepted-gaps). |
| 3 | ¿Qué podemos comprobar por nuestra cuenta? | El código fuente es público, y cada versión lleva firmas, SBOM y procedencia de la compilación. Consulta [Evidencias de la cadena de suministro](./supply-chain-evidence.md). Hay un resultado público de [OpenSSF Scorecard](https://scorecard.dev/viewer/?uri=github.com/devicechain-io/devicechain). |
| 4 | ¿Hay garantía o un tiempo de respuesta garantizado? | **No.** La [licencia](https://github.com/devicechain-io/devicechain/blob/main/LICENSE) entrega el software sin garantía. La [política de seguridad](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md) fija objetivos para los informes de seguridad, no garantías. |

## Ubicación de los datos y privacidad {#data}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 5 | ¿Dónde se guardan nuestros datos? | En las bases de datos, el broker de mensajes y el almacén de objetos de tu instalación. Tú eliges el clúster, la región y la ubicación de las copias de seguridad. |
| 6 | ¿Envía el producto datos al proveedor? | **No.** Los servicios, la consola y `dcctl` no comunican al proyecto ningún dato de uso ni telemetría. La telemetría de la extensión TimescaleDB está desactivada. Este sitio de documentación cuenta las visitas; eso es independiente del producto. |
| 7 | ¿Contacta el producto con otros sistemas externos? | Sí, en estos casos. El clúster descarga imágenes de registros públicos. Por defecto, los mapas cargan sus teselas de OpenStreetMap en el navegador del usuario; puedes [configurar otra fuente](../concepts/basemaps.md). Los conectores, las notificaciones, los proveedores de inicio de sesión, los proveedores de IA y las comprobaciones de certificados de dispositivo revocados solo contactan con otros sistemas si los configuras. |
| 8 | ¿Qué subencargados del tratamiento se usan? | El proyecto no usa ninguno para tus datos, porque no recibe tus datos. Tus propios proveedores de alojamiento, correo, mapas o IA pueden ser subencargados tuyos. |
| 9 | ¿Qué datos personales guarda el producto? | Direcciones de correo y nombres opcionales de los usuarios, registros de inicio de sesión y los nombres del diario de auditoría. Las posiciones y lecturas de los dispositivos también pueden ser datos personales. Lo que guardes sobre tus clientes depende de ti. |
| 10 | ¿Cuánto tiempo se conservan los datos? | Por defecto, los datos de eventos se conservan sin límite. Puedes fijar un tiempo de retención, y otro distinto para las posiciones. El diario de auditoría no se depura automáticamente. |
| 11 | ¿Cómo se eliminan los datos? | Al eliminar un inquilino se borran sus datos en todos los almacenes activos y se registra el resultado. El borrado se confirma tras al menos cinco minutos de comprobaciones limpias; el proceso completo tarda al menos 12 horas por defecto. Las copias en los respaldos permanecen hasta que estos caducan. Consulta [Eliminación de inquilinos](./tenant-deletion.md). Al eliminar un solo dispositivo se conserva su historial de eventos. |
| 12 | ¿Podemos llevarnos nuestros datos? | Sí. Las bases de datos son PostgreSQL. Puedes leer los datos de eventos con [SQL](../guides/sql-and-bi-access.md), usar la [API GraphQL](../reference/graphql-api.md) y exportar listas como CSV en la consola. |

## Cifrado {#encryption}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 13 | ¿Se cifran los datos en tránsito? | **En parte.** TLS protege las conexiones de los dispositivos con el broker, las de los servicios con el broker y la dirección web pública. Las llamadas entre servicios dentro del clúster usan HTTP sin TLS. Las conexiones con la base de datos usan TLS cuando el servidor lo ofrece, pero no lo exigen. Si necesitas cifrado en todo el clúster, añádelo en la red. |
| 14 | ¿Se cifran los datos en reposo? | **En parte.** Los secretos guardados se cifran con AES-256-GCM. Las contraseñas y los tokens de dispositivo se guardan solo como resúmenes con clave, y las contraseñas de las cuentas como hashes bcrypt. El producto no cifra los demás datos, como las lecturas, los registros de dispositivos y las copias de seguridad. Usa volúmenes cifrados y un almacenamiento de copias cifrado. |
| 15 | ¿Cómo se gestionan las claves? | Una clave raíz por instancia envuelve las claves de los secretos guardados. Se guarda en un Secret de Kubernetes. Todavía no se admite un servicio de claves externo, y la clave raíz no se puede cambiar en una instancia existente. Consulta [Recuperación ante desastres](./disaster-recovery.md#replace-root-key). |
| 16 | ¿Está validada la criptografía según FIPS 140? | **No** se declara ninguna validación de ese tipo. |

## Inquilinos y acceso {#access}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 17 | ¿Cómo se separan los inquilinos? | Por software, dentro de servicios y bases de datos compartidos. Cada consulta sobre datos de un inquilino se limita a ese inquilino, y se rechaza una consulta sin inquilino. En el broker, cada dispositivo solo puede usar sus propios asuntos. La base de datos en sí no impone la separación. Si necesitas una separación más fuerte, opera una instancia por cliente. Consulta [Multitenencia](../concepts/multi-tenancy.md). |
| 18 | ¿Cómo inician sesión los usuarios? | Con contraseña, o a través de tu proveedor de identidad con OpenID Connect. SAML 2.0 está disponible como Preview, desactivado de forma predeterminada. Un inquilino puede exigir el inicio de sesión único. Consulta [Inicio de sesión único](../concepts/single-sign-on.md). |
| 19 | ¿Hay autenticación multifactor? | Sí, con una aplicación de autenticación y códigos de recuperación. Un inquilino puede exigirla. Todavía no hay un ajuste que la exija a los operadores de toda la instancia. |
| 20 | ¿Hay reglas para las contraseñas? | **No** se impone una longitud mínima ni una complejidad a las contraseñas de las cuentas. Los intentos fallidos se frenan con esperas crecientes. Si quieres reglas más estrictas, usa tu proveedor de identidad. |
| 21 | ¿Cómo se gestionan los permisos? | Por roles. La API comprueba los permisos en cada llamada. Un miembro puede quedar limitado a los datos de ciertos clientes o grupos, y nadie puede conceder más de lo que tiene. Consulta [Miembros, roles y usuarios de cliente](../user-guide/members-roles-and-customer-users.md). |
| 22 | ¿Cuándo termina el acceso después de retirarlo? | En la siguiente renovación de la sesión, como máximo 15 minutos después por defecto. |
| 23 | ¿Cómo se autentican los dispositivos? | Con una contraseña, un token o un certificado de cliente propios. Por defecto no se acepta un evento de un dispositivo sin una credencial válida. Consulta [Credenciales de dispositivo](../guides/device-credentials.md). |
| 24 | ¿Cómo se autentican otros sistemas? | Con [cuentas de servicio](../user-guide/service-accounts.md), que reciben tokens de acceso válidos durante cinco minutos. |

## Registros y supervisión {#logging}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 25 | ¿Hay un registro de auditoría? | Sí. Se registran las operaciones de creación, modificación y eliminación sobre los datos del inquilino con la identidad que actúa, y también los inicios de sesión. La lectura de datos no se registra ahí; las llamadas a herramientas de los asistentes de IA se escriben en un registro propio. Consulta [Auditoría](../user-guide/audit.md). |
| 26 | ¿Se puede modificar el registro de auditoría? | El producto no modifica las entradas, salvo que vacía los nombres cuando se elimina un inquilino. Las entradas son filas de la base de datos y no están firmadas. Alguien con acceso directo de escritura a la base de datos podría cambiarlas. |
| 27 | ¿Podemos enviar los registros a nuestro propio sistema? | Los servicios escriben registros JSON estructurados en la salida de error estándar. Tu recolector de registros puede leerlos ahí. El producto no tiene un almacén de registros propio. |
| 28 | ¿Contienen secretos los registros? | La configuración de un servicio nunca se registra, y las sentencias de base de datos se registran sin sus valores. Un mensaje de error de la base de datos puede citar un valor rechazado. Consulta [Registros](./observability.md#logs). |
| 29 | ¿Hay supervisión? | Sí. Se incluyen métricas y alertas para Prometheus, con una [guía de alertas](./alert-runbook.md). Nadie recibe avisos hasta que configures un destinatario. |

## Copias de seguridad y disponibilidad {#availability}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 30 | ¿Hay copias de seguridad? | Sí, ambas bases de datos se archivan de forma continua. El periodo de recuperación por defecto es de 30 días para los datos principales y de 7 días para los datos de eventos. Por defecto, las copias se guardan en el mismo clúster. En producción, configura una ubicación fuera de él. El almacén de objetos necesita su propia copia. |
| 31 | ¿Qué tiempos de recuperación se garantizan? | **Ninguno.** Dependen de tu instalación. Practica el [procedimiento documentado](./disaster-recovery.md) y mide. |
| 32 | ¿Es posible la alta disponibilidad? | Sí. La opción [`--ha`](./bootstrap.md#ha) ejecuta tres brokers y tres servidores por base de datos. Resiste la pérdida de un nodo. No es la opción por defecto. |

## Vulnerabilidades y desarrollo {#development}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 33 | ¿Cómo informamos de una vulnerabilidad? | En privado, como describe la [política de seguridad](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md). |
| 34 | ¿Cómo se encuentran las vulnerabilidades? | La CI busca en el código Go vulnerabilidades conocidas que este pueda alcanzar, ejecuta análisis estático del código Go y web, y comprueba las dependencias nuevas en cada pull request. |
| 35 | ¿Cómo nos enteramos y cómo recibimos las correcciones? | Por los [avisos de seguridad de GitHub](https://github.com/devicechain-io/devicechain/security/advisories) y las versiones de parche. Suscríbete a ellos. Las actualizaciones las instalas tú. |
| 36 | ¿Qué versiones reciben correcciones? | La última versión menor y, durante 90 días, la anterior para hallazgos altos y críticos. Consulta [Ventana de soporte](./versioning-policy.md#support-window). |
| 37 | ¿Cómo se controlan los cambios en el código? | La rama principal está protegida. Los cambios llegan mediante pull requests con comprobaciones obligatorias. Consulta [Proceso de seguridad](./security-process.md). |
| 38 | ¿Se usa IA en el desarrollo? | Sí. Los agentes de IA escriben código, documentación y revisiones. No pueden firmar ni publicar una versión. Consulta [Desarrollo asistido por IA](./security-process.md#ai-assisted-sdl). |

## Funciones de IA en el producto {#ai}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 39 | ¿Usa el producto IA con nuestros datos? | Por defecto, no. El servicio de IA es opcional. Ayuda a escribir reglas y a configurar una solución, y no participa en el procesamiento de eventos. |
| 40 | ¿Qué datos llegan a un proveedor de IA? | Para un borrador de regla: la descripción que escribe el usuario y la lista de métricas del perfil de dispositivo. Para un borrador de solución (vista previa): solo el texto que escribe el usuario. El operador elige el proveedor, que puede ser un modelo en tus propios servidores. Antes hay que activar el uso para cada inquilino. Consulta [Autoría asistida por IA](../concepts/ai-authoring.md). |
| 41 | ¿Puede un asistente de IA operar la plataforma? | Solo si instalas el [servidor MCP](../concepts/mcp.md) opcional. El asistente tiene, como máximo, los derechos de su usuario. Puede leer y, si lo permites, proponer acciones que debe aprobar una persona. |

## Red {#network}

| N.º | Pregunta | Respuesta |
| --- | --- | --- |
| 42 | ¿Qué puertos son públicos? | La dirección web de la instancia y el puerto TLS para MQTT (8883) si lo expones. Los servicios de dispositivo opcionales, como LwM2M, tienen sus propios puertos. Las métricas, las comprobaciones de salud y los endpoints internos no tienen ruta pública. Consulta [Endurecimiento de producción](./production-hardening.md). |
| 43 | ¿Puede un inquilino llegar a nuestra red interna a través del producto? | Los webhooks, el correo y los conectores rechazan las direcciones privadas, de loopback y de metadatos de la nube, salvo que el operador las permita. Consulta [Tráfico de salida](../concepts/security-model.md#egress). |
| 44 | ¿Cómo se protegen los contenedores? | Los servicios se ejecutan sin derechos de root, con un sistema de archivos de solo lectura y sin privilegios adicionales. Hay una política de red disponible, pero está desactivada por defecto. |

## Relacionado {#related}

- [Modelo de seguridad](../concepts/security-model.md)
- [Correspondencia de controles](./security-control-mapping.md)
- [Ley de Ciberresiliencia](./cyber-resilience-act.md)

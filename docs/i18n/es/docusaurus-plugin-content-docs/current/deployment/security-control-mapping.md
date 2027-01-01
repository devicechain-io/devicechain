---
sidebar_position: 13
title: Correspondencia de controles
---

# Correspondencia de controles {#control-mapping}

Esta página indica qué funciones de DeviceChain pueden ayudarte a cumplir un área de control de cuatro normas de
seguridad, y qué sigue siendo trabajo tuyo. Úsala como punto de partida de tu propia evaluación.

:::warning Esto no es una declaración de cumplimiento
DeviceChain es software de código abierto con licencia Apache 2.0. Ni el proyecto ni el producto
tienen un certificado, un informe de auditoría o una atestación para ninguna norma de esta página, y no se declara ninguno.
Una fila dice que existe una función. No dice que la función baste para cumplir el control.
:::

## Cómo leer las tablas {#how-to-read}

- **Referencia** es el número del control en la norma. El tema que aparece al lado está escrito con nuestras palabras.
  Lee la propia norma para conocer el requisito real.
- **Qué hace el producto** describe la versión actual. El enlace lleva a la página con los detalles y los límites.
- **Queda en tus manos** es la parte que el software no puede hacer, o que este software no hace.

Operas DeviceChain en tu propio clúster de Kubernetes. Por tanto, la seguridad física, el personal, los proveedores, el clúster, la
red y el almacenamiento son tuyos en todas las filas, y las tablas no lo repiten. Las áreas de control
sin fila no tienen ninguna función en el producto.

Las carencias aceptadas del producto están en [Lo que aún no se hace cumplir](../concepts/security-model.md#accepted-gaps).
Léelas junto con esta página.

## ISO/IEC 27001:2022, anexo A {#iso-27001}

ISO/IEC 27001 certifica el sistema de gestión de una organización, no un producto. El anexo A enumera los controles
entre los que elige la organización.

| Referencia | Qué hace el producto | Queda en tus manos |
| --- | --- | --- |
| 5.15, 5.18 Control de acceso y derechos de acceso | Los roles llevan permisos, y la API los comprueba en cada llamada. Una membresía puede limitarse a los datos de un cliente. Nadie puede conceder más de lo que tiene. Consulta [Personas y programas](../concepts/security-model.md#api-access). | Diseña los roles, revísalos con regularidad y retira a las personas que se van. |
| 5.16, 5.17 Identidades y secretos de inicio de sesión | Una identidad por persona, [inicio de sesión único](../concepts/single-sign-on.md) con OpenID Connect y contraseñas guardadas como hashes unidireccionales. | Fija reglas para las contraseñas. El producto no impone una longitud mínima a las contraseñas de las cuentas. |
| 5.21 Cadena de suministro | Imágenes y charts firmados, un SBOM por imagen y procedencia de la compilación. Consulta [Evidencias de la cadena de suministro](./supply-chain-evidence.md). | Verifica lo que despliegas. Evalúa los componentes de terceros que añade el instalador. |
| 5.24 a 5.26 Gestión de incidentes | Alertas, cada una con una entrada en la [guía de alertas](./alert-runbook.md). El proyecto gestiona los informes sobre el software mediante su [proceso de seguridad](./security-process.md). | Dirige las alertas a una persona. Escribe y practica tu propio plan de incidentes. |
| 5.34 Datos personales | Borrado de los datos de un inquilino, con constancia del resultado. Consulta [Eliminación de inquilinos](./tenant-deletion.md). | Decide qué datos personales tratas y con qué base jurídica. |
| 8.2 Acceso privilegiado | Los derechos de operador están separados de los roles de inquilino. Queda constancia de un superusuario que entra en un inquilino. Consulta [Autenticación en dos pasos](../concepts/security-model.md#two-factor). | Mantén bajo el número de superusuarios. Restringe quién puede administrar el clúster. |
| 8.3 Restricción del acceso a la información | Cada consulta sobre datos de un inquilino se limita a ese inquilino. Se rechaza una consulta sin inquilino. Consulta [Inquilinos](../concepts/security-model.md#tenants). | Decide si te bastan los servicios compartidos o si necesitas una instancia propia. |
| 8.5 Inicio de sesión seguro | Códigos de una aplicación de autenticación, códigos de recuperación, una espera tras intentos fallidos y la exigencia del segundo factor por inquilino. Consulta [Autenticación en dos pasos](../guides/two-factor-authentication.md). | Activa la exigencia. No hay un ajuste así para los operadores de toda la instancia. |
| 8.8 Vulnerabilidades técnicas | Análisis de dependencias y de código en la CI, informes privados y avisos publicados. Consulta [Proceso de seguridad](./security-process.md). | Vigila los avisos y actualiza. Analiza el clúster y sus nodos. |
| 8.9 Gestión de la configuración | Un servicio se niega a arrancar con una clave de configuración desconocida o no válida. Los ajustes se aplican con `dcctl`. Consulta [Ajustar una instancia](./tuning-an-instance.md). | Mantén tus archivos de valores bajo control de versiones y revisa los cambios. |
| 8.10 Borrado de información | Eliminación de inquilinos en todos los almacenes y un tiempo de retención opcional para los datos de eventos. | Elige el tiempo de retención. Por defecto, los datos de eventos se conservan sin límite. |
| 8.13 Copias de seguridad | Archivado continuo de ambas bases de datos. Consulta [Recuperación ante desastres](./disaster-recovery.md). | Guarda las copias fuera del clúster, respalda el almacén de objetos y prueba una restauración. |
| 8.14 Redundancia | Una instalación con tres brokers y tres servidores por base de datos. Consulta [`--ha`](./bootstrap.md#ha). | Elígela al instalar y aporta los nodos. Por defecto hay uno de cada. |
| 8.15, 8.16 Registro y supervisión | Un [diario de auditoría](../concepts/security-model.md#audit), registros estructurados, métricas y alertas. Consulta [Observabilidad](./observability.md). | Recoge, conserva y revisa los registros. |
| 8.20, 8.22 Seguridad y separación de redes | Los endpoints internos y las métricas tienen puertos propios a los que no llega ninguna ruta pública. Una política de red opcional limita el acceso a los pods. Consulta [Endurecimiento de producción](./production-hardening.md). | Activa la política de red. Está desactivada por defecto. Protege el perímetro. |
| 8.24 Criptografía | TLS en el broker y en el perímetro, y AES-256-GCM para los secretos guardados. Consulta [Secretos](../concepts/security-model.md#secrets). | Cifra los volúmenes y el almacenamiento de las copias. Guarda en lugar seguro la custodia de la clave raíz. |
| 8.25, 8.28, 8.29 Desarrollo y pruebas seguros | Comprobaciones obligatorias y revisión antes de fusionar, análisis estático y pruebas que deben fallar ante un defecto plantado. Consulta [Proceso de seguridad](./security-process.md#ai-assisted-sdl). | Aplica tu propio proceso a lo que construyas encima. |
| 8.32 Gestión de cambios | Notas de versión, un procedimiento de actualización y una [política](./versioning-policy.md) sobre qué puede cambiar en cada versión. | Prueba y aprueba cada actualización. |

## SOC 2, criterios de servicios de confianza {#soc-2}

Un informe SOC 2 lo escribe un auditor independiente sobre una organización que presta un servicio. El
proyecto DeviceChain proporciona software y no opera ningún servicio para ti, así que no tiene ese informe. Si ofreces un servicio que funciona con
DeviceChain, estas funciones pueden apoyar tu propia auditoría.

| Referencia | Qué hace el producto | Queda en tus manos |
| --- | --- | --- |
| CC6.1 Acceso lógico | Tokens firmados que se comprueban en cada servicio, aislamiento de inquilinos y cifrado de los secretos guardados. Consulta [Modelo de seguridad](../concepts/security-model.md). | Protege el clúster, las bases de datos y la clave raíz. |
| CC6.2, CC6.3 Conceder, cambiar y retirar el acceso | Invitaciones, roles y membresías que se pueden deshabilitar o eliminar. Consulta [Miembros, roles y usuarios de cliente](../user-guide/members-roles-and-customer-users.md). | Aprueba el acceso, revísalo y conserva las pruebas. |
| CC6.6 Amenazas externas | Límites de tasa por inquilino para el tráfico de dispositivos, límites de inicios de sesión fallidos y una comprobación de cada destino de salida que aporta un inquilino. Consulta [Gobernanza](../concepts/governance.md). | Protege el perímetro público. La API GraphQL no tiene límite de solicitudes por inquilino. |
| CC6.7 Datos en tránsito y extracción de datos | TLS para los dispositivos y para el perímetro público. Los permisos deciden quién puede leer qué datos. | Usa certificados de confianza. Controla quién exporta datos. |
| CC6.8 Software no autorizado | Imágenes firmadas, contenedores que no se ejecutan como root y un sistema de archivos de solo lectura en los contenedores de los servicios. Consulta [Evidencias de la cadena de suministro](./supply-chain-evidence.md). | Rechaza las imágenes sin firma al desplegar. Protege los nodos contra el malware. |
| CC7.1, CC7.2 Detección de debilidades y anomalías | Métricas y alertas, incluida una para un segundo factor bloqueado. Consulta [Observabilidad](./observability.md). | Analiza tu entorno. Vigila las alertas. |
| CC7.3, CC7.4 Evaluación y gestión de incidentes | El diario de auditoría muestra quién cambió qué. Consulta [Auditoría](../user-guide/audit.md). | Lleva a cabo el proceso de incidentes. |
| CC7.5 Recuperación | Un procedimiento de restauración documentado. Consulta [Recuperación ante desastres](./disaster-recovery.md). | Practícalo. |
| CC8.1 Gestión de cambios | Versiones numeradas con notas. Las reglas de detección tienen versiones y se pueden [revisar](../guides/reviewing-a-rule-change.md) antes de publicarlas. | Registra tus propias aprobaciones. |
| A1.2, A1.3 Infraestructura de recuperación y pruebas | Archivado continuo de las bases de datos y una instalación con réplicas. | Planifica la capacidad, elige la ubicación de las copias y prueba la recuperación. |
| C1.1, C1.2 Información confidencial y su eliminación | Aislamiento de inquilinos, secretos sellados y [eliminación de inquilinos](./tenant-deletion.md). | Clasifica los datos. Borra las copias cuando corresponda. |

## IEC 62443-4-2 {#iec-62443}

IEC 62443-4-2 fija requisitos técnicos para los componentes de sistemas de automatización industrial, en varios
niveles de seguridad. DeviceChain no se ha evaluado según esta norma, y esta página no nombra ningún nivel de seguridad. La tabla cubre la plataforma,
no tus dispositivos. No se cubren los requisitos para dispositivos integrados, equipos host y dispositivos de red.

| Referencia | Qué hace el producto | Queda en tus manos |
| --- | --- | --- |
| CR 1.1 Usuarios humanos | Contraseña, segundo factor o inicio de sesión único. | Exige el segundo factor o el inicio de sesión único. |
| CR 1.2 Dispositivos y software | Cada dispositivo se autentica con su propia contraseña, token o certificado. Las integraciones usan cuentas de servicio. Consulta [Credenciales de dispositivo](../guides/device-credentials.md). | Da a cada dispositivo su propia credencial. |
| CR 1.3, CR 1.5 Cuentas y autenticadores | Las cuentas y las credenciales se pueden deshabilitar, rotar y eliminar. Los secretos se muestran una vez. | Rota las credenciales según tu propio calendario. |
| CR 1.7 Robustez de las contraseñas | Se rechazan las contraseñas de dispositivo de menos de 16 bytes. Las contraseñas de las cuentas no tienen longitud mínima. | Impón reglas de contraseñas mediante tu proveedor de identidad. |
| CR 1.8, CR 1.9 Certificados | Los certificados de dispositivo se comprueban contra un ancla de confianza que añades tú. Se rechazan las claves débiles y SHA-1. Consulta [Identidad por certificado](../concepts/device-certificates.md). | Opera la autoridad de certificación y protege sus claves. |
| CR 1.11 Inicios de sesión fallidos | Esperas crecientes tras contraseñas y códigos fallidos. | Vigila los intentos contra cuentas de operador. |
| CR 2.1 Autorización | Comprobación de permisos en cada llamada a la API. Un dispositivo solo puede usar sus propios asuntos en el broker. | Asigna los mínimos derechos que funcionen. |
| CR 2.8, CR 6.1 Eventos de auditoría y acceso a ellos | Un diario de cambios con la identidad que actúa, una pantalla para el inquilino y exportación a CSV. La lectura de datos no se registra ahí. | Exporta o recoge las entradas que debas conservar. |
| CR 2.9 Almacenamiento de auditoría | El diario no se depura automáticamente. | Vigila el tamaño de la base de datos. |
| CR 2.10 Fallo al escribir una entrada de auditoría | En el registro de dispositivos, el cambio no se hace si no se puede escribir su entrada. Un fallo al escribir la entrada de un inicio de sesión no bloquea el inicio de sesión. Consulta [Auditoría](../concepts/security-model.md#audit). | Vigila en los registros los fallos al escribir entradas de inicio de sesión. |
| CR 3.1, CR 4.1 Integridad y confidencialidad de la comunicación | TLS en el broker y en el perímetro público. Las llamadas entre servicios dentro del clúster usan HTTP sin TLS. | Cifra la red del clúster si lo necesitas. |
| CR 3.4 Integridad del software y de la información | Versiones firmadas. Los archivos de actualización para dispositivos se comprueban contra un tamaño y un digest, y por defecto deben estar firmados. Consulta [Actualizaciones over-the-air](../concepts/over-the-air-updates.md). | Verifica las versiones. Comprueba la firma en el dispositivo. |
| CR 3.9 Protección de la información de auditoría | El producto no modifica las entradas, salvo que vacía los nombres cuando se elimina un inquilino. Las entradas no están firmadas. | Restringe el acceso directo a la base de datos. |
| CR 4.2 Eliminación de información | [Eliminación de inquilinos](./tenant-deletion.md). | Borra los volúmenes, las instantáneas y las copias. |
| CR 4.3 Criptografía | AES-256-GCM para los secretos, RS256 para los tokens, TLS en tránsito. No se declara ninguna validación FIPS. | Contrasta los algoritmos con tus propias reglas. |
| CR 6.2 Supervisión continua | Métricas, alertas y registros estructurados. | Conéctalos a tu supervisión. |
| CR 7.1 Denegación de servicio | Un límite de lecturas por inquilino, una parte de él por dispositivo en el broker y límites de tamaño de las solicitudes. Consulta [Gobernanza](../concepts/governance.md). | Protege el perímetro de la red. |
| CR 7.3, CR 7.4 Copia de seguridad y recuperación | Archivado de las bases de datos, custodia cifrada de la clave raíz y un procedimiento de restauración. | Prueba la recuperación. |
| CR 7.7 Funcionalidad mínima | Los servicios opcionales se instalan solo cuando los eliges. Las herramientas de desarrollo y el perfilado están desactivados por defecto. | Activa solo lo que uses. |
| CR 7.8 Inventario de componentes | Un SBOM por cada imagen publicada. | Mantén un inventario del sistema completo. |

## ETSI EN 303 645 {#etsi-en-303-645}

Esta norma trata de los dispositivos IoT de consumo. La cumple el fabricante del dispositivo, no la plataforma. Las referencias son
a la [versión 3.1.3](https://www.etsi.org/deliver/etsi_en/303600_303699/303645/03.01.03_60/en_303645v030103p.pdf),
que ETSI publica sin coste. La plataforma puede aportar las siguientes partes.

| Referencia | Qué hace el producto | Queda en tus manos |
| --- | --- | --- |
| 5.1 Sin contraseñas universales por defecto | Cada dispositivo puede tener su propia credencial. Un dispositivo también puede [registrarse por sí mismo](../guides/device-self-registration.md) una vez con un secreto compartido y elegir después la suya. | Las contraseñas del propio dispositivo. Protege el secreto compartido: quien lo tenga puede registrar dispositivos que aún no estén registrados. |
| 5.2 Informes de vulnerabilidades | Una política y un contacto para el propio DeviceChain. | Una política y un contacto para tu producto. |
| 5.3 Mantener el software actualizado | Archivos de actualización firmados, despliegues por etapas y un estado por dispositivo, sobre MQTT. Consulta [Actualizaciones over-the-air](../concepts/over-the-air-updates.md). | La función de actualización del dispositivo, actualizaciones a tiempo y un periodo de soporte publicado. |
| 5.4 Almacenamiento seguro de parámetros de seguridad | La plataforma guarda las contraseñas y los tokens de dispositivo solo como resúmenes con clave. | El almacenamiento seguro en el dispositivo. |
| 5.5 Comunicación segura | TLS para MQTT y certificados de dispositivo. | La configuración de TLS y la comprobación de certificados en el dispositivo. |
| 5.6 Superficie de ataque pequeña | Con MQTT y HTTPS es el dispositivo quien abre la conexión, así que no necesita ningún puerto abierto para la plataforma. | Las interfaces, los servicios y los puertos de depuración del dispositivo. |
| 5.7 Integridad del software | La firma de un archivo de actualización se entrega al dispositivo. | El arranque seguro y la comprobación de la firma. |
| 5.8 Datos personales | Cifrado en tránsito y un permiso aparte para las posiciones. | La información a los usuarios sobre sensores y datos. |
| 5.9 Interrupciones | El broker conserva los mensajes mientras un servicio está caído, dentro de unos [límites](../concepts/security-model.md#accepted-gaps). El [agente de borde](./edge-services.md) almacena datos temporalmente en una sede. | El funcionamiento local del dispositivo sin red. |
| 5.10 Datos de telemetría | Las reglas de detección pueden buscar valores inusuales y dispositivos que dejan de informar. Consulta [Procesamiento de eventos](../concepts/event-processing.md). | Escribe reglas que se ajusten a tu producto. |
| 5.11 Borrado de datos de usuario | Al eliminar un dispositivo se eliminan su último estado y sus credenciales, pero se conserva su historial de eventos. Al eliminar el inquilino se borran los datos en los almacenes activos. | Una función para tus usuarios y el borrado en el dispositivo. |
| 5.13 Comprobación de entradas | Los mensajes que no se pueden decodificar se rechazan y se registran. Las métricas declaradas tienen un tipo. | Las comprobaciones en el dispositivo y en tus aplicaciones. |

Las secciones 5.12 (instalación y mantenimiento) y 6 (protección de datos para IoT de consumo) no tienen fila: se refieren a tu dispositivo y a tu organización.

## Fuentes de los números {#sources}

Los números de los controles se contrastaron con estos documentos públicos:

- el índice público de [ISO/IEC 27002:2022](https://www.iso.org/standard/75652.html), cuya numeración usa el anexo A
- el [índice público de ISA/IEC 62443-4-2](https://www.isa.org/documents/d/isa-public/isa-62443-4-2-toc)
- el texto completo de ETSI EN 303 645
- listas públicas de los criterios de servicios de confianza. Los criterios en sí están disponibles en el
  [AICPA](https://www.aicpa-cima.com/resources/download/2017-trust-services-criteria-with-revised-points-of-focus-2022).

No se usó el texto completo de los documentos de ISO, IEC y AICPA.

## Relacionado {#related}

- [Cuestionario de seguridad](./security-questionnaire.md)
- [Evidencias de la cadena de suministro](./supply-chain-evidence.md)
- [Ley de Ciberresiliencia](./cyber-resilience-act.md)

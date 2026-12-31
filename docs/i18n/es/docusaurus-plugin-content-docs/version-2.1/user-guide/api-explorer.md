---
title: Explorador de API
sidebar_position: 12.8
---

# Explorador de API {#api-explorer}

La página **Explorador de API** ejecuta una consulta o mutación GraphQL contra un área de tu instancia, con tu propia sesión. Úsala para probar una llamada antes de escribirla en un script o una integración, o para leer algo que la consola no muestra en ninguna pantalla. Este capítulo es para los miembros y operadores que trabajan con la API.

## Abrir la página {#open}

Elige **Conectar → Explorador de API** en la barra lateral. Se ofrece a todo miembro que puede leer el registro de dispositivos. La página no concede nada por sí misma: cada área comprueba cada solicitud que recibe contra tu rol, igual que en el resto de la consola.

## Elegir un área {#area}

Cada área funcional de DeviceChain sirve su propia API. Elige una en **Área**. La indicación bajo el selector dice qué sesión acepta el área:

- **Token de acceso del inquilino**: las áreas habituales. Las solicitudes se ejecutan como tú, en tu tenant actual, con las autoridades que concede tu rol.
- **Token de identidad, solo operadores**: las áreas de administración de la instancia. Solo aceptan la sesión de un operador.

Si el área no está desplegada en tu instalación, la página lo dice y no envía nada.

## Escribir y comprobar un documento {#write}

Escribe la consulta o mutación en **Documento**. Pulsa **Ctrl+Espacio** para ver lo que puede ir en el cursor: los campos de la selección en la que estás, los argumentos de un campo, los valores de una enumeración o un nombre de tipo. Usa las flechas y **Intro** o **Tab** para insertar una sugerencia.

Las sugerencias y comprobaciones usan el esquema publicado del área, el de la [referencia de la API GraphQL](../reference/graphql-api.md). Funcionan con la introspección del servidor desactivada, que es el valor por defecto. El explorador de API usa ese esquema de forma local y se niega a enviar documentos que contengan `__schema` o `__type`, incluso cuando las herramientas de desarrollo del servidor están activadas.

Bajo el editor, la página indica si el documento coincide con el esquema publicado y lista cada problema con su línea y columna. **Ejecutar** no está disponible hasta que el documento sea una única consulta o mutación válida. Las suscripciones no se pueden ejecutar aquí.

Pon las variables, si el documento declara alguna, en **Variables (JSON)** como un objeto JSON.

## Ejecutarlo {#run}

Selecciona **Ejecutar** o pulsa **Ctrl+Intro** en el editor. La respuesta aparece bajo **Respuesta**. Cuando el área rechaza la solicitud, la página dice por qué:

| Mensaje | Qué significa |
| --- | --- |
| *rechazó esta solicitud: tu rol no concede la autoridad que necesita* | Se aceptó tu sesión, pero tu rol no tiene la autoridad que nombra la operación. Pide la concesión a un administrador. |
| *no aceptó tu sesión* | El área no aceptó tu sesión. Vuelve a iniciar sesión; para un área de operador, inicia sesión como operador. |
| *No se pudo contactar* | El área no respondió. Inténtalo más tarde o avisa a tu operador. |

Una mutación ejecutada aquí cambia tus datos igual que la misma llamada desde cualquier otro cliente.

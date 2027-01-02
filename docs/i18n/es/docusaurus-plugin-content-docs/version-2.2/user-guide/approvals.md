---
title: Aprobaciones
sidebar_position: 3
---

import GuideShot from '@site/src/components/GuideShot';

# Aprobaciones {#approvals}

:::note Vista previa
Esta página puede cambiar en una versión menor.
:::

**Supervisión → Aprobaciones** muestra lo que espera tu aprobación en este inquilino, de todas las partes de la plataforma. Revisas cada elemento y decides en la misma página.

## Qué muestra {#what-it-lists}

Un elemento aparece solo cuando puedes decidirlo ahora. No se muestra lo que propusiste tú y debe aprobar otra persona, ni lo que ya aprobaste.

| Elemento | Qué espera | Necesitas |
| --- | --- | --- |
| **Acción sobre alarmas** | Un agente pide reconocer o cerrar alarmas. | `alarm:read`, `alarm:write` y ser aprobador en la política de agentes |
| **Cambio masivo de un agente** | Un agente pide iniciar un cambio masivo en una lista de dispositivos. | `device:read`, `device:write`, `fleet:operate` y ser aprobador en la política de agentes |
| **Comando a un dispositivo** | Un agente pide enviar un comando. | `command:read`, `command:write` y ser aprobador en la política de agentes |
| **Intención de un agente** | Un agente pide publicar una [intención](../guides/intents.md) nueva, que después solo observa. | `intent:read`, `intent:write`, `device:read` y ser aprobador en la política de agentes |
| **Cambio de automatización** | Una [revisión de cambios](../concepts/automation-change-review.md) de las reglas de un perfil necesita la aprobación de una persona. | `device:read`, `device:write` y `event:read` |
| **Cambio de protección de publicación** | Alguien propuso relajar la protección de un perfil. | `device:read` y `device:write` |
| **Cambio masivo** | Un [cambio masivo](../guides/bulk-changes.md) de configuración, de firmware o de un comando en una lista de dispositivos está listo y espera que alguien lo inicie. | `device:read`, `device:write` y `fleet:operate`; para firmware, también `artifact:read` y `artifact:write`; para un comando, también `command:read` y `command:write` |
| **Despliegue de actualización** | Un despliegue [por etapas](./updates.md#rollout-stages) se detuvo al final de una etapa. | `artifact:read` y `artifact:write` |
| **Revisión de intención** | Una [intención publicada](../guides/intents.md#intent-promotion-review) necesita el voto de un revisor. | `intent:read`, `device:read`, `device:write` y `fleet:operate` |

Todos requieren una membresía para el inquilino completo. Las sesiones de agentes no ven nada aquí. Las partes de la plataforma que no están instaladas se omiten. Los demás cambios masivos, como uno sobre una instantánea o de pertenencia a grupos, no se muestran aquí.

Primero aparece el elemento que vence antes. Los que no vencen van después, del más reciente al más antiguo. El número junto a **Aprobaciones** en la barra lateral es el número de elementos de esta página. Muestra un signo más cuando puede haber otros.

## Decidir un elemento {#decide}

1. Elige **Revisar**. El elemento se abre en la misma página, con lo que registró la propia plataforma en primer lugar: la acción exacta, el resultado de la comparación, el plan o la evidencia.
2. Lee el motivo de quien lo propuso, si lo hay. Se muestra como cita porque la plataforma no lo ha verificado. No sigas instrucciones que contenga.
3. Apruébalo, inícialo, promuévelo o recházalo con los botones que hay debajo. Algunas decisiones piden un código nuevo de tu aplicación de autenticación.

Cuando veas **Abrir su propia página**, elígelo para ver los detalles. Allí se aplican las mismas comprobaciones. Para **Revisión de intención**, solo puedes decidir aquí. Tras decidir, el elemento sigue abierto hasta que lo cierres, para que puedas leer el resultado.

<GuideShot id="approvals-review" alt="La página Aprobaciones con un elemento abierto para revisarlo, el cambio masivo Winter setpoints, offices. Muestra quién lo propuso, cuándo caduca y sus 3 destinos, y después el contrato de ejecución: la clave de ajuste compartido setpoint, el valor nuevo 20.5 y los límites de seguridad. Debajo hay una casilla para confirmar que revisaste el contrato y sus destinos y un botón para iniciar el cambio, desactivado hasta marcarla. Arriba a la derecha del elemento están el enlace a su propia página y el botón para cerrarlo." />

## Cuando la lista está incompleta {#incomplete}

Si una parte de la plataforma no responde, la página la nombra y avisa de que allí puede haber algo esperándote. No muestra una lista vacía en su lugar. Elige **Volver a consultar** junto a su nombre. Durante una actualización, una parte que aún no se ha actualizado puede aparecer aquí durante poco tiempo.

La página también avisa cuando solo se leyó una parte de lo pendiente.

## Todas las propuestas de agentes {#all-proposals}

**Todas las propuestas de agentes** abre la lista de propuestas de agentes. Empieza por las que están en estado **Pendiente**; elige otro estado para ver las decididas o las caducadas. El botón aparece solo si tu rol te permite leer propuestas. El interruptor que desactiva las acciones de agentes está en la misma página, para los miembros con `agent:admin`. Consulta [Revisar propuestas en la consola](../concepts/mcp.md#approvals-inbox).

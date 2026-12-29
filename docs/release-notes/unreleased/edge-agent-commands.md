---
section: whats-new
order: 81
---

## en

- **Commands to devices behind an edge agent (Preview).** A command to a device that is assigned to a gateway can now go through the edge agent at its site. It waits while the agent is offline, reaches the device at most once, and ends once. If the platform cannot know whether it arrived, it is shown as `TIMEOUT` with the outcome `UNKNOWN`, never as not delivered. Nothing changes for a gateway whose agent has not reported that it takes commands. Upgrade the platform first, then the agent, then set `commands.enabled` in the agent's configuration. A tenant that sends commands this way cannot turn on enforcement of control claims. See [commands to devices behind the agent](./edge-services.md#agent-commands).

## es

- **Comandos a dispositivos tras un agente de borde (vista previa).** Un comando a un dispositivo asignado a una pasarela puede pasar ahora por el agente de borde de su planta. Espera mientras el agente está desconectado, llega al dispositivo como máximo una vez y termina una sola vez. Si la plataforma no puede saber si llegó, se muestra como `TIMEOUT` con el resultado `UNKNOWN`, nunca como no entregado. Nada cambia para una pasarela cuyo agente no ha informado de que acepta comandos. Actualiza primero la plataforma, después el agente, y luego define `commands.enabled` en la configuración del agente. Un inquilino que envía comandos por esta vía no puede activar el cumplimiento de las reclamaciones de control. Consulta [comandos a dispositivos tras el agente](./edge-services.md#agent-commands).

## zh-CN

- **发往边缘代理后设备的命令（预览）。** 发往已分配给网关的设备的命令，现在可以经由其现场的边缘代理。代理离线时命令等待，最多到达设备一次，并且只结束一次。如果平台无法知道命令是否到达，则显示为 `TIMEOUT`，结果为 `UNKNOWN`，绝不显示为未交付。代理尚未报告自己接收命令的网关不受任何影响。请先升级平台，再升级代理，然后在代理配置中设置 `commands.enabled`。以这种方式发送命令的租户不能开启控制声明的强制执行。参见[发往代理后设备的命令](./edge-services.md#agent-commands)。

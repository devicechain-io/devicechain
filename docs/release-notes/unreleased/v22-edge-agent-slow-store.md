---
section: whats-new
---

## en

- **The edge agent starts with a full store on a slow disk.** It used to give up when its stored events took more than 15 seconds to open, and then started over without end. It now waits up to 10 minutes and says in its log that it is still opening them.

## es

- **El agente de borde arranca con el almacén lleno en un disco lento.** Antes se rendía si abrir los eventos guardados tardaba más de 15 segundos, y volvía a empezar sin fin. Ahora espera hasta 10 minutos e indica en su registro que todavía los está abriendo.

## zh-CN

- **存储已满且磁盘较慢时，边缘代理也能启动。** 以前，打开已存储的事件超过 15 秒时代理会放弃，然后不断重新开始。现在最多等待 10 分钟，并在日志中说明仍在打开。

---
section: whats-new
---

## en

- **Failed-event replay (Preview) stays off, with its controls prepared.** No instance accepts replays yet. `dcctl events failed replay` now asks the instance first and stops without sending anything while replay is off, and `dcctl events failed replays` lists stored replay jobs. The console's replay controls stay hidden until an instance reports that it accepts replays. Connect and disconnect events will not be replayable.

## es

- **La reproducción de eventos fallidos (Preview) sigue desactivada, con sus controles preparados.** Ninguna instancia acepta reproducciones todavía. `dcctl events failed replay` pregunta ahora primero a la instancia y se detiene sin enviar nada mientras la reproducción está desactivada, y `dcctl events failed replays` lista los trabajos de reproducción guardados. Los controles de reproducción de la consola permanecen ocultos hasta que una instancia indique que acepta reproducciones. Los eventos de conexión y desconexión no se podrán reproducir.

## zh-CN

- **失败事件重放（Preview）仍处于关闭状态，相关控件已就绪。** 目前没有实例接受重放。`dcctl events failed replay` 现在会先询问实例，在重放关闭时直接停止，不发送任何请求；`dcctl events failed replays` 可列出已保存的重放任务。在实例报告接受重放之前，控制台的重放控件保持隐藏。连接和断开事件将无法重放。

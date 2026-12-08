---
section: whats-new
---

## en

- **device-state stops cleanly at shutdown.** When shutdown began while an inactivity sweep was still running, a sweep that was already queued could start after the shutdown signal. The inactivity monitor now checks for shutdown first and does not begin another sweep.

## es

- **device-state se detiene limpiamente al apagarse.** Si el apagado comenzaba mientras aún se ejecutaba un barrido de inactividad, un barrido que ya estaba en cola podía empezar después de la señal de apagado. El monitor de inactividad ahora comprueba primero el apagado y no inicia otro barrido.

## zh-CN

- **device-state 在关闭时可以干净地停止。** 如果在不活动扫描仍在运行时开始关闭，已排队的扫描可能在关闭信号之后启动。现在不活动监控会先检查是否正在关闭，不再开始新的扫描。

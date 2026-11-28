---
section: whats-new
---

## en

- **Hourly rollup backfills complete under load.** On a busy instance, an hour whose refresh took longer than 30 seconds was cancelled on every pass, so the backfill stopped advancing and that hour's hourly rollups stayed missing. A started hour can now finish beyond the 30-second admission budget, then the worker yields before starting another hour. Completed hours remain recorded across restarts; shutdown still cancels active work. A slow hour can hold the shared backfill connection and lock longer than 30 seconds. New `rollup_hour_backfill_slow_windows_total` and `rollup_hour_backfill_timeouts_total` metrics and window-specific logs expose slow refreshes and repeated timeouts.

## es

- **El relleno histórico de agregados horarios avanza bajo carga.** En una instancia con mucha carga, una hora cuya actualización tardaba más de 30 segundos se cancelaba en cada pasada, de modo que el relleno dejaba de avanzar y faltaban los agregados horarios de esa hora. Una hora ya iniciada puede terminar aunque supere el presupuesto de admisión de 30 segundos; después, el proceso cede antes de iniciar otra hora. Las horas completadas quedan registradas entre reinicios y el apagado sigue cancelando el trabajo activo. Una hora lenta puede retener la conexión y el bloqueo compartidos durante más de 30 segundos. Las nuevas métricas `rollup_hour_backfill_slow_windows_total` y `rollup_hour_backfill_timeouts_total`, junto con registros de cada ventana, permiten detectar actualizaciones lentas y tiempos de espera agotados repetidamente.

## zh-CN

- **小时汇总历史回填可在高负载下完成。** 在高负载实例上，刷新耗时超过 30 秒的小时会在每次执行时被取消，导致回填停止推进，该小时的小时汇总一直缺失。已开始的小时刷新现在可以超过 30 秒的任务准入预算，完成后工作进程会让出执行机会，再开始下一小时。已完成的小时记录在重启后仍然保留，服务关闭仍会取消正在执行的任务。较慢的小时刷新可能占用共享回填连接和锁超过 30 秒。新增的 `rollup_hour_backfill_slow_windows_total` 和 `rollup_hour_backfill_timeouts_total` 指标以及包含具体时间窗口的日志，可用于发现慢刷新和重复超时。

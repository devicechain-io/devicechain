---
section: whats-new
---

## en

- **Daily event usage.** The rollup preserves all hours of a day while catching up after downtime. It closes an hour by the earlier of the service host clock and the database clock, so a fast clock on either side cannot finalize hours early. Recovery is protected once no v1.18 pod owns the sweep; while a v1.18 pod still runs it, a catch-up that spans days can still count fewer hours than arrived.

## es

- **Uso diario de eventos.** La agregación conserva todas las horas del día al ponerse al día tras una interrupción. Cierra una hora según el más temprano de los relojes del servidor del servicio y de la base de datos, de modo que un reloj adelantado en cualquiera de los dos no cierre horas antes de tiempo. La recuperación queda protegida cuando ningún pod v1.18 es propietario del barrido; mientras un pod v1.18 siga ejecutándolo, una puesta al día que abarque varios días puede contar menos horas de las que llegaron.

## zh-CN

- **每日事件用量。** 用量汇总在停机后补算时会保留当天所有小时的数据。它按服务主机时钟与数据库时钟中较早者来结算小时，因此任一方时钟偏快都不会导致提前结算。只有在不再有 v1.18 的 Pod 持有该清扫任务后，恢复才受到保护；在 v1.18 的 Pod 仍运行该任务期间，跨多天的补算仍可能少计已到达的小时数据。

---
section: whats-new
---

## en

- **`dcctl destroy` no longer waits for PostgreSQL's autovacuum to leave the instance's database.** When an autovacuum worker happened to be working on the instance's database, dropping it was refused with "permission denied to terminate process", and the destroy retried until the vacuum finished, which on a large database could take long enough to exhaust the destroy's wait. The destroy now ends the worker as part of the drop and proceeds. A session it cannot end, such as a superuser's, is still waited for as before.

## es

- **`dcctl destroy` ya no espera a que el autovacuum de PostgreSQL abandone la base de datos de la instancia.** Cuando un proceso de autovacuum trabajaba en ese momento sobre la base de datos de la instancia, su eliminación se rechazaba con "permission denied to terminate process" y el destroy reintentaba hasta que terminaba el vacuum, lo que en una base de datos grande podía tardar lo suficiente como para agotar la espera del destroy. Ahora el destroy finaliza ese proceso como parte de la eliminación y continúa. Una sesión que no puede finalizar, como la de un superusuario, se sigue esperando como antes.

## zh-CN

- **`dcctl destroy` 不再等待 PostgreSQL 的 autovacuum 离开实例的数据库。** 以前，如果恰好有 autovacuum 工作进程正在处理实例的数据库，删除该数据库会被拒绝并报 "permission denied to terminate process"，destroy 会一直重试到 vacuum 结束；对于大型数据库，这可能耗尽 destroy 的等待时间。现在 destroy 会在删除过程中结束该工作进程并继续执行。对于无法结束的会话（例如超级用户的会话），仍会像以前一样等待。

---
section: before-upgrade
---

## en

- **Tenant purges during the upgrade from v1.15.** A tenant purge that runs while instances are moving from v1.15 to v1.16 can fail once with a database deadlock error. The purge either completes or changes nothing, and the purge reconciler retries it automatically, so no action is needed. To avoid the error entirely, wait until the rollout has finished before starting tenant purges.

## es

- **Purgas de inquilinos durante la actualización desde v1.15.** Una purga de inquilino que se ejecute mientras las instancias pasan de v1.15 a v1.16 puede fallar una vez con un error de interbloqueo de la base de datos. La purga se completa o no cambia nada, y el reconciliador de purgas la reintenta automáticamente, por lo que no hace falta ninguna acción. Para evitar el error por completo, espere a que termine el despliegue antes de iniciar purgas de inquilinos.

## zh-CN

- **从 v1.15 升级期间的租户清除。** 在实例从 v1.15 升级到 v1.16 的过程中运行的租户清除，可能会因数据库死锁错误而失败一次。清除要么全部完成，要么不做任何更改，并且清除协调器会自动重试，因此无需任何操作。如需完全避免该错误，请等滚动升级完成后再启动租户清除。

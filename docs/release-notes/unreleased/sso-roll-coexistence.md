---
section: before-upgrade
---

## en

- **Single sign-on during the rolling upgrade.** A pod of the previous release shares the sign-in code store with upgraded pods but does not write or check the new link and session-epoch fields. A sign-in code written or redeemed by such a pod is therefore not tied to the exact identity link it was resolved through, and is not ended by a session revoke in the minute before it is redeemed. The window closes 60 seconds, plus 10 seconds of grace, after the last pod of the previous release stops; no code without those fields can be redeemed after that. Connection administration stays available for the whole rollout, so if you delete a connection or change its tenant list while pods of both releases run, check that connection's managed memberships once the rollout has finished and correct any that are wrong. Confirming a second-factor enrollment can also deadlock between a pod of the previous release and an upgraded pod; PostgreSQL aborts one side, the person sees a failure, and confirming again succeeds.

## es

- **Inicio de sesión único durante la actualización progresiva.** Un pod de la versión anterior comparte con los pods actualizados el almacén de códigos de inicio de sesión, pero no escribe ni comprueba los nuevos campos de vínculo y de época de sesión. Por tanto, un código de inicio de sesión escrito o canjeado por ese pod no queda ligado al vínculo de identidad exacto por el que se resolvió, y no lo termina una revocación de sesiones ocurrida en el minuto anterior a su canje. La ventana se cierra 60 segundos, más 10 de margen, después de que se detenga el último pod de la versión anterior; después no puede canjearse ningún código sin esos campos. La administración de conexiones sigue disponible durante todo el despliegue, así que si elimina una conexión o cambia su lista de inquilinos mientras se ejecutan pods de ambas versiones, revise las membresías gestionadas de esa conexión cuando el despliegue termine y corrija las que sean incorrectas. Confirmar el alta de un segundo factor también puede provocar un interbloqueo entre un pod de la versión anterior y uno actualizado; PostgreSQL aborta uno de los dos lados, la persona ve un fallo y al confirmar de nuevo funciona.

## zh-CN

- **滚动升级期间的单点登录。** 上一版本的 Pod 与已升级的 Pod 共用登录码存储，但不会写入或检查新增的链接和会话纪元字段。因此，由这类 Pod 写入或兑换的登录码不会绑定到其解析时所经过的确切身份链接，兑换前一分钟内发生的会话撤销也不会使其失效。该窗口在最后一个上一版本 Pod 停止后 60 秒（另加 10 秒宽限）关闭，此后不再能兑换缺少这些字段的登录码。连接管理在整个滚动升级期间保持可用，因此如果在两个版本的 Pod 同时运行期间删除了某个连接或更改了其租户列表，请在升级完成后检查该连接的受管成员关系，并更正有误的项。确认第二因素注册时，上一版本的 Pod 与已升级的 Pod 之间也可能发生死锁；PostgreSQL 会中止其中一方，用户会看到一次失败，再次确认即可成功。

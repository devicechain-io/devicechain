---
section: before-upgrade
---

## en

- **Deleting a tenant after reusing its token.** The system now always selects the newest
  deletion for that token, even if the clock moves back. If the clock ran ahead, the token
  may stay reserved longer. The hold starts no earlier than the recorded deletion time.
  During the upgrade, if an older server tries to reuse the same timestamp or an earlier one,
  the system refuses the deletion and leaves the tenant unchanged. Retry after the upgrade.

## es

- **Eliminar un inquilino tras reutilizar su token.** El sistema ahora siempre selecciona
  la eliminación más reciente de ese token, aunque el reloj retroceda. Si el reloj se adelantó,
  el token puede quedar reservado más tiempo. El plazo de reserva no empieza antes de la hora
  de eliminación registrada. Durante la actualización, si un servidor antiguo intenta usar
  la misma marca de tiempo o una anterior, el sistema rechaza la eliminación y el inquilino
  queda sin cambios. Vuelva a intentarlo después de la actualización.

## zh-CN

- **删除使用了旧令牌的租户。** 现在，即使时钟回拨，系统也始终选择该令牌对应的最新删除记录。
  如果时钟曾经走快，令牌的保留时间可能会延长。保留期最早从记录的删除时间开始计算。
  升级期间，如果旧版服务器尝试使用与上次相同或更早的时间戳，系统会拒绝删除，租户保持不变。
  请在升级完成后重试。

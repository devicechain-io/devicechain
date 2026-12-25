---
section: whats-new
---

## en

- **Device update deadlines.** Update attempts expire according to the database clock. The deadline sweep gives each tenant a turn, so one tenant's backlog or repeated write failures cannot prevent another tenant's overdue attempts from expiring.

## es

- **Plazos de actualización de dispositivos.** Los intentos de actualización caducan según el reloj de la base de datos. La revisión de plazos da un turno a cada inquilino, de modo que la acumulación de intentos o los fallos de escritura repetidos de un inquilino no impiden que caduquen los intentos vencidos de otro.

## zh-CN

- **设备更新期限。** 更新尝试按数据库时钟判定是否超时。期限扫描会轮流处理各租户的更新尝试，单个租户的积压或反复写入失败不会妨碍其他租户的逾期尝试进入超时状态。

---
section: whats-new
---

## en

- **Database snapshots.** When choosing a backup for recovery at the start of the retention window,
  the operator now skips backups already being deleted. If the window is too large to represent,
  the operator reports `SnapshotRetentionInvalid`, keeps all snapshots for that schedule and leaves
  the last successful check time unchanged.

## es

- **Instantáneas de la base de datos.** Al elegir una copia de seguridad para recuperar los datos al
  inicio del período de retención, el operador ahora descarta las copias que ya se están eliminando.
  Si el período supera el límite admitido, el operador emite `SnapshotRetentionInvalid`, conserva
  todas las instantáneas de esa programación y mantiene la hora de la última comprobación correcta.

## zh-CN

- **数据库快照。** 选择用于恢复到保留期起点的备份时，Operator 现在会跳过正在删除的备份。
  如果保留期超出可表示的范围，Operator 会报告 `SnapshotRetentionInvalid`，保留该计划的所有快照，
  并保持上次成功检查的时间不变。

---
section: whats-new
---

## en

- **Less work during periodic device cleanup.** Orphaned device attributes are now selected separately from live and deleted rows using tenant indexes. A tenant with no orphans no longer scans other tenants' attributes during each cleanup pass.

## es

- **Menos trabajo durante la limpieza periódica de dispositivos.** Los atributos huérfanos de dispositivos se seleccionan ahora por separado entre las filas activas y eliminadas mediante índices por tenant. Un tenant sin atributos huérfanos ya no recorre los atributos de otros tenants en cada pasada de limpieza.

## zh-CN

- **减少定期设备清理的扫描开销。** 清理孤立设备属性时，现在使用租户索引分别从未删除和已删除的行中选择候选项。没有孤立属性的租户在每轮清理中不再扫描其他租户的属性。

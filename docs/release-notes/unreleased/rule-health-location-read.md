---
section: before-upgrade
order: 9
---

## en

- **Rule health follows `location:read`.** When and how often a rule that reads positions fired is now shown only to a caller that also holds `location:read`, as its alarms and live detections already are. For everyone else, `ruleHealth` returns null and a fire count of 0, and `message` says they are withheld.

## es

- **La salud de las reglas respeta `location:read`.** Cuándo y cuántas veces se disparó una regla que lee posiciones solo se muestra ahora a quien además tiene `location:read`, igual que sus alarmas y detecciones en vivo. Para los demás, `ruleHealth` devuelve null y un conteo de disparos de 0, y `message` indica que se han retenido.

## zh-CN

- **规则健康状态遵循 `location:read`。** 对于读取位置的规则，其触发时间和次数现在只对同时拥有 `location:read` 的调用方显示，与其告警和实时检测一致。对其他人，`ruleHealth` 返回 null，触发次数为 0，并由 `message` 说明已隐藏。

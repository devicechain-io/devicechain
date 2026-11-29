---
section: whats-new
---

## en

- **The intent bulk-change readiness query now answers `false` while a writer-protocol default is set.** `intentBulkChangeReadiness` checks the same database-level and role-level settings that starting a bulk change checks. A default for `devicechain.attr_protocol` on the database, or on a role in it, makes every writer look like a protocol writer, so a bulk change refuses to start while one is set. The query now answers `ready: false` in that case, where it could previously answer `true`, and answers `true` again once the default is removed.

## es

- **La consulta de disponibilidad de cambios masivos para intenciones ahora responde `false` mientras hay un valor predeterminado del protocolo de escritura.** `intentBulkChangeReadiness` comprueba los mismos ajustes a nivel de base de datos y de rol que comprueba el inicio de un cambio masivo. Un valor predeterminado de `devicechain.attr_protocol` en la base de datos, o en un rol dentro de ella, hace que todo escritor parezca un escritor del protocolo, por lo que un cambio masivo se niega a iniciarse mientras exista. La consulta ahora responde `ready: false` en ese caso, donde antes podía responder `true`, y vuelve a responder `true` cuando se elimina el valor predeterminado.

## zh-CN

- **当设置了写入协议默认值时，意图批量变更就绪查询现在返回 `false`。** `intentBulkChangeReadiness` 会检查与启动批量变更时相同的数据库级和角色级设置。在数据库上（或在该数据库中的某个角色上）为 `devicechain.attr_protocol` 设置的默认值会让每个写入方都被视为协议写入方，因此只要存在这样的默认值，批量变更就会拒绝启动。此时查询现在返回 `ready: false`（此前可能返回 `true`），移除该默认值后会再次返回 `true`。

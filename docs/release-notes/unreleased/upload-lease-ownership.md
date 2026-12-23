---
section: whats-new
---

## en

- **Two artifact uploads can no longer be mistaken for one.** An artifact upload lease is now identified by an ID stored beside its start time, and completing or releasing an upload checks both. Before, the start time alone identified the holder, so two claims that landed on the same microsecond, or a claim that reused an old time after a clock correction, could be taken for the same upload. The upgrade adds a nullable `upload_lease_id` column to the update-management artifacts table. During a rolling upgrade, replicas that still run the previous release keep claiming by start time alone and leave an old ID in the row; the new replicas still refuse the former holder in that case, and an old replica can still complete or release its own claim. Right after the column is added, a replica of the previous release can get one PostgreSQL `0A000` error on an artifact read it had already cached; retry the request and it works.

## es

- **Dos cargas de artefactos ya no pueden confundirse con una sola.** Ahora un arrendamiento de carga de artefacto se identifica con un ID guardado junto a su hora de inicio, y completar o liberar una carga comprueba ambos. Antes, la hora de inicio por sí sola identificaba al titular, de modo que dos reclamaciones en el mismo microsegundo, o una reclamación que reutilizara una hora antigua tras una corrección del reloj, podían tomarse por la misma carga. La actualización añade una columna `upload_lease_id` que admite nulos a la tabla de artefactos de update-management. Durante una actualización gradual, las réplicas que aún ejecutan la versión anterior siguen reclamando solo por la hora de inicio y dejan un ID antiguo en la fila; las réplicas nuevas siguen rechazando al titular anterior en ese caso, y una réplica antigua puede completar o liberar su propia reclamación. Justo después de añadir la columna, una réplica de la versión anterior puede recibir un error `0A000` de PostgreSQL en una lectura de artefacto que ya tenía en caché; repite la solicitud y funcionará.

## zh-CN

- **两次制品上传不会再被误认为同一次。** 制品上传租约现在由与开始时间一同存储的 ID 标识，完成或释放上传时会同时检查两者。此前仅凭开始时间识别持有者，因此落在同一微秒的两次申请，或时钟校正后重用旧时间的申请，可能被当作同一次上传。升级会在 update-management 的制品表中新增一个可为空的 `upload_lease_id` 列。滚动升级期间，仍运行上一版本的副本继续只按开始时间申请，并在行中留下旧 ID；此时新副本仍会拒绝前一个持有者，旧副本也仍可完成或释放自己的申请。新增该列后，上一版本的副本对已缓存的制品读取可能会收到一次 PostgreSQL `0A000` 错误；重试请求即可。

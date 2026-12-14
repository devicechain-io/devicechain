---
section: whats-new
---

## en

- **Tenant deletion.** A delayed purge stops when another replica has completed the deletion, protecting messages sent by a new tenant using the same token. If a purge cannot save a sweep result, the next clean sweep restarts both the settling period and the token hold.

## es

- **Eliminación de inquilinos.** Si otra réplica ya ha completado la eliminación, una purga retrasada se detiene para proteger los mensajes de un nuevo inquilino que use el mismo token. Si no se puede guardar el resultado de un barrido, el siguiente barrido que confirme que no quedan datos reinicia tanto el período de estabilización como el de reserva del token.

## zh-CN

- **租户删除。** 如果其他副本已完成删除，延迟执行的清理任务会停止，以保护复用同一令牌的新租户发送的消息。如果无法保存清理结果，下次确认数据已清空时，系统会重新计算稳定等待期和令牌保留期。

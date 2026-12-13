---
section: before-upgrade
---

## en

- **Cross-tenant event envelopes are reported without their contents once every event-management pod is upgraded.** An event envelope whose tenant does not match its subject is refused for storage and reported on the failed-events list of the subject's tenant. Upgraded pods now report the refusal with no payload and with an error that names neither tenant. Pods still on the previous release keep the envelope's contents in the report until the rollout completes. Such an envelope should never occur. If your logs show an envelope refused for a tenant mismatch during the upgrade, review that tenant's failed events from the rollout window.

## es

- **Los sobres de eventos de otro inquilino se notifican sin su contenido cuando todos los pods de event-management están actualizados.** Un sobre de eventos cuyo inquilino no coincide con su asunto se rechaza para almacenamiento y se notifica en la lista de eventos fallidos del inquilino del asunto. Los pods actualizados notifican ahora el rechazo sin carga útil y con un error que no nombra a ningún inquilino. Los pods que siguen en la versión anterior conservan el contenido del sobre en el informe hasta que termina el despliegue. Un sobre así no debería producirse nunca. Si sus registros muestran un sobre rechazado por no coincidir el inquilino durante la actualización, revise los eventos fallidos de ese inquilino del periodo del despliegue.

## zh-CN

- **所有 event-management Pod 升级后，跨租户事件信封的报告将不再包含其内容。** 租户与其主题不符的事件信封会被拒绝存储，并在主题所属租户的失败事件列表中报告。已升级的 Pod 现在报告此类拒绝时不附带负载，错误信息也不会提及任何租户。仍运行上一版本的 Pod 在推出完成前仍会在报告中保留信封内容。此类信封本不应出现。如果日志显示升级期间有信封因租户不符而被拒绝，请检查该租户在推出期间的失败事件。

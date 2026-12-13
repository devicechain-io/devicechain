---
section: whats-new
---

## en

- **`dcctl destroy` stops if the instance changed after you confirmed.** Destroy asks for confirmation before it takes the cluster lock. If another operator destroys or rebuilds the instance in between, destroy now stops before it removes anything and asks you to run it again. A destroy that stops because another operation holds the lock no longer leaves the local marker that made `dcctl bootstrap` and `dcctl upgrade` refuse the instance.

## es

- **`dcctl destroy` se detiene si la instancia cambió después de tu confirmación.** Destroy pide confirmación antes de tomar el bloqueo del clúster. Si otro operador destruye o reconstruye la instancia entretanto, destroy ahora se detiene antes de eliminar nada y te pide que lo vuelvas a ejecutar. Un destroy que se detiene porque otra operación mantiene el bloqueo ya no deja el marcador local que hacía que `dcctl bootstrap` y `dcctl upgrade` rechazaran la instancia.

## zh-CN

- **确认之后实例若有变化，`dcctl destroy` 会停止。** destroy 在取得集群锁之前请求确认。如果在此期间另一位运维人员销毁或重建了该实例，destroy 现在会在删除任何内容之前停止，并提示你重新运行。因其他操作持有锁而停止的 destroy 不再留下本地标记，此前该标记会导致 `dcctl bootstrap` 和 `dcctl upgrade` 拒绝该实例。

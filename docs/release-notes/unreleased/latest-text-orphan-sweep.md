---
section: before-upgrade
---

## en

- **Long latest STRING copies of devices deleted mid-rollout are cleaned up.** While old and new device-state pods overlap, an old pod that handles a device's deletion removes the device's live state but not the separate copy a new pod stored for text longer than 256 bytes. The device-state orphan sweep, which runs every ten minutes, now also removes any such copy that no current reading names, so nothing is left behind once the rollout completes. The copy is never served in the meantime.

## es

- **Se limpian las copias de lecturas STRING largas de los dispositivos eliminados en mitad del despliegue.** Mientras conviven pods antiguos y nuevos de device-state, un pod antiguo que procesa la eliminación de un dispositivo borra su estado en vivo, pero no la copia aparte que un pod nuevo guardó para los textos de más de 256 bytes. El barrido de huérfanos de device-state, que se ejecuta cada diez minutos, ahora también elimina cualquier copia de ese tipo que ninguna lectura actual referencie, de modo que no queda nada pendiente al terminar el despliegue. Mientras tanto, esa copia nunca se sirve.

## zh-CN

- **清理滚动升级期间被删除设备的长 STRING 最新读数副本。** 新旧 device-state pod 并存期间，若由旧 pod 处理设备删除，它会删除该设备的实时状态，但不会删除新 pod 为超过 256 字节的文本另存的副本。device-state 的孤儿清理每十分钟运行一次，现在也会删除所有不被任何当前读数引用的此类副本，因此升级完成后不会遗留数据。在此期间，这些副本从不对外提供。

---
section: whats-new
---

## en

- **A deleted parent stays deleted.** A write that names a parent looked up earlier in the same request no longer writes that parent back if it was deleted in the meantime. This covers creating a device, a device credential, an area, an asset, a customer, or a command, metric or detection-rule definition, and opening, reopening, cancelling or redeeming a device claim. Such a write now fails because its parent no longer exists. Definitions and claims are the exception: they record a parent that is gone, as they did when the parent was deleted after the write.
- **A provisioning profile never outlives its device type.** Creating a profile, or moving one to another type, now fails with "not found" if the type is deleted before the profile is saved. Deleting a type while a profile that names it is being saved now waits for that save and is then refused because the type is in use. Before, either race could leave a profile naming a deleted type, and every registration through it failed.
- During a rolling upgrade, pods of the previous release keep the old behaviour until they are replaced.

## es

- **Un elemento padre eliminado sigue eliminado.** Una escritura que nombra un elemento padre consultado antes en la misma solicitud ya no vuelve a escribirlo si se eliminó entretanto. Esto cubre la creación de un dispositivo, una credencial de dispositivo, un área, un activo, un cliente o una definición de comando, métrica o regla de detección, y la apertura, reapertura, cancelación o canje de una reclamación de dispositivo. Esa escritura falla ahora porque su elemento padre ya no existe. Las definiciones y las reclamaciones son la excepción: registran un elemento padre que ya no existe, igual que cuando el padre se elimina después de la escritura.
- **Un perfil de aprovisionamiento nunca sobrevive a su tipo de dispositivo.** Crear un perfil, o cambiarlo a otro tipo, falla ahora con «no encontrado» si el tipo se elimina antes de guardar el perfil. Eliminar un tipo mientras se guarda un perfil que lo nombra espera ahora a que termine ese guardado y después se rechaza porque el tipo está en uso. Antes, cualquiera de las dos carreras podía dejar un perfil que nombraba un tipo eliminado, y todos los registros a través de él fallaban.
- Durante una actualización gradual, los pods de la versión anterior mantienen el comportamiento anterior hasta que se reemplazan.

## zh-CN

- **已删除的父项保持删除状态。** 如果某次写入引用了同一请求中较早查到的父项，而该父项在此期间已被删除，系统不再将其重新写回。这适用于创建设备、设备凭据、区域、资产、客户，或命令、指标、检测规则定义，以及发起、重新发起、取消或兑现设备认领。此类写入现在会失败，因为其父项已不存在。定义和认领是例外：它们会记录一个已不存在的父项，与父项在写入之后被删除时的情况相同。
- **预配配置文件不会比其设备类型存在得更久。** 创建配置文件或将其改为另一类型时，如果该类型在配置文件保存之前被删除，现在会以“未找到”失败。在保存引用某类型的配置文件期间删除该类型，现在会等待保存完成，然后因该类型仍在使用而被拒绝。此前，这两种竞争都可能留下引用已删除类型的配置文件，经由它的所有注册都会失败。
- 在滚动升级期间，上一版本的 Pod 在被替换之前保持原有行为。

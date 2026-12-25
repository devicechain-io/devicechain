---
section: whats-new
order: 254
---

## en

- **Safer instance removal.** `dcctl destroy` stops if Helm reports an uninstall error other than a confirmed missing release, or if the release record remains. Infrastructure and database teardown wait until the release is confirmed gone.

## es

- **Eliminación de instancias más segura.** `dcctl destroy` se detiene si Helm devuelve un error de desinstalación distinto de una ausencia confirmada del release o si su registro todavía existe. La infraestructura y la base de datos se eliminan una vez confirmada la ausencia del release.

## zh-CN

- **更安全地删除实例。** 如果 Helm 报告了发布不存在以外的卸载错误，或卸载后仍能查到发布记录，`dcctl destroy` 会停止。确认发布已不存在后，才会继续删除基础设施和数据库。

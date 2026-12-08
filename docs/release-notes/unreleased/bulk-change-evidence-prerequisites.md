---
section: before-upgrade
---

## en

- **Signed bulk-change evidence needs a staging disk and an initialized issuer.** The evidence routes and a disk-backed staging volume are installed by default, but downloads are refused until the instance operator has initialized the evidence issuer, and that call is an identity-token API that `dcctl` reaches only over HTTPS. Before first use, check that the cluster can give device-management's pods the disk: the chart mounts a `320Mi` emptyDir in device-management only (the root filesystem stays read-only), and `functionalAreas.device-management.evidenceSpoolMiB` sets its size between 288 and 65,536 MiB. The 288 MiB minimum covers two 128 MiB downloads plus 32 MiB for filesystem overhead. Both `dcctl bootstrap --values` and `dcctl upgrade --values` accept this key. Then initialize the issuer, grant `device:read` and `fleet:export-evidence` to the members who need them, and give auditors the trust document and issuer ID.

## es

- **La evidencia firmada de cambios masivos necesita un disco de preparación y un emisor inicializado.** Las rutas de evidencia y un volumen de preparación respaldado en disco se instalan por defecto, pero las descargas se rechazan hasta que el operador de la instancia haya inicializado el emisor de evidencia, y esa llamada es una API con token de identidad a la que `dcctl` solo llega por HTTPS. Antes del primer uso, compruebe que el clúster puede dar ese disco a los pods de device-management: el chart monta un emptyDir de `320Mi` solo en device-management (el sistema de archivos raíz sigue siendo de solo lectura), y `functionalAreas.device-management.evidenceSpoolMiB` fija su tamaño entre 288 y 65.536 MiB. El mínimo de 288 MiB cubre dos descargas de 128 MiB más 32 MiB para la sobrecarga del sistema de archivos. Tanto `dcctl bootstrap --values` como `dcctl upgrade --values` aceptan esta clave. Después inicialice el emisor, conceda `device:read` y `fleet:export-evidence` a los miembros que los necesiten y entregue a los auditores el documento de confianza y el ID del emisor.

## zh-CN

- **签名的批量变更证据需要暂存磁盘和已初始化的签发者。** 证据路由和基于磁盘的暂存卷默认安装，但在实例运维人员初始化证据签发者之前，所有下载都会被拒绝；该调用是使用身份令牌的 API，`dcctl` 只能通过 HTTPS 访问。首次使用之前，请确认集群能为 device-management 的 Pod 提供该磁盘：chart 只在 device-management 中挂载一个 `320Mi` 的 emptyDir（根文件系统仍为只读），`functionalAreas.device-management.evidenceSpoolMiB` 可在 288 至 65,536 MiB 之间设置其大小。288 MiB 的最小值可容纳两个 128 MiB 的下载，并为文件系统开销预留 32 MiB。`dcctl bootstrap --values` 和 `dcctl upgrade --values` 都接受该键。然后初始化签发者，把 `device:read` 和 `fleet:export-evidence` 授予需要的成员，并把信任文档和签发者 ID 交给审计人员。

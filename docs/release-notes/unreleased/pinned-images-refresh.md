---
section: whats-new
---

## en

- **The pinned base image and the default in-cluster MinIO image moved to newer builds.** The base image of every published DeviceChain image and the default image of the in-cluster object store used for backups are both pinned by digest, and both pins now point at newer upstream builds that carry current security fixes. An instance that uses the default object store image pulls the new one the next time its object store is applied; the cluster root offers no override for it.

## es

- **La imagen base fijada y la imagen predeterminada de MinIO en el clúster pasaron a compilaciones más recientes.** La imagen base de todas las imágenes publicadas de DeviceChain y la imagen predeterminada del almacén de objetos del clúster que se usa para las copias de seguridad están fijadas por digest, y ambas apuntan ahora a compilaciones más recientes que incluyen correcciones de seguridad actuales. Una instancia que usa la imagen predeterminada del almacén de objetos descarga la nueva la próxima vez que se aplique su almacén de objetos; la raíz del clúster no ofrece ninguna opción para sustituirla.

## zh-CN

- **固定的基础镜像和集群内 MinIO 默认镜像已更新为较新的构建。** 所有已发布的 DeviceChain 镜像的基础镜像，以及用于备份的集群内对象存储的默认镜像，都按摘要固定，现在两者都指向包含最新安全修复的较新上游构建。使用默认对象存储镜像的实例会在下次应用其对象存储时拉取新镜像；集群根不提供覆盖该镜像的选项。

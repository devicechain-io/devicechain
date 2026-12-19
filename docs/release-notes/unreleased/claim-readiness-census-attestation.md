---
section: whats-new
---

## en

- **Writer census recognises the release's own workloads.** With the census enabled and a release catalogue present, `tenantControlAdmissionReadiness` no longer reports every pod that holds the shared database login as a possible device-management or command-delivery writer.
  - The catalogue counts only if it attests user-management's own pod, and only if it names both owners and user-management. Otherwise it is ignored.
  - A pod of another area is left out only when it is running, ready, not terminating and has an address, and when every container (regular, init and ephemeral) meets all of these conditions:
    - It is declared with a catalogue image pinned by its index digest.
    - It keeps that image's own entrypoint.
    - It is reported running that same image or one of the image's platform images.
  - Any unknown image, sidecar, debug container, overridden entrypoint, or missing or extra status keeps the pod a possible writer, as before. So does a pod that is waiting, failed, not ready or terminating.
  - A pod counts as device-management's or command-delivery's own, and is always probed, when its labels or a container's name say so, or when any of its containers or statuses names that area's image repository at any version. This applies whether or not the pod holds a credential the census recognises.
  - Only an owner whose own release image the catalogue attests may supply the area's store evidence.
- **Changes that apply with or without a catalogue:**
  - An inventory with no such trusted owner reports `WRITER_INVENTORY_UNAVAILABLE`. Without a catalogue, an owner identified by its labels or container name counts as trusted, as before.
  - A pod counts as departed only when every container it declares has a terminated status.
  - Without a catalogue, no pod is left out.
- During a rolling upgrade, the census reports `LIVE_OLD_WRITER` for owners that reply with writer protocol 1. Unknown images and unverifiable writers still block readiness. Protocol 2 writers continue to report `canEnforce: false`. Claims remain in SHADOW.

## es

- **El censo de escritores reconoce las cargas de trabajo de la propia versión.** Con el censo activado y un catálogo de versión presente, `tenantControlAdmissionReadiness` ya no informa de todos los pods que tienen el inicio de sesión compartido de la base de datos como posibles escritores de device-management o command-delivery.
  - El catálogo solo cuenta si certifica el propio pod de user-management y si nombra a ambos propietarios y a user-management. En caso contrario, se ignora.
  - Un pod de otra área solo se excluye cuando está en ejecución, listo, no se está terminando y tiene dirección, y cuando todos sus contenedores (normales, de inicialización y efímeros) cumplen todas estas condiciones:
    - Está declarado con una imagen del catálogo fijada por el digest de su índice.
    - Conserva el punto de entrada propio de esa imagen.
    - Se informa ejecutando esa misma imagen o una de sus imágenes por plataforma.
  - Cualquier imagen desconocida, sidecar, contenedor de depuración, punto de entrada reemplazado, o estado ausente o sobrante mantiene el pod como posible escritor, como antes. Lo mismo ocurre con un pod en espera, fallido, no listo o terminándose.
  - Un pod cuenta como propio de device-management o de command-delivery, y siempre se sondea, cuando sus etiquetas o el nombre de un contenedor lo indican, o cuando alguno de sus contenedores o estados nombra el repositorio de imágenes de esa área, en cualquier versión. Esto se aplica tenga o no una credencial que el censo reconozca.
  - Solo un propietario cuya propia imagen de la versión certifica el catálogo puede aportar la evidencia de almacén del área.
- **Cambios que se aplican con o sin catálogo:**
  - Un inventario sin ningún propietario de confianza de ese tipo informa `WRITER_INVENTORY_UNAVAILABLE`. Sin catálogo, un propietario identificado por sus etiquetas o por el nombre de su contenedor cuenta como de confianza, como antes.
  - Un pod solo se considera retirado cuando todos los contenedores que declara tienen un estado terminado.
  - Sin catálogo, no se excluye ningún pod.
- Durante una actualización gradual, el censo informa `LIVE_OLD_WRITER` para los propietarios que responden con el protocolo de escritura 1. Las imágenes desconocidas y los escritores que no se pueden verificar siguen bloqueando la preparación. Los escritores del protocolo 2 siguen indicando `canEnforce: false`. Las reclamaciones permanecen en SHADOW.

## zh-CN

- **写入方普查可识别本版本自己的工作负载。** 启用普查且存在版本目录时，`tenantControlAdmissionReadiness` 不再把每个持有共享数据库登录的 Pod 都报告为 device-management 或 command-delivery 的潜在写入方。
  - 只有当目录证明了 user-management 自身的 Pod，并且列出了两个所有者区域和 user-management 时，目录才会生效；否则将被忽略。
  - 其他区域的 Pod 只有在正在运行、已就绪、未处于终止中、已有地址，并且其所有容器（常规、初始化和临时容器）都满足以下全部条件时，才会被排除：
    - 以按索引摘要固定的目录镜像声明。
    - 保留该镜像自身的入口点。
    - 状态显示运行的正是该镜像或其某个平台镜像。
  - 任何未知镜像、边车容器、调试容器、被替换的入口点、缺失或多余的状态，都会像以前一样使该 Pod 保留为潜在写入方。处于等待、失败、未就绪或终止中的 Pod 也是如此。
  - 当 Pod 的标签或某个容器的名称表明它属于 device-management 或 command-delivery，或者它的任一容器或状态指向该区域的镜像仓库（任何版本）时，该 Pod 被视为该区域自己的副本，并且始终会被探测。无论它是否持有普查能识别的凭据，都是如此。
  - 只有目录证明其运行本版本自身镜像的所有者副本，才能提供该区域的存储证据。
- **无论是否有目录都适用的变化：**
  - 如果清单中没有这样的可信所有者，则报告 `WRITER_INVENTORY_UNAVAILABLE`。没有目录时，通过标签或容器名称识别的所有者与以前一样被视为可信。
  - 只有当 Pod 声明的每个容器都有已终止状态时，才视为已退出。
  - 没有目录时，不会排除任何 Pod。
- 滚动升级期间，普查会将使用写入协议 1 响应的所有者副本标记为 `LIVE_OLD_WRITER`。未知镜像和无法验证的写入方仍会阻止就绪。使用协议 2 的写入方仍报告 `canEnforce: false`。声明保持在 SHADOW 模式。

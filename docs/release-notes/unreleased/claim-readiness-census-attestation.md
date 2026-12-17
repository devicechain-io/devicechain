---
section: whats-new
---

## en

- **Writer census recognises the release's own workloads.** With the census enabled and a release catalogue present, `tenantControlAdmissionReadiness` no longer reports every pod that holds the shared database login as a possible device-management or command-delivery writer. A pod of another area is left out only when it is running, not terminating, has an address, and every one of its containers (regular, init and ephemeral) is declared with a catalogue image pinned by digest and is reported running that same image or one of its platform images. Any unknown image, sidecar, debug container, missing or extra status, or a waiting, failed or terminating pod keeps it a possible writer, as before. A pod running device-management's or command-delivery's image is probed as that area's own, whatever its labels. Store evidence is now taken only from the area's own replicas, and an inventory with none of them reports `WRITER_INVENTORY_UNAVAILABLE`. Without a catalogue the census behaves as before. No tenant can become ready yet: every writer still reports that it cannot enforce, and claims remain in SHADOW.

## es

- **El censo de escritores reconoce las cargas de trabajo de la propia versión.** Con el censo activado y un catálogo de versión presente, `tenantControlAdmissionReadiness` ya no informa de todos los pods que tienen el inicio de sesión compartido de la base de datos como posibles escritores de device-management o command-delivery. Un pod de otra área solo se excluye cuando está en ejecución, no se está terminando, tiene dirección y todos sus contenedores (normales, de inicialización y efímeros) están declarados con una imagen del catálogo fijada por digest y se informan ejecutando esa misma imagen o una de sus imágenes por plataforma. Cualquier imagen desconocida, sidecar, contenedor de depuración, estado ausente o sobrante, o un pod en espera, fallido o terminándose, lo mantiene como posible escritor, como antes. Un pod que ejecuta la imagen de device-management o de command-delivery se sondea como propio de esa área, sean cuales sean sus etiquetas. La evidencia de almacén ahora solo se toma de las réplicas propias del área, y un inventario sin ninguna de ellas informa `WRITER_INVENTORY_UNAVAILABLE`. Sin catálogo, el censo se comporta como antes. Ningún tenant puede quedar listo todavía: todos los escritores siguen indicando que no pueden aplicar la restricción, y las reclamaciones siguen en SHADOW.

## zh-CN

- **写入方普查可识别本版本自己的工作负载。** 启用普查且存在版本目录时，`tenantControlAdmissionReadiness` 不再把每个持有共享数据库登录的 Pod 都报告为 device-management 或 command-delivery 的潜在写入方。其他区域的 Pod 只有在以下条件全部满足时才会被排除：正在运行、未处于终止中、已有地址，并且其所有容器（常规、初始化和临时容器）都以按摘要固定的目录镜像声明，且状态显示运行的正是该镜像或其某个平台镜像。任何未知镜像、边车容器、调试容器、缺失或多余的状态，或处于等待、失败或终止中的 Pod，都会像以前一样保留为潜在写入方。运行 device-management 或 command-delivery 镜像的 Pod，无论标签如何，都会作为该区域自己的副本被探测。存储证据现在只取自该区域自己的副本；如果清单中一个也没有，则报告 `WRITER_INVENTORY_UNAVAILABLE`。没有目录时，普查行为与以前相同。目前还没有租户能够就绪：每个写入方仍报告无法执行强制，声明仍处于 SHADOW 模式。

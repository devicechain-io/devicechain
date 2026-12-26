---
section: whats-new
---

## en

- **A start time and a maintenance window for a firmware rollout.** A rollout can wait for a start time and work only inside weekly openings, with holidays, in one time zone or in each device's own (its `timezone` attribute, or that of its area). Set them in **New rollout** in the console, or in `createUpdateRollout`. A device that is downloading when the window closes finishes the download and waits for the next opening before it installs. The assignment carries the window in two new fields, `opensAt` and `closesAt`, that the device must respect: a device that ignores them installs as soon as the image is verified. Before it installs, the device asks with a `syncId` in its `sync` and waits for the assignment that repeats it. A device that refuses unknown fields, as the reference device of v2.0 does, refuses the update. Assignments and syncs without a window are unchanged. See [A start time and a maintenance window](../concepts/over-the-air-updates.md#rollout-windows). While an upgrade from an earlier version is in progress, wait until it has finished before you create such a rollout.

## es

- **Una hora de inicio y una ventana de mantenimiento para un despliegue de firmware.** Un despliegue puede esperar a una hora de inicio y trabajar solo dentro de aperturas semanales, con días festivos, en una zona horaria o en la de cada dispositivo (su atributo `timezone` o el de su área). Se definen en **Nuevo despliegue**, en la consola, o en `createUpdateRollout`. Un dispositivo que está descargando cuando la ventana se cierra termina la descarga y espera a la siguiente apertura para instalar. La asignación lleva la ventana en dos campos nuevos, `opensAt` y `closesAt`, que el dispositivo debe respetar: uno que los ignora instala en cuanto la imagen está verificada. Antes de instalar, el dispositivo pregunta con un `syncId` en su `sync` y espera la asignación que lo repite. Un dispositivo que rechaza campos desconocidos, como el dispositivo de referencia de v2.0, rechaza la actualización. Las asignaciones y los sync sin ventana no cambian. Consulta [Una hora de inicio y una ventana de mantenimiento](../concepts/over-the-air-updates.md#rollout-windows). Mientras se actualiza desde una versión anterior, espera a que termine antes de crear un despliegue así.

## zh-CN

- **固件发布的开始时间和维护窗口。**发布可以等到某个开始时间，并且只在每周的开放时段内进行，可排除节假日，时区可以统一，也可以按每台设备自己的时区（设备或其所在区域的 `timezone` 属性）。可在控制台的**新建推出**或 `createUpdateRollout` 中设置。窗口关闭时正在下载的设备会完成下载，并等到下次打开再安装。分配消息用两个新字段 `opensAt` 和 `closesAt` 携带窗口，设备必须遵守：忽略它们的设备会在校验完镜像后立即安装。安装之前，设备在 `sync` 中带上 `syncId` 提问，并等待重复该值的分配。拒绝未知字段的设备（例如 v2.0 的参考设备）会拒绝该更新。没有窗口的分配和 sync 不变。参见[开始时间和维护窗口](../concepts/over-the-air-updates.md#rollout-windows)。从早期版本升级时，请等升级完成后再创建这样的发布。

---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **`dcctl upgrade` now takes the cluster lock before it writes anything, and `dcctl install` and `dcctl upgrade` stop if they lose it.** An upgrade refuses to start when it cannot take the lock, and says that nothing has been changed. If another `dcctl` run is still alive, stop that process first: a live run keeps renewing the lock and cannot be reclaimed. If a run was killed and left the lock behind, take it with `dcctl instances reclaim`, which waits one lease duration and asks you to type the holder back. Both commands re-confirm they still hold the lock before each batch of cluster writes, so a run that was reclaimed by another operator stops before its next write. A write already in flight is not cancelled. A dry run takes no lock.

## es

- **`dcctl upgrade` toma ahora el bloqueo del clúster antes de escribir nada, y `dcctl install` y `dcctl upgrade` se detienen si lo pierden.** Una actualización se niega a empezar cuando no puede tomar el bloqueo y avisa de que no se ha cambiado nada. Si otra ejecución de `dcctl` sigue activa, detenga primero ese proceso: una ejecución activa renueva el bloqueo y no se puede recuperar. Si una ejecución se interrumpió y dejó el bloqueo, tómelo con `dcctl instances reclaim`, que espera la duración de un arrendamiento y le pide que escriba de nuevo el titular. Ambos comandos vuelven a confirmar que conservan el bloqueo antes de cada lote de escrituras en el clúster, de modo que una ejecución recuperada por otro operador se detiene antes de su siguiente escritura. Una escritura ya en curso no se cancela. Una simulación no toma el bloqueo.

## zh-CN

- **`dcctl upgrade` 现在会在写入任何内容之前获取集群锁，`dcctl install` 和 `dcctl upgrade` 在失去该锁后会停止。** 升级在无法获取集群锁时会拒绝开始，并说明尚未做任何更改。如果另一个 `dcctl` 进程仍在运行，请先停止它：运行中的进程会持续续期，无法被接管。如果某次运行被中止并遗留了锁，请使用 `dcctl instances reclaim` 接管，该命令会等待一个租约时长，并要求您重新输入持有者名称。两个命令都会在每批集群写入之前再次确认仍持有该锁，因此被其他操作员接管的运行会在下一次写入前停止。已在进行中的写入不会被取消。试运行不会获取该锁。

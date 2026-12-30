---
section: before-upgrade
---

## en

- **Multi-floor building plans.** Keep `buildingsPreview.v2Writes` off until all readers and recovery tools support v2. Enable it in a separate upgrade with `buildingsPreview.enabled` on. Turning it off blocks new v2 writes and keeps stored plans readable.

## es

- **Planos de edificios de varias plantas.** Deja `buildingsPreview.v2Writes` desactivado hasta que todos los lectores y las herramientas de recuperación admitan v2. Actívalo en una actualización independiente con `buildingsPreview.enabled` activo. Al desactivarlo se bloquean las nuevas escrituras de v2 y se pueden seguir leyendo los planos guardados.

## zh-CN

- **多层建筑平面图。** 在所有读取端和恢复工具都支持 v2 后，保持 `buildingsPreview.enabled` 开启，在单独一次升级中启用默认关闭的 `buildingsPreview.v2Writes`。关闭此开关后，系统会拒绝新的 v2 写入，仍可读取已保存的平面图。

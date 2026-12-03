---
section: whats-new
---

## en

- **Compatibility for larger intents (Preview).** v1.12 prepares automation and device management to read larger intents. Admission stays at 10,000 devices per intent in v1.12, including after a rolling upgrade from v1.11. `automationInfo.limits.maxDevicesPerIntent` reports the admission ceiling. A later release can raise it after all automation and device-management pods can read larger intents. Once the instance stores a larger intent, run releases that can read it. `dcctl` blocks upgrades to earlier releases.

## es

- **Compatibilidad con intenciones de mayor alcance (vista previa).** La versión 1.12 prepara las áreas de automatización y gestión de dispositivos para leer intenciones de mayor alcance. El límite de admisión de la versión 1.12 sigue siendo de 10 000 dispositivos por intención, incluso después de una actualización gradual desde la versión 1.11. `automationInfo.limits.maxDevicesPerIntent` indica el límite de admisión. Una versión posterior podrá elevarlo una vez que todos los pods de ambas áreas puedan leer intenciones de mayor alcance. Cuando la instancia almacene una intención de mayor alcance, use versiones que puedan leerla. `dcctl` impide pasar a versiones anteriores.

## zh-CN

- **较大规模意图的兼容性（预览）。** v1.12 为自动化和设备管理服务读取较大规模的意图做好准备。v1.12 的准入上限仍为每个意图 10,000 台设备，从 v1.11 滚动升级完成后也适用。`automationInfo.limits.maxDevicesPerIntent` 报告准入上限。两个区域的所有 Pod 都能读取较大规模的意图后，后续版本才可提高上限。实例存入较大规模的意图后，请运行能读取该意图的版本。`dcctl` 会阻止切换到较早版本。

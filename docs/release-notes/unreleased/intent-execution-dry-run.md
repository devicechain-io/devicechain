---
section: whats-new
---

## en

- **Intent execution dry run (Preview).** The automation service can ask device management for a candidate wave and see a result for each current selector member, including refusals such as `CONFIGURATION_TOO_LARGE`. Reviewed devices that leave the selector are omitted. The preview rejects a replacement device that reuses a reviewed token. Comparing with a prior digest can detect a write that moved a generation or revision even when the value stayed the same. Quota, pacing, and interlock checks would come later. The preview reserves nothing and changes no devices. Intent activation remains unavailable.

## es

- **Simulación de ejecución de intenciones (versión preliminar).** El servicio de automatización puede solicitar al de gestión de dispositivos un lote candidato y consultar el resultado de cada miembro actual del selector, incluidos rechazos como `CONFIGURATION_TOO_LARGE`. Se omiten los dispositivos revisados que dejan de cumplir el selector. La simulación rechaza los dispositivos de reemplazo que reutilizan un token revisado. Comparar con un resumen anterior permite detectar una escritura que cambió la generación o la revisión, aunque se mantuviera el mismo valor. Las comprobaciones de cuota, ritmo de ejecución y bloqueos de seguridad vendrían después. La simulación no reserva recursos ni modifica dispositivos. La activación de intenciones sigue sin estar disponible.

## zh-CN

- **意图执行模拟（预览）。** 自动化服务可以向设备管理服务查询候选批次，并查看当前符合选择器条件的每台设备的结果，包括 `CONFIGURATION_TOO_LARGE` 等拒绝原因。已审核但不再符合选择器条件的设备会从结果中省略。模拟会拒绝复用已审核令牌的替换设备。与先前的摘要比较，可以发现改变了写入代数或修订号的写入，即使配置值没有变化。配额、执行频率和联锁检查会在后续阶段进行。模拟不会预留资源或更改设备。意图激活仍不可用。

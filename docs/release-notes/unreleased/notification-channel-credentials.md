---
section: before-upgrade
---

## en

- **Wait until all notification pods have upgraded before editing channel destinations or credentials.** Older pods can save only part of an edit or send a new credential to the previous address. Upgraded pods save the address and credential together. Each delivery reads the current pair just before sending and keeps it for all retries of that send. A change before the read redirects the notification to the new address. If a previous save failed, verify the address and re-enter the credential after upgrading.

## es

- **Espere a que se actualicen todos los pods de notificaciones antes de modificar los destinos o las credenciales de los canales.** Los pods antiguos pueden guardar solo parte de un cambio o enviar una credencial nueva a la dirección anterior. Los pods actualizados guardan la dirección y la credencial juntas. Cada entrega lee ambos valores justo antes del envío y los conserva para todos los reintentos de ese envío. Si la dirección cambia antes de la lectura, la notificación llega a la nueva dirección. Si antes falló algún cambio al guardarlo, compruebe la dirección y vuelva a introducir la credencial después de la actualización.

## zh-CN

- **请等所有通知服务 Pod 升级完成后再修改渠道的目标地址或凭据。** 旧版 Pod 可能只保存部分更改，也可能将新凭据发送到旧地址。升级后的 Pod 会一起保存地址和凭据。每次发送通知前，系统会同时读取当前地址和凭据，并在本次发送的所有重试中沿用这组值。如果地址在读取前已变更，通知将发往新地址。如果之前保存失败，请在升级后核对地址并重新输入凭据。

---
section: whats-new
---

## en

- Device management is now connected to user management's authority check for delegated alarm acknowledgements. Each proposal is checked with the proposer's own sign-in, and is refused whenever user management does not confirm live authority. This is groundwork only: no served API submits these proposals yet, and the check stays off by default in user management. A proposal, once it can be made, records a receipt and does not change any alarm.

## es

- La gestión de dispositivos ya está conectada a la comprobación de permisos de la gestión de usuarios para las confirmaciones delegadas de alarmas. Cada propuesta se comprueba con la sesión de quien la presenta y se rechaza siempre que la gestión de usuarios no confirme los permisos vigentes. Se trata solo de trabajo preparatorio: ninguna API publicada envía todavía estas propuestas, y la comprobación sigue desactivada de forma predeterminada en la gestión de usuarios. Cuando se pueda presentar, una propuesta registrará un comprobante sin modificar ninguna alarma.

## zh-CN

- 设备管理现已接入用户管理服务对委托确认告警的权限核验。每个提案都使用提议者本人的登录会话进行核验；只要用户管理服务未确认其当前权限，提案即被拒绝。这仅是基础工作：目前尚无已发布的 API 可提交此类提案，且用户管理服务默认关闭此核验。将来可以提交提案时，提案只会记录回执，不会更改任何告警。

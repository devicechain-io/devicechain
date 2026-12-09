---
section: before-upgrade
---

## en

- **An automation-review approval is now tied to the account that gave it.** When someone approves an automation review, DeviceChain records which account approved, and a protected publish checks that the same account still qualifies. The approval still counts after the approver signs out. It stops counting when that account's sessions are all ended: the email is deleted and created again, the password or second factor is set or reset, the account is disabled, or an administrator signs it out everywhere. If that happens while a review it approved is still waiting for other approvals, the person can approve it again, and the new approval replaces the earlier one. Approvals given before the upgrade are checked as they were before. During the upgrade, approving a review can be refused as unavailable until every user-management pod runs the new release; approve again once the rollout has finished.

## es

- **Una aprobación de una revisión de automatización queda ligada a la cuenta que la dio.** Cuando alguien aprueba una revisión de automatización, DeviceChain registra qué cuenta la aprobó, y una publicación protegida comprueba que esa misma cuenta sigue cumpliendo los requisitos. La aprobación sigue contando después de que quien aprobó cierre la sesión. Deja de contar cuando se terminan todas las sesiones de esa cuenta: se elimina el correo y se vuelve a crear, se establece o restablece la contraseña o el segundo factor, se deshabilita la cuenta o un administrador cierra todas sus sesiones. Si eso ocurre mientras una revisión que aprobó todavía espera otras aprobaciones, la persona puede volver a aprobarla y la nueva aprobación sustituye a la anterior. Las aprobaciones dadas antes de la actualización se comprueban como antes. Durante la actualización, aprobar una revisión puede rechazarse como no disponible hasta que todos los pods de user-management ejecuten la nueva versión; vuelva a aprobar cuando termine el despliegue.

## zh-CN

- **自动化审查的批准现在与给出批准的账户绑定。** 有人批准自动化审查时，DeviceChain 会记录是哪个账户批准的，受保护的发布会检查同一账户是否仍然符合条件。批准人退出登录后，批准仍然有效。当该账户的所有会话被终止时，批准不再有效：邮箱被删除后重新创建、密码或第二因素被设置或重置、账户被禁用，或管理员将其从所有位置注销。如果在其批准的审查仍在等待其他批准时发生这种情况，此人可以再次批准，新的批准将取代之前的批准。升级前给出的批准仍按以前的方式检查。在升级期间，批准审查可能会被拒绝并提示不可用，直到所有 user-management Pod 都运行新版本；部署完成后请重新批准。

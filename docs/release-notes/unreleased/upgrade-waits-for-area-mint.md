---
section: whats-new
---

## en

- **`dcctl upgrade` reports an instance upgraded only once a re-created automation credential is in use.** When the automation area's service-token credential Secret was missing and `dcctl upgrade` (or `dcctl bootstrap`) created a new one, user-management kept checking the old value until Kubernetes refreshed the mounted Secret, up to a couple of minutes, while dcctl had already reported the instance ready. In that window the automation area could not obtain a service token and refused tenant work. The pods of user-management and of the automation area now carry a stamp of that Secret, so a new credential restarts both as part of the release, and the command reports success only after they are ready. A run that leaves the Secret as it was restarts nothing. The first upgrade to this release adds the stamp, which restarts those two Deployments along with the rest of the upgrade.

## es

- **`dcctl upgrade` informa de que una instancia se actualizó solo cuando la credencial recreada del área de automatización ya está en uso.** Cuando faltaba el Secret con la credencial de token de servicio del área de automatización y `dcctl upgrade` (o `dcctl bootstrap`) creaba uno nuevo, user-management seguía comprobando el valor anterior hasta que Kubernetes actualizaba el Secret montado, lo que podía tardar un par de minutos, mientras dcctl ya había informado de que la instancia estaba lista. Durante ese intervalo el área de automatización no podía obtener un token de servicio y rechazaba el trabajo de los tenants. Los pods de user-management y del área de automatización llevan ahora una marca de ese Secret, de modo que una credencial nueva reinicia ambos como parte de la publicación, y el comando informa del éxito solo cuando están listos. Una ejecución que deja el Secret como estaba no reinicia nada. La primera actualización a esta versión añade la marca, lo que reinicia esos dos Deployments junto con el resto de la actualización.

## zh-CN

- **只有在重新创建的自动化区域凭据已生效后，`dcctl upgrade` 才会报告实例已升级。** 以前，当自动化区域的服务令牌凭据 Secret 缺失、由 `dcctl upgrade`（或 `dcctl bootstrap`）新建一个时，user-management 会继续使用旧值进行校验，直到 Kubernetes 刷新挂载的 Secret（最长约两分钟），而 dcctl 此时已经报告实例就绪。在这段时间内，自动化区域无法获取服务令牌，并会拒绝租户工作。现在 user-management 和自动化区域的 pod 都带有该 Secret 的标记，因此新凭据会在发布过程中重启这两者，命令只有在它们就绪后才报告成功。未改动该 Secret 的运行不会重启任何内容。首次升级到此版本时会添加该标记，这会在升级其余部分的同时重启这两个 Deployment。

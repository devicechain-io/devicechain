---
section: before-upgrade
order: 53
---

## en

- **With update-management installed, device-management restarts once more at the end of the upgrade.** dcctl submits the Helm release a second time, which opens firmware rollouts. Until then they are unavailable. If dcctl is interrupted between the two steps, the next `dcctl upgrade` opens them. The upgrade also creates one more Secret, the credential device-management uses to reach update-management.

## es

- **Con update-management instalado, device-management se reinicia una vez más al final de la actualización.** dcctl envía el release de Helm una segunda vez, lo que abre los despliegues de firmware. Hasta entonces no están disponibles. Si dcctl se interrumpe entre los dos pasos, el siguiente `dcctl upgrade` los abre. La actualización crea además un Secret más, la credencial con la que device-management accede a update-management.

## zh-CN

- **安装了 update-management 时，device-management 会在升级结束时再重启一次。** dcctl 会再次提交 Helm 发行实例，从而开放固件发布。在此之前固件发布不可用。如果 dcctl 在两步之间被中断，下一次 `dcctl upgrade` 会将其开放。升级还会多创建一个 Secret，即 device-management 访问 update-management 所用的凭据。

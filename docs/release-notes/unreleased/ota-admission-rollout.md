---
section: before-upgrade
---

## en

- **Firmware rollouts add a Secret and a second restart.** When update-management is installed, `dcctl install` and `dcctl upgrade` create one more Secret (the credential device-management uses to reach update-management) and mount it into device-management and user-management. At the end of an upgrade, once the new pods are ready and the old ones have stopped, dcctl submits the release a second time, which restarts device-management once more and opens firmware-rollout admission. Until then firmware rollouts stay unavailable; if dcctl is interrupted between the two steps, admission stays closed and the next `dcctl upgrade` opens it.

## es

- **Los despliegues de firmware añaden un Secret y un segundo reinicio.** Cuando update-management está instalado, `dcctl install` y `dcctl upgrade` crean un Secret más (la credencial con la que device-management accede a update-management) y lo montan en device-management y user-management. Al final de una actualización, cuando los pods nuevos están listos y los antiguos se han detenido, dcctl envía la versión una segunda vez, lo que reinicia device-management una vez más y abre la admisión de despliegues de firmware. Hasta entonces los despliegues de firmware no están disponibles; si dcctl se interrumpe entre los dos pasos, la admisión permanece cerrada y el siguiente `dcctl upgrade` la abre.

## zh-CN

- **固件发布新增一个 Secret 和第二次重启。** 安装了 update-management 时，`dcctl install` 和 `dcctl upgrade` 会多创建一个 Secret（device-management 访问 update-management 所用的凭据），并挂载到 device-management 和 user-management。升级结束时，待新 Pod 就绪、旧 Pod 停止后，dcctl 会再次提交发布，使 device-management 再重启一次并开放固件发布准入。在此之前固件发布不可用；如果 dcctl 在两步之间被中断，准入保持关闭，下一次 `dcctl upgrade` 会将其开放。

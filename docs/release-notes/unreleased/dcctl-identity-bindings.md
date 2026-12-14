---
section: whats-new
---

## en

- **LwM2M upgrades.** Reordering `--lwm2m-identities` no longer swaps keys between devices when old pods restart. If `dcctl` warns that the rollout is still in progress, rerun the upgrade with the same file after the rollout finishes to remove unused keys.
- **Tenant deletion.** `dcctl tenant-deletion status --wait` follows the first deletion it finds even if another tenant takes the same token between polls.

## es

- **Actualizaciones de LwM2M.** Al cambiar el orden de las identidades en `--lwm2m-identities`, los pods antiguos ya no intercambian claves entre dispositivos al reiniciarse. Si `dcctl` avisa de que el despliegue sigue en curso, repita la actualización con el mismo archivo cuando termine el despliegue para eliminar las claves que ya no se usan.
- **Eliminación de inquilinos.** `dcctl tenant-deletion status --wait` sigue la primera eliminación que encuentra aunque otro inquilino reutilice el token entre consultas.

## zh-CN

- **LwM2M 升级。** 调整 `--lwm2m-identities` 文件中身份的顺序后，旧 Pod 重启时不会再混用不同设备的密钥。如果 `dcctl` 提示滚动更新仍在进行，请在更新完成后使用同一文件重新运行升级命令，以移除不再使用的密钥。
- **租户删除。** 即使其他租户在两次轮询之间复用了同一令牌，`dcctl tenant-deletion status --wait` 也会继续跟踪首次查到的删除记录。

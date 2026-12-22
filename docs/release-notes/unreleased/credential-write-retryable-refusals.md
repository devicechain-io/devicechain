---
section: whats-new
---

## en

- **Retrying concurrent device changes.** A credential move waits for the first device in ID order. If another writer holds a later device, the credential itself or a conflicting unique key, the service rolls back and retries briefly. A credential edit that finds a different owner under lock returns `STALE_WRITE`. Reload the credential before repeating the edit.
- Persistent contention can return `STALE_WRITE` even when ownership stays the same. This applies to credential creation (including certificates), edits, moves and deletion, provisioning resets, provisioning profile revocation, provisioning and device profile deletion, gateway assignment, device changes, type re-pointing and delegated alarm decisions. Reload and retry. A credential delete keeps the original credential IDs and a revoke keeps the original profile ID, so neither follows a reused token. While v1.18 pods are still running, a legacy write can also be aborted by PostgreSQL. Check the current state before retrying it.
- If a device changes during registration or stays busy, HTTPS registration with a provisioning key and secret returns `503 PROVISIONING_UNAVAILABLE` with `Retry-After: 1`. Certificate registration over MQTT returns the usual connection refusal. The device can reconnect.

## es

- **Reintentos de cambios simultáneos en dispositivos.** Un traslado de credencial espera por el primer dispositivo en orden de ID. Si otra escritura bloquea un dispositivo posterior, la propia credencial o una clave única en conflicto, el servicio revierte la transacción y vuelve a intentarlo durante un breve periodo. Si al bloquear la credencial una edición detecta que ha cambiado de propietario, devuelve `STALE_WRITE`. Vuelva a leer la credencial antes de repetir la edición.
- Si el bloqueo persiste, puede recibir `STALE_WRITE` aunque el propietario siga siendo el mismo. Esto se aplica a la creación de credenciales (incluidos los certificados), su edición, traslado y eliminación, al restablecimiento del aprovisionamiento, a la revocación de perfiles de aprovisionamiento, a la eliminación de perfiles de aprovisionamiento y de dispositivo, a la asignación de una puerta de enlace, a cambios de dispositivos, al cambio de perfil de un tipo y a decisiones sobre alarmas delegadas. Vuelva a leer los datos y reintente la operación. Una eliminación conserva los ID originales de las credenciales y una revocación conserva el ID original del perfil. Así, ninguna afecta a un registro nuevo que reutilice el token. Mientras haya pods v1.18, PostgreSQL también puede cancelar una escritura de esa versión. Compruebe el estado actual antes de repetirla.
- Si el dispositivo cambia durante el registro o continúa ocupado, el registro HTTPS con clave y secreto de aprovisionamiento devuelve `503 PROVISIONING_UNAVAILABLE` con `Retry-After: 1`. El registro por certificado a través de MQTT devuelve el rechazo de conexión habitual. El dispositivo puede volver a conectarse.

## zh-CN

- **重试并发设备更改。** 迁移凭据时，服务会按 ID 顺序等待锁定第一台设备。如果其他写入操作锁定了后续设备、凭据本身或有冲突的唯一键，服务会回滚事务并在短时间内重试。编辑凭据时，如果加锁后发现所属设备已更改，服务会返回 `STALE_WRITE`。请重新读取凭据后再编辑。
- 即使所属设备未变，持续的锁争用也可能导致 `STALE_WRITE`。这适用于凭据（包括证书）的创建、编辑、迁移和删除，预配重置，预配配置文件的吊销，预配配置文件和设备配置文件的删除，网关分配，设备更改，设备类型关联的配置文件变更以及委托告警审批。请重新读取数据后重试。删除凭据时会保留原凭据 ID，吊销时会保留原配置文件 ID，因此这两种操作均不会影响复用同一令牌的新记录。只要仍有 v1.18 Pod 在运行，PostgreSQL 也可能中止旧版本的写入。请先检查当前状态再重试。
- 如果注册过程中设备发生变化或持续繁忙，使用预配密钥和密钥口令的 HTTPS 注册会返回 `503 PROVISIONING_UNAVAILABLE` 和 `Retry-After: 1`。通过 MQTT 进行证书注册时，连接会像往常一样被拒绝。设备可以重新连接。

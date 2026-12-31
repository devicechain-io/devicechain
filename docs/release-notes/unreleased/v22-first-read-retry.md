---
section: before-upgrade
---

## en

- **A few requests can fail once while v2.1 and v2.2 pods run together.** v2.2 adds columns to existing tables. On each of its database connections, a v2.1 pod can fail the first time it repeats a query on such a table, with `cached plan must not change result type` (SQLSTATE `0A000`), and then works normally. This can affect:
  - setting or deleting a shared attribute that the device's profile declares as configuration (`setEntityAttribute`, for example): the change is not saved;
  - reading a device's configuration or its revisions (`deviceConfiguration`, `deviceConfigurationRevisions`);
  - reading or publishing a device profile (`deviceProfiles`, `publishDeviceProfile`);
  - reading a device's last location (`latestLocation`, `latestLocations`).

  No stored data is lost: retry the request.

## es

- **Algunas solicitudes pueden fallar una vez mientras conviven pods v2.1 y v2.2.** v2.2 añade columnas a tablas existentes. En cada una de sus conexiones a la base de datos, un pod v2.1 puede fallar la primera vez que repite una consulta sobre una de esas tablas, con `cached plan must not change result type` (SQLSTATE `0A000`), y después funciona con normalidad. Puede afectar a:
  - fijar o eliminar un atributo compartido que el perfil del dispositivo declara como configuración (`setEntityAttribute`, por ejemplo): el cambio no se guarda;
  - leer la configuración de un dispositivo o sus revisiones (`deviceConfiguration`, `deviceConfigurationRevisions`);
  - leer o publicar un perfil de dispositivo (`deviceProfiles`, `publishDeviceProfile`);
  - leer la última ubicación de un dispositivo (`latestLocation`, `latestLocations`).

  No se pierden datos guardados: repite la solicitud.

## zh-CN

- **v2.1 与 v2.2 的 Pod 同时运行期间，少量请求可能失败一次。** v2.2 会向现有表添加列。v2.1 的 Pod 在其每个数据库连接上，首次重复查询这类表时可能失败，并返回 `cached plan must not change result type`（SQLSTATE `0A000`），之后即恢复正常。可能受影响的操作：
  - 设置或删除设备配置文件声明为配置的共享属性（例如 `setEntityAttribute`）：更改不会保存；
  - 读取设备的配置或其修订版本（`deviceConfiguration`、`deviceConfigurationRevisions`）；
  - 读取或发布设备配置文件（`deviceProfiles`、`publishDeviceProfile`）；
  - 读取设备的最后已知位置（`latestLocation`、`latestLocations`）。

  已保存的数据不会丢失，重试请求即可。

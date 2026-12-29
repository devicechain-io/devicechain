---
section: before-upgrade
order: 2
---

## en

- **A few requests can fail once while v2.0 and v2.1 pods run together.** v2.1 adds columns to existing tables. On each of its database connections, a v2.0 pod can fail the first time it repeats a query on such a table, with `cached plan must not change result type` (SQLSTATE `0A000`) in its log, and then works normally. No data is lost: retry the request. A device that renews its certificate at that moment can be refused with *Not authorized*, so check that your devices retry after that answer, as they must after any broker restart.

## es

- **Algunas solicitudes pueden fallar una vez mientras conviven pods v2.0 y v2.1.** v2.1 añade columnas a tablas existentes. En cada una de sus conexiones a la base de datos, un pod v2.0 puede fallar la primera vez que repite una consulta sobre una de esas tablas, con `cached plan must not change result type` (SQLSTATE `0A000`) en su registro, y después funciona con normalidad. No se pierden datos: repite la solicitud. Un dispositivo que renueve su certificado en ese momento puede ser rechazado con *Not authorized*, así que comprueba que tus dispositivos lo reintentan tras esa respuesta, como deben hacer tras cualquier reinicio del broker.

## zh-CN

- **v2.0 与 v2.1 的 Pod 同时运行期间，少量请求可能失败一次。** v2.1 会向现有表添加列。v2.0 的 Pod 在其每个数据库连接上，首次重复查询这类表时可能失败，日志中会出现 `cached plan must not change result type`（SQLSTATE `0A000`），之后即恢复正常。数据不会丢失，重试请求即可。恰好在此时更新证书的设备可能会被拒绝，并收到 *Not authorized*；请确认你的设备在收到该应答后会重试，任何一次消息代理（broker）重启之后也需要如此。

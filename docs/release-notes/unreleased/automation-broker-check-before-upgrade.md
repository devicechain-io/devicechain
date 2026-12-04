---
section: before-upgrade
---

## en

- **Confirm the broker refuses anonymous clients before upgrading an instance that runs the automation area.** The area holds no broker login, so it relies on the broker authenticating every client, and in v1.12 intent evaluation also depends on that: a pod that cannot show the broker refuses a connection with no credential claims no intent and evaluates nothing. `dcctl install` and `dcctl upgrade` already refuse to deploy automation onto a broker without authentication. Run `dcctl doctor --instance ID` first and check that `broker-anonymous` passes, then confirm after the rollout that `devicechain_automation_broker_probe_total{result="open"}` has not increased. A fresh `dcctl bootstrap` with automation and a `--values` overlay or a filesystem object store now passes its early chart render, so a refusal there is a real broker-authentication problem.

## es

- **Confirma que el broker rechaza a los clientes anónimos antes de actualizar una instancia que ejecuta el área de automatización.** El área no tiene credenciales de broker propias, por lo que depende de que el broker autentique a todos los clientes, y en v1.12 la evaluación de intenciones también depende de ello: un pod que no puede demostrar que el broker rechaza una conexión sin credenciales no reclama ninguna intención y no evalúa nada. `dcctl install` y `dcctl upgrade` ya se niegan a desplegar la automatización sobre un broker sin autenticación. Ejecuta primero `dcctl doctor --instance ID` y comprueba que `broker-anonymous` pasa; después del despliegue, confirma que `devicechain_automation_broker_probe_total{result="open"}` no ha aumentado. Un `dcctl bootstrap` nuevo con automatización y un archivo de valores `--values` o un almacén de objetos en el sistema de archivos ya supera su renderización inicial del chart, así que un rechazo ahí indica un problema real de autenticación del broker.

## zh-CN

- **升级运行自动化区域的实例之前，请确认消息代理拒绝匿名客户端。** 该区域没有自己的代理登录凭据，因此依赖代理对每个客户端进行身份验证；在 v1.12 中，意图评估也依赖于此：如果某个 Pod 无法证明代理会拒绝不带凭据的连接，它就不会领取任何意图，也不会进行任何评估。`dcctl install` 和 `dcctl upgrade` 本来就会拒绝把自动化区域部署到未启用身份验证的代理上。请先运行 `dcctl doctor --instance ID`，确认 `broker-anonymous` 检查通过；滚动升级完成后，确认 `devicechain_automation_broker_probe_total{result="open"}` 没有增加。启用自动化区域的全新 `dcctl bootstrap`，即使使用 `--values` 覆盖配置或基于文件系统的对象存储，现在也能通过早期的 Chart 渲染检查，因此在该步骤出现的拒绝说明代理身份验证确实存在问题。

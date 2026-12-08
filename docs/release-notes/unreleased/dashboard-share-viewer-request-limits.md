---
section: whats-new
---

## en

- **A share link that has used up its allowance answers HTTP 429.** The public viewer endpoint
  limits each link's request allowance and the number of requests it serves at once across all
  links. A request over either limit is refused with status `429` and `request limit exceeded`,
  so a client that receives it should wait before retrying.

## es

- **Un enlace compartido que agotó su cuota responde HTTP 429.** El punto de acceso público del
  visor limita la cuota de peticiones de cada enlace y el número de peticiones que atiende a la
  vez entre todos los enlaces. Una petición que supere cualquiera de los dos límites se rechaza
  con el estado `429` y `request limit exceeded`, así que un cliente que lo reciba debe esperar
  antes de reintentar.

## zh-CN

- **用尽配额的分享链接会返回 HTTP 429。** 公开查看器端点会限制每个链接的请求配额，以及所有链接合计同时处理的
  请求数量。超过任一限制的请求都会被拒绝，返回状态 `429` 和 `request limit exceeded`，收到该响应的客户端
  应等待后再重试。

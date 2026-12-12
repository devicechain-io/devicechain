---
section: whats-new
---

## en

- **Agent proposals.** Each `agentProposals` response now reads the total and the page from the same snapshot, even when another proposal arrives during the query. During a rolling upgrade, older pods can still return a page that disagrees with its total.

## es

- **Propuestas de agentes.** Cada respuesta de `agentProposals` obtiene el total y la página de la misma instantánea, incluso si llega otra propuesta durante la consulta. Durante una actualización gradual, los pods anteriores aún pueden devolver una página que no concuerde con el total.

## zh-CN

- **智能体提案。** 现在，`agentProposals` 每次查询都从同一快照读取总数和当前页的数据，即使查询期间有新提案提交，两者也能保持一致。滚动升级期间，旧版 Pod 返回的页面数据仍可能与总数不一致。

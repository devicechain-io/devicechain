---
section: whats-new
---

## en

- **Distinct group members.** A static group's GraphQL `members` field now returns each live member once, even when duplicate membership edges exist. Pagination and `totalRecords` count distinct members. This bug fix restores the field's documented behavior and is not a semantic change. While a rolling upgrade is in progress, a client paging through a group that has duplicate edges can see a page from each version; page again once the upgrade completes.

## es

- **Miembros de grupo sin duplicados.** El campo GraphQL `members` de un grupo estático ahora devuelve cada miembro no eliminado una sola vez, aunque existan relaciones de pertenencia duplicadas. La paginación y `totalRecords` cuentan miembros distintos. Esta corrección restaura el comportamiento documentado del campo y no supone un cambio semántico. Durante una actualización gradual, un cliente que pagina un grupo con relaciones duplicadas puede recibir páginas de cada versión; vuelva a paginar cuando termine la actualización.

## zh-CN

- **群组成员去重。** 静态群组的 GraphQL `members` 字段现在对每个未被软删除的成员仅返回一次，即使存在重复的成员关系。分页和 `totalRecords` 均按不同成员计算。此错误修复恢复了该字段文档所述的行为，不属于语义变更。在滚动升级期间，客户端对存在重复成员关系的群组分页时，可能分别收到来自新旧两个版本的页面；升级完成后请重新分页。

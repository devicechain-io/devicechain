---
section: whats-new
---

## en

- **Fleet adoption for v1.18.0 instances.** The v2.0 fleet provider can create adoption plans for instances running v1.18.0 and accept unexpired plans issued by the v1.18.0 provider after the provider upgrade.
  - A release candidate can also plan for instances on its exact prerelease tag. If the recorded tag has the same base version but differs from the provider’s candidate tag, the adoption-plan API returns HTTP 422 with `code: ReleaseCatalogUnavailable` and `reason: PrereleaseCatalogMismatch`. Project API calls made with a browser session can return HTTP 503 `StandingUnavailable` when the provider cannot check the session’s current standing.

## es

- **Adopción de instancias v1.18.0 en Fleet.** El proveedor de Fleet v2.0 puede crear planes de adopción para instancias que ejecutan v1.18.0 y, tras actualizar el proveedor, aceptar los planes vigentes emitidos por el proveedor v1.18.0.
  - Una versión candidata también puede planificar la adopción de instancias que usen su etiqueta preliminar exacta. Si la etiqueta registrada tiene la misma versión base pero difiere de la etiqueta candidata del proveedor, la API de planes de adopción devuelve HTTP 422 con `code: ReleaseCatalogUnavailable` y `reason: PrereleaseCatalogMismatch`. Las llamadas a la API de proyectos con una sesión de navegador pueden devolver HTTP 503 `StandingUnavailable` si el proveedor no puede comprobar el estado actual de la sesión.

## zh-CN

- **Fleet 支持纳管 v1.18.0 实例。** v2.0 Fleet 提供程序可以为运行 v1.18.0 的实例创建纳管计划，并在提供程序升级后接受 v1.18.0 提供程序签发且尚未过期的计划。
  - 候选版本还可以为使用同一预发布标签的实例创建计划。如果记录的标签与提供方候选标签的基础版本号相同，但并非同一标签，纳管计划 API 会返回 HTTP 422，并给出 `code: ReleaseCatalogUnavailable` 和 `reason: PrereleaseCatalogMismatch`。通过浏览器会话调用项目 API 时，如果提供方无法核查该会话的当前状态，可能返回 HTTP 503 `StandingUnavailable`。

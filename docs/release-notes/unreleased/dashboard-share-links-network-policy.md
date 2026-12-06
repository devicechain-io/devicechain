---
section: whats-new
---

## en

- **Share-link readers are limited to the instance namespace.** With `networkPolicy.enabled`, the
  chart now also renders a NetworkPolicy for device-management and event-management that admits
  their share-link reader port (8082) only from pods in the instance namespace, as it already does
  for user-management's internal port. Their public, operations and `extraPorts` ports stay open
  as before.

## es

- **Los lectores de enlaces compartidos quedan limitados al namespace de la instancia.** Con
  `networkPolicy.enabled`, el chart ahora también genera una NetworkPolicy para device-management y
  event-management que solo admite su puerto de lectura de enlaces compartidos (8082) desde pods
  del namespace de la instancia, como ya hacía con el puerto interno de user-management. Sus
  puertos públicos, de operaciones y de `extraPorts` siguen abiertos como antes.

## zh-CN

- **分享链接读取端口仅限实例命名空间访问。** 启用 `networkPolicy.enabled` 时，chart 现在还会为
  device-management 和 event-management 生成 NetworkPolicy，仅允许实例命名空间内的 Pod 访问其分享链接
  读取端口（8082），与 user-management 内部端口的现有做法一致。它们的公共端口、运维端口和
  `extraPorts` 端口保持原样开放。

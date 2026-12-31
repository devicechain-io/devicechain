---
section: whats-new
---

## en

- **The local CPU check now says what a full-size install asks for.** It asks for about 6.4 CPUs,
  so `dcctl install local` without `--compact` now warns when Docker has 4 to 6 CPUs, where it
  passed before, because pods may stay Pending. Docker needs at least 7 CPUs for the full-size
  install; fewer than 4 is refused, as before. `--compact` is now checked against 2 CPUs.

## es

- **La comprobación local de CPU ahora indica lo que pide una instalación de tamaño completo.** Pide
  unas 6,4 CPU, así que `dcctl install local` sin `--compact` ahora avisa cuando Docker tiene de 4 a
  6 CPU, donde antes pasaba, porque los pods pueden quedarse en `Pending`. Docker necesita al menos
  7 CPU para la instalación de tamaño completo; con menos de 4 se rechaza, como antes. `--compact` se
  comprueba ahora contra 2 CPU.

## zh-CN

- **本地 CPU 检查现在会说明完整规格安装实际请求的资源。** 完整规格安装请求约 6.4 个 CPU，因此当 Docker 有 4 到 6 个 CPU 时，
  不带 `--compact` 的 `dcctl install local` 现在会发出警告（此前直接通过），因为 Pod 可能一直处于 Pending。完整规格安装需要
  Docker 至少有 7 个 CPU；少于 4 个会像以前一样被拒绝。`--compact` 现在按 2 个 CPU 检查。

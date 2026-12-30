---
section: before-upgrade
---

## en

- **The local CPU check now matches what an install asks for.** A full-size local install requests
  about 6.4 CPUs, so `dcctl install local` without `--compact` now refuses a Docker engine with
  fewer than 7 CPUs (before, 4). This includes running it again on an existing kind cluster. Give
  Docker 7 CPUs. `--compact` is now checked against 2 CPUs and remains a warning. If your instance
  runs a smaller profile and already fits the machine, `--skip-preflight` skips the checks, all of
  them.

## es

- **La comprobación local de CPU ahora coincide con lo que pide una instalación.** Una instalación
  local de tamaño completo solicita unas 6,4 CPU, así que `dcctl install local` sin `--compact`
  ahora rechaza un motor Docker con menos de 7 CPU (antes, 4). Esto incluye volver a ejecutarlo en
  un clúster kind existente. Asigna 7 CPU a Docker. `--compact` se comprueba ahora contra 2 CPU y
  sigue siendo una advertencia. Si tu instancia ejecuta un perfil más pequeño y ya cabe en la
  máquina, `--skip-preflight` omite las comprobaciones, todas ellas.

## zh-CN

- **本地 CPU 检查现在与安装实际请求的资源一致。** 完整规格的本地安装请求约 6.4 个 CPU，因此不带 `--compact` 的
  `dcctl install local` 现在会拒绝少于 7 个 CPU 的 Docker 引擎（此前为 4 个）。在现有 kind 集群上再次运行也是如此。请给
  Docker 分配 7 个 CPU。`--compact` 现在按 2 个 CPU 检查，并且仍然只是警告。如果你的实例运行的是更小的配置档并且机器本来就装得下，
  `--skip-preflight` 可以跳过检查（跳过全部检查）。

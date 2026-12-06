---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Rollout fence status after restarts and evictions.** Status recognizes confirmed container exits after a restart within the same Pod and completed Pods left behind by any controller. It checks the replacement's own heartbeat and evaluates heartbeat freshness at the database snapshot time.

## es

- **Estado de la barrera de despliegue tras reinicios y desalojos.** El estado reconoce las salidas confirmadas de contenedores tras un reinicio dentro del mismo Pod y los Pods finalizados que deja cualquier controlador. Comprueba la señal de actividad del reemplazo y evalúa su vigencia en el momento de la instantánea de la base de datos.

## zh-CN

- **重启和驱逐后的滚动部署屏障状态。** 状态命令可识别同一 Pod 内重启前已确认退出的容器，也可识别任何控制器留下的已终止 Pod。命令会检查替换实例自身的心跳，并以数据库快照的时间判断心跳是否有效。

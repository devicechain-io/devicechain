---
sidebar_position: 4.7
title: 迁移到 Traefik
---

# 将现有安装迁移到 Traefik {#ingress-cutover}

DeviceChain v2.0 使用 Traefik 和 Kubernetes Gateway API。如果实例仍使用 ingress-nginx，请在安装 v2.0 前先用 v1.18 完成迁移。

1. 使用 v1.18 的 dcctl 安装 Traefik，再以 `--ingress-controller gateway` 升级各实例。
2. 将 DNS 指向 Traefik，验证主机及证书，并将 HTTP-01 验证配置为 `gatewayHTTPRoute`。
3. 使用 v1.18 删除各实例的旧 Ingress 对象，再删除旧控制器。在 kind 上连续执行这两步，以转交主机端口。

v1.18 仍支持的迁移命令见 [v1.17 部署指南](https://github.com/devicechain-io/devicechain/blob/v1.17.0/docs/i18n/zh-CN/docusaurus-plugin-content-docs/current/deployment/ingress-cutover.md)。

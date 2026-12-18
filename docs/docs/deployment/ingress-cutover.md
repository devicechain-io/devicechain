---
sidebar_position: 4.7
title: Moving to Traefik
---

# Moving an existing install to Traefik {#ingress-cutover}

DeviceChain v2.0 uses Traefik and the Kubernetes Gateway API. If an instance still uses ingress-nginx, complete the cutover with v1.18 before running the v2.0 installer or upgrading its chart.

1. Install Traefik using v1.18 dcctl and add the instance Gateway using the v1.18 upgrade command with `--ingress-controller gateway`.
2. Move DNS and verify the host and Gateway certificate. Switch any HTTP-01 solver that used nginx to `gatewayHTTPRoute`, using the `http` listener of the `devicechain` Gateway.
3. Use v1.18 to remove each instance's legacy Ingress objects and then the old cluster controller. On kind, do these steps back to back to transfer the host ports.

See the [v1.17 deployment guide](https://github.com/devicechain-io/devicechain/blob/v1.17.0/docs/docs/deployment/ingress-cutover.md) for the full procedure and commands that the v1.18 bridge still supports.

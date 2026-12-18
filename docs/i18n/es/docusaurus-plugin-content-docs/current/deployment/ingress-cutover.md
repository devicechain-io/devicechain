---
sidebar_position: 4.7
title: Pasar a Traefik
---

# Pasar una instalación existente a Traefik {#ingress-cutover}

DeviceChain v2.0 usa Traefik y la Gateway API de Kubernetes. Si una instancia aún usa ingress-nginx, completa la migración con v1.18 antes de instalar v2.0.

1. Instala Traefik con dcctl v1.18. Actualiza cada instancia con `--ingress-controller gateway`.
2. Cambia el DNS a Traefik y verifica el host y su certificado. Configura `gatewayHTTPRoute` para las validaciones HTTP-01.
3. Usa v1.18 para quitar los Ingress antiguos de cada instancia y después el controlador antiguo. En kind, ejecuta estos pasos seguidos para transferir los puertos del host.

Consulta la [guía de despliegue v1.17](https://github.com/devicechain-io/devicechain/blob/v1.17.0/docs/i18n/es/docusaurus-plugin-content-docs/current/deployment/ingress-cutover.md) para ver los comandos de migración que conserva v1.18.

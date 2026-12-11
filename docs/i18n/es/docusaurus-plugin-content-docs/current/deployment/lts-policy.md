---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
draft: true
title: Política de soporte a largo plazo
---

# Política de soporte a largo plazo {#long-term-support-policy}

Ninguna línea de versiones de DeviceChain está designada para el soporte a largo plazo (LTS).
La [política de versionado y actualización](./versioning-policy.md) se aplica a todas las versiones.

## Correcciones para las líneas designadas {#fixes}

La política de LTS ofrece correcciones públicas de seguridad y de defectos críticos en versiones de
parche de la línea designada. Las correcciones críticas cubren problemas como la pérdida de datos,
fallos de arranque o actualización, fallos de autenticación o de aislamiento entre tenants y
vulnerabilidades alcanzables en las dependencias distribuidas. Cada designación indicará la línea y
sus fechas de soporte.

## Actualizar entre líneas {#upgrading}

Sigue la política de versionado y las notas de actualización de cada versión de tu ruta. El comando
habitual `dcctl upgrade` comprueba la versión en ejecución y rechaza el salto de una versión menor.
`--allow-skipped-minor` es una excepción sin soporte. La base de datos sigue aplicando sus protecciones.

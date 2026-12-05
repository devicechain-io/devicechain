{/* Copyright The DeviceChain Authors
    SPDX-License-Identifier: Apache-2.0 */}

# Endurecimiento de producción {#production-hardening}

Antes de abrir una instancia a Internet, compruebe qué sirve su puerto público, use certificados
TLS de confianza y restrinja el acceso al clúster. Esta página describe los listeners de la
versión actual. Antes de v1.6.0, las métricas y las sondas de salud se servían en el puerto
público de la API y eran accesibles mediante `/api/<area>/...`; actualice antes de confiar en la
separación descrita aquí.

## Puerto público y puerto de operaciones {#public-port}

Los pods y el Service de cada área tienen dos puertos HTTP:

| Puerto | Nombre | Qué sirve | Enrutado desde fuera |
| --- | --- | --- | --- |
| **8080** | `graphql` | `/graphql`, las rutas HTTP propias del área y `/graphiql` con herramientas de desarrollo habilitadas | Sí: el chart reenvía `/api/<area>/<path>` a `/<path>` |
| **8083** | `ops` | `/metrics`, `/healthz`, `/readyz` y `/startupz` | No: ninguna ruta del chart apunta a él |

Los endpoints operativos responden sin autenticación; por eso están en un puerto al que no llega
ninguna ruta pública. A través de la ruta pública por prefijo, `/api/<area>/metrics`,
`/api/<area>/healthz`, `/api/<area>/readyz` y `/api/<area>/startupz` devuelven **404**: el puerto de la API no sirve
esas rutas. Las sondas de Kubernetes y los ServiceMonitor de Prometheus del chart usan el puerto
`ops` directamente dentro del clúster. Consulte [Observabilidad](./observability.md).

`/graphiql` sirve la página del explorador sin autenticación cuando se habilitan las herramientas
de desarrollo. Están deshabilitadas por defecto, y la introspección del esquema se deshabilita con
ellas.

`/graphql` también es accesible antes de iniciar sesión: la autenticación y autorización dependen
de la operación. El inicio de sesión, el inicio de SSO y el descubrimiento público deben funcionar
sin token; las operaciones protegidas siguen exigiendo credenciales verificadas y permisos.

La emisión de tokens de servicio `/auth/service-token` y las claves de firma `/auth/jwks` están
en el listener interno separado de user-management, no en el puerto 8080. El chart no publica
ninguna ruta a ese listener; el puerto público devuelve 404 para esas rutas. Mantenga su Service
interno. Los perfiles Go están deshabilitados por defecto y usan otro listener de loopback al
habilitarlos; consulte [Perfilar un servicio](./observability.md#profiling).

## Techo de autoridades de los tokens de servicio {#service-token-ceiling}

En v1.12, `functionalAreas.user-management.serviceTokenCeilingMode` tiene el valor
predeterminado `observe`. User-management compara cada solicitud de emisión válida y
autenticada con el secreto compartido con las autoridades permitidas al llamante, registra el
veredicto y emite el token como antes. El chart configura `DC_SERVICE_TOKEN_CEILING_MODE` solo en
user-management. El servicio lo lee al arrancar, registra el modo efectivo y publica
`devicechain_usermanagement_service_token_ceiling_mode{mode="observe"}` (o `mode="enforce"`) con valor 1.

Mantén `observe` durante la actualización progresiva. Antes de activar la aplicación del techo,
captura `devicechain_usermanagement_service_token_checks_total{caller,verdict}` en cada réplica de
user-management durante una ventana de tráfico en GKE y un simulacro de actualización de v1.11 a v1.12.
Ejercita las rutas de emisión de cada llamante y ten en cuenta los reinicios de las réplicas.
Exige un aumento de `within_ceiling` para cada llamante e investiga cualquier aumento de
`over_ceiling`, `wildcard` o `unknown_caller`.

Cuando las pruebas confirmen que todos los llamantes legítimos respetan sus techos y todas las
réplicas de user-management que sirven tráfico ejecuten v1.12, cambia el valor de Helm a
`enforce` y despliega de nuevo user-management. Comprueba el indicador del modo en cada réplica.
Una solicitud que supera el techo del llamante, que pide la autoridad comodín o que procede de un
llamante desconocido devuelve HTTP 403 con el código `SERVICE_TOKEN_CEILING_VIOLATION`.
Los tokens ya emitidos siguen siendo válidos hasta su vencimiento habitual. Para volver a observar,
cambia el valor a `observe` y despliega de nuevo user-management.

## Su propia entrada o perímetro {#edge-rule}

Si aporta su propio controlador de entrada, Gateway o proxy inverso, dirija la API solo al puerto
`graphql`, nunca a `ops` ni al listener interno de user-management. Cierre el acceso público
directo a puertos de nodo, balanceadores y puertos de servicio distintos de su perímetro, para que
nadie llegue al puerto `ops` rodeándolo.

Si habilita las herramientas de desarrollo en una instancia accesible desde Internet, bloquee
también el explorador en el perímetro. En un proxy inverso NGINX **delante de** la entrada o
Gateway del chart, añada esta ubicación al bloque HTTPS `server` de la instancia, antes de la
ubicación de proxy general. `devicechain_edge` representa el upstream existente hacia la entrada
o Gateway:

```nginx
location ~* ^/api/[^/]+/graphiql(/|$) {
    return 403;
}
location / {
    proxy_pass http://devicechain_edge;
}
```

Bloquear el explorador no bloquea las consultas GraphQL y, con las herramientas de desarrollo
habilitadas, la introspección del esquema sigue disponible en `/graphql`. Mantenga las
herramientas de desarrollo deshabilitadas en una instancia expuesta a Internet.

Tras una instalación, una actualización o un cambio en el perímetro, compruebe desde fuera sin
credenciales:

```bash
curl -i https://INSTANCE_HOST/api/device-management/metrics
curl -i https://INSTANCE_HOST/api/device-management/healthz
curl -i https://INSTANCE_HOST/api/device-management/readyz
curl -i https://INSTANCE_HOST/api/device-management/startupz
curl -i https://INSTANCE_HOST/api/device-management/graphiql
```

`/metrics`, `/healthz`, `/readyz` y `/startupz` deben devolver **404**, o **403** si su propio perímetro
también los bloquea. `/graphiql` debe devolver 404 con las herramientas de desarrollo
deshabilitadas, o 403 con la regla anterior. Repita para cada área pública habilitada. Confirme
que funcionan el inicio de sesión y una petición GraphQL autorizada, que las sondas siguen sanas y
que Prometheus sigue recogiendo métricas. Cualquier respuesta de métricas o de salud desde fuera
indica un perímetro que enruta al puerto `ops`.

## Controles del clúster y las credenciales {#controls}

- Use certificados TLS de confianza en el perímetro público y conserve TLS del broker. Consulte
  [Conexión desde fuera](./connecting-from-outside.md).
- Configure [proxies de confianza](./bootstrap.md#trusted-proxies) para la cadena real, de modo que
  los límites por dirección usen la dirección de origen prevista.
- Restrinja el acceso de red a bases de datos, broker, monitorización y puertos internos de los
  servicios, incluido `ops`; un perímetro público no aísla los pods de otras cargas del clúster.
- Limite los permisos de Kubernetes para leer Secrets, ejecutar en pods o redirigir puertos.
  Mantenga los perfiles deshabilitados fuera de sesiones de diagnóstico controladas.
- Proteja la clave raíz de la instancia y las copias de seguridad, y ensaye la
  [recuperación ante desastres](./disaster-recovery.md). Use roles con privilegios mínimos y rote
  credenciales filtradas. Revise los límites restantes en el [Modelo de seguridad](../concepts/security-model.md).

---
title: Gestor de flota (vista previa)
---

# Gestor de flota (vista previa) {#fleet-manager}

El gestor de flota se ejecuta en un **clúster de gestión**, distinto de los clústeres que ejecutan
tus instancias de DeviceChain. En esta versión es **solo de observación**: registra que existe un
gestor de flota en el clúster y ejecuta un observador de ese registro. No guarda credenciales, no
escribe nada y no crea, cambia ni elimina ninguna instancia. La inscripción de clústeres de
instancias y la ejecución de operaciones sobre ellos llegarán en versiones posteriores.

El gestor de flota, su chart y los comandos `dcctl fleet-manager` están en **vista previa**: pueden
cambiar en una versión menor, y las notas de la versión lo indican cuando ocurre (consulta la
[política de versiones](./versioning-policy.md#preview-interfaces)).

## Qué se instala {#what-is-installed}

`dcctl fleet-manager install` instala el chart de Helm `devicechain-fleet` incluido en `dcctl` como
la release de Helm `devicechain-fleet`:

| Objeto | Nombre | Notas |
| --- | --- | --- |
| CustomResourceDefinition | `fleetmanagers.core.devicechain.io` | Se instala una vez. La release nunca la cambia ni la elimina. |
| FleetManager | `cluster` | El único registro del clúster. `spec.namespace` es el namespace de la release y no se puede cambiar después. |
| ServiceAccount | `devicechain-fleet-manager` | Solo la usa el Deployment. |
| ClusterRole y ClusterRoleBinding | `devicechain-fleet-manager` | `get`, `list` y `watch` sobre `fleetmanagers`. Ningún otro permiso. |
| Deployment | `devicechain-fleet-manager` | Una réplica de la imagen `operator` de la versión, ejecutada con `--fleet-manager`. |

No hay Service, ingress ni endpoint de métricas. El pod se ejecuta con un usuario no root, con el
sistema de archivos raíz de solo lectura y sin capacidades añadidas. Que esté listo indica que el
observador se está ejecutando; no es prueba de que ninguna operación de flota haya tenido éxito.

Nada de esto afecta a un clúster de instancias. El operador que `dcctl install` instala en un clúster
de instancias no instala ni el tipo `FleetManager` ni el modo de gestor de flota.

## Requisitos previos {#prerequisites}

- Un clúster de Kubernetes que actúe como clúster de gestión, y un kube-context para él.
- Permiso para crear un namespace, una CustomResourceDefinition, un ClusterRole y un
  ClusterRoleBinding en ese clúster.
- Una versión publicada de `dcctl`, o Helm con soporte para OCI si instalas el chart directamente.
  `dcctl` instala la imagen del operador de su propia versión por digest.

## Instalar {#install}

```bash
dcctl fleet-manager install --kube-context <management-context>
```

`--kube-context` es obligatorio: el comando nunca recurre a tu contexto actual. La release y su carga
de trabajo van al namespace `dc-fleet` salvo que indiques `--namespace`. Para ver qué se instalaría
sin cambiar nada, añade `--dry-run`.

| Opción | Significado |
| --- | --- |
| `--kube-context` | El kube-context del clúster de gestión. Obligatorio. |
| `--namespace` | Namespace de la release y su carga de trabajo. Predeterminado `dc-fleet`. |
| `--registry` | Descarga la imagen del operador desde un espejo. La etiqueta y el digest siguen siendo los de esta versión. |
| `--image-tag`, `--image-digest` | Instala otra imagen del operador en lugar de la de esta versión, para una compilación de desarrollo de `dcctl`. |
| `--dry-run` | Comprueba el clúster y genera la release sin cambiar nada. |

A partir de v1.18, las versiones publican el chart del gestor de flota en
`oci://ghcr.io/devicechain-io/charts/devicechain-fleet`. [Verifica la versión](./verifying-releases.md#script)
antes de instalarlo. Asigna a `TAG` la etiqueta de la versión verificada (por ejemplo, `v1.18.0`)
y a `FLEET_CHART_DIGEST` y `OPERATOR_DIGEST` los digests verificados `sha256:...` de
`charts/devicechain-fleet` y `operator`, respectivamente.

```bash
helm install devicechain-fleet "oci://ghcr.io/devicechain-io/charts/devicechain-fleet@$FLEET_CHART_DIGEST" \
  --kube-context <management-context> --namespace dc-fleet --create-namespace \
  --set-string "image.tag=$TAG" --set-string "image.digest=$OPERATOR_DIGEST"
```

Para instalar desde el código fuente de la misma versión, usa `deploy/helm/devicechain-fleet` como ruta del chart y conserva los mismos ajustes de imagen.

## Comprobarlo {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

El gestor de flota escribe una línea de registro cada vez que observa el registro `FleetManager`.

## Ejecutarlo de nuevo {#rerun}

Si la instalación es solo de observación, vuelve a ejecutar `dcctl fleet-manager install` para
actualizar la misma release. Si el proveedor está habilitado, usa `helm upgrade` y vuelve a pasar
el archivo de valores del proveedor, con `provider.enabled: true` y el digest de la imagen del
proveedor para la versión de destino.

`dcctl fleet-manager install` rechaza lo siguiente antes de hacer cambios:

- un `FleetManager` que no pertenece a una release de Helm `devicechain-fleet`;
- un gestor de flota instalado en otro namespace (indica ese `--namespace` o desinstálalo primero);
- una release con una operación todavía en curso o interrumpida;
- pasar a una versión anterior a la instalada;
- una definición `fleetmanagers.core.devicechain.io` existente que esta versión no puede usar.

Solo puede ejecutarse un gestor de flota por clúster.

## Publicar la consola del proveedor {#provider-console}

El inicio de sesión desde el navegador es opcional. Usa Helm para desplegar el proveedor.
Prepara el servicio de identidad dedicado, el cliente registrado, los Secrets de confianza
y de sesión y el digest de la imagen firmada de la interfaz. El emisor debe estar
accesible durante la instalación. En el espacio de nombres de la versión, configura el
Gateway `fleet-login-gateway` con un listener TLS en modo passthrough llamado
`fleet-console`. No publiques el dominio de la consola en otras rutas.

1. Configura `origin`, `clientId` y `frontendDigest` en `provider.console`. Deja
   `replicasReady` en `false`. Espera a que terminen los despliegues de identidad y del
   proveedor. Comprueba que cada réplica del proveedor responde con HTTP 204 a una
   solicitud anónima `GET /auth/session`.
2. En una segunda actualización, establece `provider.console.replicasReady` en `true`
   para publicar la TLSRoute. Comprueba que el Gateway la ha aceptado e inicia sesión.

Si usas un emisor externo, registra el origen exacto de la consola seguido de
`/auth/callback/external`. El arranque no verifica el registro remoto. Prueba el inicio
de sesión externo antes de depender de él. Si el emisor rechaza al cliente, usa el código
de error de la página de inicio de sesión para revisar el ID del cliente y la URI de redirección.

## Desinstalar {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

Esto elimina el registro `FleetManager`, el Deployment, su ServiceAccount y sus permisos. La
CustomResourceDefinition y el namespace se conservan. Si no hay release en el namespace, no hace
nada y termina correctamente.

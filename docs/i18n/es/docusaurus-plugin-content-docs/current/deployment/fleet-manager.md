---
title: Gestor de flota
---

# Gestor de flota {#fleet-manager}

El gestor de flota se ejecuta en un **clúster de gestión**, distinto de los clústeres que ejecutan
tus instancias de DeviceChain. En esta versión es **solo de observación**: registra que existe un
gestor de flota en el clúster y ejecuta un observador de ese registro. No guarda credenciales, no
escribe nada y no crea, cambia ni elimina ninguna instancia.

Para cambiar instancias hacen falta otras piezas en vista previa que esta instalación no activa.
Inscribes un clúster de instancias con el
[ejecutor dentro del clúster](./kubernetes-operator.md#in-cluster-executor). Después, la consola
del proveedor de flota opcional puede
[actualizar una instancia o cambiar sus áreas](./kubernetes-operator.md#provider-changes), cuando
el propietario de la instancia lo permite. El proveedor no puede crear instancias.

El observador, sus valores del chart y los comandos `dcctl fleet-manager install` y `uninstall`
están cubiertos por la [política de versiones](./versioning-policy.md#compatibility-surfaces).
El proveedor de flota opcional, sus ajustes y sus comandos siguen en vista previa.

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
- El `dcctl` publicado para la versión que quieras instalar.

## Instalar {#install}

[Verifica la versión](./verifying-releases.md#script) antes de instalarla. El `dcctl` publicado
incluye el chart del gestor de flota y fija la imagen del operador por el digest de esa versión.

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

Si compilaste `dcctl` desde el código fuente, asigna a `TAG` la etiqueta de la imagen del operador
y a `OPERATOR_DIGEST` su digest verificado `sha256:...`. Usa la compilación de `dcctl` que
corresponde a esa versión.

```bash
dcctl fleet-manager install --kube-context <management-context> \
  --image-tag "$TAG" --image-digest "$OPERATOR_DIGEST"
```

## Comprobarlo {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

El gestor de flota escribe una línea de registro cada vez que observa el registro `FleetManager`.

## Ejecutarlo de nuevo {#rerun}

Para actualizar una instalación que solo ejecuta el observador, ejecuta `dcctl fleet-manager install`
con el binario de `dcctl` de la versión de destino y el mismo contexto y espacio de nombres que
usaste para instalarla.
Para un proveedor habilitado en v1.18 mediante el chart de Helm, usa `helm upgrade` y vuelve a pasar
el archivo de valores del proveedor, con `provider.enabled: true` y el digest de la imagen del
proveedor para la versión de destino. Antes, añade `ca.crt` al Secret de base de datos del proveedor,
como indican las notas de actualización de v2.0; el `dsn` del Secret requiere `sslmode=verify-full` y un host que coincida con el certificado del servidor.

Para una consola instalada con dcctl, usa [provider upgrade](../reference/dcctl.md#dcctl-fleet-manager-provider-upgrade)
de la versión de destino. Haz una copia conjunta de ambas bases de datos. Conserva el Secret del operador,
`PGSSLROOTCERT`, el plan, el archivo de custodia y los archivos de confianza originales. Evita que otros
procesos cambien la instalación. Elige un identificador de solicitud nuevo. Para el acceso externo, incluye
también los archivos originales de `--external-ca` y `--external-pins`.

```sh
dcctl fleet-manager provider upgrade --kube-context management --namespace dc-fleet \
  --plan provider.json --request maintenance-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

El inicio de sesión se suspende mientras dcctl cierra ambas rutas, migra primero la base de identidad
y luego la de Fleet con sus respectivos propietarios y comprueba las migraciones y los permisos de ejecución. Espera a que las cargas privadas
estén listas y verifica cada punto de acceso antes de publicar el emisor y, después, la consola.
El observador continúa activo. El inventario puede retrasarse. Las instancias administradas no cambian.

Puedes reconciliar la misma versión. Un parche posterior o el paso a la siguiente versión menor requiere
una combinación validada por la versión de destino. **v2.3.0 solo acepta actualizaciones desde v2.2.0.**
Antes de actualizar, ambas bases de datos deben tener exactamente las migraciones y los permisos de v2.2.0.
Si usas una versión anterior, actualiza primero a v2.2.0, de versión menor en versión menor, cada una con su propio dcctl.
Se rechazan las compilaciones desconocidas, los retrocesos y los saltos de versiones menores antes de escribir.
El código 0 indica que la operación terminó tras verificar HTTPS en el Gateway. Tras una interrupción o el código 1,
comprueba el registro y las rutas. Repite con **el mismo identificador y los mismos datos**.
Si no puedes confirmar el UID de una ruta, bloquea el tráfico externamente y verifica la propiedad en el registro
de auditoría de la API. Nunca fuerces una reversión ni elimines una revisión pendiente de Helm.

`dcctl fleet-manager install` rechaza lo siguiente antes de hacer cambios:

- un `FleetManager` que no pertenece a una release de Helm `devicechain-fleet`;
- un gestor de flota instalado en otro namespace (indica ese `--namespace` o desinstálalo primero);
- una release con una operación todavía en curso o interrumpida;
- pasar a una versión anterior a la instalada;
- una definición `fleetmanagers.core.devicechain.io` existente que esta versión no puede usar.

Solo puede ejecutarse un gestor de flota por clúster.

## Publicar la consola del proveedor {#provider-console}

El inicio de sesión desde el navegador es opcional. Instala primero el observador y
[prepara las dos bases de datos del proveedor y los Secrets de entrada](./fleet-provider-databases.md).
Usa [`dcctl fleet-manager provider install`](../reference/dcctl.md#dcctl-fleet-manager-provider-install)
con el binario publicado que corresponda al observador instalado.

Configura un `fleet-login-gateway` programado en el namespace del observador.
Usa los nombres de host y puertos exactos del plan y mantenlos fuera de otras rutas.

- `fleet-console` usa TLS en modo passthrough y admite TLSRoute v1.
- `fleet-issuer` termina HTTPS con `fleet-identity-tls` y admite HTTPRoute v1.
  Etiqueta el namespace y los pods del Gateway con `devicechain.io/fleet-login-gateway=true`.
  Configura una BackendTLSPolicy v1 aceptada para todo el Service `devicechain-fleet-identity`.
  Usa el nombre de host del emisor para la verificación y un único ConfigMap inmutable
  con `ca.crt` que coincida con `--builtin-ca`.

Ejecuta el mismo comando sin `--dry-run` para preparar las bases de datos y desplegar
las cargas de trabajo en privado. El comando se detiene entonces con el código de salida 20.
Completa `provider enroll` y `provider finalize` por separado. Repite la instalación con el mismo plan, solicitud y archivo de custodia.
El instalador muestra la dirección de inicio de sesión tras verificar los endpoints y HTTPS a través del Gateway.

Si usas un emisor externo, registra el origen exacto de la consola seguido de
`/auth/callback/external`. El arranque no verifica el registro remoto. Prueba el inicio
de sesión externo antes de depender de él. Si el emisor rechaza al cliente, usa el código
de error de la página de inicio de sesión para revisar el ID del cliente y la URI de redirección.

## Desinstalar y volver a conectar un proveedor {#provider-uninstall}

Después de actualizar, usa solo la nueva versión de dcctl para la consola del proveedor.

Si instalaste el proveedor con dcctl, usa la versión de dcctl que coincida con la que tiene instalada ahora el proveedor. Para un proveedor v1.18 instalado con Helm, [sigue usando Helm](#rerun). Suspende la automatización y otras escrituras. Usa el plan, el archivo de custodia y los archivos de confianza originales, incluidos `--external-ca` y `--external-pins` si están configurados. Permite eliminar los recursos propios del chart y las dos rutas, y leer todos los pods, ReplicaSets y la PVC del broker. Permite también listar los objetos BackendTLSPolicy del namespace y leer el ConfigMap de la CA del emisor al que apunta la política.

```sh
dcctl fleet-manager provider uninstall --kube-context management --namespace dc-fleet \
  --plan provider.json --request remove-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

dcctl retira las dos rutas, verifica el cierre del Gateway, elimina las cargas del proveedor y comprueba la ausencia de controladores, pods, Services, políticas, ServiceAccount y configuración del broker. El observador sigue activo. El comando enumera el namespace, el historial de Helm, las bases de identidad y Fleet, la PVC, el archivo de custodia, los Secrets generados y los dos registros de propiedad que conserva. La desinstalación del observador se bloquea mientras haya estado del proveedor. Si se interrumpe, mantén el tráfico bloqueado. Reintenta con el mismo contexto, namespace, plan y solicitud. Antes de retirar una ruta, dcctl comprueba los UID de ambas y verifica que los Secrets del operador, TLS, generados y de la revisión de Helm, la PVC del broker y los dos ConfigMaps de propiedad no tengan referencias de propietario. Resuelve cualquier conflicto antes de reintentar.

Para volver a conectar el mismo dominio, reutiliza el plan y los archivos con una solicitud nueva. Omite la contraseña de registro, también con `--dry-run`. Cada solicitud se usa una sola vez: dcctl rechaza cualquier solicitud que ya se haya ejecutado, incluidas desinstalaciones o reconexiones anteriores. dcctl autentica el estado conservado, prepara las cargas en privado y verifica los endpoints antes de publicar. Cada reconexión usa una clave de navegador nueva y otro directorio de sesiones en el mismo volumen del broker. Comprueba el espacio disponible. Los usuarios vuelven a iniciar sesión.

Tras actualizar con dcctl, espera a que se publique la consola y usa la versión instalada de dcctl. Si se interrumpe la actualización, complétala con su solicitud original. La desinstalación y la reconexión se rechazan si hubo alguna rotación, incluso una abortada. La actualización y la rotación siguen sin estar disponibles tras una reconexión o una restauración sin conexión.

Mantén detenida la automatización con versiones anteriores de dcctl. Helm muestra `pending-upgrade` desde la primera escritura de la desinstalación hasta que termina la reconexión, incluso cuando solo funciona el observador. Esto bloquea una desinstalación iniciada con v1.18 durante ese intervalo. Si ya había pasado la comprobación de estado, puede continuar. Conserva la revisión.

La huella `v3/` incluye los UID y los datos de los Secrets inmutables. Los cambios de metadatos por sí solos no reinician los pods. Si el registro o la huella son antiguos, bloquea el tráfico externamente y verifica los UID de las rutas y las referencias de propietario en los registros de auditoría antes de eliminarlas manualmente.

Si no se confirmó la creación de una ruta, la coincidencia del nombre, las etiquetas y la configuración no demuestra su propiedad. Mientras exista esa ruta, dcctl deja ambas intactas. Bloquea el tráfico externamente y verifica el UID de creación en el registro de auditoría de la API de Kubernetes antes de eliminar una ruta a mano. Completa la solicitud interrumpida.

Al repetir `provider install` con la consola publicada, dcctl vuelve a comprobarla. Si lee algo que contradice la publicación, como un pod o un endpoint que no verificó, una BackendTLSPolicy incorrecta u otro firmante, cierra las rutas que le pertenecen. Corrige la causa y repite la instalación. Si una comprobación no puede terminar por una conexión perdida, un tiempo de espera agotado, un objeto ilegible o una base de datos que no responde, las dos rutas siguen abiertas y dcctl informa de la causa. En ese caso, la consola queda sin verificar. Repite la instalación hasta que se complete o desinstala el proveedor. dcctl comprueba el archivo de custodia, el registro de estado, los Secrets y las bases de datos antes de tomar el bloqueo del clúster. Un fallo detectado en esa fase deja las rutas como están, aunque el aislamiento de la adopción no funcione. Usa `provider uninstall` para cerrarlas.

Para cerrar las rutas, dcctl necesita el servidor de la API y el bloqueo del clúster. Si indica que no pudo cerrarlas, o si también fallan las comprobaciones de la desinstalación, bloquea los dos nombres de host en el balanceador de carga, el cortafuegos o el DNS situado delante del Gateway. Compara los UID de la HTTPRoute `devicechain-fleet-issuer` y la TLSRoute `devicechain-fleet-console` con `fleet-provider-lifecycle` o con el registro de auditoría de la API, y elimina solo las rutas que coincidan. Después, corrige la causa y repite la misma solicitud de desinstalación.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request attach-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

### Retirada manual

1. Completa la desinstalación del proveedor. Verifica las [copias emparejadas](./fleet-provider-databases.md#backup-and-restore) y guarda el plan, la revisión de Helm y los UID de `fleet-provider-lifecycle`. Detente si falta la prueba de propiedad o hay discrepancias. Condiciona las eliminaciones al UID y a la versión del recurso.
2. Pide al DBA que retire solo los esquemas, permisos y marcadores verificados del proveedor. Esto elimina las cuentas, claves, historial de proyectos y permisos. Conserva las bases y los usuarios del cliente.
3. Eliminar la PVC verificada retira el almacenamiento de sesiones. Revisa antes el volumen, la política de recuperación y las instantáneas con su responsable. Retirar los Secrets generados enumerados elimina las credenciales, la confianza, las claves del navegador y la semilla de instalación.
4. En el namespace, retira al final los ConfigMaps de reserva y ciclo de vida. Así termina el seguimiento de propiedad y reanudación. Mantén el observador salvo que retires por separado su versión verificada y su historial. Conserva el Gateway, los certificados, los Secrets de entrada, los CRD compartidos y los objetos ajenos. Retira el archivo de custodia por separado según la política de conservación cuando las copias cifradas ya no lo necesiten.

## Desinstalar {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

Esto elimina el registro `FleetManager`, el Deployment, su ServiceAccount y sus permisos. La
CustomResourceDefinition y el namespace se conservan. Si no hay release en el namespace, no hace
nada y termina correctamente.

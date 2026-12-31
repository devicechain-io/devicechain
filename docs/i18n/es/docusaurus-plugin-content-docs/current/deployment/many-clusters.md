---
title: Inquilinos en varios clústeres (vista previa)
---

# Inquilinos en varios clústeres (vista previa) {#many-clusters}

Puedes ejecutar instancias de DeviceChain en varios clústeres y mantener una sola lista de dónde vive cada inquilino. La lista está en el proveedor de flota. Con ella eliges una instancia para un inquilino nuevo, reservas su lugar, lo confirmas cuando el inquilino ya existe y entregas al cliente un enlace a su instancia.

Esto es una **vista previa** en v3.0. Puede cambiar en una versión menor. Consulta la [política de versionado](./versioning-policy.md#preview-interfaces).

La lista es un directorio, no un sistema compartido. Cada instancia conserva sus propios inquilinos, cuentas, datos y dispositivos. Los clientes y los dispositivos se conectan directamente a su instancia y nunca pasan por el proveedor de flota.

Coloca en **clústeres distintos** las instancias que no deban fallar a la vez. Dos instancias de un mismo clúster caen juntas.

## Antes de empezar {#before}

- Un clúster de gestión con el [gestor de flota](./fleet-manager.md) y la [consola del proveedor](./fleet-manager.md#provider-console). Anota el ID de tu proyecto.
- Cada instancia tiene TLS activado, un nombre de host y [MQTT expuesto](./connecting-from-outside.md) con su propio nombre de host (`--mqtt-exposure gateway` o `loadbalancer`). Fleet solo acepta `https://<host>` y `mqtts://<host de mqtt>:8883`.
- Cada instancia ejecuta una versión para la que el proveedor puede [planificar la adopción](./kubernetes-operator.md#provider-inventory).
- Elige esos nombres de host antes de colocar ningún inquilino. Consulta [Límites](#limits).
- La consola del proveedor ejecuta la v3.0 o posterior. Su base de datos tiene el [rol para leer clústeres](./fleet-provider-databases.md#cluster-reader).

## Conecta los clústeres {#set-up}

Haz estos pasos una vez por clúster.

1. Inscribe el clúster. Consulta la [inscripción del ejecutor](./kubernetes-operator.md#in-cluster-executor) para saber qué es `EXECUTOR_IMAGE` y qué necesita la inscripción.

   ```bash
   dcctl executor enroll --kube-context <cluster-context> --owner <name> --image "$EXECUTOR_IMAGE"
   ```

2. Añade el clúster. El ID del clúster lo eliges tú. `PGSSLROOTCERT` es un archivo local idéntico, byte a byte, al `db-ca.crt` del Secret del operador.

   ```bash
   export PGSSLROOTCERT=<database-ca-file>

   dcctl fleet-manager provider cluster add --kube-context <management-context> \
     --plan provider.json --request add-west-1 --escrow <escrow-file> \
     --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west
   ```

   El comando muestra una **generación** y la fecha en que Fleet deja de usar su token. Guarda la generación. La necesitas para renovar o quitar el clúster. Si el comando se interrumpe, ejecútalo de nuevo con el mismo `--request`.

   La dirección del clúster en tu kubeconfig debe empezar por `https://`, tener su CA en el kubeconfig y ser accesible desde el clúster de gestión. En el clúster añadido, el comando crea una cuenta que puede leer la inscripción y listar las instancias, y nada más.

3. Espera unos dos minutos. Las instancias del clúster aparecen entonces en la consola.

4. En la consola, abre la instancia, elige **Revisar el plan de adopción** y luego **Aceptar solo para observación**. Fleet solo coloca inquilinos en instancias adoptadas y listas.

Si antes registraste un clúster a mano en la base de datos, detén el proceso que lo lee. Después ejecuta el mismo comando con `--claim`.

### Renueva el acceso {#renew}

Fleet deja de usar el token de un clúster a los **90 días**. El propio clúster acepta el token hasta que se elimine allí su cuenta, y eso lo hacen la renovación y la retirada. Pasados los 90 días, sus instancias muestran **Desconectada**, sin efecto para los clientes ni los dispositivos. Renuévalo antes de esa fecha con un ID de solicitud nuevo:

```bash
dcctl fleet-manager provider cluster add --kube-context <management-context> \
  --plan provider.json --request renew-west-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west \
  --renew --generation <generation>
```

El comando muestra una generación nueva y elimina la cuenta anterior en el clúster. Si indica que la cuenta anterior sigue pendiente, ejecútalo de nuevo con el mismo `--request`. Después de restaurar el proveedor en un clúster de gestión nuevo, renueva todos los clústeres.

Si ya no tienes la generación, ejecuta `cluster remove` sin `--generation`. No cambia nada y muestra la actual.

### Quita un clúster {#remove-cluster}

Retira primero sus entradas. Después:

```bash
dcctl fleet-manager provider cluster remove --kube-context <management-context> \
  --plan provider.json --request remove-west-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --remote-context <cluster-context> --cluster-id west \
  --generation <generation>
```

El inventario del clúster deja de cambiar de inmediato. El lector deja de consultar el clúster cuando el Secret modificado llega a su pod, lo que tarda hasta unos dos minutos. La cuenta en el clúster puede leer hasta que se elimine. Se conservan el inventario, las adopciones y el historial de ubicaciones. Para volver a leerlo, añádelo con el mismo ID de clúster. Al añadirlo se termina primero una retirada pendiente, y el comando te avisa si queda una cuenta antigua.

**Si no se puede acceder al clúster**, se quita igualmente de Fleet y el comando termina con un error. El token de solo lectura sigue siendo válido en ese clúster hasta que se elimine allí su cuenta. Repite el mismo comando cuando el clúster vuelva, o comprueba que el contexto corresponde a ese clúster y ejecuta el comando que se muestra:

```bash
kubectl --context <cluster-context> -n dc-executor-system \
  delete clusterrolebinding,clusterrole,serviceaccount --ignore-not-found <names>
```

Si el clúster responde pero su inscripción o la cuenta no coinciden, no se muestra ese comando. El mensaje indica qué no coincide, y debes comprobarlo primero. Si el error indica un paso pendiente en el clúster de gestión, repite el mismo comando con los valores de `--request` y `--generation` que muestra.

### El proceso que lee los clústeres {#reader}

Se ejecuta como el contenedor `reader` en el pod de la consola del proveedor. Lee hasta 8 clústeres a la vez y puede usar 256 MiB de memoria. Si usa más, Kubernetes lo reinicia. La consola deja entonces de estar accesible un momento, porque ambos contenedores están en el mismo pod. Los clientes y los dispositivos no se ven afectados.

## Da acceso a una persona {#access}

Para leer la lista hace falta `inventory:read`. Para cambiarla hace falta `placements:write`. El primer administrador del proveedor tiene `inventory:read` pero **no** `placements:write`. Configura `PGSSLROOTCERT` con la ruta a un archivo local idéntico, byte a byte, a `db-ca.crt` en el Secret del operador. Sin él, los comandos siguientes se niegan a ejecutarse.

Para una cuenta del inicio de sesión propio del proveedor, lee primero su valor de identidad y luego concede los permisos con él. Cada concesión da un solo permiso y necesita su propio ID de solicitud. Sin `inventory:read`, la consola no puede abrir la lista ni la página de reserva. Omite esa concesión si la persona ya lo tiene:

```bash
export PGSSLROOTCERT=<database-ca-file>

dcctl fleet-manager provider resolve --kube-context <management-context> \
  --plan provider.json --request resolve-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --subject <account>

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request read-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission inventory:read

dcctl fleet-manager provider grant --kube-context <management-context> \
  --plan provider.json --request place-1 --escrow <escrow-file> \
  --passphrase-file <passphrase-file> --issuer <issuer> --subject <account> \
  --incarnation <value-from-resolve> --permission placements:write
```

Para un usuario de un proveedor de identidad externo, sáltate `resolve`, que solo encuentra las cuentas propias del proveedor. Ejecuta únicamente los dos comandos `grant`, con el emisor externo y el sujeto exacto, y omite `--incarnation`.

La consola muestra los botones a todo el que puede leer la lista. Sin `placements:write`, usar uno responde que no tienes permiso.

## Coloca un inquilino nuevo {#place}

1. En la consola, abre tu proyecto, elige **Ver inquilinos** y luego **Reservar un lugar para un inquilino**.
2. Escribe el **Nombre del inquilino**, el **Nivel** y el **ID del inquilino en la instancia** (ya viene uno nuevo). Elige la instancia y selecciona **Reservar este lugar**.
3. Pide a un operador de esa instancia que ejecute el comando que muestra la página. Tiene esta forma, entrecomillada para un shell POSIX:

   ```bash
   dcctl tenant create --server <host> --tls --id <tenant-id> --name '<name>' --tier <tier> \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

   Si la cuenta usa un segundo factor, el comando pide el código, o lo recibe con `--otp <code>`. Si se pierde la respuesta, ejecuta esto desde la misma máquina:

   ```bash
   dcctl tenant create --server <host> --tls --resume \
     --email "$OPERATOR_EMAIL" --password "$OPERATOR_PASSWORD"
   ```

4. Abre el inquilino en la instancia. Comprueba que está habilitado y que su ID, nombre y nivel coinciden.
5. De vuelta en la consola, escribe el **Nivel que muestra la instancia** y selecciona **Confirmar este inquilino**.
6. Copia el **Enlace del cliente** y dáselo al cliente. Añade los usuarios del cliente en la instancia como siempre.

Fleet no crea el inquilino ni lee la instancia para comprobarlo. **Tu confirmación es la única comprobación.** Fleet tampoco comprueba el nivel ni el ID del inquilino cuando reservas. Si la instancia no tiene ese nivel, el comando falla y tienes que abandonar la reserva.

Si la consola pierde la respuesta al reservar, muestra **Resultado desconocido**. Selecciona **Volver a consultar** o **Enviar de nuevo la misma solicitud**. No reserves el mismo inquilino en otra instancia. La página recuerda la solicitud solo en esa pestaña del navegador.

### Registra un inquilino que ya existe {#existing}

La consola no tiene formulario para esto. Usa `POST /provider/v1/projects/{project}/placements`, descrito en [la API del proveedor](./kubernetes-operator.md#provider-inventory). Estas entradas no tienen nombre ni nivel, así que la consola muestra el ID del inquilino y **Desconocida**.

## Deshacer {#undo}

| Quieres | Haz esto | Qué ocurre |
| --- | --- | --- |
| Descartar una reserva sin confirmar | En la página del inquilino, **Abandonar esta reserva** y luego **Abandonar de forma permanente** | La entrada sigue en la lista como **Abandonado** |
| Quitar un inquilino confirmado | **Retirar este inquilino** y luego **Retirar de forma permanente** | El enlace del cliente desaparece. La entrada queda como **Retirado** |

No puedes deshacer ninguna de las dos acciones. Ambas liberan el ID del inquilino solo en la lista de Fleet. Si el inquilino sigue existiendo en la instancia, puedes [registrarlo de nuevo](#existing). Si abandonaste la reserva antes de crear el inquilino, puedes reservar otra vez el mismo ID. **El ID de un inquilino borrado no se puede volver a crear nunca en esa instancia**, ni siquiera con otras mayúsculas y minúsculas, aunque Fleet acepte la reserva. Elige un ID nuevo. Usa un ID de directorio nuevo para cada entrada y un ID de solicitud nuevo para cada reserva. Si repites la solicitud original, recibes la entrada histórica.

Ninguna borra el inquilino ni detiene su servicio. Si el inquilino ya estaba creado, [bórralo en la instancia](./tenant-deletion.md). Borrar un inquilino en una instancia no retira su entrada. Retírala tú.

## Lo que ves en la consola {#console}

**Inquilinos** lista cada entrada con su nombre, estado, instancia, clúster, estado de la instancia, si su enlace del cliente está disponible, nivel e ID del inquilino. El estado es **Activo**, **Pendiente de confirmación**, **Retirado** o **Abandonado**. La lista muestra 25 entradas por página y no tiene búsqueda.

La página de un inquilino muestra los detalles y, si está activo, el enlace del cliente. El enlace es la dirección de la consola de la instancia, así que todos los inquilinos de una instancia tienen el mismo. La dirección MQTT guardada solo está en la API.

**Estado de la instancia** es **Lista**, **No está lista**, **Desconocida**, **Observación desactualizada** o **Desconectada**. Se refiere a la instancia exacta en la que se ubicó el inquilino, no a otra con el mismo nombre.

**El enlace solo se muestra mientras Fleet puede confirmar esa instancia.** Debe estar adoptada y lista, su clúster debe estar conectado y con un informe reciente, y debe seguir informando de las dos direcciones guardadas. Si no, la página no muestra ningún enlace y explica por qué. La API del proveedor da la misma respuesta en `home.link`. La API sigue devolviendo las direcciones guardadas, así que úsalas solo cuando `home.link` sea `available`.

## Cuando algo falla {#failures}

### Un clúster está en pausa o no responde {#unreachable}

Fleet lee cada clúster cada 15 segundos, cada uno por separado. En alrededor de un minuto la instancia muestra **Desconectada** u **Observación desactualizada**.

- No puedes reservar en esa instancia ni confirmar allí una reserva. Sí puedes abandonarla.
- Las entradas activas no cambian. Siguen como **Activo**, pero el enlace no se muestra hasta que Fleet vuelva a ver la instancia como lista.
- Los clientes y dispositivos de ese clúster no pueden usarlo. Los demás clústeres funcionan como antes. Nada se traslada a otro clúster.
- Cuando el clúster vuelve, Fleet lo ve de nuevo. Confirma entonces las reservas pendientes.

### Fleet está caído {#fleet-down}

Los clientes inician sesión y los dispositivos envían datos como siempre. No puedes leer ni cambiar la lista hasta que Fleet vuelva.

### Se elimina un clúster o una instancia {#removed}

Fleet no limpia nada.

- Una instancia destruida sigue en el inventario como observación desactualizada. Sus entradas activas siguen como **Activo**, y su página indica que la instancia se eliminó y no muestra ningún enlace. Retíralas una a una.
- Para quitar un clúster, retira sus entradas y [quítalo](#remove-cluster).
- Una instancia reconstruida con el mismo nombre es otra instancia. Fleet no le traslada las entradas. Las entradas antiguas no muestran ningún enlace, y su página indica que la instancia se reconstruyó. **Un enlace que ya le hayas dado a un cliente sigue abriendo la instancia nueva** si tiene el mismo nombre de host. El inquilino no está allí. Retira las entradas antiguas.

## Límites {#limits}

- No se trasladan inquilinos entre instancias y no hay conmutación automática por error.
- No hay inicio de sesión único entre clústeres. Cada cliente inicia sesión en su propia instancia.
- No hay enrutamiento ni dirección compartida. Clientes y dispositivos usan las direcciones de su instancia.
- Fleet no elige instancia por ti, no crea inquilinos ni comprueba que existan.
- **Cambiar el nombre de host de una instancia o el de MQTT rompe sus entradas.** Una reserva pendiente ya no se puede confirmar. Una entrada activa no muestra enlace si cambió cualquiera de los dos. Abandona la reserva pendiente o retira la entrada activa. Tras verificar el inquilino en la instancia, regístralo mediante la API con el mismo ID de inquilino, un ID de directorio nuevo y las direcciones actuales.
- Si vuelves a inscribir un clúster, Fleet se niega a leerlo con su ID anterior. Quítalo y añádelo con un ID de clúster nuevo. Sus entradas activas no muestran enlace. Abandona sus reservas pendientes y retira las entradas activas anteriores. Verifica cada inquilino en la instancia tras la inscripción y regístralo mediante la API con el `binding` actual y un ID de directorio nuevo.
- Fleet no renueva por sí solo el acceso a un clúster.

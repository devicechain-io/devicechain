---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
title: Preparar las bases del proveedor
---

# Preparar las bases del proveedor {#fleet-provider-databases}

La consola del proveedor, opcional, es un inicio de sesión en el navegador para quienes operan un [gestor de flota](./fleet-manager.md). Guarda sus datos en dos bases PostgreSQL que tú creas y administras: una para las identidades de usuario y otra para el inventario de la flota. Esta página explica a quien administra la base de datos cómo prepararlas antes de que las tome el instalador.

## Lista de comprobación {#checklist}

- Pide el plan público del proveedor al operador del gestor de flota.
- Crea dos bases de datos PostgreSQL 16 o 17 vacías y cuatro roles de inicio de sesión dedicados.
- Exige TLS con verificación del nombre de host y autenticación por contraseña.
- Define los comentarios de estado pendiente para el plan exacto.
- Aprovisiona los Secrets de entrada en el namespace del observador.
- Ejecuta la simulación de instalación. Comprueba por separado los cuatro roles y cierra las sesiones de prueba.
- Acuerda un procedimiento para respaldar y restaurar el par de bases de datos.

La consola del proveedor está en vista previa. Observa las instancias y solo cambia una cuando su propietario y el proveedor lo han acordado.
Instálala con `dcctl fleet-manager provider install`.

## Confirmar el plan {#plan}

Usa el mismo plan público y la misma versión de `dcctl` que usará el operador para instalar. Comprueba los valores de `Host`, `Port` y `Database` para `Identity` y `Fleet`. Usa dos nombres de base de datos distintos, en minúsculas y de hasta 43 caracteres. Empieza y termina cada nombre con una letra minúscula o un dígito. Usa solo minúsculas, dígitos y guiones. Comprueba también que los nombres de los roles generados sean distintos.

```sh
dcctl fleet-manager provider plan --kube-context management --namespace dc-fleet --plan provider.json
```

Usa `Target` en los Secrets de autorización. Vincula el plan al clúster de gestión y a los endpoints de las bases de datos. Usa `Realm` en el comentario de la base de Fleet y el valor exacto de `Issuer`, el emisor integrado, en el comentario de la base de identidad. Incluye `Managed` en el plan de instalación. Escribe `"Managed": []` si no conoces claves de verificación de las instancias gestionadas; si omites la clave, se rechaza. Vuelve a calcular los digests después de cada cambio en el plan.

## Crear las bases de datos y los roles {#provision}

Ejecuta estos comandos en `psql` como DBA, desde una base de datos de administración. Crea cada base fuera de una transacción. El ejemplo usa un servidor. Si usas dos, ejecuta las instrucciones de cada base en su servidor.
Sustituye los nombres por los del plan. El rol propietario se llama igual que su base. El rol de ejecución es `<base>_user-management` en la base de identidad y `<base>_fleet` en la base de Fleet. Crea las bases a partir de `template0` para evitar copiar objetos o extensiones de `template1`.
Introduce cuatro contraseñas aleatorias distintas, de al menos 16 bytes cada una, cuando `\password` te las pida.

```sql
CREATE ROLE identity LOGIN;
CREATE ROLE "identity_user-management" LOGIN;
CREATE ROLE inventory LOGIN;
CREATE ROLE inventory_fleet LOGIN;
\password identity
\password "identity_user-management"
\password inventory
\password inventory_fleet

CREATE DATABASE identity OWNER identity TEMPLATE template0;
CREATE DATABASE inventory OWNER inventory TEMPLATE template0;
REVOKE ALL ON DATABASE identity FROM PUBLIC;
REVOKE ALL ON DATABASE inventory FROM PUBLIC;
GRANT CONNECT ON DATABASE identity TO "identity_user-management";
GRANT CONNECT ON DATABASE inventory TO inventory_fleet;
```

| Rol | Uso permitido |
| --- | --- |
| `identity` | Es propietario de la base de identidad. `dcctl` lo usa sin cargas de trabajo activas para las migraciones de esquema, los permisos de ejecución y las operaciones de identidad. |
| `identity_user-management` | Solo se conecta a la base de identidad. Tras la migración puede leer registros de identidad, OAuth, dominio de identidad y auditoría. Puede completar un registro pendiente y consumirlo. Sus escrituras se limitan al estado de inicio de sesión y MFA, los secretos sellados, las claves de firma y los eventos de auditoría. El operador crea cuentas y administra los clientes OAuth y los permisos de proyecto sin cargas de trabajo activas. |
| `inventory` | Es propietario de la base de Fleet. `dcctl` lo usa sin cargas de trabajo activas para las migraciones de esquema, los permisos de ejecución, las operaciones de proyecto y de permisos, y la configuración de políticas de adopción. |
| `inventory_fleet` | Solo se conecta a la base de Fleet. Tras la migración puede leer el inventario, los permisos de proyecto, los registros de claves de adopción y los eventos de auditoría. Puede escribir el estado del navegador, añadir eventos de auditoría, bloquear filas de permisos de proyecto y de clúster, y marcar inventario como adoptado. Con las políticas por fila puede leer, crear, consumir o eliminar planes de adopción e insertar recibos de adopción. Usa un rol aparte para cada proceso que escriba observaciones. |

Antes de instalar, los roles de ejecución solo reciben `CONNECT`. No les des propiedad de objetos, permisos para crear esquemas ni permisos manuales de aplicación. El instalador aplica los permisos de ejecución de la versión. No concedas a ninguno de los cuatro roles pertenencia a otros roles, `SUPERUSER`, `BYPASSRLS`, `CREATEROLE`, `CREATEDB` ni `REPLICATION`. Limita cada rol a su propia base en las reglas de conexión del servidor. Reserva las credenciales de propietario para los operadores que trabajan sin cargas activas.

### El rol para leer clústeres {#cluster-reader}

Solo necesitas este rol para [leer varios clústeres](./many-clusters.md). Puedes crearlo más tarde, antes de añadir el primer clúster. Se llama `<base de Fleet>_fleet_observer`:

```sql
CREATE ROLE inventory_fleet_observer LOGIN CONNECTION LIMIT 25;
\password inventory_fleet_observer
GRANT CONNECT ON DATABASE inventory TO inventory_fleet_observer;
```

Elige una contraseña de al menos 16 bytes, distinta de las otras cuatro, y guárdala con la clave `fleet-observer` en el Secret `fleet-provider-operator`. No le concedas nada más. `dcctl fleet-manager provider cluster add` le da permiso para registrar lo que informan los clústeres. Las reglas anteriores para los demás roles también se aplican a este.

### Definir los comentarios de estado pendiente {#markers}

Sustituye la URL de ejemplo por el valor exacto de `Issuer` y `REPLACE_WITH_REALM_DIGEST` por el valor de `Realm` que muestra el comando. Marca solo bases de datos recién creadas y vacías. Deja ambas bases sin esquemas de usuario, extensiones, objetos en el esquema público ni objetos grandes.

```sql
COMMENT ON DATABASE identity IS 'pending:devicechain-provider-identity:v1:https://login.example.org';
COMMENT ON DATABASE inventory IS 'pending:devicechain-provider-fleet:v1:REPLACE_WITH_REALM_DIGEST';
```

Durante la preparación, el instalador quita `pending:` de cada comentario antes de migrar esa base. Si la instalación se interrumpe una vez iniciada la preparación, conserva intactos los comentarios y los datos. Repite la instalación con el mismo plan, ID de solicitud y archivo de custodia.

## Configurar TLS y los Secrets {#tls-and-secrets}

Exige TLS y autenticación por contraseña para los cuatro roles, por ejemplo con `hostssl` y SCRAM. Haz que el nombre de host del plan coincida con el certificado de cada servidor. `sslmode=verify-full` verifica la cadena de certificados y el nombre de host. Proporciona al instalador un paquete de CA en PEM que permita verificar ambos endpoints. Configura `PGSSLROOTCERT` con la ruta a un archivo local idéntico, byte a byte, a `db-ca.crt` en el Secret del operador. Desactiva el registro de parámetros SQL en ambas bases durante la instalación, incluidos los errores. Configura `log_parameter_max_length` y `log_parameter_max_length_on_error` en `0`.

Aprovisiona estos Secrets en el namespace del observador mediante el almacén de secretos del clúster de gestión. Restringe el acceso de lectura por nombre de Secret.

| Secret | Claves y valores |
| --- | --- |
| `fleet-provider-operator` | `plan` contiene el digest `Target`. `identity-owner`, `identity-runtime`, `fleet-owner` y `fleet-runtime` contienen las cuatro contraseñas. `db-ca.crt` y `broker-ca.crt` contienen los paquetes de CA de las bases de datos y del broker. `adoption-keys.json` asocia el valor exacto de `Project` con una única clave de 32 bytes aleatorios independientes codificada en hexadecimal. |
| `fleet-provider-finalizer` | `plan`, `identity-owner`, `identity-runtime`, `fleet-owner`, `fleet-runtime` y `db-ca.crt` usan los mismos valores. Autoriza por separado el acceso para `provider finalize`. |
| `fleet-identity-tls`, `fleet-tls`, `fleet-identity-broker-tls` | Secrets TLS inmutables con `tls.crt` y `tls.key` para el emisor integrado, la consola y `devicechain-fleet-identity-nats`, respectivamente. |

Mantén los Secrets del operador y de finalización fuera de las cargas de trabajo. `dcctl` crea los Secrets de servicio `fleet-identity-db` (`host`, `port`, `database`, `username`, `password`, `ca.crt`) y `fleet-db` (`dsn`, `ca.crt`). Estos Secrets solo contienen credenciales de base de datos de los roles de ejecución.

## Comprobar antes de instalar {#preflight}

Concede a la identidad de Kubernetes que ejecuta `dcctl` el permiso `get` sobre `nodes` del grupo de API principal en todo el clúster. El ClusterRole del operador no concede este permiso al instalador. Compruébalo con `kubectl --context management auth can-i get nodes` usando las mismas credenciales. La instalación, la rotación, su cancelación y la actualización necesitan este acceso para verificar las imágenes de cada plataforma, incluso si los pods actuales solo indican el digest del índice. Los pods de reemplazo pueden ejecutarse en otros nodos.

Con el [observador del gestor de flota](./fleet-manager.md#install) instalado, ejecuta la simulación. Configura el [Gateway de la consola](./fleet-manager.md#provider-console) con el operador del clúster. Usa archivos de acceso restringido para la frase de paso del archivo de custodia y para la contraseña de registro de un solo uso. Usa entre 24 y 72 caracteres ASCII aleatorios para la contraseña de un solo uso. El archivo de custodia debe estar en un directorio existente.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request initial-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --temporary-file /private/first \
  --builtin-ca /private/login-ca.crt --console-ca /private/console-ca.crt --dry-run
```

La simulación comprueba el plan, el clúster de gestión, los archivos requeridos y los endpoints externos fijados que hayas proporcionado. Renderiza cuatro fases de instalación en memoria. No lee Secrets ni se conecta a las bases de datos. El auxiliar de credenciales de kubeconfig aún puede escribir en su propia caché.

| Motivo de rechazo en la simulación | Cómo resolverlo |
| --- | --- |
| Plan público, dominio de identidad, cliente, orígenes HTTPS, callback o inventario de claves gestionadas | Usa los campos documentados del plan. Proporciona el correo canónico de `First`, `Project` en minúsculas, un `Client` válido, orígenes HTTPS distintos y el origen exacto de la consola seguido de `/auth/callback/builtin`. Usa un nombre DNS para la consola. Incluye `Managed`. |
| Destinos de base de datos no válidos o en conflicto | Comprueba ambos hosts, puertos y nombres. Usa dos nombres de base de datos y cuatro nombres de rol distintos. |
| Contexto de gestión, UID del clúster, namespace o propiedad del observador | Selecciona el kube-context correcto. Haz coincidir con el plan el UID real del namespace `kube-system` y el namespace activo del observador. Comprueba el acceso de lectura al clúster y el registro de propiedad del observador. |
| NetworkPolicy, almacenamiento o Gateway | Comprueba que NetworkPolicy se aplique antes de anotar el namespace con `devicechain.io/network-policy-enforced=true`. Proporciona una única StorageClass dinámica por defecto y un `fleet-login-gateway` programado con un listener `fleet-console` en modo TLS passthrough para el host y puerto exactos de la consola. El listener debe admitir TLSRoute v1. |
| Solicitud, custodia o archivos requeridos | Usa un ID de solicitud único en minúsculas en el primer intento. Consérvalo en los reintentos. Usa una ruta de custodia válida y archivos de entrada legibles y no vacíos. Para el inicio de sesión externo, configura `ExternalIssuer` y `ExternalClient`. Proporciona `--external-ca` y `--external-pins` con los endpoints HTTPS correctos y el callback `/auth/callback/external`. |
| Versión publicada, imágenes o chart | Usa una versión publicada de `dcctl` con su manifiesto, imágenes y chart integrado intacto. |

Por separado, conéctate desde el host de instalación con cada uno de los cuatro roles. Sustituye el host, el puerto, la base de datos y el rol por los del plan y la tabla de roles. Introduce cada contraseña cuando se te pida.

```sh
psql -X -W "host=postgres.example.org port=5432 dbname=identity user=identity sslmode=verify-full sslrootcert=/private/db-ca.crt"
```

```sql
SELECT current_database(), session_user, shobj_description(oid, 'pg_database') AS marker
FROM pg_database WHERE datname = current_database();
```

Comprueba que la base de datos, el rol y el marcador pendiente devueltos sean los esperados. Cierra todas las sesiones de prueba y mantén inactivos los servicios del proveedor y los demás clientes que usen los roles de ejecución. La instalación real comprueba los cuatro roles, los marcadores y el aislamiento de los permisos antes de preparar las bases.

## Resolver rechazos de la instalación {#refusals}

El instalador puede mostrar `provider database preflight failed: check TLS, role isolation, database markers and grants`. El mensaje omite los diagnósticos de la base de datos y los detalles de conexión. Usa estas comprobaciones para encontrar la causa.

| Condición | Cómo resolverla |
| --- | --- |
| Servidor, base de datos o rol incorrectos, o versión de PostgreSQL no compatible | Comprueba el endpoint y la base y el rol devueltos. Usa PostgreSQL 16 o 17. Si un rol de ejecución no puede conectarse, concédele `CONNECT` solo sobre su propia base. Si un rol no puede leer los catálogos de PostgreSQL, comprueba la conectividad y el acceso habitual al catálogo. |
| CA, TLS o autenticación por contraseña no válidos | Comprueba el acceso de red, la validez y la cadena del certificado y el nombre de host. Usa el mismo paquete PEM para el Secret y `PGSSLROOTCERT`. Comprueba que cada rol tenga la contraseña correspondiente y que el servidor la exija. Sustituye las contraseñas ausentes, cortas o reutilizadas. |
| Propietario incorrecto, privilegios elevados, pertenencia a otros roles, o permisos de ejecución `CREATE`, `TEMP` o propiedad | Asigna cada base a su propietario dedicado. Retira los atributos elevados, la pertenencia directa o indirecta a otros roles y los permisos adicionales, incluidos los concedidos a través de `PUBLIC`. Comprueba que ningún rol de ejecución sea propietario de objetos. Después de migrar, comprueba que los permisos de esquema coincidan con los de la versión. |
| Marcador incorrecto o base pendiente con objetos | Compara los comentarios con el emisor y el valor de Realm exactos. Para una instalación nueva, usa destinos vacíos recién aprovisionados. Si ya se consumió un marcador, recupera el plan, la solicitud y el archivo de custodia originales antes de reintentar. Conserva los marcadores consumidos. Una inicialización completada no puede reanudarse como una nueva. |
| Sesión concurrente, bloqueo de activación no disponible o procesos del proveedor que pueden escribir | Detén los clientes de ejecución y las demás instalaciones en curso. Comprueba que durante la preparación no haya Deployment, ReplicaSets ni pods del proveedor. Antes de reintentar, confirma que cualquier proceso fallido y su actividad en la base de datos se hayan detenido. |
| Autorización, Secret o archivo de custodia rechazado | Comprueba el UID del clúster, el namespace, el acceso de lectura al Secret y el valor de `plan`. Revisa los datos de CA y TLS y la única clave de adopción del proyecto del plan. Si hubo una interrupción, recupera el archivo de custodia asociado a la solicitud original. Conserva el registro de intención de la instalación. |
| Migración o aislamiento de adopción fallidos, o comprobación de adopción pendiente | Revisa los marcadores, los derechos del propietario, los requisitos del esquema, los permisos de la versión, las políticas por fila y la clave de adopción original. Mantén inactivas las cargas de trabajo. Cuando soluciones la causa, repite la instalación con la misma solicitud y archivo de custodia. |

## Rotar una credencial {#rotate}

Detén todas las tareas de dcctl v1.18 antes de empezar. Desde justo antes de
que dcctl abra la rotación en su recibo hasta justo después de registrar que
terminó, dcctl mantiene en `pending-upgrade` la última revisión de Helm del
proveedor, de modo que una desinstalación con v1.18 iniciada en ese intervalo se
rechaza. No protege las comprobaciones previas, y una desinstalación que ya pasó
su comprobación de Helm aún puede eliminar el proveedor.

Si se interrumpe una ejecución, repite la misma solicitud con los mismos datos.
Si Kubernetes creó una ruta o un Secret preparado y dcctl no recibió la
respuesta de creación, puede ser necesaria una limpieza manual. Si se trata de
una ruta, bloquea el tráfico externamente. Consulta la auditoría de la API de
Kubernetes para verificar el UID y la propiedad, y elimina el objeto solo cuando
hayas confirmado que es seguro hacerlo. Después, repite la solicitud original.
Nunca vuelvas a crear una ruta a mano: un UID distinto detiene la recuperación.

Cuando el recibo indique que terminó, el reintento solo concilia el estado de
Helm. Si se pierde la respuesta de la actualización del estado de Helm, repite
la misma solicitud. Verifica la disponibilidad por separado. Deja que dcctl
concilie el estado pendiente de Helm.

Si falta una ruta tras una rotación o un aborto, programa otra pausa del acceso
antes de actualizar. Ejecuta una rotación normal con un ID nuevo y los datos
actuales, por ejemplo `--credential signing` si quieres sustituir las claves de
firma y del navegador. Se retira la ruta restante, se verifican las cargas y los
datos de entrada y se publican ambas rutas. Comprueba el acceso al terminar.

**Antes de actualizar o rotar**, configura `log_parameter_max_length = 0` y
`log_parameter_max_length_on_error = 0` para las cuentas de propietario y de ejecución de Fleet
y para cualquier usuario de ejecución cuya contraseña vayas a rotar. Configura
`debug_print_parse`, `debug_print_rewritten` y `debug_print_plan` en `off`.
Configura `auto_explain.log_min_duration = -1` si el módulo está cargado.
Excluye esas cuentas de la auditoría de parámetros y de los proxies que registran
SQL en las conexiones del proveedor y de dcctl. dcctl indica los ajustes inseguros
de PostgreSQL, pero no puede verificar todas las extensiones ni los proxies.

Verifica los valores efectivos con `SHOW` en las sesiones existentes, incluidos
los grupos de conexiones de v1.18. Los valores del rol se aplican al iniciar
sesión. Si no puedes verificar cada sesión, pausa la adopción, vacía los grupos,
reconecta y verifica las sesiones nuevas antes de que los pods de ambas versiones
atiendan solicitudes a la vez. Mantén estas medidas activas.

Una rotación nueva enumera los Secrets sin respuesta de creación confirmada y se
detiene antes de escribir. Puede ocurrir con un recibo antiguo o una respuesta
perdida. Comprueba cada UID en la auditoría de la API de Kubernetes. Usa
`--confirm-origin NOMBRE=dcctl` o `--confirm-origin NOMBRE=foreign` solo al abrir
la solicitud. Omite la opción al reanudar una solicitud abierta o usar `--abort`.
Con ambas respuestas se conserva el Secret anterior tras sustituirlo y se quita
del recibo. Considera que su creador conoce el contenido. Antes de retirarlo a
mano, verifica de forma independiente su UID, su propietario y que nadie lo usa.

Programa una pausa del acceso para una consola publicada con dcctl. Usa la versión
correspondiente de dcctl, el plan y el depósito originales y un ID de solicitud nuevo por
cada credencial. Excluye a otros escritores. El observador sigue activo y las instancias
administradas no reciben escrituras. Las instalaciones de v1.18 con el chart conservan el
procedimiento documentado de `helm upgrade`.

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --credential identity-db \
  --candidate-file /private/next-password
```

Indica las CA actuales y, para el acceso externo, `--external-ca` y `--external-pins`.
Mantén `PGSSLROOTCERT` apuntando a la CA de la base de datos del operador.

- `identity-db` y `fleet-db` cambian la contraseña del usuario de ejecución
  correspondiente. Genera al menos 24 caracteres ASCII imprimibles, sin espacios, y elige
  cada uno al azar de forma independiente. Desactiva el registro de parámetros SQL tanto
  en las operaciones correctas como en las fallidas. dcctl termina todas las demás
  sesiones del usuario de ejecución al cambiar la contraseña. Tras confirmar el cambio las
  sigue terminando durante el `authentication_timeout` del servidor (un minuto por
  defecto) más un margen, para que no pueda completarse un inicio de sesión empezado con
  la contraseña anterior, y comprueba que no queda ninguna. El administrador conserva las
  claves de propietario.
- Si PostgreSQL rechaza un cambio de contraseña, dcctl evita que el error incluya
  el verificador SCRAM. Las extensiones de auditoría y los proxies que registran SQL
  aún pueden guardarlo. También puede quedar registrado si se termina la sesión
  durante el `ALTER ROLE` anidado. Excluye al usuario de ejecución de esos registros
  y trata todo verificador registrado como una credencial.
- `adoption` usa el formato de `adoption-keys.json`, con un único proyecto y una
  clave nueva de 32 bytes aleatorios en hexadecimal. Conserva el archivo exacto.
- Para estas tres opciones usa un archivo privado Unix (0400 o 0600) o sustituye
  `--candidate-file` por `--candidate-secret NOMBRE`. El Secret inmutable del espacio
  de administración debe contener solo `plan` (resumen Target), `request` y
  `candidate`. Nunca pases contraseñas ni claves por la línea de comandos.
- Para `trust`, usa la CA de reemplazo del emisor o los pines externos en los archivos
  correspondientes. Omite las opciones de candidato. Verifica la confianza por un canal
  independiente. Mantén el emisor, cliente y retorno. Sustituye todo el paquete afectado
  sin conservar raíces anteriores. Bloquea primero el tráfico y coordina los cambios de
  PKI y Gateway. La nueva CA debe validar el Secret del servidor y coincidir con la
  política del backend. dcctl comprueba el descubrimiento externo y JWKS desde el equipo
  del operador.
- `signing` no requiere candidato. Genera una clave sellada sin conexión y elimina la
  clave de verificación anterior. Se cierran las sesiones del navegador y los usuarios
  vuelven a iniciar sesión.

Ante una posible filtración, bloquea ambos hosts públicos de inmediato en el perímetro del
cliente. Añade `--compromised` a la rotación afectada. También sustituye las claves de
firma y navegador, termina las sesiones, invalida las altas pendientes y cambia las
encarnaciones de cuentas integradas. Exige un nuevo inicio de sesión. Revisa los permisos
y usa `resolve` y `grant` para las cuentas aprobadas. Mantén el bloqueo externo hasta
verificar el reemplazo. Permite las comprobaciones de Gateway que realiza dcctl desde el
equipo del operador.

Quien tenga una credencial filtrada no puede sobrevivir en silencio a una rotación comprometida. Si
ya eliminaste las rutas de la consola, dcctl acepta su ausencia, pero cualquier
ruta con el mismo nombre que no haya creado la detiene. Si un administrador de
base de datos ya puso el candidato como contraseña del usuario de ejecución, dcctl
lo acepta y lo usa. Si la base rechaza tanto la contraseña actual como la
candidata, por ejemplo, porque quien tiene la credencial filtrada cambió la contraseña antes, dcctl se detiene
sin cambiar nada. Pide a un administrador de base de datos que ponga el candidato
como contraseña del usuario de ejecución y termine sus sesiones, y repite la misma
solicitud. Un usuario de ejecución puede terminar sus propias sesiones, así que
quien ya tenga una sesión puede seguir terminando las de dcctl. En ese caso dcctl
se detiene y lo indica, sin dar el cambio por completado. Pide a un administrador
de base de datos que termine las sesiones del usuario de ejecución como
superusuario y repite la misma solicitud. El Gateway debe seguir programado: dcctl comprueba a través de él que
la consola está cerrada antes del cambio.

La rotación y la actualización comparten un mismo registro de la instalación, así
que cualquiera puede seguir a la otra. Cada ID de solicitud que haya usado
cualquiera de las dos queda usado.

Conserva sin cambios el archivo o Secret candidato hasta que dcctl informe que
terminó. Cada reintento depende de él y, hasta el cambio, la consola sigue sin
servicio salvo que vuelvas a aportar el mismo candidato o la [abortes](#rotate-abort).
Si pierdes una contraseña de base de datos candidata tras la preparación, el
Secret de reemplazo preparado que nombra el recibo de ciclo de vida guarda la
misma contraseña. Vuelve a crear el
candidato a partir de él en el equipo del operador, nunca en el historial del
shell ni en un registro. Tras el éxito, elimina el Secret o archivo candidato. El
Secret preparado ya guarda la credencial.

dcctl retira ambas rutas, prepara Secrets inmutables, detiene ambos servicios y verifica
el cambio antes de retirar la generación anterior y reabrir el acceso. Permite actualizar
los dos Deployments y eliminar los Secrets retirados. Si falla, mantén el acceso cerrado y
repite la solicitud sin cambiar las entradas. Cuando termine correctamente, actualiza las
entradas del operador y del finalizador que se gestionan por separado y las copias de
seguridad antes de realizar otras operaciones. Conserva los nombres actuales de los
Secrets que figuran en el recibo de ciclo de vida. Nunca vuelvas a una revisión anterior
de Helm.

### Abortar una rotación sin terminar {#rotate-abort}

Antes de abortar `trust`, bloquea el tráfico externamente. Si es necesario,
restaura el certificado de servicio del emisor y la `BackendTLSPolicy` del Gateway
para que ambos funcionen con la CA original. Abortar puede reiniciar la consola, así
que, para el inicio de sesión externo, el IdP en vivo debe pasar las comprobaciones
de descubrimiento y JWKS desde el equipo del operador con la CA y los pines de
endpoint originales antes de que cualquier aborto escriba nada, sea cual sea la
credencial que deshace.

Mientras ninguna credencial haya cambiado, puedes deshacer una rotación en lugar
de terminarla. Ejecuta el mismo comando con `--abort`:

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --abort
```

Usa la misma solicitud, el mismo plan y el mismo depósito de claves, y los archivos
actuales de CA y de pines, no los de reemplazo. Omite las opciones de candidato.
`--credential` es opcional. Mantén definido `PGSSLROOTCERT`: antes de registrar nada,
dcctl comprueba que ambos usuarios de ejecución siguen aceptando sus contraseñas actuales,
que la clave de adopción actual sigue verificándose y que la clave de firma no se ha
sustituido. Registra el aborto mientras mantiene el bloqueo de base de datos que un cambio
de contraseña o de clave de adopción hecho por dcctl mantiene hasta confirmarse, así que
ninguna otra ejecución de dcctl puede cambiar esa credencial mientras tanto. El bloqueo no
detiene un cambio hecho fuera de dcctl, por ejemplo un usuario de ejecución que cambia su
propia contraseña, así que dcctl vuelve a comprobar las credenciales antes de eliminar
nada. Después elimina solo los Secrets preparados que registra el recibo de ciclo de vida,
reinicia ambos servicios con las credenciales actuales y reabre ambas rutas. Si se
interrumpe, sigue los pasos de recuperación anteriores y repite el mismo comando de
aborto.

dcctl se niega a abortar en cuanto una credencial ha cambiado, y siempre que no
puede demostrar que ninguna lo ha hecho. Una base de datos que ya no acepta las
credenciales actuales produce ese rechazo, y el rechazo no indica el motivo. En
ese caso termina la rotación con la misma solicitud y el mismo candidato. Si otra
sesión de base de datos mantiene el bloqueo del cambio, el aborto lo indica. Un
cambio de dcctl puede estar confirmándose, así que vuelve a intentarlo. Si el
rechazo persiste, busca en `pg_locks` la sesión que mantiene el bloqueo. Para una
contraseña de ejecución mantiene un bloqueo `advisory` en esa base de datos del
proveedor. Para la clave de adopción mantiene un bloqueo sobre la tabla
`provider_projects` en la base de datos de flota del proveedor, normalmente por
una transacción que quedó abierta (consulta `pg_stat_activity`, estado
`idle in transaction`). Asegúrate de que esa sesión no sea una ejecución de dcctl
aún en curso, termínala con `pg_terminate_backend` y vuelve a intentarlo.

El bloqueo solo obliga a dcctl. No hagas fuera de dcctl ningún cambio en estas
credenciales hasta que el aborto informe que terminó: ningún `ALTER ROLE` sobre
los usuarios de ejecución y ninguna edición manual de la clave de adopción.
dcctl vuelve a comprobar las credenciales después de registrar el aborto, pero
un cambio que llegue después de esa última comprobación, mientras dcctl elimina
los Secrets preparados o restaura los servicios, no se detecta. Entonces los
servicios no pueden conectarse, y ni el aborto ni la ejecución hacia delante
pueden terminar. Para recuperarte, pide al administrador de la base de datos que
devuelva la credencial cambiada a su valor actual, el que usa este aborto, y
repite el mismo comando con `--abort`.

dcctl nunca elimina un Secret preparado cuya respuesta de creación se perdió,
porque no puede demostrar que lo creó él: el aborto indica el Secret. Revisa el
registro de auditoría de Kubernetes, elimina el Secret solo si lo creó dcctl y
repite el comando. Ejecuta una rotación abierta de principio a fin con una sola
versión de dcctl. No se admite mezclar versiones. Si la rotación la inició una
versión anterior, el aborto indica del mismo modo todos los Secrets preparados y
no elimina ninguno. Un Secret preparado que otra persona ya eliminó se olvida.
Otro objeto en su lugar detiene el aborto. Si ya se aplicó un cambio de
contraseña de base de datos o de clave de adopción, el aborto se niega, y al
ejecutar la misma solicitud sin `--abort` se vuelve a preparar el Secret que
falta a partir del mismo candidato. Si esa ejecución también se interrumpe,
repítela. Una rotación de la clave de firma
interrumpida después de cerrar las sesiones del navegador, pero antes de
sustituir la clave, aún se puede abortar, pero esas sesiones siguen cerradas y
sus usuarios vuelven a iniciar sesión. Una rotación comprometida no se puede
abortar. Tras un aborto la solicitud queda usada, así que inicia la siguiente
rotación con un ID de solicitud nuevo. Mientras un aborto no ha terminado, una
ejecución de la misma solicitud sin `--abort` solo continúa si dcctl descubre
que un cambio sí llegó a aplicarse. Entonces vuelve a preparar los Secrets y
termina la rotación.

## Respaldar y restaurar el par {#backup-and-restore}

Respalda las dos bases como un solo conjunto de recuperación. Detén las escrituras en ambas bases o usa un respaldo coordinado que conserve un punto de recuperación común. Guarda los comentarios de las bases, las definiciones de roles y sus permisos, los secretos sellados, los registros de auditoría, las autorizaciones de adopción y los recibos. Protege por separado el archivo de custodia, la frase de paso, las credenciales del proveedor, la clave de adopción, el plan público, la PKI y el manifiesto de la versión.

Con las escrituras detenidas, pide al DBA que guarde los comentarios existentes de los esquemas. Asigna a los esquemas `user-management` en identidad y `fleet` en Fleet el mismo comentario `dcctl-backup-v1:REALM:PAIR`. Sustituye REALM por el digest Realm exacto y PAIR por 16 bytes aleatorios nuevos en 32 dígitos hexadecimales en minúscula. Usa `COMMENT ON SCHEMA` con cada propietario y entrecomilla el nombre del esquema. Guarda ambas copias con los comentarios y restablece los comentarios originales en el origen antes de reanudar las escrituras. Mantén los comentarios de las bases intactos. Nunca reutilices el ID ni lo añadas tras restaurar. La marca acredita este procedimiento coordinado. dcctl no puede comprobar por separado la simultaneidad.

Verifica las copias y las marcas en hosts aislados. Usa un namespace de observador nuevo sin cargas del proveedor, rutas, Secrets generados ni volúmenes. La operación se detiene antes de registrarse si falta una marca, si no coinciden, si el archivo de custodia es incorrecto o si el par cambia al reintentar. Cada instalación posterior a una restauración, incluidas las reconexiones, vuelve a comprobar las dos marcas y el registro de restauración de Fleet antes de preparar y antes de publicar, también al reintentar. Si alguna base ya no coincide, por ejemplo porque se restauró otra vez desde otra copia, la instalación se detiene antes de preparar o publicar. No edites las marcas. Averigua qué copia contiene cada base. La marca es una etiqueta que escribe el DBA, no una prueba de origen. Quien pueda comentar cualquiera de los esquemas puede hacer coincidir dos copias sin relación, así que elige las dos copias según los registros y las comprobaciones de integridad de tu sistema de copias, nunca solo por la marca.

Restaura ambas copias sin cargas de trabajo activas en una infraestructura de bases de datos aislada. Conserva los nombres de las bases, sus propietarios, los privilegios y los comentarios con el marcador consumido. Usa un clúster de gestión y un observador nuevos, con almacenamiento nuevo para el broker y credenciales nuevas para el navegador. Conserva el nombre original del namespace. Actualiza el UID del clúster y los endpoints de base de datos en el plan. Vuelve a calcular el digest Target y aprovisiona los Secrets de entrada en el nuevo clúster. Conserva los campos del dominio de identidad y confirma que el digest Realm coincida.

Después de restaurar las bases de datos, pide al operador que ejecute [el comando de restauración del proveedor sin cargas activas](../reference/dcctl.md#dcctl-fleet-manager-provider-restore) con el archivo de custodia original y un nuevo ID de solicitud. Reutiliza ese ID si hay una interrupción. El comando verifica ambas bases, rota el firmante, invalida los permisos integrados, las sesiones y los registros pendientes, y pone en cuarentena los permisos externos. Revisa los cambios y revocaciones posteriores al respaldo antes de aprobar cualquier acceso. Mantén cerrado el inicio de sesión desde el navegador y con proveedores externos después de la restauración.

```sh
dcctl fleet-manager provider restore --kube-context management --namespace dc-fleet \
  --plan provider.json --request recover-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase
```

Mantén cerrado el acceso hasta terminar la revisión. Usa `resolve` y `grant` para accesos integrados aprobados y `regrant` para permisos externos revisados. Sigue [la instalación privada](./fleet-manager.md#provider-uninstall) con el plan actualizado, los archivos de confianza y **el mismo ID de restore** (`recover-1` aquí). Omite `--temporary-file`. Si el registro estaba pendiente, usa `recover`, completa el registro en privado y finaliza antes de publicar.

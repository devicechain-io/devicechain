---
sidebar_position: 6
title: Recuperación ante desastres
---

# Recuperación ante desastres

Para restaurar una instancia de DeviceChain necesitas dos cosas: una copia de seguridad de sus
bases de datos y la **clave raíz del almacén de secretos** de la instancia. Casi todos los
procedimientos de copia de seguridad capturan la primera y omiten la segunda en silencio. Esta
página explica qué es la clave raíz, cómo conservar una copia recuperable de ella y cómo
reconstruir una instancia a partir de ambas.

## Dos copias de seguridad, no una {#two-tiers}

Los datos de una instancia residen en dos servidores de base de datos distintos. Respáldalos y
restáuralos como dos operaciones separadas, no como una:

| | **Datos de núcleo** (PostgreSQL) | **Datos de eventos** (TimescaleDB) |
|---|---|---|
| Qué | Inquilinos, identidades, dispositivos, perfiles, reglas de detección, cuadros de mando, conectores, último estado conocido y secretos de los servicios del núcleo | Mediciones, histórico de eventos, agregados y credenciales cifradas de los destinos de Parquet |
| Tamaño | Megabytes; crece con la *configuración* de tu flota | El nivel de volumen; crece con el tiempo |
| Perderlos | La instancia no se puede reconstruir | Se pierde el histórico; la instancia sigue funcionando |
| Necesita la clave raíz | **Sí** | No. El arranque inicial borra las credenciales de Parquet |

Esta división no es una política impuesta sobre una única base de datos: es como la plataforma ya
almacena las cosas.

- `event-management` es el propietario del almacén de eventos —su esquema, sus hypertables, sus
  políticas de retención— y es el único servicio que escribe telemetría en él.
- Todos los demás servicios guardan sus propios datos en el servidor relacional.
- El único otro servicio que llega a TimescaleDB es `user-management`. Usa una conexión invitada
  que no crea ningún esquema ni ejecuta migraciones, y solo para borrar las filas de un inquilino
  purgado.

Ninguna escritura abarca ambos almacenes, así que no hay nada que mantener transaccionalmente
consistente entre ellos.

El almacén relacional conserva un registro de cada eliminación completada incluso después
de borrar la fila del inquilino. Si restauras los dos almacenes y el de eventos es anterior
a una eliminación registrada como completa, falta el bloqueo correspondiente en el almacén
de eventos. `dcctl bootstrap` se detiene antes de iniciar Helm.

Planifica en torno a dos consecuencias:

- **Calendarios distintos.** Ambos almacenes se archivan de la misma forma: una copia base más un
  flujo continuo del registro de escritura anticipada (WAL). Pero no quieren la misma cadencia de
  copias base ni la misma retención. Los datos de núcleo son pequeños y cambian cuando alguien
  cambia algo. Los datos de eventos son volumen, casi siempre de anexado, y ya están sujetos a una
  política de retención ([ciclo de vida de los datos](../concepts/architecture.md)). Conservar
  copias base de fragmentos que el reconciliador de ciclo de vida está a punto de eliminar es
  pagar dos veces por almacenar las mismas filas. Tampoco reciben la misma retención: por
  defecto, los datos de núcleo se pueden recuperar a cualquier punto de los últimos 30 días y los
  datos de eventos a cualquier punto de los últimos 7 (consulta
  [Ventanas de recuperación](./bootstrap.md#backup-retention)). Un objetivo de un punto en el
  tiempo, sea `--restore-rdb-at` o `--restore-tsdb-at`, tiene que caer dentro de la ventana de ese
  almacén; lo anterior ya no está en el archivo. Así que una restauración de los dos almacenes a un
  mismo punto tiene que caer dentro de la ventana más corta. Unos datos de núcleo restaurados más
  atrás quedan junto a datos de eventos de un punto posterior, que es el desajuste descrito arriba
  en la otra dirección: un inquilino creado después del objetivo de los datos de núcleo sigue
  teniendo telemetría, pero ninguna fila de inquilino que impulse su borrado.
- **Objetivos de recuperación distintos.** Restaurar solo los datos de núcleo te devuelve una
  instancia *operativa*: los dispositivos se reconectan, las reglas de detección se ejecutan, los
  comandos se despachan y los secretos se descifran. Restaurar los datos de eventos rellena el
  histórico. Una instancia sin sus datos de eventos está degradada (widgets de histórico vacíos),
  no caída, de modo que las dos mitades pueden tener objetivos de tiempo de recuperación
  genuinamente distintos.

Puedes leer las mediciones sin la clave raíz. TimescaleDB también guarda las credenciales del
bucket de [exportación a Parquet](./parquet-export.md#restore), cifradas con la clave raíz de la
instancia. Conserva el artefacto de depósito correspondiente aunque desactives los envíos.
Al restaurar, bootstrap borra las credenciales de Parquet. Vuelve a guardarlas y prueba la conexión antes de iniciar otra exportación.

## Por qué la clave raíz necesita su propio procedimiento {#root-key}

Todos los secretos que DeviceChain almacena se cifran en reposo con una clave de datos por secreto.
Eso incluye la clave que firma todos los tokens de inicio de sesión, las credenciales de los
conectores de salida, las contraseñas SMTP y las claves de proveedores de IA. Cada clave de datos
va a su vez envuelta por una única **clave raíz** de la instancia (la clave de cifrado de claves, o
KEK; véase [Arquitectura](../concepts/architecture.md)). Toda instancia almacena la clave de firma
de tokens, sea cual sea su perfil, así que toda instancia depende de su clave raíz: sin ella, nadie
puede iniciar sesión.

La clave raíz se guarda en el Secret dedicado de Kubernetes `dci-<id>-root-key` y en la configuración
anterior de la instancia en todas las versiones actuales. Ambos se guardan en **etcd**, y
ninguna copia de seguridad de bases de datos contiene etcd. Una copia de PostgreSQL archiva
PostgreSQL; una copia de TimescaleDB cubre TimescaleDB. Ninguna contiene un solo byte de la clave.

Esto produce un fallo que supera precisamente el simulacro que la mayoría de la gente hace:

- **Restaura las bases de datos en el mismo sitio**, en el mismo clúster, y todo funciona, porque
  etcd todavía tiene la clave. Este ensayo da una confianza falsa.
- **Restaura en un clúster nuevo** —el desastre real— y las filas cifradas se rehidratan
  perfectamente y la restauración informa de éxito, pero todos esos secretos quedan ilegibles para
  siempre. El clúster nuevo acuñó una clave raíz *distinta*, y la antigua no se puede derivar de
  nada de lo que aún conservas.

Antes esto solo aparecía más tarde, como un error de descifrado inexplicable mucho después de que
la copia de seguridad que podría haber ayudado ya hubiera rotado. Ahora lo detectan dos
comprobaciones, en momentos distintos y sobre pruebas distintas:

- **Antes de construir nada**, `dcctl bootstrap` le pregunta al almacén relacional qué contiene ya
  para la instancia. Una base de datos que está ahí sin que este clúster la haya construido solo
  puede haber sobrevivido al clúster que sí lo hizo, así que el bootstrap se detiene en lugar de
  acuñar una clave por encima de ella. Esta comprobación evita el error.
- **Al arrancar**, un servicio que almacena secretos comprueba su clave raíz contra sus propias
  filas almacenadas y se niega a servir si la clave no las abre. Esta comprobación detecta una
  clave equivocada en lugar de una ausente —una recuperación apuntada al artefacto incorrecto—,
  algo que ninguna lectura del almacén puede ver.

La comprobación al arrancar derriba toda la API, no solo las integraciones. `user-management`
almacena la clave de firma de tokens, así que es uno de los servicios que se niegan a arrancar.
Todos los demás servicios esperan las claves de firma de `user-management` antes de declararse
listos, así que ninguno sirve tampoco, y nadie puede iniciar sesión.

Ambas comprobaciones convierten el error en algo ruidoso e inmediato en lugar de lento y disperso.
Ninguna recupera nada. Si la clave se perdió, se perdió.

:::danger No hay recuperación posible tras perder la clave raíz
La clave son 256 bits de aleatoriedad y las claves de datos envueltas no se pueden descifrar por
fuerza bruta. Si la clave desaparece, los secretos desaparecen; un ticket de soporte no puede
recuperarlos. Eso incluye la clave de firma de tokens, así que una instancia cuya clave raíz se ha
perdido o es incorrecta **no arranca**: `user-management` se niega, y nada más llega a estar listo
sin él. Este es el único dato de DeviceChain sin segunda oportunidad, y por eso el depósito
descrito abajo está activado por defecto.
:::

## El artefacto de depósito

`dcctl bootstrap` escribe un **artefacto de depósito cifrado**: un pequeño archivo de texto que
contiene la clave raíz, sellada con una frase de contraseña que tú eliges.

```
~/.devicechain/escrow/<instance>-rootkey.escrow
```

El archivo es autodescriptivo. Alguien que nunca haya visto uno puede abrirlo dentro de años y
saber qué es, qué protege, qué ocurre si se pierde y el comando exacto para recuperar, sin
necesidad de esta página.

Importan dos propiedades:

- **No se guarda junto a la instancia.** Deliberadamente *no* vive en
  `~/.devicechain/instances/<instance>/`, porque [`dcctl destroy`](#after-destroy) elimina ese
  directorio. `dcctl` rechaza una ruta `--escrow-file` que esté dentro de él.
- **Lleva una huella de la clave en claro.** Eso te permite responder «¿sigue siendo este el
  depósito correcto?» *sin* la frase de contraseña. Consulta [verificación](#verify).

### Elegir una frase de contraseña

El bootstrap toma la frase de contraseña de la primera de estas fuentes que encuentre:

| Fuente | Cuándo usarla |
|--------|---------------|
| `--escrow-passphrase-file <path>` | Automatización con un gestor de secretos; se elimina el salto de línea final. |
| `DCCTL_ESCROW_PASSPHRASE` | CI e instalaciones automatizadas. Si la defines y la dejas vacía, se produce un error en vez de usar otra opción. |
| Solicitud interactiva | Una persona en un terminal. Se pide dos veces, para detectar un error de tecleo ahora y no durante una recuperación. |

Si no hay ninguna disponible y no hay terminal donde preguntar, el bootstrap falla. Es deliberado:
la alternativa es producir en silencio una instancia cuyos secretos mueren con su clúster.

:::warning Guarda el archivo y la frase de contraseña por separado, y fuera del clúster
Si ambos están en el mismo sitio, una sola intrusión puede dejarte sin ninguna protección. Si ambos
están en el clúster, un solo desastre puede dejarte sin copia de seguridad.
:::

### Desactivarlo

Para una instancia realmente desechable —una ejecución de CI, una demostración, un experimento
local— pasa `--no-escrow`. `--dev` lo implica.

```bash
dcctl bootstrap local scratch --dev            # sin depósito, desechable por construcción
dcctl bootstrap local scratch --yes --no-escrow
```

El resumen del bootstrap lo indica entonces en rojo. No lo uses para nada cuyos secretos vayas a
echar de menos.

## Recuperar una instancia {#recover}

La recuperación **construye** un clúster nuevo y una instancia nueva sobre él. Deliberadamente no
hay un paso de «restaurar sobre la instancia en marcha»: restaurar por debajo de servicios que ya
han creado sus propios esquemas implica eliminar tablas que tienen abiertas y competir con sus
migraciones. Recupera reconstruyendo.

:::note En un clúster que toma respaldos base como instantáneas de volumen
Con [`--backup-snapshot-class`](./bootstrap.md#snapshot-base-backups), los dos pasos siguientes
siguen recuperando desde el almacén de respaldos, nunca desde una instantánea: desde el respaldo
base semanal más reciente y el log archivado desde entonces. Así que cada uno puede reproducir
hasta una semana de log, y tarda más de lo que tardaría con respaldos base diarios. Las
instantáneas pertenecen al clúster que se sustituye, y una reconstrucción no tiene ningún paso que
las lea. Se quedan en tu proveedor de nube cuando el clúster antiguo ya no existe, y nada en el
clúster nuevo las poda. Guardan el contenido de las bases de datos, incluidos los datos que ha
eliminado el borrado de un inquilino: cuando hayas verificado la instancia recuperada, bórralas de
la lista de instantáneas de tu proveedor (para Google Kubernetes Engine, consulta
[cómo desmontarlo](https://github.com/devicechain-io/devicechain/blob/main/deploy/gke/README.md#tearing-it-down), en inglés).
:::

Recuperas las dos bases de datos con dos comandos, en este orden, porque los dos almacenes
pertenecen a cosas distintas:

- La base de datos relacional se instala una vez por clúster y contiene los datos de **todas** las
  instancias, así que la recupera `dcctl install`.
- El almacén de eventos pertenece a una instancia, así que lo recupera `dcctl bootstrap`.

Antes de empezar, decide el nombre de la instancia: una recuperación tiene que usar el nombre que
tenía la instancia. Consulta
[Recupera con el nombre propio de la instancia](#recover-under-the-instances-own-name).

**1. Recupera la base de datos relacional compartida** al preparar el clúster.

```bash
dcctl install local --restore-rdb-from dc-rdb
```

`--restore-rdb-from` nombra la carpeta dentro del bucket de respaldo. Para un almacén que nunca se
ha restaurado es `dc-rdb`, ya que el archivo histórico se escribe bajo el nombre propio del
clúster.

Añade `--restore-rdb-at`, una marca de tiempo RFC 3339 estrictamente anterior al daño, para el otro
tipo de desastre: los datos se destruyeron correctamente, por una migración errónea o un borrado
equivocado, y quieres el estado justo anterior.

Pasa el mismo `--backup-credentials-file` que usó la instalación original, para que el clúster
nuevo lea el archivo histórico que escribió el anterior.

La opción solo surte efecto cuando se *crea* el almacén relacional. Apuntada a un clúster que ya
tiene uno, no mueve ningún dato en lugar de funcionar a medias, y `dcctl` lo dice antes de aplicar
nada. Recupera instalando en un clúster cuyo almacén relacional no esté presente.

`dcctl` elige dónde archiva el almacén recuperado *después*, y no hay opción para ello. Una base de
datos recuperada que siguiera archivando en la ruta que leyó se detendría en su propia comprobación
de seguridad y se quedaría colgada al arrancar. `dcctl` le da una ruta propia y la conserva en
todas las ejecuciones posteriores.

:::warning Las filas vuelven; las claves no
Una copia de seguridad de base de datos no contiene ninguna clave raíz. Cada secreto del almacén
recuperado sigue sellado con la clave de la instancia que lo escribió, y esa clave solo vivía en el
clúster que acabas de perder. Reconstruye cada instancia con `--restore-root-key` en el paso 2.
:::

**2. Reconstruye la instancia con su clave raíz**, y con sus datos de eventos.

Antes de ejecutar bootstrap, mantén en cero las cargas de la instancia y pausa los escritores externos y los clientes del agente de mensajes, incluidos los consumidores de repetición. `dcctl` espera a los dos servidores primarios y comprueba los bloqueos por eliminación de inquilinos antes de iniciar Helm. Si algún escritor sigue en ejecución, detenlo y vuelve a ejecutar `dcctl bootstrap`. Si un servidor primario no estaba disponible, vuelve a intentarlo cuando esté listo. Si los registros de eliminación no coinciden, al reintentar se comprueban los mismos almacenes. Reconstruye el almacén que va por delante desde un punto anterior: el almacén de eventos con `dcctl destroy <provider> <instance> --keep-backups` y después `dcctl bootstrap` con `--restore-tsdb-from` y `--restore-tsdb-at` (sin `--restore-root-key`); el almacén relacional con `dcctl install` y `--restore-rdb-from` y `--restore-rdb-at`. La comprobación también se ejecuta al reintentar sin las opciones de restauración.

```bash
dcctl bootstrap local my-instance \
  --restore-root-key ~/backups/my-instance-rootkey.escrow \
  --restore-tsdb-from dc-tsdb-my-instance-1a2b3c4d
```

La clave raíz del almacén de secretos de la instancia se siembra desde el artefacto de depósito en
lugar de acuñarse. La instancia conserva la clave con la que se cifraron sus secretos, así que las
filas recuperadas en el paso 1 pueden descifrarse. Se te pedirá la frase de contraseña del
artefacto, o puedes proporcionarla con `--escrow-passphrase-file` / `DCCTL_ESCROW_PASSPHRASE`.

Las credenciales del broker no están en el depósito y no necesitan estarlo. La instancia
reconstruida acuña unas nuevas, incluidas las claves del callout de autenticación de dispositivos y la credencial de la cuenta de
identidad del broker y la credencial propia de cada área, y se las entrega al broker y a los servicios en la misma ejecución. Ninguna de las credenciales anteriores se conserva, y una instancia reconstruida no tiene una credencial compartida del broker: cada área inicia sesión con la credencial acuñada para ella, y las de la instancia destruida no abren nada. Los dispositivos no guardan
ninguna de ellas: inician sesión con sus propias credenciales, que vuelven con la base de datos.

La [superposición de valores](./tuning-an-instance.md) tampoco está en el depósito ni en una copia de
seguridad de las bases de datos. Estaba registrada en la declaración de la instancia, que se perdió
con el clúster. Añade `--values` al comando anterior con el archivo en el que la guardas. Sin él, la
instancia reconstruida funciona con los valores predeterminados y nada lo indica. Guarda una copia del archivo fuera del clúster, junto al artefacto de depósito.

`dcctl bootstrap` se niega a reconstruir la instancia sin su clave raíz; es la primera de las dos comprobaciones
descritas [arriba](#root-key). Antes de escribir nada, le pregunta al almacén recuperado qué
contiene ya bajo el nombre de esa instancia, y una ejecución sin `--restore-root-key` se detiene y
nombra la opción.

Esa negativa es la última línea de defensa, no la primera. Solo puede hablar por una instancia
cuyo artefacto de depósito siga existiendo. Una instancia arrancada con `--no-escrow` no tiene
ninguna segunda copia de su clave en ninguna parte, y nada puede volver a abrir esas filas.

`--restore-tsdb-from` es opcional. El almacén de eventos mantiene su propia línea
de tiempo a propósito: rebobinar la telemetría hasta ayer no significa que el plano de control deba
rebobinarse con ella, y el paso 3 no depende de ello. Admite `--restore-tsdb-at` para un punto en
el tiempo, de la misma forma. El almacén de eventos de cada instancia archiva bajo una ruta propia,
así que lee la ruta del archivo histórico en vez de adivinarla. `dc-tsdb` a secas es el nombre al
estilo relacional y no estará allí.

:::warning Recuperar una instancia en un clúster que sigue en marcha
Para recuperar el almacén de eventos de una instancia dentro del clúster en el que se ejecuta —por
ejemplo, hasta un momento anterior a un borrado por error—, destruye la instancia con
`dcctl destroy <provider> <instance> --keep-backups` y luego vuelve a arrancarla con `--restore-tsdb-from` (y
`--restore-tsdb-at`), **sin `--restore-root-key`**.

Esto reconstruye la instancia con un plano de control vacío. El destroy también elimina la base de
datos de la instancia en el almacén relacional compartido, así que sus inquilinos, dispositivos,
usuarios y secretos del núcleo se borran. La copia de eventos puede conservar las credenciales
cifradas de Parquet. Para recuperar ambos almacenes con la clave original, recupera el clúster
completo como se describe arriba.

Al faltar la base de datos relacional, el arranque inicial rechaza `--restore-root-key` y genera
una clave raíz nueva. Aparta antes el artefacto de depósito antiguo de la instancia, porque el arranque
inicial no sobrescribe ninguno (consulta [`--restore-root-key`](./bootstrap.md#useful-flags)), y
consérvalo: sigue siendo la única clave de las copias de seguridad relacionales tomadas antes del
destroy (consulta [Después de `dcctl destroy`](#after-destroy)).

Cuando las copias de seguridad de la instancia están en el almacén de objetos propio del clúster, un
destroy sin `--keep-backups` borra justo el archivo que lee la restauración.
:::

Una restauración es una de las pocas cosas que sí pueden ejecutarse contra una instancia que ya
existe. La recuperación es justamente la situación en la que una ejecución se interrumpe y hay que
reintentarla. Una guarda más precisa lo hace seguro: permite el reintento solo cuando el artefacto
de depósito lleva la clave sobre la que la instancia ya está funcionando.

**3. Confirma que la clave raíz es la del depósito** con `dcctl secrets escrow verify` (consulta
[Verificar el depósito](#verify)).

Poder iniciar sesión es la primera señal de que la clave es la correcta: `user-management` no
arranca hasta que la clave raíz abre su clave de firma de tokens sellada. Leer de vuelta un objeto
respaldado por un secreto —un conector de salida, un canal de notificación— es la comprobación más
fuerte. Está disponible en cuanto el paso 1 ha recuperado el almacén donde vive ese objeto. Una
restauración que devuelve filas no es una prueba; un valor que se descifra sí lo es.

**4. Si restauraste datos de eventos, revisa la maquinaria, no el número de filas.** Un almacén de
eventos recuperado puede conservar todas las filas y aun así haber dejado de ser, en silencio, una
base de datos de series temporales. Las tablas están ahí y las consultas responden; lo que falta es
el trabajo en segundo plano. Ese almacén responde consultas perfectamente durante el tiempo que
tarde el disco en llenarse.

Abre una shell en el primario del almacén de eventos. Bajo el operador CloudNativePG, `psql` no
necesita contraseña allí. El comando usa dos nombres construidos a partir del id de instancia, y no
son la misma cadena: el namespace es `dci-` más el id de instancia, mientras que la base de datos
es el id de instancia a secas, sin prefijo.

```bash
instance=my-instance  # Sustituye my-instance por el id de tu instancia.
ns="dci-$instance"
read -r primary target <<< "$(kubectl -n "$ns" get clusters.postgresql.cnpg.io dc-tsdb -o jsonpath='{.status.currentPrimary}{" "}{.status.targetPrimary}')"
if [[ -n "$primary" && "$primary" == "$target" ]]; then
  kubectl -n "$ns" exec -it "$primary" -c postgres -- psql -U postgres -d "$instance"
else
  echo "Comprueba el estado del clúster y vuelve a intentarlo cuando el primario esté estable." >&2
fi
```

Después hazle dos preguntas. Primero, ¿siguen siendo hypertables las tablas de eventos?

```sql
SELECT hypertable_schema, hypertable_name FROM timescaledb_information.hypertables;
```

Tus tablas de eventos viven en el esquema `event-management` y todas deberían aparecer. Una tabla
que volvió como tabla ordinaria es el fallo que esto detecta. Es invisible en un volcado de
esquema, donde una tabla normal y una hypertable se ven idénticas. (No busques
`measurement_rollups` ni `measurement_rollups_1h`. Son agregados continuos, y las hypertables que
los respaldan son internas, así que su ausencia de esta lista es normal.)

Segundo, y esta es la que importa: ¿está realmente ejecutándose el planificador de trabajos _en
este clúster_? Ejecuta esto, espera un minuto o dos y ejecútalo de nuevo:

```sql
SELECT job_id, proc_name, total_runs, last_run_status
  FROM timescaledb_information.job_stats ORDER BY job_id;
```

**`total_runs` tiene que avanzar.** Esa es toda la comprobación. `total_runs` es un contador, así
que verlo avanzar observa trabajo ocurriendo en el clúster que tienes delante.

:::danger No juzgues esto por `next_start` ni por un indicador de programado
Un almacén recuperado cuyo planificador nunca arrancó sigue mostrando cada trabajo como programado,
con un `next_start` futuro perfectamente plausible, y se queda así para siempre. Parece sano
**porque los datos se restauraron, no porque algo vaya a ejecutarse nunca.**
:::

`next_start` es el campo obvio al que recurrir, y aquí no puede decirte nada. La tabla que lo
respalda es una tabla ordinaria, así que una restauración física la devuelve con los valores del
clúster *antiguo*.

### Comprueba que cada base de datos terminó de recuperarse {#check-recovery-finished}

`dcctl install` y `dcctl bootstrap` esperan a que cada base de datos esté sana con todas sus
instancias unidas, y terminan con un error si alguna no lo está en 15 minutos. Un archivo grande
puede tardar más en reproducirse, así que una restauración puede necesitar más de una ejecución. Una
recuperación que no puede alcanzar su archivo se queda esperando en lugar de fallar. Una base de
datos sana no dice que las filas hayan vuelto, así que comprueba la propia base de datos antes de
dar por buena una restauración:

```bash
kubectl get clusters.postgresql.cnpg.io --all-namespaces
```

La base de datos relacional (`dc-rdb`) está en `dc-system`; el almacén de eventos (`dc-tsdb`) está
en el namespace propio de la instancia.

Buscas `Cluster in healthy state`. Un clúster atascado en `Setting up primary` no se ha recuperado.
Lo más habitual es que el archivo histórico sea inalcanzable, o que `--restore-rdb-from` /
`--restore-tsdb-from` indique una ruta que no existe en el bucket.

### Recupera con el nombre propio de la instancia {#recover-under-the-instances-own-name}

Una recuperación tiene que usar el nombre que tenía la instancia. La base de datos relacional lleva
el nombre de la instancia, así que la restauración del paso 1 la devuelve con el nombre *antiguo*,
propiedad del login de esa misma instancia.

Un bootstrap ejecutado con `--restore-root-key` bajo un nombre *distinto* consulta el almacén y no
encuentra allí ninguna base de datos suya. En un clúster que tampoco contiene una instancia a medio
construir con ese nombre, se detiene antes de escribir nada:

```text
--restore-root-key recovers the key that opens instance "<new-name>"'s stored secrets, and
there is nothing here for it to open: the relational store holds no database for "<new-name>" ...
```

Se niega porque la alternativa es una instancia *vacía* sellada con una clave recuperada, que desde
fuera parece una recuperación exitosa y no contiene ninguno de los datos por los que volviste. El
aviso amarillo `note: ... was escrowed for instance "<old-name>"` impreso antes en la misma
ejecución es la advertencia, no la negativa.

Para superarla, repite el paso 2 con el nombre original: el que `dcctl secrets escrow show` muestra
como `Instance:` para el artefacto, y el que lleva la base de datos recuperada.

:::warning Decide el nombre antes de empezar
La negativa llega *después* de que la restauración relacional ya se haya ejecutado, así que decide
el nombre antes de empezar, no durante el incidente.
:::

El artefacto sí registra el nombre para el que se escribió, y ese nombre está autenticado: no se
puede editar sin invalidar el archivo. Renombrar una instancia es una migración, no una
restauración, y hoy la plataforma no lo hace.

## Verifica el depósito antes de necesitarlo {#verify}

Un depósito que ya no corresponde a la clave en uso es indistinguible de uno bueno hasta el día en
que lo usas. Compruébalo un martes cualquiera:

```bash
dcctl secrets escrow verify ~/backups/my-instance-rootkey.escrow --instance my-instance
```

Esto compara la huella del artefacto con la clave que la instancia **realmente está usando**. No
necesita frase de contraseña y termina con un código distinto de cero si no coinciden, así que
encaja en un cron o en una puerta de CI. Una discrepancia significa que la instancia no tiene un
depósito utilizable, casi siempre porque se volvió a hacer bootstrap después de escribir el
archivo.

Para ver qué es un artefacto sin abrirlo:

```bash
dcctl secrets escrow show ~/backups/my-instance-rootkey.escrow
```

:::warning Lo que `verify` no demuestra
Demuestra que el artefacto nombra la clave correcta. No demuestra que el artefacto todavía *se
abra*; eso requiere la frase de contraseña. Ensaya una recuperación real periódicamente: una
comprobación de huella es un detector de humo, no un simulacro de incendio.
:::

## Credenciales durante el bootstrap y la actualización {#credentials-and-the-two-commands-that-touch-them}

Dos comandos tocan las credenciales de una instancia. `dcctl bootstrap` las crea; `dcctl upgrade`
las conserva.

`dcctl bootstrap` **acuña** todas las credenciales que tiene una instancia, porque ninguna de ellas
existe todavía. Por eso se niega a ejecutarse contra una instancia que ya está viva: no hay ningún
orden en el que entregarle credenciales nuevas a una instancia en funcionamiento sea seguro.

- Reescribir la clave raíz vuelve permanentemente ilegible todo secreto almacenado.
- Reescribir las credenciales del broker es recuperable pero disruptivo. El broker y los servicios
  se actualizan por mecanismos distintos y en momentos distintos, así que unas credenciales nuevas
  abren una ventana en la que un lado rechaza al otro, y los pods que arrancan dentro de ella no
  llegan a conectarse al broker.

`dcctl upgrade` es el comando que actúa sobre una instancia viva, y **no acuña nada**. Vuelve a
leer y conserva todos estos:

- la clave raíz del almacén de secretos;
- la autoridad y los inicios de sesión del broker (la semilla del emisor de callout, la credencial de cada área y la
  contraseña de sistema);
- las contraseñas de las bases de datos (la del propietario compartido, la del aprovisionador, la
  del login propio de la instancia y la del propietario del almacén de eventos);
- el secreto de autenticación entre servicios;
- cuando el monitoreo y las copias de seguridad dentro del clúster están habilitados, la contraseña
  de administrador de Grafana y las credenciales del almacén de objetos.

Un cambio de versión no puede convertirse en un cambio de credenciales. Lo único que puede crear es
una credencial que no existía: la primera actualización de una instancia construida antes de que se
cifrara la devolución de llamada de autenticación de dispositivos acuña la clave de cifrado de esa
devolución, la guarda junto con la semilla del emisor en el Secret de la instancia para ella, y no
la reemplaza nunca después. Lo mismo vale para la credencial de la cuenta de identidad del broker,
que guarda el estado de inicio de sesión: se acuña una sola vez, se guarda en un Secret que solo
monta `user-management` y se conserva desde entonces. Lo mismo vale para el inicio de sesión propio de cada servicio en el broker: una instancia construida antes de que cada servicio tuviera el suyo los recibe acuñados una sola vez en su primera actualización, y los conserva desde entonces. El estado de inicio de sesión no se restaura
desde una copia, así que tras una reconstrucción todos inician sesión de nuevo.

### Terminar un bootstrap que falló a mitad de camino {#resuming-a-bootstrap}

La negativa se basa en dos cosas: el **documento de configuración** de la instancia, que se
escribe cerca del final de la ejecución, y una anotación en la declaración de la instancia que
indica que su primer arranque inicial no ha terminado, y que solo retira una ejecución que acaba
con éxito. Una instancia sin documento, o con esa anotación, está a medio construir y no viva, y
volver a ejecutar el mismo bootstrap es la manera admitida de terminarla. Reutiliza la clave
raíz, las credenciales del broker y las contraseñas de las bases de datos que dejó en el clúster
la ejecución anterior, y el informe muestra la contraseña generada del superusuario, a la que la
ejecución fallida nunca llegó. Las instancias cuyo primer arranque inicial empezó con una versión
anterior no llevan esa anotación. Consulta [Qué hace bootstrap](./bootstrap.md#what-it-does).

El broker es la razón por la que esa ventana tiene que quedar abierta. Se configura varios pasos
antes que la instancia en sí. Un bootstrap que falle en ese intervalo deja un broker en
funcionamiento que ninguna ejecución posterior podría reconocer solo a partir del clúster: allí
únicamente quedan una clave pública y dos hashes de contraseña, y ninguno de ellos puede
convertirse de vuelta en las credenciales que necesitan los servicios.

Por eso `dcctl` también registra las credenciales del broker en la máquina desde la que lo
ejecutas, en `~/.devicechain/instances/<instance>/`, antes de configurar el broker con ellas. Una
ejecución posterior las reutiliza desde ahí cuando todavía no hay una instancia a la que preguntar.
El archivo solo es legible por ti, y `dcctl destroy` lo elimina junto con el resto del estado local
de la instancia.

### El depósito se reconcilia en cada actualización {#escrow-reconcile}

Comprobar un depósito no necesita frase de contraseña. El artefacto registra una huella de la clave
que protege, así que compararla con la clave que la instancia está usando no abre nada. Por eso
`dcctl upgrade` lo hace cada vez, sin pedirte nada:

| Artefacto de depósito | Qué hace la actualización |
|---|---|
| Coincide con la clave en uso | Lo confirma y lo deja intacto. |
| **No** coincide | Avisa con claridad y lo nombra por lo que muy probablemente es: un depósito que pertenece a una instancia anterior con el mismo nombre. Restaurar desde él recuperaría un clúster incapaz de leer sus propios secretos. |
| No existe | Escribe uno, si pasaste `--escrow-passphrase-file` (o definiste `DCCTL_ESCROW_PASSPHRASE`). Así es como una instancia creada inicialmente con `--no-escrow` obtiene un depósito más tarde. Si no hay ninguna frase de contraseña disponible, avisa en su lugar y no la pide: una actualización se ejecuta desatendida y, a estas alturas, ya ha movido la instancia. |

Ninguno de esos desenlaces hace fallar la actualización. Un problema de depósito trata de un
desastre futuro, mientras que la actualización que tienes delante trata de la instancia en
funcionamiento. Y un operador que no puede actualizar rodeará la comprobación en lugar de
arreglarla.

## Sustituir la clave raíz {#replace-root-key}

En esta versión la clave raíz no se puede rotar in situ. No existe ningún comando que instale una
clave nueva y vuelva a sellar lo que protegía la anterior. Para sustituir la clave raíz, se recrea la
instancia, y una instancia recreada empieza con un plano de control vacío.

Cuatro tipos de datos guardados dependen de la clave:

- **Todos los secretos que guarda la instancia.** Cada uno está sellado bajo la clave raíz:
  credenciales de los conectores de salida, contraseñas SMTP y secretos de webhook de los canales de
  notificación, credenciales del bucket de Parquet, claves de proveedores de IA y secretos de
  cliente del inicio de sesión único.
- **La clave de firma de tokens.** `user-management` también la sella bajo la clave raíz, así que
  sin la clave nadie puede iniciar sesión.
- **Los resúmenes de las contraseñas MQTT de los dispositivos.** La clave con la que se calculan esos
  resúmenes se deriva de la clave raíz. Un resumen es de un solo sentido, así que no se puede volver
  a calcular bajo una clave nueva sin la contraseña.
- **Los resúmenes de los tokens de acceso de los dispositivos.** Un token de acceso solo se guarda
  como un resumen calculado con una clave derivada de la clave raíz. Como el resumen de una
  contraseña, no se puede volver a calcular bajo una clave nueva sin el token, así que a cada
  dispositivo con token hay que establecerle el token de nuevo, o registrarlo otra vez con el mismo.

### Qué se pierde al recrear {#replace-root-key-losses}

`dcctl destroy` elimina la base de datos de la instancia en el almacén relacional compartido, y todo
lo que se guarda allí se va con ella: tenants, usuarios y roles, tipos y perfiles de dispositivo,
dispositivos y sus credenciales, reglas de detección, paneles, conectores de salida, canales de
notificación, alarmas y último estado conocido. Nada de ello se puede trasladar a través de un cambio
de clave. Una copia relacional tampoco te permite sustituir la clave. Los secretos siguen
sellados con la clave anterior. Para leerlos, recupera esa clave por separado del archivo de depósito. Ningún
comando exporta la configuración de una instancia en su conjunto. Los paneles se pueden exportar
desde la consola e importar en la instancia nueva, y los dispositivos se pueden importar desde un
archivo CSV ([Importar dispositivos](../guides/importing-devices.md)). Todo lo demás se vuelve a
crear.

Puedes conservar el historial de eventos al cambiar de clave. El arranque inicial elimina las credenciales restauradas del bucket de Parquet antes de iniciar los servicios. [Guarda y prueba las nuevas credenciales](./parquet-export.md#restore) antes de volver a exportar.

Destruye la instancia con `--keep-backups` y ejecuta
bootstrap con `--restore-tsdb-from`, como en [Recuperar una instancia](#recover). El historial se
guarda asociado a los tokens de tenant y de dispositivo. Antes de volver a crear los tenants y
dispositivos originales con sus direcciones anteriores, concilia el registro y el historial de
retirada. Mantén reservados los tokens retirados y asigna tokens nuevos a los tenants de
reemplazo. La telemetría de un tenant que no vuelvas a
crear queda en el almacén de eventos sin una fila de tenant que dirija su eliminación. Sin
`--keep-backups`, destroy elimina las copias de seguridad del almacén de eventos guardadas en el
almacén de objetos propio del clúster.

### Recrear la instancia {#replace-root-key-steps}

Si crees que la clave raíz pudo quedar expuesta:

1. Exporta lo que puedas: las definiciones de los paneles y un registro de la configuración que
   volverás a crear.
2. Aparta el artefacto de depósito anterior. Bootstrap no sobrescribe uno existente. Consérvalo: es
   la única clave de las copias de seguridad relacionales tomadas antes del destroy.
3. Ejecuta [`dcctl destroy <provider> <instance> --keep-backups`](./bootstrap.md#destroy) y después
   [`dcctl bootstrap <provider> <instance>`](./bootstrap.md), añadiendo `--restore-tsdb-from` para
   recuperar el historial de eventos. No pases `--restore-root-key`: después de un destroy, bootstrap
   lo rechaza. La instancia nueva genera una clave raíz propia y escribe un artefacto de depósito
   nuevo.
4. Vuelve a crear tus tenants, usuarios, perfiles, reglas, conectores y canales, y vuelve a registrar
   tus dispositivos, con una contraseña MQTT para cada uno que la use. Un dispositivo puede conservar
   su contraseña anterior si proporcionas la misma, pero quien tenga la clave raíz anterior y una
   copia de la base de datos anterior puede probar intentos contra su resumen sin conexión. Una
   contraseña larga y aleatoria resiste eso; una corta no, así que da contraseñas nuevas a esos
   dispositivos.
5. Rota las credenciales que guardaba la instancia anterior, en el sistema que las emitió:
   contraseñas SMTP y secretos de webhook, las credenciales de brokers y de nube que usan los
   conectores de salida, credenciales del bucket de Parquet, claves de proveedores de IA y secretos
   de cliente del inicio de sesión único. Quien tenga la clave raíz anterior y una copia de la base
   de datos correspondiente podría leerlas. Introduce las credenciales nuevas cuando configures cada
   servicio. Las claves de firma de firmware no están en
   esta lista: la instancia solo guarda su mitad pública.

Quien tenga un artefacto de depósito y su frase de contraseña tiene la clave raíz de esa instancia,
así que guárdalos por separado.

La rotación in situ de la clave raíz todavía no está disponible.

## Qué más se guarda fuera de las bases de datos {#other-state}

Además de las dos bases de datos, una instancia guarda datos en tres lugares: los streams de
mensajes, los buckets clave-valor y el almacén de objetos. Una restauración le debe a cada elemento
una de tres cosas, y la tabla siguiente da la respuesta para cada stream y bucket que crea la
plataforma:

- **must-back-up.** Guarda la única copia de algo que la plataforma ya confirmó. Las bases de datos
  no lo reflejan, así que una restauración que lo omite lo pierde para siempre.
- **rebuildable.** La plataforma lo recalcula o lo vuelve a publicar desde las bases de datos, o el
  dispositivo o la persona a quien pertenece lo envía de nuevo. Empieza vacío tras una restauración,
  y eso es correcto.
- **transient.** Está en tránsito o dura poco: una sesión, un bloqueo, un búfer del pipeline. Lo que
  pierde una restauración queda acotado por lo que vive el elemento o por el retraso del pipeline.

Solo tres elementos son must-back-up: el stream de captura sin procesar, el stream de mensajes
fallidos de las entregas salientes de conectores que no se pudieron realizar, y el almacén de
objetos. Todo lo demás se recupera por sí solo.

<!-- durability:start -->
| Item | Kind | Class | What a restore owes it |
|---|---|---|---|
| `inbound-events` | stream | transient | events accepted and not yet resolved; a pipeline buffer, so the most a restore loses is the lag |
| `integration-uplinks` | stream | transient | raw decoder input already accepted from an integration and not yet decoded; an in-flight buffer |
| `resolved-events` | stream | transient | events resolved and not yet stored; the event store is the landing, so only the in-flight lag is lost |
| `derived-events` | stream | transient | events derived by detection and not yet consumed; an in-flight buffer |
| `calculated-averages` | stream | transient | in-flight averages awaiting persistence alongside the stored parent event |
| `device-attribute` | stream | rebuildable | attribute changes are projected from the device store, which is restored from the database |
| `device-commands` | stream | rebuildable | commands are re-dispatched from the command-delivery store by its sweep |
| `device-desired` | stream | rebuildable | the current desired state is held in the database and sent to a device again on its next sync |
| `gateway-desired` | stream | rebuildable | device-management holds the current revision and can resend it on a child's next sync |
| `device-reports` | stream | rebuildable | a device sends its reports again, and its state is held in the database |
| `device-events-capture` | stream | must-back-up | raw device telemetry already acknowledged to the device and not yet forwarded; the database holds no copy of it. Freeze producers and consumers, then export with dcctl backup and verify with dcctl backup inspect --verify. Coordinate the database recovery cutoff separately; restore --plan is read-only and does not apply a restore. |
| `command-responses` | stream | transient | a device answer not yet consumed; the command it answers is settled from its stored state as unanswered |
| `connector-dispatch` | stream | transient | outbound deliveries not yet attempted; in flight, at least once |
| `lpwan-downlink-events` | stream | transient | a network-server report not yet matched to its command; a lost report is settled by the pending record's deadline as unanswered |
| `detection-rules-published` | stream | rebuildable | a rule publish is re-derived from the stored profile version |
| `device-roster` | stream | rebuildable | roster changes are projected from the device store |
| `geofence-set-manifest` | stream | rebuildable | a fence edit is re-derived from the stored fence set |
| `entity-deleted` | stream | transient | a deletion fan-out in flight; device-management re-publishes a deletion until the broker acknowledges it, but one acknowledged just before the restore point may not have reached every consumer |
| `device-ownership` | stream | rebuildable | ownership changes are projected from the stored relationships |
| `control-claim-heads` | stream | rebuildable | command-delivery reconciles current claim floors from device-management |
| `agent-actuation-kills` | stream | rebuildable | the policy head retains the kill state and operators can repeat a kill |
| `alarm-events` | stream | transient | an alarm transition in flight; device-management re-publishes it until the broker acknowledges it, but one acknowledged just before the restore point may not have reached notification |
| `raise-alarm` | stream | transient | an in-flight request from detection, which evaluates again on the next event |
| `failed-decode` | stream | transient | a diagnostic record of an event that could not be decoded |
| `failed-events` | stream | transient | records not yet stored by their consumer; the event store keeps each one once it is consumed |
| `connector-dispatch.dead` | stream | must-back-up | the only record of an outbound delivery that could not be made, kept for the operator to inspect. Export with dcctl backup while producers and consumers are frozen, then verify with dcctl backup inspect --verify. Records absent from the backup cannot be recovered once the stream is lost; restore --plan does not apply a restore. |
| `dead-letters` | stream | transient | letters not yet stored by their consumer; the database keeps each one once it is consumed |
| `max-deliveries` | stream | transient | broker advisories for deliveries that ran out; empty in steady state |
| `dc_refresh_tokens` | bucket | transient | a live session token; people sign in again |
| `dc_oauth_codes` | bucket | transient | an authorization code that lives sixty seconds |
| `dc_sso_state` | bucket | transient | an in-flight single sign-on attempt that lives ten minutes |
| `dc_sso_codes` | bucket | transient | a completed single sign-on awaiting redemption for sixty seconds |
| `dc_mfa_challenges` | bucket | transient | a second-factor challenge that lives five minutes |
| `dc_credential_attempts` | bucket | transient | sign-in backoff counters that expire after ten minutes |
| `dc_device_credential_attempts` | bucket | transient | device connect backoff counters that expire after ten minutes |
| `dc_mqtt_session_discriminators` | bucket | transient | the MQTT client ids each device has used; a lost entry stops counting the sessions those ids left, which the broker's own session store still holds |
| `dc_locks` | bucket | transient | held locks that expire after thirty seconds |
| `dc_pending_agent_kills` | bucket | rebuildable | the policy head retains the kill state and operators can repeat a kill |
| `dc_sparkplug_commands_awaiting` | bucket | transient | commands in flight inside a confirm window of at most two hours |
| `dc_partition_placement` | bucket | rebuildable | a mirror of the placement table in the user-management database, rewritten every few minutes |
| `dc_leases` | bucket | transient | partition leases that expire after thirty seconds; a restore must also be treated as a fence invalidation, because the epoch is the bucket revision and a rebuilt bucket restarts it |
| `mqtt_capture_gap` | bucket | transient | short-lived capture accounting checkpoints and estimates tied to the live broker's stream generations |
| `dc_subscription_occupancy` | bucket | transient | counts of the subscriptions open right now, rewritten every ten seconds by the replicas that hold them; a restored one would describe sockets that no longer exist |
| `device-by-token` | bucket | rebuildable | a cache of the device store |
| `relationships-by-source` | bucket | rebuildable | a cache of the relationship store |
| `memberships-by-entity` | bucket | rebuildable | a cache of the group membership store |
| `profile-resolution-by-type` | bucket | rebuildable | a cache of the published profile versions |
| `scoped-groups-exist` | bucket | rebuildable | a cache of the group store |
| `$MQTT_msgs` | gateway stream | transient | a second copy of every QoS 1 and 2 message, held only until the platform stream has it |
| `$MQTT_out` | gateway stream | transient | outgoing QoS 2 release records, in flight |
| `$MQTT_qos2in` | gateway stream | transient | inbound QoS 2 handshake state, in flight |
| `$MQTT_sess` | gateway stream | rebuildable | persistent MQTT sessions and their subscriptions; a device that subscribes on every connect recovers by itself, one that relies on the broker having remembered its subscriptions must be made to subscribe again |
| `$MQTT_rmsgs` | gateway stream | rebuildable | retained messages; the platform publishes none itself, so each one is whatever a device or an integration retained and must publish again |
| `object-store` | object store | must-back-up | update artifact content, tenant branding images and floor pictures of building plans; the database holds only each object's size and digest. Snapshot the volume, or turn on versioning and replication for the bucket, and take that copy after the database base backup it belongs with. |
<!-- durability:end -->

Sobre tres filas de la tabla anterior:

- `calculated-averages` es transitorio: son los promedios en curso que esperan a guardarse junto con el
  evento de origen ya almacenado.
- `gateway-desired` se puede reconstruir: device-management conserva la revisión actual y puede
  volver a enviarla en la siguiente sincronización de un dispositivo hijo.
- `object-store` hay que respaldarlo: guarda el contenido de los artefactos de actualización, las
  imágenes de marca de los inquilinos y las imágenes de planta de los planos de edificios. La base de
  datos solo conserva el tamaño y el resumen (digest) de cada objeto. Haz una instantánea del volumen,
  o activa el versionado y la replicación del bucket, y toma esa copia después de la copia base de la
  base de datos a la que corresponde.

Esta tabla se genera a partir de las declaraciones de la propia plataforma, así que lista lo que
crean los servicios en ejecución. No se puede añadir un stream o un bucket sin una clase.

### Exportar streams y contenido de objetos {#export-streams-objects}

Los comandos `dcctl backup`, `dcctl backup inspect --verify` y `dcctl restore --plan` para streams y objetos, junto con el formato legible del manifiesto de copia de seguridad, están [cubiertos desde v2.0](./versioning-policy.md#covered-interfaces). Complementan las copias de bases de datos y el depósito de la clave raíz; no exportan ninguna base de datos ni la clave raíz, no eligen puntos de recuperación de las bases de datos ni coordinan el modo de mantenimiento.

Detenga productores, consumidores, cargas y eliminaciones antes de exportar. Para el backend de archivos, monte o exporte localmente el PVC de blobs en modo de solo lectura: `--blob-directory` apunta a su raíz, que contiene el directorio de la instancia (`devicechain/` en este ejemplo). El comando no crea un Job de exportación del PVC. Un directorio de instancia ausente o una carga incompleta hace fallar la exportación. Para S3, omita `--blob-directory`: se usan la configuración desplegada de bucket/endpoint y la cadena estándar de credenciales AWS del operador, no credenciales extraídas de los pods de servicio.

```bash
dcctl backup devicechain --destination ./backup-set --blob-directory /mnt/blob-export
dcctl backup inspect ./backup-set --verify
dcctl restore devicechain --from ./backup-set --plan --blob-directory /mnt/target-blob-export
```

`backup` requiere un directorio de destino nuevo y una instancia instalada. `--kube-context <context>` selecciona el clúster; `--nats-url <url>` sustituye opcionalmente el reenvío de puerto predeterminado del broker. Tanto la copia como la planificación usan las credenciales de administrador y TLS desplegados; el broker necesita los permisos de snapshot/confirmación de fragmentos de esta versión. El `--blob-directory` de la planificación lee la exportación del PVC de destino, no la copia de origen.

La exportación incluye los streams de plataforma presentes que deben preservarse en el checkpoint, incluso vacíos, con sus consumidores, además de `$MQTT_msgs` cuando existe y todos los objetos completos bajo el prefijo de instancia, incluido contenido sin referencias. La ausencia de streams de plataforma obligatorios hace fallar la exportación; la ausencia del stream del gateway MQTT se registra explícitamente. En una instancia con `infrastructure.nats.shardGroups` configurado, cada stream de grupo disponible de un stream particionado (`<stream>-g1`, `<stream>-g2`, etc.) se exporta junto con su stream base, y la distribución se registra en el manifiesto como `shard_groups`. Si el manifiesto indica qué áreas están habilitadas, consulta `disabled_streams` para ver qué streams faltan porque son opcionales, están inactivos o esas áreas no los usan. Esto también se aplica a los streams de grupo. La exportación falla si falta un grupo obligatorio, no se puede leer un grupo o el broker tiene un grupo sin declarar. Los archivos de streams contienen el snapshot nativo y metadatos de configuración/estado; el tar de objetos contiene contenido y un índice de referencias originales, tamaños y hashes SHA-256 (más tipo de contenido/ID de versión S3 cuando se devuelven). `manifest.json` se publica al final, tras verificar los archivos. Una exportación fallida puede dejar archivos de diagnóstico sin manifiesto; vuelve a intentarlo en un directorio nuevo. Estos archivos por sí solos no establecen un checkpoint coordinado de bases de datos/streams/objetos.

En un broker en clúster, `dcctl backup` reintenta las respuestas `500 failed to get consumer state` y `500 stream assignment not present in clustered mode` solo mientras no haya llegado ningún byte del archivo de ese stream. Inicia reintentos durante un máximo de diez segundos, y un intento que ya esté en marcha puede tardar más. Cualquier otro rechazo, y cualquier rechazo posterior a la llegada de bytes del archivo, hace fallar la exportación.

`backup inspect --verify` requiere `--verify` y no accede al clúster ni escribe. Valida el manifiesto y el tamaño y SHA-256 de cada snapshot listado; los errores devuelven un estado distinto de cero. El éxito solo demuestra que los bytes listados coinciden: no autentica el manifiesto, inspecciona el interior de los archivos nativos ni demuestra que el inventario esté completo o que el checkpoint sea coherente.

`restore` requiere `--from` y exactamente una de `--plan` o `--apply`. `--plan` no cambia nada. `--apply --only object-store` restaura el almacén de objetos (abajo); **la restauración de streams es experimental y no tiene soporte**: solo se ejecuta con `--only streams` y `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1`, y el procedimiento de aplicación compatible es únicamente el del almacén de objetos. En cualquier otro caso se rechaza `--apply` sin `--only object-store`. `restore --plan` verifica los bytes locales, la identidad de instancia/tenant, la cobertura del inventario obligatorio y los metadatos utilizables antes de conectar; después lee el estado de streams y los bytes de objetos del destino e imprime acciones create/replace/skip sin aplicarlas. Los manifiestos antiguos sin identidad se pueden inspeccionar, pero no planificar. Se rechazan entradas preservadas ausentes, entradas desconocidas o políticas incorrectas. Solo se permite omitir `$MQTT_msgs` si se registra explícitamente en `absent_gateway_streams` y tampoco existe en el destino. En una instancia particionada el plan enumera cada stream de grupo, y una copia de seguridad solo se planifica en una instancia con la misma distribución de grupos (el mismo `count` y los mismos sufijos) cuyo broker no contenga ningún stream de grupo que esa distribución no declare. Una copia de seguridad de una instancia particionada tomada con un dcctl anterior no registra distribución ni contiene los streams de grupo, por lo que se rechaza para un destino particionado.

Para un stream de destino no vacío, se rechaza la ausencia de hora del último mensaje, una marca temporal más reciente, una secuencia superior o más mensajes. También se rechazan objetos adicionales o divergentes en el destino, incluido un backend distinto; los objetos coincidentes se omiten y un subconjunto idéntico puede completarse. El almacenamiento de destino ausente o ilegible es un error. Con `--plan`, `--force-foreign` permite una identidad de instancia o de inquilino distinta. Se mantienen las comprobaciones de cobertura y de riesgo de pérdida de datos. La opción no migra subjects, tenants, referencias de blobs ni backends. Detenga las escrituras en el destino al planificar; la salida es una observación, no un bloqueo ni una reserva para una aplicación posterior.

#### Restaurar el almacén de objetos {#restore-object-store}

```bash
dcctl restore devicechain --from ./backup-set --apply --only object-store --blob-directory /mnt/target-blob
```

`--apply --only object-store` escribe los objetos de la copia en el almacén de objetos de la instancia instalada. No necesita el broker. Con S3 escribe en el bucket desplegado con la cadena de credenciales AWS estándar del operador. Con el backend de sistema de archivos, `--blob-directory` es un montaje local **con escritura** de la raíz del volumen de destino, en un sistema de archivos que admita enlaces duros (un recurso compartido SMB o algunos montajes FUSE no los admiten).

:::warning Ejecútelo con el usuario de los servicios
En el backend de sistema de archivos, los archivos restaurados solo puede leerlos su propietario (`0600`, directorios `0750`). Ejecute el comando con el usuario con el que se ejecutan los servicios en ese volumen, o asigne después los archivos a ese usuario. De lo contrario, los servicios no podrán leer lo restaurado.
:::

- **Primero se verifica la copia.** El comando ejecuta las mismas comprobaciones que `backup inspect --verify` y el plan antes de leer el destino, y vuelve a comprobar el tamaño y el SHA-256 de cada objeto al escribirlo. Un objeto en sistema de archivos se prepara junto a su nombre final y solo se confirma cuando sus bytes coinciden. Un objeto S3 se comprueba igual antes de subirlo y se sube con su SHA-256 como checksum del objeto. AWS S3 y MinIO rechazan bytes que no coinciden con ese checksum; otro servicio compatible con S3 puede no comprobarlo.
- **Se rechaza un destino no vacío.** Si el destino contiene algún objeto que difiere de la copia o que no está en ella, no se escribe nada y el comando nombra el primero, porque puede ser más reciente que la copia. `--overwrite-target` sustituye los objetos que difieren por los bytes de la copia; los objetos que no están en la copia se conservan y nunca se eliminan. Un directorio de instancia ausente es un error, no un almacén vacío: en un volumen recién aprovisionado, cree el directorio con el nombre de la instancia y vuelva a ejecutar el comando.
- **Volver a ejecutarlo es seguro.** Los objetos ya idénticos a la copia no se tocan y no necesitan `--overwrite-target`, así que una restauración interrumpida se completa ejecutando de nuevo el mismo comando. En el sistema de archivos, una ejecución que se mató puede dejar archivos de preparación llamados `.put-restore-*`; la siguiente ejecución elimina esos (y solo esos) del directorio de la instancia y lo indica. Un objeto nuevo solo se escribe si su nombre sigue libre al confirmarlo, de modo que un objeto que aparezca durante la restauración no se sobrescribe. En S3 eso depende de que el servicio respete una subida condicional (`If-None-Match`), como hacen AWS S3 y MinIO; con otro servicio compatible con S3, detenga las subidas para estar seguro.
- **Los objetos de más de 5 GiB en S3 aún no se restauran.** Una sola subida admite como máximo 5 GiB. Si algún objeto que la ejecución escribiría es mayor, el comando se niega antes de escribir nada.
- **Relee el destino.** Tras escribir, el destino se lee de nuevo y cada objeto de la copia debe coincidir. La salida nombra cada objeto escrito y termina con el número de objetos que coinciden.
- **Use una copia de seguridad de toda la instancia de destino.** `--apply --only object-store` exige que el nombre de la instancia coincida y que el manifiesto indique `tenant: "*"`, incluso con `--force-foreign`. El backend también debe coincidir porque la base de datos restaurada hace referencia a los objetos por el nombre y el backend de la instancia de origen.

Restaure la base de datos a la que pertenecen los objetos como se describe arriba, y detenga las subidas y eliminaciones en el destino mientras se ejecuta el comando.

### El almacén de objetos {#object-store-backup}

El almacén de objetos guarda el contenido de los artefactos de actualización, las imágenes de marca
de los tenants y las imágenes de planta de los planos de edificios. Los planos en sí están en la
base de datos. De cada objeto, la base de datos guarda solo el tamaño y el resumen, así que una
restauración de la base de datos por sí sola devuelve un catálogo cuyo contenido puede faltar.

- **Un volumen.** Es la opción por defecto en un clúster local creado por `dcctl`. En un
  clúster existente, el almacenamiento de objetos está desactivado por defecto.
  Para usar un volumen, indica `--object-store filesystem`.
  Haz una instantánea del volumen con las instantáneas de
  volumen de tu clúster, o con la política de copia de seguridad de tu clase de almacenamiento
  (`blobStorage.persistence.annotations` del chart la lleva hasta el claim).
- **Un bucket compatible con S3.** El bucket es tuyo, así que la plataforma no lo copia. Activa el
  versionado y la replicación, o usa el servicio de copia de seguridad de tu proveedor.
- **Haz la copia después de la copia base de la base de datos con la que va.** En Edificios (vista previa),
  suspende toda edición de edificios desde el punto de corte de la base de datos hasta que termine la
  copia de objetos, porque la limpieza puede borrar una imagen de planta sustituida en un borrador
  antes de que se copie. Si falta una imagen de planta tras la restauración, vuelve a subir el mismo
  archivo al mismo edificio.
  Una copia más antigua que la base de datos deja
  artefactos que la base de datos lista como disponibles sin contenido detrás. Un dispositivo al que
  se le envíe uno no puede descargarlo. Retira el artefacto y vuelve a declararlo con el mismo
  archivo; asigna de nuevo cualquier actualización que usara el retirado.

### Arrendamientos de partición y áreas de un solo escritor {#restore-fence}

El bucket de arrendamientos `dc_leases` guarda la reclamación que cada propietario de un solo
escritor (detección, las áreas de ingesta Sparkplug y LwM2M, una fuente MQTT externa) tiene sobre su
partición. No se respalda, y una restauración lo deja vacío. Su contador de época es la propia
revisión del bucket, así que también vuelve a empezar. Detén esas áreas antes de restaurar las bases
de datos e inícialas después, para que ningún propietario de la reclamación anterior siga en
ejecución cuando se conceda la nueva.

## Después de `dcctl destroy` {#after-destroy}

`dcctl destroy` elimina la instancia —su release de Helm, su broker NATS y su almacén de eventos,
su base de datos y su login de base de datos, su namespace— y su estado local. **No** elimina el
artefacto de depósito, que vive fuera de ese directorio por diseño. Destroy nombra el artefacto al
terminar.

Destroy nunca elimina el clúster, ni los requisitos previos que `dcctl install` dejó en él: la base
de datos relacional que usan las demás instancias, y el propio almacén de objetos de las copias de
seguridad, siguen donde están. Lo que destroy sí elimina de ese almacén son las copias de seguridad
del almacén de eventos de la instancia destruida, cuando están en el almacén propio del clúster.
Las copias en un almacén de objetos que tú proporcionaste no se borran nunca, y `--keep-backups`
conserva también las del almacén interno; consulta
[Qué pasa con los respaldos de la instancia](./bootstrap.md#destroy-backups). En un clúster que
toma [respaldos base como instantáneas de volumen](./bootstrap.md#snapshot-base-backups), las
instantáneas de la instancia se van con su namespace en cualquier caso.

Conserva el artefacto de depósito mientras conserves cualquier copia de seguridad de las bases de
datos de esa instancia. Es lo único que todavía puede leerlas. Elimínalo cuando esas copias hayan
desaparecido, y no antes.

---
title: Tu primera alarma
---

# De cero a tu primera alarma {#first-alarm-quickstart}

Empiezas con una máquina vacía y terminas con un dispositivo cuya lectura aparece en un panel y
dispara una alarma. Haces el trabajo en la consola web, con algunos comandos en un terminal. No
necesitas hardware: un comando `curl` hace de dispositivo.

[Tu primer dispositivo](./first-device.md) recorre el mismo camino con la API. Sigue esa página si
quieres automatizar los pasos.

## Lo que necesitas {#what-you-need}

- `dcctl`. Consulta [Obtener dcctl](./first-device.md#get-dcctl).
- `docker`, `kubectl`, [`kind`](https://kind.sigs.k8s.io/) y
  [OpenTofu](https://opentofu.org/) 1.10 o posterior en tu `PATH`.
- Docker con 8 GiB de memoria y 40 GiB de disco libre, y los puertos 80, 443, 1883, 1884 y 1885
  libres. Los [requisitos previos](./first-device.md#prerequisites) recogen el resto, incluido un
  ajuste que Linux necesita.
- Una shell bash para los comandos. En Windows usa Git Bash o WSL.

## 1. Instala DeviceChain {#1-install}

Prepara un clúster local y crea en él una instancia:

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

`--compact` deja la instancia lo bastante pequeña para un portátil.

El primer comando abre la [interfaz de terminal de instalación](../deployment/install-terminal-ui.md).
Usa `Tab` para moverte entre sus botones y `Enter` para elegir uno. Elige **Continue** en cada
pantalla, después **Approve and install** y pulsa `y`. Cuando diga que la instalación ha terminado
bien, pulsa `Enter` para salir.

El segundo comando imprime su progreso como texto. Pide dos veces una frase de contraseña que protege
la clave raíz de la instancia. Guárdala. Al terminar imprime la dirección de la consola, `http://localhost/`, el superusuario
`superuser@devicechain.local` y una contraseña que solo muestra ahí.

Si prefieres que te guíen también al crear la instancia, ejecuta `dcctl setup local --compact` en
lugar de los dos comandos. En su pantalla de instancia, pon **Name** en `devicechain` y **Host** en
`localhost`.

**Si un comando se detiene antes de tiempo,** ejecuta `dcctl preflight local`. Indica qué falta o qué
puerto está ocupado. Para volver a leer la contraseña:

```bash
kubectl -n dci-devicechain get secret dci-devicechain-superuser -o jsonpath='{.data.password}' | base64 -d
```

## 2. Crea un inquilino y tu propio acceso {#2-create-a-tenant}

Todo dispositivo pertenece a un inquilino. El superusuario administra la instancia y no tiene
dispositivos propios, así que creas un inquilino y una persona que trabaje en él.

1. Abre `http://localhost/`. Escribe `superuser@devicechain.local`, elige **Continuar**, escribe la
   contraseña y elige **Iniciar sesión**. Ves la **Consola de administración**.
2. Abre **Inquilinos → Lista** y elige **Nuevo inquilino**. Escribe un **Nombre**, como `My site`,
   elige el nivel **Silver** y pulsa **Crear inquilino**.
3. Abre **Identidades → Lista** y elige **Nueva identidad**. Escribe un **Correo electrónico** y una
   **Contraseña** tuyos, deja vacío **Roles de sistema** y elige **Crear identidad**.
4. En la página de la identidad, en **Membresías**, pon **Añadir a inquilino** en tu inquilino y
   **Roles** en **Tenant Administrator**. Elige **Añadir membresía**.
5. Abre el menú de tu cuenta al pie de la barra lateral, elige **Cerrar sesión** e inicia sesión con el
   nuevo correo y la nueva contraseña.

Ahora ves la página **Inicio** del inquilino, con la lista **Primeros pasos**.

**Si vuelves a caer en la Consola de administración,** iniciaste sesión como superusuario. **Si la
página dice que la cuenta no tiene acceso a ningún inquilino,** el paso 4 no se hizo: inicia sesión
como superusuario y añade la membresía.

:::tip Míralo funcionar primero
Mientras el inquilino no tenga dispositivos, Inicio ofrece una
[demostración en vivo](../user-guide/console-at-a-glance.md#live-demo) con doce sensores simulados y
una alarma. Elige **Eliminar datos de demostración** cuando hayas visto suficiente, confirma y continúa
aquí.
:::

## 3. Configura una solución {#3-set-up-a-solution}

**Configurar una solución** crea a la vez un perfil de dispositivo, un tipo de dispositivo, las
alarmas y un panel. Está en vista previa.

1. En la barra lateral, abre **Dispositivos** y después **Configurar una solución**.
2. Elige la tarjeta **Cámara frigorífica**. El formulario se rellena con dos lecturas, `temperature` y
   `battery`, y dos alarmas.
3. En la primera alarma, **Demasiado caliente**, pon **Durante cuánto tiempo (segundos)** en `0`. La
   plantilla espera diez minutos antes de disparar la alarma. Con `0` la dispara al instante, lo que
   conviene para una primera prueba.
4. Apunta el **ID**. La dirección del panel lo usa.
5. Elige **Probar y revisar**. La página muestra lo que se creará y cómo se comportó cada alarma al
   probarla.
6. Elige **Aprobar y crear**.

Ves **Cámara frigorífica está listo como borrador**, con tres pasos para ponerlo en marcha.

**Si ves Corrige esto primero,** corrige el campo que indica. **Si el ID ya está en uso,** elige
otro. Consulta [Configurar una solución](../user-guide/setting-up-a-solution.md).

## 4. Publica el perfil de dispositivo {#4-publish-the-profile}

Una regla de alarma solo se ejecuta después de publicar su perfil.

1. Elige **Publica el perfil de dispositivo para que sus alarmas empiecen a funcionar**.
2. Abre la pestaña **Versiones** y elige **Publicar**. En el panel **Publicar perfil**, elige
   **Publicar** otra vez.

Ves **Versión 1 publicada**, y la pestaña muestra **Versión activa: 1**.

## 5. Añade un dispositivo {#5-add-a-device}

1. Abre **Dispositivos → Dispositivos** y elige **Nuevo dispositivo**.
2. Pon **Tipo de dispositivo** en **Cámara frigorífica** y **Nombre** en `Fridge 1`. Apunta el **ID**
   que se rellena solo. Crea el dispositivo.
3. Abre el dispositivo y su pestaña **Conexión**, y despliega la sección **Credenciales**. Deja el
   tipo **Token de acceso**, elige **Generar** y después **Agregar credencial**.
4. Copia el token. La consola lo muestra una sola vez.

**Si pierdes el token,** define uno nuevo en el mismo lugar.

## 6. Envía una lectura {#6-send-a-reading}

El puerto que recibe datos de dispositivos por HTTP no se publica fuera del clúster. Reenvíalo y deja
esto en marcha en su propio terminal:

```bash
kubectl -n dci-devicechain port-forward svc/event-sources 8081:8081
```

En la pestaña **Conexión** del dispositivo, despliega la sección **Enviar datos**, elige **HTTP** y
copia el comando. En él:

- sustituye `<ingest-host>` por `localhost`;
- sustituye `<instance-id>` por `devicechain`;
- sustituye `<access-token>` por el token del paso 5;
- cambia el valor de `temperature` a `4` y el de `battery` a `90`.

El resultado tiene este aspecto, con el ID de tu inquilino y el de tu dispositivo:

```bash
curl -i -X POST 'http://localhost:8081/devicechain/<tenant-id>/events' \
  -H 'Content-Type: application/json' \
  -d '{"device":"<device-id>","eventType":"Measurement","credentialType":"ACCESS_TOKEN","credentialId":"<access-token>","payload":{"entries":[{"measurements":{"battery":"90","temperature":"4"}}]}}'
```

Ejecútalo en otro terminal. Ves `202 Accepted`. Vuelve a cargar la página del dispositivo. El
dispositivo está **En línea**, su pestaña **Resumen** muestra los dos valores en **Lecturas actuales**
y su pestaña **Lecturas y eventos** lista una medición.

| Lo que ves | Qué hacer |
| --- | --- |
| `curl: (7)`: no se pudo conectar al puerto 8081 | Inicia el reenvío de puerto de arriba. |
| `404` | El ID de la instancia en la dirección es incorrecto. Es `devicechain`. |
| `401` | El token, el ID del inquilino o el ID del dispositivo son incorrectos. Copia el comando otra vez y define un token nuevo si hace falta. |
| `202` pero sin lectura | Abre **Supervisión → Fallos de ingesta**. Una lectura rechazada, como un valor que no es un número, puede tardar un par de minutos en aparecer ahí. Consulta también [Por qué no aparecen los datos de mi dispositivo](../guides/why-isnt-my-data-showing-up.md). |

## 7. Ve la lectura en un panel {#7-see-the-dashboard}

Abre el panel con tu dispositivo seleccionado, usando los ID que apuntaste:

```text
http://localhost/dashboards/<dashboard-id>?bind.device=<device-id>
```

El panel muestra las tarjetas **Temperatura** y **Batería** con tus valores, un gráfico y una tabla
de alarmas. Es un borrador que puedes abrir como autor. Para compartirlo con otras personas, abre
**Historial** y elige **Publicar versión**.

**Si las tarjetas están vacías,** comprueba que la dirección lleva el ID de tu dispositivo y vuelve a
enviar la lectura.

## 8. Dispara la alarma {#8-raise-the-alarm}

Ejecuta de nuevo el comando del paso 6 con `temperature` en `12`.

La tabla de alarmas del panel muestra ahora **Demasiado caliente** como crítica, y
**Supervisión → Alarmas** la lista. Envía `4` una vez más y la alarma se despeja sola.

**Si no aparece ninguna alarma,** comprueba que publicaste el perfil (paso 4) y que pusiste en `0` el
tiempo de la alarma (paso 3). La pestaña **Estado de reglas** del perfil muestra si la regla se está
evaluando. Las lecturas que llegaron antes de publicar no se vuelven a comprobar.

## Adónde ir después {#where-to-go-next}

- [Políticas de notificación](../user-guide/notification-policies.md): avisa a una persona cuando se
  dispara una alarma.
- [Recorrido por las funciones](./feature-tour.md): envía un comando al dispositivo y da a un usuario
  de cliente su propia vista.
- [Conectar un dispositivo](../guides/connecting-a-device.md): conecta hardware real por MQTT.
- [Cuánto cuesta operarlo](../deployment/running-costs.md): las máquinas y los discos que hay detrás de
  una instalación real.

## Limpieza {#clean-up}

```bash
dcctl destroy local devicechain
kind delete cluster --name devicechain
```

El primer comando te pide confirmar con `y` y elimina la instancia y todos sus datos. El segundo
elimina el clúster local. Antes de volver a hacer bootstrap con el mismo nombre, aparta el archivo de custodia de la clave raíz que
`destroy` indica.

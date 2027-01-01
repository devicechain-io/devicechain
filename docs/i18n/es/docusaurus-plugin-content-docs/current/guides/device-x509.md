---
sidebar_position: 3.7
title: Conectar con un certificado
---

# Conectar con un certificado {#connecting-with-a-certificate}

Un dispositivo puede autenticarse en el broker de la plataforma con un certificado de cliente X.509 en lugar de un token o una contraseña. Esta guía te lleva de una autoridad certificadora (CA) a un dispositivo que publica su primer evento, y muestra las dos formas en que un certificado puede convertirse en dispositivo: una **credencial fijada** que creas para un dispositivo que ya existe, y un **perfil de certificado** que registra dispositivos la primera vez que se conectan.

Cómo decide la plataforma confiar en un certificado, y dónde se detiene esa confianza, está en [Identidad por certificado](../concepts/device-certificates.md). Lee sus [límites](../concepts/device-certificates.md#not-supported) antes de planificar una flota con esto: una CRL se sube o se descarga de una dirección que tú configuras, nunca de la que figura dentro de un certificado, OCSP es una comprobación opcional por ancla y desactivada por defecto, las CA con restricciones de nombre se rechazan.

:::note Estado
Disponible por MQTT en el broker de la plataforma y para enviar eventos [por HTTPS](#https) (vista previa). Los dispositivos LwM2M [también](../deployment/edge-services.md#lwm2m-certificates) pueden usar un certificado (vista previa).
:::

## Qué necesitas {#what-you-need}

- Una CA cuyos certificados vayas a aceptar, y un certificado para cada dispositivo. Esta guía crea una CA desechable con `openssl` para que puedas probar todo el recorrido; en producción usa tu propia PKI.
- Un tenant y permiso para gestionar dispositivos (`device:write`).
- El certificado de la CA de la instancia, para que el dispositivo pueda verificar el broker, como en [Conectar un dispositivo](./connecting-a-device.md#publishing-an-event).

## Crear una CA de prueba y un certificado de dispositivo {#mint}

El certificado del dispositivo debe llevar el uso extendido de clave de **autenticación de cliente** y no debe ser una CA. Si el dispositivo se registra al conectarse por primera vez, su nombre común (CN) pasa a ser su id externo. Usa el número de serie u otro id con el que quieras identificarlo. Fijar un certificado en un dispositivo existente conserva su id externo.

```bash
# A CA: a P-256 key and a self-signed certificate that may sign certificates.
openssl ecparam -name prime256v1 -genkey -noout -out ca.key
openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=Acme Device CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out ca.crt

# A device: its own key, and a certificate the CA signs for it. CN = the device's external id.
openssl ecparam -name prime256v1 -genkey -noout -out device.key
openssl req -new -key device.key -subj "/CN=SN-000123" -out device.csr
cat > device.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
EOF
openssl x509 -req -in device.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -sha256 -days 90 -extfile device.ext -out device.crt

# Check what you made.
openssl x509 -in device.crt -noout -subject -ext extendedKeyUsage -enddate
openssl verify -CAfile ca.crt -purpose sslclient device.crt
```

El último comando debe imprimir `device.crt: OK`. Mantén en privado `ca.key` y `device.key`. A la plataforma solo van `ca.crt` y `device.crt`.

La plataforma acepta claves RSA de 2.048 a 8.192 bits, ECDSA en P-256 o P-384 y Ed25519, y rechaza firmas SHA-1 en cualquier punto de la cadena. Una vigencia de 90 días es deliberada: con una vigencia corta, un certificado no deseado desaparece solo, aunque ninguna lista de revocación lo incluya.

## Añadir la CA como ancla de confianza {#trust-anchor}

Un ancla de confianza le dice al tenant en qué CA creer. En la consola, abre **Anclas de confianza**, elige añadir una y pega o sube `ca.crt`. La consola rechaza un archivo que contenga una clave privada. Las páginas de la consola se describen en [Aprovisionamiento y anclas de confianza](../user-guide/provisioning-and-trust-anchors.md). Con GraphQL:

```graphql
mutation {
  createDeviceTrustAnchor(request: {
    token: "acme-device-ca"
    name: "Acme device CA"
    certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
  }) { token fingerprintSha256 notAfter enabled }
}
```

El ancla debe ser exactamente un certificado de CA, sin caducar, con una clave admitida y sin restricciones de nombre. Si los certificados de tus dispositivos los emite una CA intermedia, ancla en la intermedia y no en la raíz, para que el tenant confíe solo en la CA que emite tu flota.

## Elegir cómo aparecen los dispositivos {#choose}

Elige una para cada flota.

### Opción A: fijar un certificado a un dispositivo que creaste {#pinned}

Úsala cuando creas los dispositivos tú y conoces el certificado de cada uno.

1. Crea el dispositivo (consulta [Importar dispositivos](./importing-devices.md) para muchos a la vez). Su token lo eliges tú.
2. Añade una credencial `X509_CERTIFICATE`. En la consola, abre la sección **Credenciales** del dispositivo, elige el tipo certificado, pega `device.crt` y elige el ancla. Con GraphQL:

   ```graphql
   mutation {
     createDeviceCredential(request: {
       token: "sn-000123-cert"
       deviceToken: "sensor-001"
       credentialType: "X509_CERTIFICATE"
       credentialId: ""
       enabled: true
       certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
       trustAnchorToken: "acme-device-ca"
     }) { token credentialId expiresAt }
   }
   ```

3. Envía `credentialId` vacío, como arriba: el esquema exige el campo, y un valor no vacío se rechaza para este tipo. El servidor lo calcula como el SHA-256 del certificado y lo devuelve. Es público, y es la huella fijada.

La plataforma verifica la cadena al crear la credencial y rechaza una que no podría autenticar. Un dispositivo puede tener hasta tres credenciales de certificado, así que puedes añadir el siguiente certificado antes de que caduque el anterior. Las credenciales deshabilitadas y las caducadas cuentan entre las tres hasta que las elimines. La caducidad de la credencial es la más temprana de toda la cadena.

### Opción B: registrar dispositivos en su primera conexión {#registration}

Úsala para una flota que sale de una línea de producción con los certificados ya instalados. No hace falta que exista ningún dispositivo de antemano.

1. Crea un **perfil de certificado**. En la consola, abre **Perfiles de aprovisionamiento**, elige el modo **Certificado** y elige el ancla. Con GraphQL, crea un perfil de aprovisionamiento que nombre el ancla:

   ```graphql
   mutation {
     createProvisioningProfile(request: {
       token: "acme-sensors-certs"
       provisionKey: "acme-sensors-certs"
       strategy: "ALLOW_NEW"
       deviceTypeToken: "acme-sensor"
       enabled: true
       maxDevices: 5000
       trustAnchorToken: "acme-device-ca"
     }) { profile { token trustAnchor { token } } issuedSecret }
   }
   ```

   `issuedSecret` vuelve nulo: un perfil de certificado no tiene secreto que grabar, proteger ni rotar.
2. Fija `maxDevices`. Con `ALLOW_NEW`, cualquier certificado que emita la CA del ancla con un nombre común que ningún dispositivo haya usado registra un dispositivo nuevo, así que el tope y un ancla estrecha son lo que acota el daño de un error.
3. Pon en marcha la flota. La primera vez que un dispositivo se conecta, la plataforma lo crea con el nombre común del certificado como id externo, le fija el certificado y lo deja entrar. Las conexiones posteriores usan la huella fijada.

El token del dispositivo se deriva de su nombre común, lo que importa para el ID de cliente de abajo. El registro habitual en la primera conexión crea un dispositivo nuevo. Para un dispositivo precreado y reservado para el perfil, usa una credencial fijada (opción A).

Para volver a inscribir un dispositivo con certificado que cumpla los requisitos en su registro existente, sigue el [procedimiento de `resetDeviceCertificates`](../concepts/device-certificates.md#certificate-reset-and-recovery). Vuelve a conectar con un certificado válido para la misma identidad para registrar el nuevo pin. Para la renovación habitual en un perfil que la tenga habilitada, consulta la [renovación en el mismo dispositivo](#renewal).

## Conectar {#connect}

El dispositivo se conecta al mismo endpoint MQTT que cualquier otro, por TLS. Lo que cambia:

| Ajuste | Valor |
| --- | --- |
| Certificado de cliente | `device.crt` (seguido de los certificados de CA intermedios) y `device.key` |
| Usuario | `{tenant}:@x509` |
| Contraseña | ninguna. Una contraseña enviada con este usuario se rechaza |
| Client id | `{instanceId}:{tenant}:{deviceToken}`, como en todos los dispositivos |

La `@` hace imposible confundir el usuario con un id de credencial. El tenant sale del usuario, nunca del certificado.

```bash
mosquitto_pub \
  --cafile instance-ca.crt --cert device.crt --key device.key \
  -h <mqtt-host> -p 1883 \
  -i 'devicechain:acme:pv-SN-000123-06e08144e3e8' \
  -u 'acme:@x509' \
  -t 'devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events' \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

El cuerpo del evento y el topic son los mismos que en cualquier otro dispositivo; consulta [Conectar un dispositivo](./connecting-a-device.md). Un dispositivo cuyo certificado emitió una CA intermedia debe enviar esa intermedia después de su propio certificado, porque la plataforma construye la cadena con lo que presenta el dispositivo hasta el ancla. Envía la hoja y como máximo una intermedia: la plataforma acepta como máximo cinco certificados y 16 KiB, y algunas pilas TLS (mbedTLS con su búfer de salida de 16 KiB por defecto) no pueden enviar una cadena más larga.

### El client id {#client-id}

Un dispositivo fijado (opción A) usa el token que le diste, como siempre. Un dispositivo que se registra en la primera conexión (opción B) usa el token que la plataforma deriva de su nombre común, de modo que el dispositivo puede calcularlo a partir de su propio certificado:

```text
pv-{slug}-{hash}
```

- `slug`: el nombre común con cada carácter que no sea letra, dígito, `-` o `_` sustituido por `-`, y sin `-` ni `_` al principio ni al final.
- `hash`: los primeros 12 caracteres hexadecimales del SHA-256 del nombre común.
- El token completo tiene como máximo 128 caracteres; un `slug` largo se recorta para que quepa, y se elimina cualquier `-` o `_` que el recorte deje al final.
- Si ningún carácter del nombre común llega al `slug`, el token es `pv-{hash}`.

Con el shell, para el certificado de arriba:

```bash
CN=SN-000123
slug=$(printf '%s' "$CN" | sed -E 's/[^A-Za-z0-9_-]/-/g; s/^[-_]+//; s/[-_]+$//')
hash=$(printf '%s' "$CN" | openssl dgst -sha256 -hex | sed 's/^.*= //' | cut -c1-12)
echo "devicechain:acme:pv-$slug-$hash"     # devicechain:acme:pv-SN-000123-06e08144e3e8
```

Una primera conexión cuyo client id no coincide se rechaza antes de crear nada, de modo que un error no puede dejar un dispositivo a medio registrar. Un nombre común debe ser UTF-8 válido de 1 a 256 caracteres, sin carácter NUL y sin espacios al principio ni al final.

Si creas un dispositivo de antemano para un perfil de certificado, deja su token vacío y dale el id externo: la consola y la API rellenan el token derivado y rechazan uno distinto.

## Cuando se rechaza una conexión {#refused}

Como en todos los rechazos de dispositivos, el dispositivo solo ve el código de retorno CONNACK 5. El motivo está del lado del operador, como la etiqueta `result` del contador `devicechain_devicemanagement_callout_x509_total`. Comprueba en este orden:

1. **`no_cert`.** El cliente no envió certificado. Revisa `--cert` y que la clave corresponda al certificado.
2. **`chain_invalid`.** La cadena no llega al ancla, un certificado ha caducado, al uso extendido de clave le falta la autenticación de cliente, una firma usa SHA-1 o una clave está fuera del conjunto permitido. Reprodúcelo con `openssl verify -CAfile ca.crt -purpose sslclient device.crt` y comprueba que el dispositivo envía sus intermedios.
3. **`anchor_disabled`, `revoked`, `cert_revoked`, `revocation_unknown`.** El ancla o la credencial se deshabilitó a propósito (`anchor_disabled`, `revoked`), el certificado lo nombra una lista de revocación subida o una revocación manual (`cert_revoked`), o el ancla exige una lista vigente del emisor y no la tiene (`revocation_unknown`).
4. **`client_id_mismatch`.** El client id no es `{instanceId}:{tenant}:{deviceToken}` de este dispositivo o, en una primera conexión, el derivado.
5. **`unknown_pin`.** El certificado no está fijado y no encadena con ningún perfil de certificado utilizable.
6. **`jit_*`.** Se rechazó un registro en la primera conexión: `jit_rate_limited` y `jit_busy` significan que el dispositivo debe esperar y reintentar, `jit_ambiguous` significa que dos perfiles empatan, y el resto lleva el código de error del registro.

[Observabilidad](../deployment/observability.md#certificate-alerts) enumera las alertas y qué hacer con cada una. Un certificado enviado con un usuario de token o de contraseña se ignora (se cuenta como `x509_cert_ignored`) y la conexión se juzga por el token o la contraseña.

## Reintentos y vigencias {#lifetimes}

- **Reintenta con espera creciente.** Un dispositivo rechazado con `jit_rate_limited` o `jit_busy` no está equivocado; MQTT no tiene forma de decir «inténtalo más tarde». Reintenta con espera exponencial y jitter completo, para que una tirada de fábrica no machaque el broker.
- **La sesión termina en la primera caducidad.** La plataforma cierra la sesión cuando caduca el primer certificado de la cadena. El margen de renovación solo afecta a si la credencial anterior puede autorizar un reemplazo.
- **Un margen de 5 minutos** cubre un certificado emitido hace un momento para un dispositivo cuyo reloj va algo atrasado.

## Renovar un certificado en el mismo dispositivo {#renewal}

Abre el perfil de aprovisionamiento por certificado en la consola y usa **Renovación de certificados**
para permitir la renovación en el dispositivo, establecer el periodo de gracia en
segundos o retirar el certificado anterior cuando el de reemplazo se conecte correctamente por
primera vez. La renovación y la retirada anticipada están desactivadas por defecto, y el periodo de
gracia vale cero segundos. El periodo de gracia permite renovar hasta siete días después de que
caduque el certificado anterior y nunca amplía la validez para autenticarse.

Para guardar en la consola o usar la mutación GraphQL
`setProvisioningProfileRenewal` hace falta el permiso `device:write`. Por ejemplo, para habilitar
la renovación mediante GraphQL:

```graphql
mutation EnableCertificateRenewal($token: String!) {
  setProvisioningProfileRenewal(token: $token, input: { enabled: true }) {
    x509RenewalEnabled
    x509RenewalGraceSeconds
    x509RetireOnFirstUse
  }
}
```

Emite un certificado de cliente con el mismo nombre común y la misma clave pública, bajo la misma ancla de confianza y con una fecha de caducidad de la cadena posterior. Vuelve a conectarte por MQTT con el mismo ID de cliente y el nuevo certificado. La renovación añade una credencial fijada al dispositivo original y se cuenta como `jit_renewed` si se autoriza la conexión de renovación.

La credencial anterior caduca en la fecha prevista de forma predeterminada. Pasa `retireOnFirstUse: true` en el argumento `input` de la mutación para retirarla cuando el servicio de autenticación conceda la primera sesión con la nueva credencial. La retirada anticipada programa el cierre de las sesiones del dispositivo en el broker, por lo que puede ser necesario volver a conectar con el nuevo certificado. El campo `graceSeconds` vale cero de forma predeterminada y permite un margen de hasta siete días tras la caducidad. Los campos omitidos conservan sus valores guardados. Una credencial deshabilitada o revocada no puede autorizar la renovación. Durante el periodo de gracia, un número de serie del certificado anterior que haya figurado en una CRL almacenada impide la renovación aunque la CA retire la entrada. Un certificado más reciente puede sustituir a un reemplazo sin usar. El historial registra cuándo se eliminó ese reemplazo.

Si se compromete una clave privada, revoca su certificado más antiguo en el historial de renovaciones. Esto revoca todas las credenciales fijadas de esa cadena de renovaciones que comparten la clave, incluidas las que ya se usaron. Emite un certificado con una clave nueva y fíjalo manualmente.

Para cambiar también la clave, consulta [renovar con una clave nueva](#renewal-new-key). [Fija un certificado manualmente](#pinned) para cambiar el ancla, o si el ancla usa OCSP. Cada dispositivo puede tener hasta tres certificados fijados. Durante una actualización gradual, un pod v1.11 puede usar un certificado ya fijado y rechaza los reemplazos que aún no se hayan fijado.

Usa `deviceCredentials` y `deviceCertificateRenewals` en GraphQL, o `dcctl device credentials DEVICE_TOKEN`, para consultar las credenciales y el historial de renovaciones. Estas consultas requieren `device:write`.

### Renovar con una clave nueva {#renewal-new-key}

:::note Estado
Vista previa.
:::

Una renovación también puede pasar el dispositivo a una clave privada nueva, de modo que la clave no tenga que durar tanto como el dispositivo. Actívalo con **Permitir que una renovación cambie la clave del dispositivo** en el perfil, o pasa `allowKeyChange: true` en el `input` de la mutación. Está desactivado de forma predeterminada, y la renovación en el dispositivo también debe estar activada.

La palabra de la autoridad de certificación no basta: quien tenga la clave **actual** del dispositivo debe firmar el nuevo certificado. El dispositivo lo hace en una sola conexión:

1. Crea una clave nueva y pide a tu CA un certificado con el mismo nombre común, bajo la misma ancla de confianza y con una caducidad posterior.
2. Firma la declaración siguiente con la clave privada **actual**.
3. Conéctate por MQTT con el certificado y la clave **nuevos**, el mismo ID de cliente y el mismo nombre de usuario, y la firma como contraseña.

```bash
fingerprint() { openssl x509 -in "$1" -outform DER | openssl dgst -sha256 -r | cut -d' ' -f1; }

# Cinco líneas, sin salto de línea al final: una primera línea fija, el tenant, el nombre común
# y el SHA-256 del certificado actual y del nuevo.
printf 'devicechain x509 key change v1\n%s\n%s\n%s\n%s' \
  "acme" "SN-000123" "$(fingerprint device.crt)" "$(fingerprint device-new.crt)" > statement.txt

# Firmado con la clave ACTUAL. Con una clave Ed25519: openssl pkeyutl -sign -rawin -inkey device.key -in statement.txt
signature=$(openssl dgst -sha256 -sign device.key statement.txt | openssl base64 -A | tr '+/' '-_' | tr -d '=')

mosquitto_pub -h mqtt.example.com -p 8883 --cafile instance-ca.crt \
  --cert device-new.crt --key device-new.key \
  -i "devicechain:acme:pv-SN-000123-06e08144e3e8" -u "acme:@x509" -P "dc-key-change-v1.$signature" \
  -t "devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events" \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

Las claves RSA firman con SHA-256 y PKCS #1 v1.5, las ECDSA con SHA-256, y las Ed25519 firman la propia declaración. La contraseña es `dc-key-change-v1.` seguido de la firma en base64url sin relleno. Las conexiones posteriores no necesitan contraseña; un dispositivo que siga enviando la prueba no se rechaza.

- **La clave anterior deja de servir cuando se usa la nueva por primera vez.** El certificado anterior se elimina en el mismo paso que admite el nuevo, diga lo que diga `retireOnFirstUse`, y antes se eliminan las demás credenciales fijadas del dispositivo que tengan la clave anterior. Una sesión que siga abierta con un certificado anterior la termina el siguiente barrido de sesiones, en unos 30 segundos, y el barrido siguiente lo comprueba otra vez. Hasta el primer uso, el dispositivo aún puede conectarse con el certificado anterior, así que un cambio interrumpido se puede reintentar.
- **Una clave anterior robada no puede recuperar el dispositivo.** Tras el cambio, solo la clave nueva puede firmar otra, y un certificado de la clave anterior se rechaza aunque tu CA emita uno más reciente.
- **Una firma ausente o incorrecta** se rechaza y se cuenta como `jit_certificate_key_change_refused`. No se escribe nada.
- **Revocar después el certificado anterior también retira el nuevo**, porque quien tuviera la clave anterior podría haber pedido el cambio. El certificado anterior ya no sirve, así que revócalo solo si quieres detener el dispositivo.

## Enviar eventos por HTTPS (vista previa) {#https}

Un dispositivo cuyo certificado ya está registrado también puede enviar eventos por HTTPS con él, sin token en el cuerpo. Esta dirección está desactivada por defecto y es distinta de la dirección web habitual de la instancia, porque la plataforma debe terminar ella misma la conexión TLS para ver que el dispositivo demuestra que tiene la clave. Un certificado que un proxy comunica en una cabecera no se lee nunca.

Para abrirla, crea en el espacio de nombres de la instancia un Secret `kubernetes.io/tls` con un certificado de servidor en el que confíen tus dispositivos, y nómbralo en la [superposición de ajustes](../deployment/tuning-an-instance.md):

```yaml
eventSources:
  deviceHttps:
    secretName: device-https-tls
    loadBalancer:
      sourceRanges:
        - 203.0.113.0/24
```

Esto crea el Service `event-sources-device-https`, un balanceador de carga en el puerto 443. Un `sourceRanges` vacío permite cualquier dirección de origen. Un Secret renovado se aplica sin reiniciar. La versión debe haber terminado de desplegarse antes de que los dispositivos usen la dirección.

Esto requiere una nube que aprovisione Services `LoadBalancer`, u otro controlador en el clúster que les dé una dirección. Sin ello, el Service nunca recibe una dirección, y `dcctl upgrade` la espera 10 minutos y luego falla por tiempo de espera agotado.

```bash
curl --cert device.crt --key device.key \
  -H 'Content-Type: application/json' \
  -d '{"device":"sensor-001","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}' \
  https://devices.example.com/{instanceId}/{tenant}/events
```

El cuerpo debe nombrar el dispositivo, y el certificado debe estar registrado exactamente para ese dispositivo. El ancla de confianza, la cadena, la revocación y OCSP se comprueban igual que en MQTT.

| Respuesta | Significado |
| --- | --- |
| `202` | Aceptado. |
| `400` | El cuerpo no nombra ningún dispositivo o lleva una credencial. Aquí el certificado es la única credencial. |
| `401` | El certificado no autentica este dispositivo. La respuesta no dice por qué. |
| `429` | El tenant supera su límite de ingesta. Reinténtalo más tarde. |
| `503` | No se pudo comprobar el certificado, la ingesta está aplicando contrapresión o no se confirmó que el evento se guardara. Reinténtalo pasado el tiempo de `Retry-After`, o tras una breve espera si no lo hay. Puede que el evento ya esté guardado: un reintento con los mismos `altId` y `occurredTime` [se guarda una sola vez](./connecting-a-device.md). |

- Un certificado revocado o desactivado se rechaza al cabo de unos 10 segundos, también en una conexión que sigue abierta.
- Un dispositivo no se registra ni renueva su certificado por HTTPS. Haz ambas cosas por MQTT, o fija antes el certificado. Tras una renovación, conecta una vez por MQTT con el certificado nuevo: hasta entonces HTTPS lo rechaza.
- Aquí solo se sirve `/events`. La consulta de comandos y los payloads sin procesar siguen en la dirección habitual con un token o una credencial básica.

## Conectar desde el SDK de C# {#csharp-sdk}

El SDK de C# (`DeviceChain.Sdk`, y el paquete de Unity que se apoya en él) presenta un certificado de cliente en el handshake TLS. Carga el certificado y su clave, asigna el certificado a la sesión y apunta la confianza a la CA de tu instancia:

```csharp
using System;
using DeviceChain.Sdk.Mqtt;
using DeviceChain.Sdk.Transport;

// Un certificado y una clave PEM: PKCS#8, PKCS#1 o SEC1, o una clave PKCS#8 cifrada (pasa su contraseña como tercer argumento)...
using var cert = MqttClientCertificate.FromPemFiles("device.crt", "device.key");
// ...o un PFX:  MqttClientCertificate.FromPfxFile("device.pfx", password)

var options = new MqttSessionOptions(
    new Uri("ssl://mqtt.example.com:8883"), "devicechain", "acme", "pv-SN-000123-06e08144e3e8", credentialId: "")
{
    ClientCertificate = cert,
    Trust = MqttTrust.PinnedCaFromFile("instance-ca.crt"),   // omítelo si el certificado del broker encadena con una raíz pública
};

await using var session = new MqttDeviceSession(options);
await session.StartAsync(handler, cancellationToken);
```

Con un certificado asignado, la sesión se conecta con el usuario `{tenant}:@x509`, sin contraseña y con el id de cliente habitual, así que el argumento del id de credencial no se usa. La confianza del dispositivo en el broker es independiente de su identidad: `Trust` decide si el dispositivo cree al broker.

- **Los errores se producen antes de cualquier conexión.** Un certificado sin su clave privada, una clave que no corresponde, un certificado de CA, un certificado cuyo uso extendido de clave no incluye la autenticación de cliente, y una contraseña incorrecta del PFX o de la clave lanzan `MqttClientCertificateException` con el motivo. Una dirección de broker en texto plano (`tcp://`) lanza `ArgumentException` al construir la sesión. Una sesión cuyo certificado deja de ser utilizable deja de reintentar y queda en `Blind`.
- **Solo claves RSA y ECDSA.** .NET no puede usar una clave Ed25519, así que un dispositivo con un certificado Ed25519 no puede presentarlo con este SDK.
- **El reloj del dispositivo.** El SDK no rechaza por sí mismo un certificado caducado, porque el reloj de un dispositivo no siempre es correcto. `cert.NotAfter` y `cert.IsExpired(DateTimeOffset.UtcNow)` permiten comprobarlo, y un fallo de conexión con un certificado caducado según el reloj local lo indica.
- **Envía solo el certificado del dispositivo.** Ancla el tenant en la CA que emite los certificados de los dispositivos, como en [Añadir la CA como ancla de confianza](#trust-anchor). Los intermedios que acompañan al certificado se ofrecen a la pila TLS, pero que los envíe depende de la plataforma.
- **Unity.** El paquete usa las mismas clases. Los certificados requieren una compilación nativa o de escritorio; WebGL no tiene MQTT.

## Pruébalo sin firmware {#simulator}

El simulador representa dispositivos con certificado: `dc-simulator --x509` crea una CA desechable y certificados (ECDSA P-256, autenticación de cliente, CN = id externo), los registra mediante la API con `--x509-register` y conecta cada uno. `--x509-jit N` crea certificados para dispositivos que nunca registra, para probar un perfil de certificado. Consulta el README del simulador para los indicadores.

## Lo que esto no hace {#limits}

- **Las listas de revocación las aportas tú; OCSP es opcional y limitado.** Sube la lista de revocación de una CA al ancla de confianza, [configura una dirección de la que descargarla](../concepts/device-certificates.md#crl-fetch), o revoca un certificado por huella; todas estas opciones lo rechazan desde su siguiente conexión y además terminan las sesiones abiertas que afecta. Tras subir una lista o revocar, comprueba `sessionsEnded` en el resultado; una lista descargada no lo indica. Una revocación de CA reconecta a todos los dispositivos del ancla. Para detener un dispositivo sin revocar un certificado, deshabilita su credencial (o el dispositivo, o el ancla). Un ancla también puede consultar al respondedor OCSP del certificado en la conexión (`ocspMode` con `ENFORCE_KNOWN` o `REQUIRE_CURRENT`; el valor por defecto es `OFF`, y el interruptor de la instancia `deviceManagement.callout.ocsp.enabled` está desactivado hasta que un operador lo active). Una respuesta que indica que se revocó el certificado rechaza esa conexión, pero todavía no termina las sesiones abiertas ni actualiza el almacén de revocaciones, y no hay actualización en segundo plano. Consulta [Revocación](../concepts/device-certificates.md#revocation).
- **Una CA con restricciones de nombre se rechaza.** El ancla de confianza es el límite de la identidad.
- **Adopción tras un restablecimiento general del aprovisionamiento.** Para que un dispositivo que cumpla los requisitos vuelva a registrarse, restablece sus certificados con `resetDeviceCertificates`. Vuelve a conectarlo con un certificado válido para la misma identidad.
- **Sin registro, renovación ni comandos por HTTPS, y sin registro ni renovación por LwM2M.**

La [página de conceptos](../concepts/device-certificates.md#not-supported) explica por qué. Para el lado del broker, incluido lo que cambia al actualizar una instancia existente, consulta [Autenticación por certificado](../deployment/device-certificates.md).

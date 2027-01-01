---
sidebar_position: 11
title: Verificar las versiones
---

# Verificar las versiones {#verifying-releases}

El flujo de publicación de DeviceChain **firma** las imágenes de contenedor y los charts de Helm. También firma una declaración sobre cómo se construyó cada uno (procedencia de la compilación) y la lista de lo que contiene cada imagen (SBOM). Una versión final puede publicarse aunque haya fallado la verificación del propio flujo, así que comprueba las firmas y las atestaciones de los digests que vayas a desplegar. No necesitas ninguna clave. Para comprobar la procedencia, inicia sesión en GitHub.

| Qué | Dónde está | Qué te dice |
| --- | --- | --- |
| **Firma** | Junto a la imagen o el chart en el registro | La publicó el flujo de trabajo de versiones de DeviceChain, para esa etiqueta exacta. |
| **SBOM** (SPDX) | Junto a cada imagen, como atestación firmada | Los paquetes que contiene la imagen. |
| **Procedencia de la compilación** (SLSA) | Junto a cada imagen y cada chart, y en el almacén de atestaciones de GitHub | Qué commit, flujo de trabajo y ejecución la construyó. |

La firma es **sin clave**: no hay ninguna clave de larga duración que pueda filtrarse o rotarse. Cada firma queda ligada a la identidad de la ejecución del flujo de trabajo que la produjo, se registra en un registro de transparencia público y se verifica contra esa identidad. Una firma de cualquier otro flujo de trabajo, repositorio o rama no se verifica como una versión.

:::note Qué versiones
La firma empieza con la `v0.25.0`. Las versiones anteriores a la `v0.25.0` no llevan firma, y verificar una falla con «no signatures found». Esa es la respuesta correcta, no un fallo de tu configuración.
:::

## Qué está firmado {#what}

- cada imagen de servicio: `ghcr.io/devicechain-io/<servicio>` (por ejemplo `device-management`)
- la imagen del operador de Kubernetes: `ghcr.io/devicechain-io/operator`
- la imagen del agente de borde: `ghcr.io/devicechain-io/dc-edge-agent`
- la imagen del administrador del bróker, que ejecuta el job pre-install y pre-upgrade del chart: `ghcr.io/devicechain-io/dc-broker-admin`
- la imagen del bróker de mensajes, la compilación de DeviceChain del servidor NATS, que instala la infraestructura: `ghcr.io/devicechain-io/dc-nats-server`
- la imagen de la consola web: `ghcr.io/devicechain-io/frontend`
- el chart de Helm de la instancia (`chart`): `oci://ghcr.io/devicechain-io/charts/devicechain`
- el chart de Helm del gestor de flota (`fleet-chart`, a partir de v1.18): `oci://ghcr.io/devicechain-io/charts/devicechain-fleet`

Las imágenes llevan la etiqueta de la versión (`v0.25.0`). Los charts llevan la versión **sin** la `v` (`0.25.0`). Los archivos de `dcctl` y del agente de borde adjuntos a la versión de GitHub tienen su propia procedencia; consulta [Versiones y actualizaciones](./releases-and-upgrades.md).

## Verificarlo todo de una vez {#script}

El repositorio incluye un script que comprueba todas las imágenes y todos los charts, y después demuestra que su propia comprobación puede fallar. Necesita [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/) 3 o posterior, `jq` y la [CLI de GitHub](https://cli.github.com/) con la sesión iniciada (`gh auth login`) para la procedencia. A partir de `v1.18` también necesita [`oras`](https://oras.land/docs/installation) y `sha256sum`.

```bash
TAG=v1.18.0
curl -fsSLO "https://raw.githubusercontent.com/devicechain-io/devicechain/$TAG/hack/verify-release-signatures.sh"
chmod +x verify-release-signatures.sh
./verify-release-signatures.sh "$TAG"
```

Obtén el script de la **misma etiqueta** que estás verificando. Termina con un código distinto de cero si falla cualquier comprobación de firma, SBOM o procedencia, e indica cuál. A partir de v1.18 verifica la firma y la procedencia de ambos charts. Pasa el SHA completo del commit de la versión con `--source-digest` para comprobar que la procedencia identifica ese commit.

A partir de `v1.18`, una verificación correcta termina con la lista de todas las imágenes y los charts verificados, por digest. El resultado responde **solo de esos digests**. Al final, el script lee cada etiqueta por segunda vez y falla si alguna ha cambiado, pero una etiqueta puede moverse en cualquier momento posterior, así que [despliega los digests](#digest).

:::note En Windows
Git Bash reescribe los argumentos que parecen rutas antes de iniciar un programa de Windows como `cosign.exe` o `gh.exe`, lo que estropea la identidad que exige la comprobación. El script desactiva esa conversión para los comandos que ejecuta. Si ejecutas `cosign` o `gh` a mano desde Git Bash, desactívala tú antes:

```bash
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*'
```

Sin ello, una versión firmada puede fallar con "no matching CertificateIdentity found".
:::

El script ejecuta dos **controles negativos** antes de volver a comprobar las etiquetas. Un verificador que solo ha visto entradas correctas nunca ha demostrado que rechace nada, así que el script verifica una imagen firmada de DeviceChain contra una identidad que no puede coincidir, y verifica una imagen que no se firmó para esta versión (por defecto, una imagen anterior del operador de DeviceChain, de antes de que las versiones se firmaran), y exige que ambas se rechacen por el motivo correcto. Una ejecución que omita cualquiera de los dos no es un éxito.

## Verificar una imagen a mano {#by-hand}

```bash
TAG=v0.25.0
IMAGE=ghcr.io/devicechain-io/device-management:$TAG

cosign verify "$IMAGE" \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Ambas opciones importan. Sin la identidad, `cosign verify` aceptaría la firma de cualquiera que pueda firmar sin clave, es decir, de todo el mundo. Nombrar el flujo de trabajo **y la etiqueta** es lo que hace que la respuesta signifique «la versión `$TAG` de DeviceChain».

El SBOM y la procedencia:

```bash
# El SBOM, como atestación firmada; imprime la lista de paquetes.
cosign verify-attestation --type spdxjson "$IMAGE" \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  | jq -r '.payload | @base64d | fromjson | .predicate.packages[].name' | sort -u

# Procedencia de la compilación.
gh attestation verify "oci://$IMAGE" --repo devicechain-io/devicechain \
  --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml
```

Para comprobar manualmente la firma de un chart, selecciona su ruta en el registro y su versión. Este ejemplo comprueba el chart de la instancia de v0.25.0. Para el chart del gestor de flota, usa `charts/devicechain-fleet` y una etiqueta de v1.18 o posterior, y usa la identidad del flujo de trabajo de esa versión.

```bash
cosign verify ghcr.io/devicechain-io/charts/devicechain:0.25.0 \
  --certificate-identity "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v0.25.0" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Fije por digest {#digest}

Una etiqueta es un puntero, y un registro puede moverla. `cosign verify` imprime el digest que verificó; despliega **ese** (`imagen@sha256:...`) y lo que ejecutas es lo que comprobaste. Si replicas las imágenes en tu propio registro, copia con ellas las firmas (`cosign copy`), o verifica antes de replicar y registra los digests. Para [instalar el gestor de flota](./fleet-manager.md#install), usa el `dcctl` publicado para la versión que verificaste. Incluye el chart y fija la imagen del operador por digest.

Para rechazar imágenes sin firmar en la admisión en lugar de a mano, exige la misma identidad y el mismo emisor con una política de admisión como el [policy controller de Sigstore](https://docs.sigstore.dev/policy-controller/overview/).

## Qué le dice esto y qué no {#limits}

- **Origen, no idoneidad.** Una firma dice que el flujo de trabajo de versiones de DeviceChain produjo el artefacto. No dice que el código esté libre de defectos; para eso están las puertas de la versión y tus propias pruebas.
- **El SBOM se genera a partir de la variante `amd64` de la imagen.** La variante `arm64` se construye con el mismo código y las mismas dependencias, pero la atestación cubre el índice multiarquitectura completo y se produjo desde una sola plataforma.
- **La procedencia nombra al constructor, no el contenido.** Te permite confirmar el commit y el flujo de trabajo; no sustituye leer el SBOM.
- **La publicación y la aprobación del manifiesto de reproducción se firman por separado.** Una versión publica un manifiesto de reproducción firmado, y el responsable de la versión lo aprueba en un segundo paso firmado. Nada en el manifiesto activa la [reproducción de eventos fallidos](../user-guide/ingest-failures.md#replay), y activarla no requiere el manifiesto.
- **La verificación confía en la infraestructura pública de Sigstore** (la autoridad certificadora y el registro de transparencia) y en los tokens de identidad de GitHub. Si no puedes alcanzarlos desde donde verificas, verifica donde puedas y lleva los digests contigo.

Para informar de un problema con una firma, o de una vulnerabilidad en cualquier cosa verificada aquí, consulta la [política de seguridad](https://github.com/devicechain-io/devicechain/security/policy).

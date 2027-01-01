---
sidebar_position: 14
title: Evidencias de la cadena de suministro
---

# Evidencias de la cadena de suministro {#supply-chain-evidence}

Cada versión de DeviceChain publica evidencias sobre sus propios archivos: firmas, listas de contenido y
declaraciones sobre la compilación. Esta página indica qué existe para cada archivo, cómo guardarlo para tus registros y
qué no existe. En [Verificar las versiones](./verifying-releases.md) se explica cómo funciona la firma.

Los comandos de esta página se ejecutaron contra la versión `v2.1.0`. Asigna a `TAG` la versión que usas.

## Qué existe para cada archivo {#what-exists}

| Archivo publicado | Firma | Lista de contenido (SBOM) | Procedencia de la compilación |
| --- | --- | --- | --- |
| Imágenes de contenedor | Sí, Sigstore | Sí, SPDX 2.3, firmada | Sí, SLSA, firmada |
| Charts de Helm | Sí, Sigstore | No | Sí, SLSA, firmada |
| Archivos comprimidos de `dcctl`, el agente de borde y el simulador | Sin firma aparte; la procedencia está firmada | No | Sí, SLSA, firmada |
| Archivos de sumas de comprobación | No | No | No |
| Paquetes npm | De npm | No | Sí, procedencia de npm |
| Paquete de C# en NuGet | Ninguna de este proyecto | No | No |

Un **SBOM** (lista de materiales de software) es una lista de los paquetes que contiene un archivo. La **procedencia** es una declaración
firmada que nombra el commit de origen y el flujo de trabajo que construyó el archivo. Esta página no declara ningún nivel de SLSA.

## Antes de empezar {#tools}

Necesitas [`cosign`](https://docs.sigstore.dev/cosign/system_config/installation/) 3 o posterior, `jq` y la
[CLI de GitHub](https://cli.github.com/) con la sesión iniciada. El script para una versión completa también necesita
[`oras`](https://oras.land/docs/installation) y `sha256sum`. En Git Bash en Windows, lee antes la
[nota sobre las rutas](./verifying-releases.md#script).

## Verificar una versión completa {#whole-release}

Esto comprueba todas las imágenes y ambos charts, y demuestra que la comprobación puede fallar:

```bash
TAG=v2.1.0
COMMIT=$(gh api "repos/devicechain-io/devicechain/commits/$TAG" --jq .sha)
curl -fsSLO "https://raw.githubusercontent.com/devicechain-io/devicechain/$TAG/hack/verify-release-signatures.sh"
bash verify-release-signatures.sh "$TAG" --source-digest "$COMMIT" | tee "verification-$TAG.txt"
```

La salida termina con el digest de cada archivo verificado. Guárdala con tus registros de compra o
aprobación, y despliega esos digests. Si una comprobación falla por un error de red, ejecuta el script otra vez: un
resultado solo cuenta cuando pasa la ejecución completa.

## Guardar los SBOM {#save-sboms}

Esto verifica y guarda un archivo SPDX por imagen. Usa el script del paso anterior para obtener la lista de imágenes:

```bash
IDENTITY="https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/$TAG"
ISSUER=https://token.actions.githubusercontent.com
mkdir -p sbom
for image in $(bash verify-release-signatures.sh --list-images "$TAG"); do
  cosign verify-attestation --type spdxjson "ghcr.io/devicechain-io/$image:$TAG" \
    --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
    | jq -r '.payload | @base64d | fromjson | .predicate' > "sbom/$image.spdx.json"
done
```

Para ver qué imágenes contienen un paquete, y en qué versión, busca en los archivos:

```bash
jq -r --arg name github.com/nats-io/nats.go \
  '.packages[] | select(.name == $name) | "\(input_filename) \(.versionInfo)"' sbom/*.spdx.json
```

Es probable que tu escáner de vulnerabilidades pueda leer los mismos archivos.

## Verificar un archivo descargado {#archives}

Los archivos comprimidos tienen sumas de comprobación y procedencia firmada. La suma detecta una descarga dañada. La
procedencia demuestra de dónde viene el archivo:

```bash
VERSION=${TAG#v}
FILE=dcctl_${VERSION}_linux_amd64.tar.gz
gh release download "$TAG" --repo devicechain-io/devicechain \
  --pattern "$FILE" --pattern checksums.txt --pattern "devicechain_${VERSION}_provenance.sigstore.json"

sha256sum --ignore-missing -c checksums.txt

gh attestation verify "$FILE" --repo devicechain-io/devicechain \
  --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml \
  --source-ref "refs/tags/$TAG"
```

Para usar el archivo de procedencia de la versión en lugar del almacén de GitHub, añade
`--bundle "devicechain_${VERSION}_provenance.sigstore.json"` al último comando.

`checksums.txt` cubre los archivos de `dcctl`. El agente de borde y el simulador tienen sus propios archivos,
`dc-edge-agent_checksums.txt` y `dc-simulator_checksums.txt`.

## Comprobar un paquete npm {#npm}

```bash
npm view "@devicechain/client@${TAG#v}" dist.attestations --json
```

La respuesta nombra el tipo de procedencia y la dirección de la atestación. Este comando muestra que la
procedencia existe. No la verifica.

## Límites de las evidencias {#limits}

- **En el SBOM de la consola faltan las bibliotecas de JavaScript.** La lista de la imagen `frontend` contiene sus
  paquetes del sistema operativo. Las bibliotecas integradas en las páginas web no figuran. Están en
  [`frontend/package-lock.json`](https://github.com/devicechain-io/devicechain/blob/main/frontend/package-lock.json)
  en la etiqueta de la versión.
- **La mayoría de las licencias no constan en los SBOM.** La mayoría de los paquetes llevan el valor de licencia `NOASSERTION`. Usa tu propio
  escáner de licencias si necesitas una lista de licencias.
- **Los SBOM describen las imágenes `amd64`.** Consulta [Límites](./verifying-releases.md#limits) en Verificar las versiones.
- **Los componentes de terceros no están cubiertos.** `dcctl` también instala software de otros proyectos, como el
  operador de base de datos, el gestor de certificados, la puerta de enlace y la pila de supervisión. Sus imágenes no están
  firmadas por DeviceChain y no figuran en sus SBOM. Evalúalas como a cualquier otro proveedor.
- **No se comprueba que las imágenes y los charts sean compilaciones reproducibles.** `dcctl` y el agente de borde sí se comprueban. Consulta
  [Compilaciones reproducibles](./security-process.md#reproducible).
- **Una firma muestra el origen, no la calidad.** No dice que el software carezca de defectos.

## Paquete de evidencias {#evidence-pack}

El repositorio tiene un flujo de trabajo que puede reunir los SBOM, una declaración sobre vulnerabilidades conocidas, la salida de la verificación y
los resultados de las pruebas en un solo archivo firmado para una candidata a versión. Consulta la
[política de seguridad](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md#evidence-for-security-reviews). Se inicia a mano, y no todas las versiones
tienen ese archivo: `v2.1.0` no lo tiene. Si existe, está adjunto a la versión de GitHub.

## Relacionado {#related}

- [Verificar las versiones](./verifying-releases.md)
- [Proceso de seguridad](./security-process.md)
- [Correspondencia de controles](./security-control-mapping.md)

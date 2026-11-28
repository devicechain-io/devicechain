---
section: whats-new
---

## en

- **dcctl warns about a loosely permissioned escrow passphrase file, and narrows the escrow artifact on Windows.** When `--escrow-passphrase-file` names a file that users other than its owner can read (Linux and macOS), `dcctl bootstrap` and `dcctl upgrade` still use it but print a warning with the `chmod 600` that fixes it. On Windows, the escrow artifact `dcctl` writes, including one at a custom `--escrow-file` path, now gets an access list that grants only the current user, instead of inheriting its directory's.

## es

- **dcctl avisa de un archivo de frase de paso de custodia con permisos amplios y restringe el artefacto de custodia en Windows.** Cuando `--escrow-passphrase-file` apunta a un archivo que pueden leer usuarios distintos de su propietario (Linux y macOS), `dcctl bootstrap` y `dcctl upgrade` lo siguen usando, pero muestran un aviso con el `chmod 600` que lo corrige. En Windows, el artefacto de custodia que escribe `dcctl`, incluido uno en una ruta `--escrow-file` personalizada, recibe ahora una lista de acceso que solo concede acceso al usuario actual, en lugar de heredar la de su directorio.

## zh-CN

- **dcctl 会对权限过宽的托管口令文件发出警告，并在 Windows 上收紧托管工件的访问权限。** 当 `--escrow-passphrase-file` 指向的文件可被其所有者以外的用户读取时（Linux 和 macOS），`dcctl bootstrap` 和 `dcctl upgrade` 仍会使用它，但会打印一条警告，并给出修复所需的 `chmod 600`。在 Windows 上，`dcctl` 写入的托管工件（包括位于自定义 `--escrow-file` 路径的工件）现在会获得仅授予当前用户访问权限的访问控制列表，而不再继承其所在目录的设置。

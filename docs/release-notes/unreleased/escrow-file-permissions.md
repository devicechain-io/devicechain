---
section: whats-new
---

## en

- **dcctl warns about a loosely permissioned escrow passphrase file, and narrows the escrow artifact on Windows.** When `--escrow-passphrase-file` names a file that users other than its owner can read (Linux and macOS), `dcctl bootstrap` and `dcctl upgrade` still use it but print a warning with the `chmod 600` that fixes it. On Windows, the escrow artifact `dcctl` writes, including one at a custom `--escrow-file` path, now gets an access list that grants only the current user, instead of inheriting its directory's. On a network share, that is the account the share's server made the file's owner, which is the account the share was connected as. On a drive that keeps no per-file access lists (FAT, exFAT and some network drives), the artifact is written as before, with a warning that anyone who can read the drive can read it. If the access list cannot be set at a custom `--escrow-file` path, the artifact is still written and `dcctl` warns that it keeps its directory's access list; at the default path, `dcctl bootstrap` stops before writing anything.

## es

- **dcctl avisa de un archivo de frase de paso de custodia con permisos amplios y restringe el artefacto de custodia en Windows.** Cuando `--escrow-passphrase-file` apunta a un archivo que pueden leer usuarios distintos de su propietario (Linux y macOS), `dcctl bootstrap` y `dcctl upgrade` lo siguen usando, pero muestran un aviso con el `chmod 600` que lo corrige. En Windows, el artefacto de custodia que escribe `dcctl`, incluido uno en una ruta `--escrow-file` personalizada, recibe ahora una lista de acceso que solo concede acceso al usuario actual, en lugar de heredar la de su directorio. En un recurso compartido de red, ese usuario es la cuenta que el servidor del recurso asignó como propietaria del archivo, es decir, la cuenta con la que se conectó el recurso. En una unidad que no guarda listas de acceso por archivo (FAT, exFAT y algunas unidades de red), el artefacto se escribe como antes, con un aviso de que cualquiera que pueda leer la unidad puede leerlo. Si la lista de acceso no se puede establecer en una ruta `--escrow-file` personalizada, el artefacto se escribe igualmente y `dcctl` avisa de que conserva la lista de acceso de su directorio; en la ruta predeterminada, `dcctl bootstrap` se detiene antes de escribir nada.

## zh-CN

- **dcctl 会对权限过宽的托管口令文件发出警告，并在 Windows 上收紧托管工件的访问权限。** 当 `--escrow-passphrase-file` 指向的文件可被其所有者以外的用户读取时（Linux 和 macOS），`dcctl bootstrap` 和 `dcctl upgrade` 仍会使用它，但会打印一条警告，并给出修复所需的 `chmod 600`。在 Windows 上，`dcctl` 写入的托管工件（包括位于自定义 `--escrow-file` 路径的工件）现在会获得仅授予当前用户访问权限的访问控制列表，而不再继承其所在目录的设置。在网络共享上，该用户是共享服务器指定为文件所有者的帐户，即连接该共享时使用的帐户。在不保存逐文件访问控制列表的驱动器上（FAT、exFAT 以及部分网络驱动器），工件仍按原方式写入，并附带一条警告：任何能读取该驱动器的人都能读取它。如果无法在自定义 `--escrow-file` 路径上设置访问控制列表，工件仍会写入，`dcctl` 会警告它沿用所在目录的访问控制列表；在默认路径上，`dcctl bootstrap` 会在写入任何内容之前停止。

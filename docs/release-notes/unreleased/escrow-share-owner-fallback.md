---
section: whats-new
---

## en

- **The escrow artifact on Windows falls back the same way wherever its access list cannot be applied.** When a custom `--escrow-file` is on a network drive that refuses the owner-only access list as the file is created, or on a share that makes another account the owner of new files (for example a Samba share set to inherit the owner of its directory, where an owner-only list would lock you out of the artifact), `dcctl` now writes the artifact with its directory's access list and prints a warning saying so, instead of failing. At the default escrow path the same cases stop the write before anything is kept, and the message names `--escrow-file` as the way to write it elsewhere. If the access list could be set only after the file was created, `dcctl` also warns, because another account could have opened the file in the meantime. A temporary copy of the artifact that cannot be removed, because another program holds it open, is now named in a warning (or, at the default path, an error) so you can delete it. If you see one of these warnings, restrict the directory on the server or move the artifact to a directory under your user profile.

## es

- **El artefacto de custodia en Windows recurre a la misma alternativa allí donde no se puede aplicar su lista de acceso.** Cuando un `--escrow-file` personalizado está en una unidad de red que rechaza la lista de acceso exclusiva del propietario al crear el archivo, o en un recurso compartido que asigna otra cuenta como propietaria de los archivos nuevos (por ejemplo, un recurso Samba configurado para heredar el propietario de su directorio, donde una lista exclusiva del propietario te dejaría sin acceso al artefacto), `dcctl` escribe ahora el artefacto con la lista de acceso de su directorio y muestra un aviso que lo indica, en lugar de fallar. En la ruta de custodia predeterminada, esos mismos casos detienen la escritura antes de conservar nada, y el mensaje indica `--escrow-file` como forma de escribirlo en otro lugar. Si la lista de acceso solo se pudo establecer después de crear el archivo, `dcctl` también avisa, porque otra cuenta podría haber abierto el archivo entretanto. Una copia temporal del artefacto que no se puede eliminar, porque otro programa la mantiene abierta, se indica ahora por su nombre en un aviso (o, en la ruta predeterminada, en un error) para que puedas borrarla. Si ves uno de estos avisos, restringe el directorio en el servidor o mueve el artefacto a un directorio dentro de tu perfil de usuario.

## zh-CN

- **Windows 上的托管工件在无法应用访问控制列表的任何位置都采用同样的回退方式。** 当自定义 `--escrow-file` 位于在创建文件时拒绝仅限所有者访问控制列表的网络驱动器上，或位于把新文件的所有者设为其他帐户的共享上（例如设置为继承其目录所有者的 Samba 共享，此时仅限所有者的列表会让你无法访问该工件）时，`dcctl` 现在会使用其所在目录的访问控制列表写入工件，并打印一条说明此情况的警告，而不再失败。在默认托管路径上，同样的情况会在保留任何内容之前停止写入，并在消息中指出可以用 `--escrow-file` 写到其他位置。如果访问控制列表只能在文件创建之后设置，`dcctl` 也会发出警告，因为在此期间其他帐户可能已经打开了该文件。工件的临时副本如果因其他程序保持打开而无法删除，现在会在警告中（在默认路径上则在错误中）给出其名称，以便你将其删除。如果看到上述任一警告，请在服务器上限制该目录的访问权限，或将工件移到你的用户配置文件下的目录中。

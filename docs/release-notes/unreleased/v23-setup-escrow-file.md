---
section: whats-new
---

## en

- `dcctl setup local` no longer refuses an instance name because an escrow file is already there, for example one kept by `dcctl destroy`. As with `dcctl bootstrap`, the run asks for the file's passphrase. The file is never overwritten or deleted: a new instance has a root key of its own, so the run stops and asks you to move the old file aside.

## es

- `dcctl setup local` ya no rechaza el nombre de una instancia porque ya exista un archivo de depósito (escrow), por ejemplo uno que `dcctl destroy` conservó. Igual que con `dcctl bootstrap`, la ejecución pide la frase de contraseña del archivo. El archivo nunca se sobrescribe ni se borra: una instancia nueva tiene su propia clave raíz, así que la ejecución se detiene y te pide que apartes el archivo anterior.

## zh-CN

- `dcctl setup local` 不再因为已存在托管文件（例如 `dcctl destroy` 保留下来的文件）而拒绝实例名称。与 `dcctl bootstrap` 一样，运行过程会询问该文件的口令。该文件永远不会被覆盖或删除：新实例有自己的根密钥，因此运行会停止，并要求你将旧文件移开。

---
section: before-upgrade
---

## en

- **Malformed broker login hashes are refused at install or upgrade.** The per-area broker login hashes are now checked as complete bcrypt hashes (`$2a$`, `$2b$` or `$2y$`, a cost from 04 to 31 and 53 further characters) instead of by their `$2` prefix alone, because the broker cannot authenticate a login whose stored hash is not a usable bcrypt hash. Hashes written by `dcctl` already pass, so a valid instance needs no action; a hand-supplied `nats_login_password_bcrypts` value that is not a complete bcrypt hash now stops the run with a validation error. Replace it with the output of `dcctl`.

## es

- **Los hashes de acceso al broker mal formados se rechazan al instalar o actualizar.** Los hashes de acceso al broker de cada área ahora se validan como hashes bcrypt completos (`$2a$`, `$2b$` o `$2y$`, un coste de 04 a 31 y 53 caracteres más) y no solo por el prefijo `$2`, porque el broker no puede autenticar un acceso cuyo hash almacenado no es un hash bcrypt utilizable. Los hashes escritos por `dcctl` ya lo cumplen, así que una instancia válida no requiere ninguna acción; un valor de `nats_login_password_bcrypts` suministrado a mano que no sea un hash bcrypt completo ahora detiene la ejecución con un error de validación. Reemplácelo por la salida de `dcctl`.

## zh-CN

- **格式错误的代理登录哈希会在安装或升级时被拒绝。** 各区域的代理登录哈希现在按完整的 bcrypt 哈希进行校验（`$2a$`、`$2b$` 或 `$2y$`，04 至 31 的成本因子，后接 53 个字符），而不再只检查 `$2` 前缀，因为代理无法用不是可用 bcrypt 哈希的存储值完成登录认证。`dcctl` 写入的哈希已满足要求，因此有效的实例无需任何操作；手工提供且不是完整 bcrypt 哈希的 `nats_login_password_bcrypts` 值现在会因校验错误而中止运行。请改用 `dcctl` 的输出。

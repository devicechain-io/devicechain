---
section: whats-new
---

## en

- **Provider console (Preview)**. `dcctl fleet-manager provider rotate --abort` undoes an unfinished credential rotation before any credential has switched. Run it with the same request, plan and escrow and the current CA and pin files, without a candidate. dcctl first proves that the databases and the signing key still use the current credentials, then deletes only the Secrets the rotation staged, restarts the console with the current credentials and reopens sign-in. A compromised rotation cannot be aborted, and an aborted request cannot be reused.

## es

- **Consola del proveedor (vista previa)**. `dcctl fleet-manager provider rotate --abort` deshace una rotación de credenciales sin terminar antes de que cambie ninguna credencial. Ejecútalo con la misma solicitud, el mismo plan y el mismo archivo de custodia y con los archivos de CA y de pines de endpoint actuales, sin candidato. dcctl comprueba primero que las bases de datos y la clave de firma siguen usando las credenciales actuales, después elimina solo los Secrets que preparó la rotación, reinicia la consola con las credenciales actuales y reabre el acceso. Una rotación por sospecha de filtración no se puede abortar, y una solicitud abortada no se puede reutilizar.

## zh-CN

- **提供方控制台（预览）**。`dcctl fleet-manager provider rotate --abort` 可在任何凭据切换之前撤销未完成的凭据轮换。请使用同一请求、计划和托管文件以及当前的 CA 和端点固定文件运行，不提供候选值。dcctl 会先证明数据库和签名密钥仍在使用当前凭据，然后只删除该轮换准备的 Secret，用当前凭据重启控制台并重新开放登录。泄露后的轮换无法中止，已中止的请求不能再次使用。

---
section: before-upgrade
---

## en

- **Only the services' own database logins can write device attributes, commands and the control records beside them.** After the upgrade PostgreSQL refuses any other login, a superuser included, with the error `writer below control protocol floor`. Reading is unchanged. If you have a script that writes these tables, use the API instead.

## es

- **Solo los inicios de sesión de los propios servicios pueden escribir los atributos de dispositivo, los comandos y los registros de control relacionados.** Tras la actualización, PostgreSQL rechaza cualquier otro inicio de sesión, incluido un superusuario, con el error `writer below control protocol floor`. La lectura no cambia. Si tienes un script que escribe en estas tablas, usa la API en su lugar.

## zh-CN

- **只有服务自己的数据库登录账号才能写入设备属性、命令以及相关的控制记录。** 升级之后，PostgreSQL 会拒绝任何其他登录账号（包括超级用户）的写入，并报告错误 `writer below control protocol floor`。读取不受影响。如果您有直接写入这些表的脚本，请改用 API。

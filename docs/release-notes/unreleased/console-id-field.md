---
section: whats-new
---

## en

- **Create forms fill in the ID from the name.** The field and list column that the Console called "Token" are now called "ID", so that "token" comes to mean only a secret, such as an access token. The ID is filled in from the name as you type, follows your installation's pattern, and gets a number at the end if it is already taken. You can still type your own. Nothing changes in the API, `dcctl` or your existing records. The device list's CSV export now has the headers `ID` and `Type ID` instead of `Token` and `Type token`, and the exports of alarms and of a command batch have `ID` instead of `Token`. The device import accepts both, but adjust a script that reads such a file by its headers.

## es

- **Los formularios de creación rellenan el ID a partir del nombre.** El campo y la columna que la Console llamaba «Token» se llaman ahora «ID», para que «token» signifique solo un secreto, como un token de acceso. El ID se rellena a partir del nombre mientras escribes, sigue el patrón de tu instalación y añade un número al final si ya está en uso. Puedes seguir escribiendo el tuyo. Nada cambia en la API, en `dcctl` ni en los registros existentes. La exportación CSV de la lista de dispositivos usa ahora los encabezados `ID` e `ID del tipo` en lugar de los que decían `Token`, y las exportaciones de alarmas y de un lote de comandos usan `ID` en lugar de `Token`. La importación de dispositivos acepta ambos, pero ajusta los scripts que lean estos archivos por sus encabezados.

## zh-CN

- **创建表单会根据名称自动填入 ID。** 控制台以前称为“令牌”的字段和列表列现在称为“ID”，这样“令牌”就只表示访问令牌之类的机密。ID 会在您输入名称时自动生成，遵循安装环境的模式；如果已被占用，会在末尾加上数字。您仍然可以自己输入。API、`dcctl` 和现有记录都没有变化。设备列表导出的 CSV 文件的表头现在使用 `ID` 和类型 ID，不再使用令牌；告警和命令批次的导出文件也使用 `ID`。设备导入可以识别两种表头，但如果有脚本按表头读取这类文件，请相应调整。

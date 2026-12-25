---
section: whats-new
---

## en

- **Create forms ask for the name first and fill in the ID.** What the console used to call a record's token is now called its ID, so that "token" only means a secret, such as an access token. The ID is filled in from the name as you type, follows your installation's pattern, and gets a number at the end if it is already taken. You can still type your own. Nothing changes in the API, `dcctl` or your existing records. The device list's CSV export now has the headers `ID` and `Type ID` instead of `Token` and `Type token`; import accepts both, but adjust a script that reads the file by its headers.

## es

- **Los formularios de creación piden primero el nombre y rellenan el ID.** Lo que la consola llamaba token de un registro ahora se llama ID, de modo que «token» solo significa un secreto, como un token de acceso. El ID se rellena a partir del nombre mientras escribe, sigue el patrón de su instalación y añade un número al final si ya está en uso. Puede seguir escribiendo el suyo. Nada cambia en la API, en `dcctl` ni en los registros existentes. La exportación CSV de la lista de dispositivos usa ahora los encabezados `ID` e `ID del tipo` en lugar de los que decían `Token`; la importación acepta ambos, pero ajuste los scripts que lean el archivo por sus encabezados.

## zh-CN

- **创建表单先填写名称，ID 会自动填入。** 控制台以前称为记录“令牌”的内容现在称为 ID，“令牌”只表示访问令牌之类的机密。ID 会在您输入名称时自动生成，遵循安装环境的模式；如果已被占用，会在末尾加上数字。您仍然可以自己输入。API、`dcctl` 和现有记录都没有变化。设备列表导出的 CSV 文件的表头现在使用 `ID` 和类型 ID，不再使用令牌；导入时两种表头都可以识别，但如果有脚本按表头读取该文件，请相应调整。

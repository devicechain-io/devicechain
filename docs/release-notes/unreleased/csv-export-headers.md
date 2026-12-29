---
section: before-upgrade
order: 11
---

## en

- **CSV exports have new column names.** The device list export now has the headers `ID` and `Type ID` instead of `Token` and `Type token`, and the exports of alarms and of a command batch have `ID` instead of `Token`. The device import accepts both. Adjust a script that reads such a file by its headers.

## es

- **Las exportaciones CSV tienen nombres de columna nuevos.** La exportación de la lista de dispositivos usa ahora los encabezados `ID` e `ID del tipo` en lugar de los que decían `Token`, y las exportaciones de alarmas y de un lote de comandos usan `ID` en lugar de `Token`. La importación de dispositivos acepta ambos. Ajusta los scripts que lean estos archivos por sus encabezados.

## zh-CN

- **CSV 导出文件使用新的列名。** 设备列表导出文件的表头现在使用 `ID` 和类型 ID，不再使用令牌；告警和命令批次的导出文件也使用 `ID`。设备导入可以识别两种表头。如果有脚本按表头读取这类文件，请相应调整。

---
section: whats-new
---

## en

- **Update artifact media types are printable ASCII.** Declaring an update artifact now refuses a `mediaType` containing anything outside printable ASCII. An artifact already stored with such a media type still downloads; its media-type header reads `application/octet-stream`. The suggested filename of a download no longer ends in a dot and never names a reserved Windows device (`CON`, `NUL`, `COM1` and the like), and a served tenant logo is now offered as an attachment under a restrictive content security policy. The console shows logos exactly as before.

## es

- **Los tipos de medio de los artefactos de actualización son ASCII imprimible.** Al declarar un artefacto de actualización ahora se rechaza un `mediaType` que contenga cualquier carácter fuera del ASCII imprimible. Un artefacto ya almacenado con un tipo de medio así se sigue descargando; su cabecera de tipo de medio indica `application/octet-stream`. El nombre de archivo sugerido de una descarga ya no termina en punto y nunca nombra un dispositivo reservado de Windows (`CON`, `NUL`, `COM1` y similares), y el logotipo de un inquilino se sirve ahora como archivo adjunto bajo una política de seguridad de contenido restrictiva. La consola muestra los logotipos exactamente igual que antes.

## zh-CN

- **更新制品的媒体类型必须为可打印 ASCII。** 声明更新制品时，现在会拒绝包含可打印 ASCII 之外任何字符的 `mediaType`。已以此类媒体类型存储的制品仍可下载，其媒体类型头部显示为 `application/octet-stream`。下载的建议文件名不再以点结尾，也不会使用 Windows 保留设备名（`CON`、`NUL`、`COM1` 等）；租户徽标现在以附件形式提供，并附带严格的内容安全策略。控制台显示徽标的方式与之前完全相同。

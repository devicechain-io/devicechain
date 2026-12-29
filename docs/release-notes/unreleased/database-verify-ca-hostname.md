---
section: before-upgrade
order: 10
---

## en

- **`sslMode: verify-ca` may now check the database server's host name.** With no root certificate
  file for the connection, the PostgreSQL driver used to accept any publicly trusted certificate,
  whatever name it was issued to. It now also requires the name to match the host you connect to. If
  you use `verify-ca` this way, make sure the server's certificate names that host.

## es

- **`sslMode: verify-ca` puede comprobar ahora el nombre de host del servidor de base de datos.** Sin
  un archivo de certificado raíz para la conexión, el controlador de PostgreSQL aceptaba cualquier
  certificado de confianza pública, fuera cual fuera el nombre para el que se hubiera emitido. Ahora
  exige además que el nombre coincida con el host al que te conectas. Si usas `verify-ca` de esta forma,
  asegúrate de que el certificado del servidor incluya ese host.

## zh-CN

- **`sslMode: verify-ca` 现在可能会检查数据库服务器的主机名。** 当连接没有根证书文件时，PostgreSQL
  驱动过去会接受任何受公共信任的证书，而不论其签发给哪个名称。现在它还要求该名称与所连接的主机一致。如果你以
  这种方式使用 `verify-ca`，请确认服务器证书包含该主机名。

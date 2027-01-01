---
sidebar_position: 3.85
title: Decodificadores para sensores comunes
---

# Decodificadores para sensores comunes {#common-sensor-decoders}

El repositorio de DeviceChain tiene [decodificadores de payload](./payload-decoders.md) listos para sensores LoRaWAN comunes, en [`examples/decoders`](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders). Cada uno se escribió a partir de la hoja de datos o del manual de usuario publicado por el fabricante, y el motor de decodificación de la propia plataforma lo ejecuta contra sus tramas de prueba.

:::note Compruébalo con tu dispositivo
Un fabricante puede cambiar la disposición de una trama con una versión de firmware o una variante de hardware. Compara los primeros uplinks reales con lo que el dispositivo debería informar antes de confiar en las lecturas. DeviceChain no está afiliado a ninguno de estos fabricantes ni cuenta con su respaldo; sus nombres solo indican para qué sirve cada decodificador.
:::

## Los decodificadores {#devices}

| Dispositivo | Sensor | Métricas | Decodificador |
| --- | --- | --- | --- |
| Dragino LHT65N | Temperatura y humedad | `temperature`, `humidity`, `probe_temperature` (°C, %), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lht65n) |
| Decentlab DL-SHT35 | Temperatura y humedad | `temperature` (°C), `humidity` (%), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-sht35) |
| Decentlab DL-LP8P | CO2 | `co2`, `co2_filtered` (ppm), `temperature`, `barometer_temperature` (°C), `humidity` (%), `air_pressure` (Pa), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-lp8p) |
| Browan TBDW100 | Contacto de puerta | `door_open`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbdw100) |
| Dragino LDS02 | Contacto de puerta | `door_open`, `open_count`, `last_open_duration` (min), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lds02) |
| Netvox R311A | Contacto de puerta | `door_open`, `battery` (V), `battery_low` | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r311a) |
| Browan TBWL100 | Fuga de agua | `leak`, `temperature`, `board_temperature` (°C), `humidity` (%), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbwl100) |
| Dragino LWL02 | Fuga de agua | `leak`, `leak_alarm`, `leak_count`, `last_leak_duration` (min), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lwl02) |
| Dragino LSE01 | Suelo | `soil_moisture` (%), `soil_temperature` (°C), `soil_conductivity` (µS/cm), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lse01) |
| Netvox R809A | Medidor de potencia | `switch_on`, `over_current`, `surge_current`, `voltage` (V), `current` (mA), `power` (W), `energy` (Wh) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r809a) |
| Browan TBOL100 | Localizador GPS | `latitude`, `longitude` (°), `position_accuracy` (m), `gnss_fix`, `button_pressed`, `temperature` (°C), `battery` (V), `battery_level` (%) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbol100) |
| Browan TBMS100 | Movimiento y ocupación | `occupied`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [archivos](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbms100) |

Cada carpeta contiene `decoder.json` (el documento del decodificador con sus vectores de prueba) y `metadata.json` (las métricas que debes declarar con sus tipos y unidades, el fPort, un enlace a la hoja de datos, notas y, para cada vector, si su trama está impresa en la hoja de datos o se construyó a partir de la tabla de bytes). Las unidades de `metadata.json` son códigos [UCUM](https://ucum.org), como `Cel`.

## Usa uno {#use}

1. En un [perfil de dispositivo](../user-guide/device-types-and-profiles.md), declara todas las métricas que figuran en el `metadata.json` del decodificador, con la clave, el tipo y la unidad que aparecen ahí. El guardado se rechaza mientras falte declarar una métrica que el decodificador escribe.
2. Abre la pestaña **Decodificador** del perfil y elige **Importar decodificador**. Pega el contenido de `decoder.json`, o elige el archivo, y después elige **Importar**. El cuadro de diálogo nombra lo que no puede importar y las métricas que el perfil aún no declara. El decodificador rellena las filas y los vectores de prueba de la pestaña y sustituye lo que hubiera. Elige **Guardar decodificador**: hasta entonces no se guarda nada.

   Para enviar el documento desde un script, usa [GraphQL](./payload-decoders.md#graphql), con un token que permita editar dispositivos:

   ```bash
   # HOST, TOKEN (a tenant access token) and PROFILE (the device profile's token) are yours.
   jq -n --arg token "$PROFILE" \
     --rawfile document examples/decoders/dragino-lht65n/decoder.json \
     '{query: "mutation($token: String!, $document: String!) { setDeviceProfileDecoder(profileToken: $token, document: $document) { token } }",
       variables: {token: $token, document: $document}}' |
   curl -sS "https://$HOST/api/device-management/graphql" \
     -H "Authorization: Bearer $TOKEN" \
     -H "Content-Type: application/json" \
     -d @-
   ```

3. En la pestaña **Decodificador**, el decodificador aparece como filas editables, y cada vector de prueba figura como superado o fallido.
4. En el panel **Prueba** elige **Trama**, pega una trama de tu dispositivo (hexadecimal o base64), indica su `fPort` y ejecútalo. No se guarda nada. Compara las lecturas con lo que el dispositivo debería informar.
5. **Publica** el perfil. A partir de ahí, los uplinks en vivo de una [integración de entrada](./inbound-integrations.md) se decodifican con él.

Un decodificador corto también puedes copiarlo a mano en la pestaña: elige la entrada **Trama binaria** y añade la condición de cada sección, sus filas como filas de **Expresión** y los valores compartidos que tenga.

Un decodificador que nombra un puerto **ignora** los uplinks de otros puertos, que los dispositivos usan para mensajes de estado o de configuración. Una trama en el puerto esperado cuya disposición el decodificador no conoce falla con `no_section` y se registra como evento fallido.

## Aporta uno {#contribute}

1. Escribe tú el decodificador a partir de la hoja de datos o del manual de usuario del fabricante. No copies ni traduzcas un decodificador existente: tiene su propia licencia.
2. Añade `examples/decoders/<fabricante>-<modelo>/` con `decoder.json` y `metadata.json`, con la misma forma que las carpetas que hay.
3. Dale vectores de prueba: las tramas impresas en la hoja de datos cuando las tenga y, si no, tramas que construyas a partir de la tabla de bytes; indica cuál es cada una. Cubre los valores negativos y cualquier valor de "sin sensor" que defina la hoja de datos. Cada métrica necesita al menos un vector que la espere.
4. Ejecuta la comprobación desde `backend/core`: `go test ./payloaddecode/ -run ExampleDecoder`.

El lenguaje de los decodificadores no tiene bucles, así que no se puede escribir en él un formato compuesto por un número variable de canales en cualquier orden. Un dispositivo que envía [Cayenne LPP](./payload-decoders.md#example-lpp) no necesita un decodificador de esta biblioteca.

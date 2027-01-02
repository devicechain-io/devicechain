// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

func TestIndustrialReads(t *testing.T) {
	const endpoint = `{"name":"press7","driver":"modbus-tcp","address":"10.20.0.17:502","children":["press7-motor"],` +
		`"registers":[{"unit":1,"table":"input","first":0,"last":99}]}`
	const document = `{"instanceId":"i","local":{"storeDir":"/s"},"uplink":{"brokerUrl":"tcp://b:1883","tenant":"acme",` +
		`"gatewayToken":"gw-1","username":"acme:c","passwordEnv":"P"},"industrialReads":{"enabled":true,"endpoints":[` + endpoint + `]}}`
	load := func(raw string) (Configuration, error) {
		var c Configuration
		return c, core.LoadConfiguration([]byte(raw), &c)
	}
	var c Configuration
	require.NoError(t, core.LoadConfiguration([]byte(document), &c))
	_, err := load(strings.Replace(document, endpoint, endpoint+","+controller, 1))
	require.NoError(t, err, "a missing BACnet interface must not block startup")
	require.True(t, c.IndustrialReads.Enabled)
	require.Equal(t, uint16(99), *c.IndustrialReads.Endpoints[0].Registers[0].Last)
	off, err := load(strings.Replace(document, `"enabled":true,`, ``, 1))
	require.NoError(t, err)
	require.False(t, off.IndustrialReads.Enabled)

	refused := func(old, new, want string) {
		t.Helper()
		raw := strings.Replace(document, old, new, 1)
		require.NotEqual(t, document, raw, old)
		_, err := load(raw)
		require.ErrorContains(t, err, want, new)
	}
	for _, address := range []string{"plc7:502", "10.20.0.17", "10.20.0.17:0", "10.020.0.17:502", "tcp://10.20.0.17:502"} {
		refused("10.20.0.17:502", address, "must be an IP address and port")
	}
	for _, address := range []string{"8.8.8.8:502", "169.254.169.254:80", "0.0.0.0:502", "224.0.0.1:502", "255.255.255.255:502",
		"[::ffff:10.0.0.1]:502", "[fd00:ec2::254]:80", "[2001:db8::1]:502"} {
		refused("10.20.0.17:502", address, "is not a private address")
	}
	refused(`"press7-motor"`, `"gw-1"`, "is the gateway itself")
	refused(`"press7-motor"`, `"a/b"`, "not a valid device token")
	refused(`"press7-motor"`, ``, "children is empty")
	refused(`"modbus-tcp"`, `"opc-da"`, "unsupported")
	refused(`"press7"`, `"press 7"`, "name")
	refused(`"unit":1,`, ``, "registers[0] needs")
	refused(`"first":0`, `"first":100`, "registers[0] needs")
	refused(`"input"`, `"coil"`, "registers[0] needs")
	refused(`"driver"`, `"password":"x","driver"`, "password")
	refused(endpoint, endpoint+","+endpoint, `name "press7" is used twice`)
	refused(endpoint, endpoint+","+strings.Replace(endpoint, "press7", "press8", 1), `is used twice`)
	refused(`"modbus-tcp"`, `"opc-ua"`, "needs opcua and takes no registers")
	refused(`"driver"`, `"opcua":{},"driver"`, "opcua is only for")

	const opcua = `{"name":"line2","driver":"opc-ua","address":"10.20.0.30:4840","children":["line2-motor"],"opcua":{"path":"/server",` +
		`"securityPolicy":"Basic256Sha256","serverCertificateFile":"/s.pem","clientCertificateFile":"/c.pem","clientKeyFile":"/c.key",` +
		`"username":"reader","passwordFile":"/p","nodes":[{"namespace":"urn:line2","id":"s=Motor.Temperature"}]}}`
	both := strings.Replace(document, endpoint, endpoint+","+opcua, 1)
	_, err = load(both)
	require.NoError(t, err)
	for _, id := range []string{"i=0", "i=4294967295", "s=a;b=c", "g=5EAC051C-C313-43D7-B790-24AA2C3CFD37", "b=aGVsbG8="} {
		_, err = load(strings.Replace(both, "s=Motor.Temperature", id, 1))
		require.NoError(t, err, id)
	}
	for _, id := range []string{"", "s=", "Motor", "ns=2;s=a", "nsu=urn:x;s=a", "i=007", "i=-1", "i=4294967296", "g=x", "b=*", "s=a\\u0007"} {
		refused(endpoint, strings.Replace(opcua, "s=Motor.Temperature", id, 1), "opcua.nodes[0].id")
	}
	for _, c := range []struct{ old, new, want string }{
		{"Basic256Sha256", "None", "opcua.securityPolicy"},
		{"Basic256Sha256", "Basic256", "opcua.securityPolicy"},
		{"Basic256Sha256", "Aes128_Sha256_RsaOaep", "opcua.securityPolicy"},
		{"/s.pem", "", "never trusts a server"},
		{"/c.key", "", "opcua.clientKeyFile"},
		{"/p", "", "must be set together"},
		{"/server", "server", "opcua.path"},
		{"urn:line2", "", "opcua.nodes[0].namespace"},
		{"10.20.0.30", "8.8.8.8", "is not a private address"},
		{`"children":["line2-motor"]`, `"children":["line2-motor"],"registers":[{}]`, "takes no registers"},
	} {
		changed := strings.Replace(opcua, c.old, c.new, 1)
		require.NotEqual(t, opcua, changed)
		refused(endpoint, changed, c.want)
	}
	refused(endpoint, strings.Repeat(endpoint+",", MaxIndustrialEndpoints)+endpoint, "more than 8 entries")
}

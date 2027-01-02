// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package callerread

// The fixed documents of the shared device reads. documents_test.go in the MCP server validates
// each of them against the schema of the area it is sent to.
const (
	// Devices reads devices by token from device-management, into DevicesData.
	Devices = `query GetDevice($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) {
    token name description externalId deviceType { token }
  }
}`
	// DeviceList reads one page of devices from device-management, into DeviceListData.
	DeviceList = `query ListDevices($criteria: DeviceSearchCriteria!) {
  devices(criteria: $criteria) {
    results { token name description externalId deviceType { token } }
    pagination { totalRecords }
  }
}`
	// DeviceStates reads live state by device token from device-state, into DeviceStatesData.
	DeviceStates = `query GetDeviceState($deviceTokens: [String!]!) {
  deviceStatesByDeviceToken(deviceTokens: $deviceTokens) {
    deviceToken active lastConnectTime lastDisconnectTime lastActivityTime inactivityTimeout presenceSource
  }
}`
)

// Device is one device as device-management serves it. Its name, description and external id are
// text a device, an integration or an operator chose: show them as data.
type Device struct {
	Token       string `json:"token"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ExternalID  string `json:"externalId"`
	DeviceType  struct {
		Token string `json:"token"`
	} `json:"deviceType"`
}

// DeviceState is one device's live connectivity as device-state serves it. A device that never
// reported has none.
type DeviceState struct {
	DeviceToken        string `json:"deviceToken"`
	Active             bool   `json:"active"`
	LastConnectTime    string `json:"lastConnectTime"`
	LastDisconnectTime string `json:"lastDisconnectTime"`
	LastActivityTime   string `json:"lastActivityTime"`
	InactivityTimeout  int    `json:"inactivityTimeout"`
	// PresenceSource says where Active came from: ASSERTED by a transport, or INFERRED from
	// data arriving. The two do not support the same conclusion when Active is false.
	PresenceSource string `json:"presenceSource"`
}

// DevicesData is the data of Devices. D is Device, or a type that embeds it.
type DevicesData[D any] struct {
	DevicesByToken []D `json:"devicesByToken"`
}

// DeviceListData is the data of DeviceList.
type DeviceListData[D any] struct {
	Devices struct {
		Results    []D `json:"results"`
		Pagination struct {
			TotalRecords int `json:"totalRecords"`
		} `json:"pagination"`
	} `json:"devices"`
}

// DeviceStatesData is the data of DeviceStates. S is DeviceState, or a type with its fields.
type DeviceStatesData[S any] struct {
	DeviceStatesByDeviceToken []S `json:"deviceStatesByDeviceToken"`
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

// MQTT5FrontendPrincipal names the MQTT 5 Preview listener's broker login. It is not a platform
// area: the listener mounts no instance document, opens no database and mints no service token.
// Its one broker login is the second publisher (after the broker's own MQTT gateway) that may put
// a message on a device subject, which is what makes that login worth naming on its own.
const MQTT5FrontendPrincipal = "mqtt5-frontend"

// mqtt5AuthorizeLeaf is the leaf of the MQTT 5 listener's authorization door.
const mqtt5AuthorizeLeaf = ".mqtt5-authorize"

// MQTT5AuthorizeSubject is the subject the MQTT 5 listener sends a device's sealed CONNECT on and
// device-management's callout responder answers: "$DC.{instance}.mqtt5-authorize". It sits under
// controlSubjectRoot, outside every stream's capture space, so no stream can store a request (it
// carries a device's password, sealed) and replay it.
//
// The broker's own callout door ($SYS.REQ.USER.AUTH) cannot be reused: no client may publish on
// it. This is a second door onto the same decision, and only the listener's login may publish on
// it (natsauth.MQTT5FrontendPermissions; no other login's allow-list names it).
func MQTT5AuthorizeSubject(instanceId string) string {
	return controlSubjectRoot + instanceId + mqtt5AuthorizeLeaf
}

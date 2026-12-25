// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"strings"
	"time"

	"github.com/nats-io/nkeys"
)

// MQTT5FrontendPrincipal names the MQTT 5 Preview listener's broker login. It is not a platform
// area: the listener mounts no instance document, opens no database and mints no service token.
// Its one broker login is the second publisher (after the broker's own MQTT gateway) that may put
// a message on a device subject, which is what makes that login worth naming on its own.
const MQTT5FrontendPrincipal = "mqtt5-frontend"

const (
	mqtt5AuthorizeLeaf = ".mqtt5-authorize"
	mqtt5HealthLeaf    = ".mqtt5-health"
	mqtt5PolicyLeaf    = ".mqtt5-policy"
	// The replay-store protocol needs its own routes. A probe answered by a
	// compatible responder must never qualify a mixed CONNECT queue.
	mqtt5DoorVersion = ".v3"
	// The policy question's own route (MQTT5PolicySubject).
	mqtt5PolicyVersion = ".v1"
)

// MQTT5AuthorizeSubject is the subject the MQTT 5 listener sends a device's sealed CONNECT on and
// device-management's compatible callout responders answer. It sits under
// controlSubjectRoot, outside every stream's capture space, so no stream can store a request (it
// carries a device's password, sealed) and replay it.
//
// The broker's own callout door ($SYS.REQ.USER.AUTH) cannot be reused: no client may publish on
// it. This is a second door onto the same decision, and only the listener's login may publish on
// it (natsauth.MQTT5FrontendPermissions; no other login's allow-list names it).
func MQTT5AuthorizeSubject(instanceId string) string {
	return controlSubjectRoot + instanceId + mqtt5AuthorizeLeaf + mqtt5DoorVersion
}

// MQTT5HealthSubject has a separate subscription from device CONNECTs.
func MQTT5HealthSubject(instance string) string {
	return controlSubjectRoot + instance + mqtt5HealthLeaf + mqtt5DoorVersion
}

// MQTT5PolicySubject carries a listener's question about one tenant's control mode, and nothing
// else. It is versioned and has its own subscriptions, apart from the CONNECT doors: a
// device-management pod of v1.18 or earlier subscribes only to the CONNECT and health doors, and
// drops a question it cannot decode, so a question here never reaches one; and a burst of
// CONNECTs cannot take the slots the questions are answered from.
// Bump mqtt5PolicyVersion whenever a responder of the previous version would misread a question.
func MQTT5PolicySubject(instance string) string {
	return controlSubjectRoot + instance + mqtt5PolicyLeaf + mqtt5PolicyVersion
}

// MQTT5PublishSubjects lists the listener's live QoS 0 uplink routes.
func MQTT5PublishSubjects(instance string, rawUplinks bool) []string {
	var subjects []string
	for _, r := range mqtt5Routes(instance) {
		if r.lane != MQTT5LaneRawUplinks || rawUplinks {
			subjects = append(subjects, r.pattern)
		}
	}
	return subjects
}

// MQTT5SubscribeSubjects lists enabled live downlink routes.
func MQTT5SubscribeSubjects(instance string) []string {
	return []string{
		DeviceScopedSubject(instance, "*", SubjectDeviceCommands, "*"),
		DeviceScopedSubject(instance, "*", SubjectDeviceDesired, "*"),
		GatewayNoticesSubject(instance, "*", "*"),
		GatewayAcceptsSubject(instance, "*", "*"),
	}
}

// MQTT5DoorWindow bounds the life of a sealed authorization request.
const MQTT5DoorWindow = 4 * time.Second

// MQTT5DoorClockSkew is how far a listener's clock may run ahead of a responder's before the
// responder refuses its requests as too far in the future. The listener stamps its deadline at
// exactly its own now + MQTT5DoorWindow, so without an allowance any listener ahead of the
// responder by more than the transit time would have every CONNECT and probe dropped. The replay
// store must keep an entry for at least MQTT5DoorWindow + 2*MQTT5DoorClockSkew.
const MQTT5DoorClockSkew = time.Second

// MQTT5DownlinkPolicyLease is how long a listener may act on one answer about a tenant's control
// mode, counted from the moment it asked. It also bounds the wait for that answer, so like every
// door budget it has to exceed MQTT5DoorClockSkew by the responder's working time. Evidence that a
// staged tenant's listener sessions have drained must wait at least this long after the stage.
const MQTT5DownlinkPolicyLease = MQTT5DoorClockSkew + 2*time.Second

// MQTT5DoorRequest binds the sealed credentials to a particular requester and inbox.
type MQTT5DoorRequest struct {
	Instance string    `json:"instance"`
	Reply    string    `json:"reply"`
	Deadline time.Time `json:"deadline"`
	Probe    bool      `json:"probe,omitempty"`
	Username string    `json:"username,omitempty"`
	Password []byte    `json:"password,omitempty"`
	ClientID string    `json:"clientId,omitempty"`
	UserNkey string    `json:"userNkey"` // fresh user key also serves as the nonce

	// PolicyTenant asks for that tenant's control mode in place of a CONNECT decision. Only a
	// listener that can enforce control claims sets it, and only on MQTT5PolicySubject. A CONNECT
	// door drops a request whose PolicyTenant is non-empty, and the policy route one whose
	// PolicyTenant is empty; an omitted, empty or null field all read as empty.
	PolicyTenant string `json:"policyTenant,omitempty"`
}

// Valid reports whether r is a current request for this instance and inbox, judged by the
// responder's clock now. A deadline up to MQTT5DoorClockSkew beyond the window is accepted.
func (r MQTT5DoorRequest) Valid(instance, reply string, now time.Time) bool {
	prefix := InboxPrefix(MQTT5FrontendPrincipal) + "."
	token, ok := strings.CutPrefix(reply, prefix)
	return r.Instance == instance && r.Reply == reply && ok && token != "" &&
		!strings.ContainsAny(token, ".*> \r\n\t") && nkeys.IsValidPublicUserKey(r.UserNkey) &&
		r.Deadline.After(now) && !r.Deadline.After(now.Add(MQTT5DoorWindow+MQTT5DoorClockSkew))
}

func MQTT5NonceSubject(instance, nonce string) string {
	return controlSubjectRoot + instance + ".mqtt5-nonce." + nonce
}

func MQTT5ReplayStream(instance string) string { return StreamName(instance, "mqtt5-replay") }

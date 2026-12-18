// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

// BridgeTrigger pins pg_trigger and its same-schema, no-argument, volatile,
// invoker PL/pgSQL trigger function. SourceSHA256 covers raw pg_proc.prosrc
// including whitespace. Require no WHEN, column filter, arguments, transition
// tables or function settings except the two explicit usage exceptions below.
type BridgeTrigger struct {
	GuardTrigger
	Enabled, Function, SourceSHA256 string
	NewTable, SearchPath            string
}

// BridgeTriggersV20 returns a fresh snapshot of the v1.17 ARMED predecessor
// expected on the v1.18 bridge. Recheck the published v1.18 catalog before
// qualification. OTA has no predecessor guard. Unknown owners fail closed.
//
// Under the swap locks require the exact set on these relations AND the
// GuardContract.Inspect ARMED checks (including the stage, SHADOW constraints,
// nullable epoch and CD verdict stamps). Also require validated revision >= 0
// and no marker defaults, including dc.dispatch_nonce and the enqueue marker.
// A replay may instead match the complete owner-specific final catalog.
// Never accept a dormant, historical dispatch writer or mixed installation.
func BridgeTriggersV20(owner string) ([]BridgeTrigger, error) {
	switch owner {
	case DeviceManagement:
		return []BridgeTrigger{
			{
				GuardTrigger: GuardTrigger{"entity_attributes", "dc_enforce_control_write", 31},
				Enabled:      "A", Function: "dc_require_control_write",
				SourceSHA256: "3ce887fb439eb39b86aa6ff49b9facbfc477abed2b7f54d309f05320c65f85d5",
			},
			{
				GuardTrigger: GuardTrigger{"entity_attributes", "dc_enforce_attr_protocol", 31},
				Enabled:      "A", Function: "dc_require_attr_protocol",
				SourceSHA256: "fcaf3b5e6ea26d6c662f3f69b15acf56b7681447fce2f6a2b12b842b0cbb8772",
			},
			{
				GuardTrigger: GuardTrigger{"entity_attributes", "dc_enforce_attr_protocol_origin", 31},
				Enabled:      "A", Function: "dc_require_attr_protocol_origin",
				SourceSHA256: "4a444a23c3d3ecddd35eed089a915b406f61ef05718f4f27a5ad0d6d9e1edca4",
			},
		}, nil
	case CommandDelivery:
		const armed = "25696639c7c0bfe747e78541257441b19ab61088ef656cb1844836970fbb14ab"
		return []BridgeTrigger{
			{
				GuardTrigger: GuardTrigger{"commands", "dc_enforce_dispatch_control_v2", 23},
				Enabled:      "A", Function: "dc_require_dispatch_control_v2", SourceSHA256: armed,
			},
			{
				GuardTrigger: GuardTrigger{"command_control_verdicts", "dc_lock_dispatch_coverage", 23},
				Enabled:      "A", Function: "dc_require_dispatch_control_v2", SourceSHA256: armed,
			},
			{
				GuardTrigger: GuardTrigger{"commands", "dc_enforce_dispatch_control", 23},
				Enabled:      "D", Function: "dc_require_dispatch_control",
				SourceSHA256: "4b506181c42e5982cd8ac1cc9a659b0adb86338c1bcf163e484985abbf4a5cd7",
			},
			{
				GuardTrigger: GuardTrigger{"commands", "count_usage_commands", 4},
				Enabled:      "O", Function: "count_usage_commands",
				SourceSHA256: "05e9840e289ff3f1e70f78679c6fac7574ead83989ff98d0902605028072bf1c",
				NewTable:     "usage_admitted_commands", SearchPath: "pg_catalog",
			},
		}, nil
	case UpdateManagement:
		return nil, nil
	default:
		return nil, ErrInvalidEvidence
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import "fmt"

// MQTT5PreviewLoginUsers are the MQTT 5 Preview's three broker logins: the listener and the
// handoff worker in MQTT5_PREVIEW, and the broker-admin hook's in MQTT5_OPS.
func MQTT5PreviewLoginUsers() []string {
	return []string{MQTT5PreviewListenerUser, MQTT5PreviewWorkerUser, MQTT5OpsUser}
}

// MQTT5PreviewLogins completes the Preview's three logins. A login with a password in existing is
// REUSED, with the first hash that still verifies it, taken from each of hashes in turn (a caller
// passes the running broker's before the ones it recorded), else a fresh hash of the same password;
// a login with none is MINTED.
//
// 🔑 INTRODUCED, NOT EVOLVED, as WithLogins: a Preview login is absent from every instance until
// the Preview is first activated, and nothing authenticates with it until the broker is told, so
// minting it replaces nothing. A password that is present is NEVER replaced, one login at a time.
//
// existing and every map in hashes are keyed by username, as is the result.
func MQTT5PreviewLogins(existing map[string]string, hashes ...map[string]string) (map[string]Login, error) {
	out := make(map[string]Login, 3)
	for _, user := range MQTT5PreviewLoginUsers() {
		if pw := existing[user]; pw != "" {
			candidates := make([]string, 0, len(hashes))
			for _, h := range hashes {
				candidates = append(candidates, h[user])
			}
			hash, err := reuseOrRehash(pw, candidates...)
			if err != nil {
				return nil, fmt.Errorf("hashing the MQTT 5 Preview broker login %s: %w", user, err)
			}
			out[user] = Login{User: user, Password: pw, PasswordBcrypt: hash}
			continue
		}
		pw, hash, err := generateSysPassword()
		if err != nil {
			return nil, fmt.Errorf("minting the MQTT 5 Preview broker login %s: %w", user, err)
		}
		out[user] = Login{User: user, Password: pw, PasswordBcrypt: hash}
	}
	return out, nil
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scenarioverify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

// cleanReplacement models the scheduled replacement as the build under test answers it: refused and
// changing nothing while replaceDevice is withheld, a handover once it is available.
func (d *day) cleanReplacement() {
	if sim.HarborpulseReplacementWithheld {
		d.cleanReplacementWithheld()
		return
	}
	d.cleanReplacementAvailable()
}

// cleanReplacementWithheld is the refused replacement: no record, the original credential still
// enabled and accepted (the probe's battery reading stored), and the gauge reporting throughout.
func (d *day) cleanReplacementWithheld() {
	original, _ := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
	device := ReplacementDevice{ID: "gauge-id", Token: sim.HarborpulseReplacementDevice, ExternalID: sim.HarborpulseReplacementExternalID}
	d.s5.ReplacementWithheld = true
	d.s5.Ledger.Replacement = nil
	d.s5.Ledger.ReplacementWithheld = &sim.ScenarioReplacementWithheld{Device: device.Token, At: at(12.5).Format(time.RFC3339Nano), Refusal: sim.HarborpulseReplacementWithheldRefusal}
	s := ReplacementEvidence{Device: &device, ProbeStatus: 202, ProbeAt: at(27), Credentials: map[string]ReplacementCredential{}}
	c := ReplacementCredential{Token: original, Enabled: true}
	c.Device.Token = device.Token
	s.Credentials[original] = c
	for h := 12.0; h < WatchTo; h += 0.5 {
		s.Readings = append(s.Readings, Reading{Name: sim.HarborpulseWaterLevelKey, At: at(h).Add(time.Second), Value: 1})
	}
	s.Readings = append(s.Readings, Reading{Name: sim.HarborpulseBatteryKey, At: at(27), Value: 3.14159})
	d.s5.Replacement = s
}

// cleanReplacementAvailable is the handover a build with replaceDevice available performs.
func (d *day) cleanReplacementAvailable() {
	d.s5.ReplacementWithheld = false
	d.s5.Ledger.ReplacementWithheld = nil
	old, _ := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
	next := sim.HarborpulseReplacementDevice + "-replacement"
	device := ReplacementDevice{ID: "gauge-id", Token: sim.HarborpulseReplacementDevice, ExternalID: sim.HarborpulseReplacementExternalID}
	r := ReplacementRecord{Device: device, OccurredTime: at(12.5).Format(time.RFC3339Nano), UnitIdentifier: sim.HarborpulseReplacementUnit(1), RetiredCredentialTokens: []string{old}, NewCredentialToken: next}
	d.s5.Ledger.Replacement = &sim.ScenarioReplacement{Device: device.Token, At: r.OccurredTime, UnitIdentifier: r.UnitIdentifier, RetiredCredentialTokens: r.RetiredCredentialTokens, NewCredentialToken: next}
	s := ReplacementEvidence{Device: &device, Records: []ReplacementRecord{r}, ProbeStatus: 401, Credentials: map[string]ReplacementCredential{}}
	for _, token := range []string{old, next} {
		c := ReplacementCredential{Token: token, Enabled: token == next}
		c.Device.Token = device.Token
		s.Credentials[token] = c
	}
	for h := 12.0; h < WatchTo; h += 0.5 {
		s.Readings = append(s.Readings, Reading{Name: sim.HarborpulseWaterLevelKey, At: at(h).Add(time.Second), Value: 1})
	}
	d.s5.Replacement = s
}

// availableDay is cleanDay with replaceDevice available: the handover the later slices restore.
func availableDay() *day {
	d := cleanDay()
	d.cleanReplacementAvailable()
	return d
}

// The withheld build's controls, as the live rig plants them. replacement-new-device declares a
// replacement on a separate device although the mutation is withheld; replacement-old-credential-
// left-live, under a withheld build, retires the original credential although the refusal must
// change nothing.
func TestEachS5ReplacementControlModelsLiveEvidenceWhileWithheld(t *testing.T) {
	t.Run(sim.HarborpulseDefectReplacementOldCredentialLeftLive, func(t *testing.T) {
		evaluateOneRed(t, InvReplacementCredential, "disabled", func(d *day) {
			d.cleanReplacementWithheld()
			original, _ := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
			c := d.s5.Replacement.Credentials[original]
			c.Enabled = false
			d.s5.Replacement.Credentials[original] = c
			d.s5.Replacement.ProbeStatus = 401
		})
	})
	t.Run(sim.HarborpulseDefectReplacementRequestedCredentialCreated, func(t *testing.T) {
		// The refusal is recorded and the original stays live, yet the incoming credential the
		// request named was written: a half-done swap the original's checks alone would pass.
		evaluateOneRed(t, InvReplacementCredential, "requested incoming credential", func(d *day) {
			d.cleanReplacementWithheld()
			requested := sim.HarborpulseReplacementRequestedCredential(sim.HarborpulseReplacementDevice)
			c := ReplacementCredential{Token: requested, Enabled: true}
			c.Device.Token = sim.HarborpulseReplacementDevice
			d.s5.Replacement.Credentials[requested] = c
		})
	})
	t.Run(sim.HarborpulseDefectReplacementNewDevice, func(t *testing.T) {
		// The declared replacement also voids the refusal the credential invariant judges.
		evaluateRed(t, InvReplacementIdentity, "withheld", []string{InvReplacementCredential}, func(d *day) {
			d.cleanReplacementWithheld()
			d.s5.Ledger.ReplacementWithheld = nil
			d.s5.Ledger.Replacement = &sim.ScenarioReplacement{Device: sim.HarborpulseReplacementSeparateDevice, At: at(12.5).Format(time.RFC3339Nano)}
		})
	})
}

// The two ways the withheld state can be wrong, each red. A build that still withholds replacement
// but let one through; and, the control for the slices that re-enable it, a build expected to
// replace that refused with the withheld message.
func TestS5ReplacementWithheldStateIsJudged(t *testing.T) {
	d := cleanDay()
	d.cleanReplacementWithheld()
	if err := replacementIdentity(d.observe()); err != nil {
		t.Fatalf("clean withheld identity: %v", err)
	}
	if err := replacementCredential(d.observe()); err != nil {
		t.Fatalf("clean withheld credential: %v", err)
	}
	through := availableDay()
	through.s5.ReplacementWithheld = true
	if err := replacementIdentity(through.observe()); err == nil || !strings.Contains(err.Error(), "withheld") {
		t.Fatalf("a replacement that went through on a withheld build passed: %v", err)
	}
	refused := cleanDay()
	refused.cleanReplacementWithheld()
	refused.s5.ReplacementWithheld = false
	if err := replacementIdentity(refused.observe()); err == nil || !strings.Contains(err.Error(), "expects replacement to be available") {
		t.Fatalf("an unexpected refusal on a build that replaces passed: %v", err)
	}
	for name, mutate := range map[string]func(*S5){
		"record":   func(s *S5) { s.Replacement.Records = []ReplacementRecord{{}} },
		"message":  func(s *S5) { s.Ledger.ReplacementWithheld.Refusal = "some other failure" },
		"late":     func(s *S5) { s.Ledger.ReplacementWithheld.At = at(12.5).Add(time.Minute).Format(time.RFC3339Nano) },
		"early":    func(s *S5) { s.Ledger.ReplacementWithheld.At = at(12.5).Add(-time.Second).Format(time.RFC3339Nano) },
		"gap":      func(s *S5) { s.Replacement.Readings = s.Replacement.Readings[2:] },
		"missing":  func(s *S5) { s.Ledger.ReplacementWithheld = nil },
		"probe":    func(s *S5) { s.Replacement.ProbeStatus = 401 },
		"no-after": func(s *S5) { s.Replacement.Readings = s.Replacement.Readings[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			d := cleanDay()
			d.cleanReplacementWithheld()
			mutate(&d.s5)
			if replacementIdentity(d.observe()) == nil && replacementCredential(d.observe()) == nil {
				t.Fatal("a wrong withheld refusal passed both invariants")
			}
		})
	}
}

func TestEachS5ReplacementControlModelsLiveEvidence(t *testing.T) {
	t.Run(sim.HarborpulseDefectReplacementOldCredentialLeftLive, func(t *testing.T) {
		evaluateOneRed(t, InvReplacementCredential, "enabled", func(d *day) {
			d.cleanReplacementAvailable()
			old, _ := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
			c := d.s5.Replacement.Credentials[old]
			c.Enabled = true
			d.s5.Replacement.Credentials[old] = c
			d.s5.Replacement.ProbeStatus = 202
			d.s5.Replacement.ProbeAt = at(27)
			d.s5.Replacement.Readings = append(d.s5.Replacement.Readings, Reading{Name: sim.HarborpulseBatteryKey, At: at(27), Value: 3.14159})
		})
	})
	t.Run(sim.HarborpulseDefectReplacementNewDevice, func(t *testing.T) {
		// Retiring the original gauge and moving its stream also moves its flood
		// alarm, MQTT bulletins and duty pages. The East-only correlation/webhook
		// and the acknowledged north-2 control retain their evidence.
		evaluateRed(t, InvReplacementIdentity, "records", []string{InvFloodEscalates, InvMQTTBulletin, InvNotifyEscalates}, func(d *day) {
			d.cleanReplacementAvailable()
			old, next := sim.HarborpulseReplacementDevice, sim.HarborpulseReplacementSeparateDevice
			d.s5.Replacement.Records = nil
			// The new logical device did not exist before the replacement beat.
			d.s5.Replacement.Readings = d.s5.Replacement.Readings[1:]
			d.s5.Ledger.Replacement.Device = next
			newToken, _ := sim.DeriveDeviceCredential(1, next)
			delete(d.s5.Replacement.Credentials, d.s5.Ledger.Replacement.NewCredentialToken)
			d.s5.Ledger.Replacement.NewCredentialToken = newToken
			c := ReplacementCredential{Token: newToken, Enabled: true}
			c.Device.Token = next
			d.s5.Replacement.Credentials[newToken] = c
			for i := range d.alarms {
				if d.alarms[i].device == old {
					d.alarms[i].device = next
					d.alarms[i].token = "a-" + next
				}
			}
			d.s3.Attempts["a-"+next] = d.s3.Attempts["a-"+old]
			delete(d.s3.Attempts, "a-"+old)
			for i := range d.s3.Attempts["a-"+next] {
				d.s3.Attempts["a-"+next][i].AlarmToken = "a-" + next
			}
			for i := range d.s3.Sink.Messages {
				d.s3.Sink.Messages[i].Payload = strings.ReplaceAll(d.s3.Sink.Messages[i].Payload, old, next)
			}
			for i := range d.s3.Sink.Mail {
				d.s3.Sink.Mail[i].Data = strings.ReplaceAll(d.s3.Sink.Mail[i].Data, old, next)
			}
		})
	})
}

func TestS5ReplacementIdentityGuards(t *testing.T) {
	for name, mutate := range map[string]func(*S5){
		"unit":     func(s *S5) { s.Replacement.Records[0].UnitIdentifier = "other" },
		"id":       func(s *S5) { s.Replacement.Records[0].Device.ID = "other" },
		"external": func(s *S5) { s.Replacement.Device.ExternalID = "other" },
		"twice":    func(s *S5) { s.Replacement.Records = append(s.Replacement.Records, s.Replacement.Records[0]) },
		"before":   func(s *S5) { s.Replacement.Readings = s.Replacement.Readings[1:] },
		"after":    func(s *S5) { s.Replacement.Readings = s.Replacement.Readings[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			d := availableDay()
			mutate(&d.s5)
			if replacementIdentity(d.observe()) == nil {
				t.Fatal("invalid replacement identity passed")
			}
		})
	}
}

func TestS5ReplacementCredentialGuards(t *testing.T) {
	for name, mutate := range map[string]func(*S5){
		"probe": func(s *S5) { s.Replacement.ProbeStatus = 202 },
		"new-disabled": func(s *S5) {
			token := s.Ledger.Replacement.NewCredentialToken
			c := s.Replacement.Credentials[token]
			c.Enabled = false
			s.Replacement.Credentials[token] = c
		},
		"retired-mismatch": func(s *S5) { s.Replacement.Records[0].RetiredCredentialTokens = []string{"other"} },
		"no-after":         func(s *S5) { s.Replacement.Readings = s.Replacement.Readings[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			d := availableDay()
			mutate(&d.s5)
			if replacementCredential(d.observe()) == nil {
				t.Fatal("invalid replacement credential passed")
			}
		})
	}
}

func TestS5ReplacementProbeClassificationAndRetry(t *testing.T) {
	for _, status := range []int{401, 202, 400, 403, 500, 503} {
		if (classifyReplacementProbe(status) == nil) != (status == 401 || status == 202) {
			t.Fatalf("status %d classification", status)
		}
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/instance/tenant/events" {
			t.Error("probe did not use the real ingress event route")
		}
		calls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		_, secret := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
		if body["credentialId"] != secret || body["device"] != sim.HarborpulseReplacementDevice {
			t.Error("probe did not use original credential")
		}
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		w.WriteHeader(401)
	}))
	defer server.Close()
	r := &Reader{http: server.Client(), seed: 1, ingress: server.URL + "/instance/tenant/events", endpoints: sim.Endpoints{Ingress: server.URL}}
	start := time.Now()
	status, _, err := r.probeOldCredential(context.Background())
	if err != nil || status != 401 || calls != 2 || time.Since(start) < time.Second {
		t.Fatalf("probe=%d calls=%d err=%v", status, calls, err)
	}
}

func TestReplacementVerifierDocuments(t *testing.T) {
	schema := servedSchema(t, "device-management")
	for _, doc := range []struct {
		q string
		v map[string]any
	}{
		{queryReplacementDevice, map[string]any{"tokens": []string{"g"}}},
		{queryReplacementCredentials, map[string]any{"tokens": []string{"c"}}},
		{queryReplacements, map[string]any{"c": map[string]any{"pageNumber": 1, "pageSize": 100, "device": "g"}}},
	} {
		if errs := schema.ValidateWithVariables(doc.q, doc.v); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
}

// TestReplacementInstantIsComparedAsAnInstant is the live finding from the rig: replaceDevice
// answers occurredTime with the server clock's nanoseconds and the stored record reads back at
// the store's microseconds, so the two strings of ONE replacement differ. That is not a second
// replacement; an instant a whole second away is.
func TestReplacementInstantIsComparedAsAnInstant(t *testing.T) {
	d := availableDay()
	stored := at(12.5).Add(123456 * time.Microsecond)
	d.s5.Replacement.Records[0].OccurredTime = stored.Format(time.RFC3339Nano)
	d.s5.Ledger.Replacement.At = stored.Add(789 * time.Nanosecond).In(time.FixedZone("x", 3600)).Format(time.RFC3339Nano)
	if err := replacementIdentity(d.observe()); err != nil {
		t.Fatalf("one replacement at two precisions judged different: %v", err)
	}
	d.s5.Ledger.Replacement.At = stored.Add(time.Second).Format(time.RFC3339Nano)
	if replacementIdentity(d.observe()) == nil {
		t.Fatal("a declared instant a second away passed")
	}
}

// Ingress answers 202 to a disabled credential that keeps failing, and nothing is stored. After a
// refusal that is no lack of evidence: the credential reads back disabled and the judge says so,
// stored or not. An enabled credential whose probe was not stored still gives no verdict.
func TestAProbeOfTheOriginalCredentialAfterARefusal(t *testing.T) {
	wait := replacementProbeWait
	replacementProbeWait = time.Millisecond
	t.Cleanup(func() { replacementProbeWait = wait })
	original, _ := sim.DeriveDeviceCredential(1, sim.HarborpulseReplacementDevice)
	for name, c := range map[string]struct {
		enabled, stored bool
		readErr, red    string
	}{
		"disabled, not stored": {false, false, "", "disabled"},
		"disabled, stored":     {false, true, "", "disabled"},
		"enabled, not stored":  {true, false, "not yet stored: no verdict", ""},
		"enabled, stored":      {true, true, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := cleanDay()
			fixture.cleanReplacementWithheld()
			readings := fixture.s5.Replacement.Readings
			probed := ""
			ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Payload struct {
						Entries []struct{ OccurredTime string }
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Payload.Entries) != 1 {
					t.Errorf("probe body: %v %+v", err, body)
				} else {
					probed = body.Payload.Entries[0].OccurredTime
				}
				w.WriteHeader(http.StatusAccepted)
			}))
			t.Cleanup(ingress.Close)
			r := s5ReaderServer(t, func(doc string, _ map[string]json.RawMessage) (any, int) {
				page := func(rows ...any) any {
					return map[string]any{"results": rows, "pagination": map[string]any{"totalRecords": len(rows)}}
				}
				switch {
				case strings.Contains(doc, "devicesByToken("):
					return map[string]any{"devicesByToken": []any{fixture.s5.Replacement.Device}}, 0
				case strings.Contains(doc, "deviceReplacements("):
					return map[string]any{"deviceReplacements": page()}, 0
				case strings.Contains(doc, "deviceCredentialsByToken("):
					cred := fixture.s5.Replacement.Credentials[original]
					cred.Enabled = c.enabled
					return map[string]any{"deviceCredentialsByToken": []any{cred}}, 0
				case strings.Contains(doc, "measurementEvents("):
					if !c.stored {
						return map[string]any{"measurementEvents": page()}, 0
					}
					return map[string]any{"measurementEvents": page(map[string]any{"deviceToken": sim.HarborpulseReplacementDevice,
						"occurredTime": probed, "name": sim.HarborpulseBatteryKey, "value": 3.14159})}, 0
				}
				t.Errorf("unexpected %s", doc)
				return nil, http.StatusInternalServerError
			})
			r.seed, r.http, r.ingress = 1, ingress.Client(), ingress.URL
			r.endpoints.DeviceMgmtGraphQL, r.events = r.endpoints.UpdateMgmtGraphQL, r.endpoints.UpdateMgmtGraphQL
			o := fixture.observe()
			o.S5.Replacement = ReplacementEvidence{}
			err := readReplacement(t.Context(), r, &o)
			if c.readErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.readErr) {
					t.Fatalf("read = %v, want %q", err, c.readErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("no evidence: %v", err)
			}
			o.S5.Replacement.Readings = readings // the day's stream, which this server does not serve
			err = replacementCredential(o)
			if c.red == "" && err != nil || c.red != "" && (err == nil || !strings.Contains(err.Error(), c.red)) {
				t.Fatalf("judged %v, want %q", err, c.red)
			}
		})
	}
}

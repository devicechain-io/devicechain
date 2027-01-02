// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"errors"
	"slices"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dcctl/product"
)

const createDevices = `mutation($rows:[DeviceImportRow!]!) {
	importDevices(rows:$rows, mode:NONE, dryRun:false) { dryRun rows { row token outcome } }
}`

const readDevices = `query($tokens:[String!]!) {
	devicesByToken(tokens:$tokens) { token id createdAt name deviceType { token } }
}`

var uncertainDevice = errors.New("cannot verify device import or approved fields")

// DeviceReceipt entries follow dry-run order. A fingerprint alone records
// verified absence and intent. Only exact readback can complete that intent.
type DeviceReceipt struct {
	Fingerprint string
	ID          uint64
	CreatedAt   string
	Failure     string `json:",omitempty"`
}

func (r DeviceReceipt) resolved() bool {
	return r.ID != 0 || r.Failure != ""
}

func (j *Journal) readBatch(ctx context.Context, client product.Client, endpoint string, batch []object) (map[string]DeviceReceipt, error) {
	tokens := make([]string, len(batch))
	for i, row := range batch {
		tokens[i] = row["token"].(string)
	}
	var data struct {
		DevicesByToken []struct {
			deviceidentity.Row
			Name       string
			DeviceType struct{ Token string }
		}
	}
	ids, err := deviceidentity.Lookup(ctx, tokens, func(ctx context.Context, tokens []string) (deviceidentity.Answer, error) {
		err := client.Query(ctx, endpoint, readDevices, object{"tokens": tokens}, &data)
		answer := deviceidentity.Answer{OmittedAreAbsent: true}
		if data.DevicesByToken != nil {
			answer.Rows = make([]deviceidentity.Row, len(data.DevicesByToken))
			for i, row := range data.DevicesByToken {
				answer.Rows[i] = row.Row
			}
		}
		return answer, err
	}, true)
	if err != nil {
		return nil, uncertainDevice
	}
	found := map[string]DeviceReceipt{}
	for _, row := range data.DevicesByToken {
		fields := object{"token": row.Token, "deviceTypeToken": row.DeviceType.Token, "name": row.Name}
		found[row.Token] = DeviceReceipt{Fingerprint: j.fingerprint(fields), ID: ids[row.Token].ID, CreatedAt: row.CreatedAt}
	}
	return found, nil
}

func importRows(ctx context.Context, client product.Client, endpoint string, batch []object, dry bool) ([]string, error) {
	query := preview
	if !dry {
		query = createDevices
	}
	var result struct {
		ImportDevices struct {
			DryRun *bool
			Rows   []struct {
				Row            int
				Token, Outcome string
			}
		}
	}
	err := client.Query(ctx, endpoint, query, object{"rows": batch}, &result)
	got := result.ImportDevices
	if err != nil {
		return nil, destinationError(err, uncertainDevice)
	}
	if got.DryRun == nil || *got.DryRun != dry || len(got.Rows) != len(batch) {
		return nil, refusedCheck
	}
	reasons := make([]string, len(batch))
	for i, row := range got.Rows {
		if row.Row != i+1 || row.Token != batch[i]["token"] {
			return nil, refusedCheck
		}
		switch row.Outcome {
		case "CREATED":
			reasons[i] = "dry run"
		case "EXISTS":
			if !dry {
				reasons[i] = "exists"
				continue
			}
			reasons[i] = "collision"
		case "CONFLICT":
			reasons[i] = "collision"
		case "INVALID":
			reasons[i] = "invalid row"
		case "REFUSED":
			reasons[i] = "refused row"
		default:
			return nil, refusedCheck
		}
	}
	return reasons, nil
}

func dryRun(ctx context.Context, client product.Client, endpoint string, rows []object, reasons map[string]string) error {
	for batch := range slices.Chunk(rows, checkBatch) {
		outcomes, err := importRows(ctx, client, endpoint, batch, true)
		if err != nil {
			return err
		}
		for i, reason := range outcomes {
			reasons[batch[i]["token"].(string)] = reason
		}
	}
	return nil
}

func (d Destination) devices(ctx context.Context, client product.Client, endpoint string, rows []object, reasons map[string]string, recheck func() error) error {
	j := d.Journal
	n := len(j.Devices)
	if n > len(rows) || n < len(rows) && n%checkBatch != 0 {
		return uncertainDevice
	}
	// Resolve every prior intent before previewing the untouched suffix.
	previous := j.Devices
	for batch := range slices.Chunk(rows[:n], checkBatch) {
		receipts := previous[:len(batch)]
		if err := d.settle(ctx, client, endpoint, batch, receipts, reasons); err != nil {
			return err
		}
		previous = previous[len(batch):]
		// Only the final, wholly absent intent can rejoin the dry run.
		// settle has checked every fingerprint and persisted any partial success.
		if d.CreateDevices && len(previous) == 0 && !slices.ContainsFunc(receipts, DeviceReceipt.resolved) {
			n -= len(batch)
		}
	}
	if err := dryRun(ctx, client, endpoint, rows[n:], reasons); err != nil || !d.CreateDevices {
		return err
	}
	for _, row := range rows {
		switch reasons[row["token"].(string)] {
		case "verified device", "dry run":
		default:
			return nil
		}
	}
	for batch := range slices.Chunk(rows[n:], checkBatch) {
		found, err := d.Journal.readBatch(ctx, client, endpoint, batch)
		if err != nil {
			return err
		}
		if len(found) != 0 {
			for token := range found {
				reasons[token] = "collision"
			}
			return nil
		}
		if err := recheck(); err != nil {
			return err
		}
		start := n
		n += len(batch)
		retry := start < len(j.Devices)
		if !retry {
			for _, row := range batch {
				j.Devices = append(j.Devices, DeviceReceipt{Fingerprint: j.fingerprint(row)})
			}
		}
		if d.Save(*j) != nil {
			return uncertainDevice
		}
		outcomes, err := importRows(ctx, client, endpoint, batch, false)
		// A lost reply leaves the absence evidence in force under exclusive
		// access. An explicit refusal vetoes adoption even on the next run.
		rejected := false
		for i := range batch {
			r := &j.Devices[start+i]
			if err == refusedCheck {
				r.Failure = "unverified device"
			} else if err == nil && outcomes[i] == "exists" && !retry {
				r.Failure = "collision"
			} else if err == nil && outcomes[i] != "dry run" && outcomes[i] != "exists" {
				r.Failure = outcomes[i]
			} else {
				continue
			}
			rejected = true
		}
		if rejected && d.Save(*j) != nil {
			return uncertainDevice
		}
		if err := d.settle(ctx, client, endpoint, batch, j.Devices[start:], reasons); err != nil {
			return err
		}
		for _, row := range batch {
			if reasons[row["token"].(string)] != "verified device" {
				return nil
			}
		}
	}
	return nil
}

func (d Destination) settle(ctx context.Context, client product.Client, endpoint string, batch []object, receipts []DeviceReceipt, reasons map[string]string) error {
	found, err := d.Journal.readBatch(ctx, client, endpoint, batch)
	if err != nil {
		return err
	}
	changed := false
	for i, row := range batch {
		token := row["token"].(string)
		r := &receipts[i]
		live := found[token]
		switch {
		case r.Fingerprint != d.Journal.fingerprint(row) || r.ID == 0 && r.CreatedAt != "":
			return uncertainDevice
		case r.Failure != "":
			switch r.Failure {
			case "collision", "invalid row", "refused row", "unverified device":
				reasons[token] = r.Failure
			default:
				return uncertainDevice
			}
		case live.Fingerprint != r.Fingerprint || r.ID != 0 && *r != live:
			reasons[token] = "unverified device"
		default:
			if r.ID == 0 {
				*r = live
				changed = true
			}
			reasons[token] = "verified device"
		}
	}
	if changed && d.CreateDevices && d.Save(*d.Journal) != nil {
		return uncertainDevice
	}
	return nil
}

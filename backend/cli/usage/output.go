// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

type row struct {
	Tenant         string  `json:"tenant"`
	Tier           string  `json:"tier"`
	Day            string  `json:"day"`
	EventsIngested int64   `json:"eventsIngested"`
	DevicesActive  int32   `json:"devicesActive"`
	DevicesPeak    int32   `json:"devicesPeak"`
	DevicesAvg     float64 `json:"devicesAvg"`
	Complete       bool    `json:"complete"`

	AIAdmissions        *int64 `json:"aiAdmissions,omitempty"`
	AIQuality           string `json:"aiQuality,omitempty"`
	ConnectorAdmissions *int64 `json:"connectorAdmissions,omitempty"`
	ConnectorQuality    string `json:"connectorQuality,omitempty"`

	// Unexported so a row marshals without them; the JSON writer appends them
	// after every other field, and only when they were requested.
	dimensions dimensionValues
}

type dimensionValues struct {
	RegisteredDevices *int64 `json:"registeredDevices"`
	CommandsAccepted  *int64 `json:"commandsAccepted"`
}

// Columns and fields keep the order published before the dimensions existed:
// the event figures, then the admissions, and the dimensions last.
func writeRows(w io.Writer, format string, urls Endpoints, dimensions bool, collect func(func(row) error) error) error {
	switch format {
	case "csv":
		cw := csv.NewWriter(w)
		header := []string{"tenant", "tier", "day", "eventsIngested", "devicesActive", "devicesPeak", "devicesAvg", "complete"}
		if urls.AI != "" {
			header = append(header, "aiAdmissions", "aiQuality")
		}
		if urls.Connectors != "" {
			header = append(header, "connectorAdmissions", "connectorQuality")
		}
		if dimensions {
			header = append(header, "registeredDevices", "commandsAccepted")
		}
		if err := cw.Write(header); err != nil {
			return err
		}
		if err := collect(func(r row) error {
			fields := []string{
				r.Tenant, r.Tier, r.Day, strconv.FormatInt(r.EventsIngested, 10),
				strconv.FormatInt(int64(r.DevicesActive), 10), strconv.FormatInt(int64(r.DevicesPeak), 10),
				strconv.FormatFloat(r.DevicesAvg, 'g', -1, 64), strconv.FormatBool(r.Complete),
			}
			if r.AIAdmissions != nil {
				fields = append(fields, strconv.FormatInt(*r.AIAdmissions, 10), r.AIQuality)
			}
			if r.ConnectorAdmissions != nil {
				fields = append(fields, strconv.FormatInt(*r.ConnectorAdmissions, 10), r.ConnectorQuality)
			}
			if dimensions {
				fields = append(fields, formatCount(r.dimensions.RegisteredDevices), formatCount(r.dimensions.CommandsAccepted))
			}
			return cw.Write(fields)
		}); err != nil {
			return err
		}
		cw.Flush()
		return cw.Error()
	case "json":
		separator := "["
		if err := collect(func(r row) error {
			var value any = r
			if dimensions {
				value = struct {
					row
					dimensionValues
				}{r, r.dimensions}
			}
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "%s%s", separator, data); err != nil {
				return err
			}
			separator = ",\n"
			return nil
		}); err != nil {
			return err
		}
		if separator == "[" {
			_, err := io.WriteString(w, "[]\n")
			return err
		}
		_, err := io.WriteString(w, "]\n")
		return err
	default:
		return fmt.Errorf("unsupported usage export format %q", format)
	}
}

func formatCount(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func publish(output string, stdout io.Writer, stage func(io.Writer) error) error {
	dir := ""
	if output != "-" {
		dir = filepath.Dir(output)
	}
	f, err := os.CreateTemp(dir, ".dcctl-usage-*")
	if err != nil {
		return fmt.Errorf("create staged export: %w", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := stage(f); err != nil {
		return err
	}
	if output == "-" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("rewind staged export: %w", err)
		}
		if _, err := io.Copy(stdout, f); err != nil {
			return fmt.Errorf("publish export to stdout: %w", err)
		}
		return nil
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync staged export: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close staged export: %w", err)
	}
	if err := os.Rename(f.Name(), output); err != nil {
		return fmt.Errorf("publish export to %q: %w", output, err)
	}
	return nil
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/core"
)

func measurementBody(n int) []byte {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"measurements":{"m%d":"%d"}}`, i, i)
	}
	return []byte(fmt.Sprintf(`{"device":"d1","eventType":"Measurement","payload":{"entries":[%s]}}`, b.String()))
}

// Build the shipped decoder and prove its platform boundary.
func TestReadingCeilingInShippedDecoder(t *testing.T) {
	saved := Configuration
	t.Cleanup(func() { Configuration = saved })
	Configuration = config.NewEventSourcesConfiguration()
	if err := core.LoadConfiguration(nil, Configuration); err != nil {
		t.Fatal(err)
	}
	d, err := createDecoder(config.EventSource{Id: "src", Type: "mqtt",
		Decoder: config.EventDecoder{Type: processor.DECODER_TYPE_JSON}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Decode(measurementBody(257), time.Time{}); !errors.Is(err, model.ErrTooManyReadings) {
		t.Errorf("the shipped decoder must refuse 257 readings, got %v", err)
	}
	if _, _, err := d.Decode(measurementBody(256), time.Time{}); err != nil {
		t.Errorf("the shipped decoder must accept 256 readings, got %v", err)
	}
}

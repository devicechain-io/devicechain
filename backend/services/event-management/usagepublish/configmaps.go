// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagepublish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/devicechain-io/dc-microservice/incluster"
	"github.com/devicechain-io/dc-microservice/usagereport"
)

// Mount is where the chart projects the publisher's own credential: a token for a
// ServiceAccount that may get and patch the usage report ConfigMaps and nothing else.
const Mount = "/var/run/devicechain/usage-reports"

// slotStore reads and replaces the document of one slot.
type slotStore interface {
	// read returns the slot's document, nil when it is empty, and the version to write against.
	read(ctx context.Context, slot int) (raw []byte, version string, err error)
	// write replaces the document if the slot is still at version. A nil document empties it.
	write(ctx context.Context, slot int, raw []byte, version string) error
}

type configMaps struct {
	cluster  *incluster.Cluster
	instance string
}

type configMap struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	BinaryData map[string][]byte `json:"binaryData"`
}

func (c configMaps) read(ctx context.Context, slot int) ([]byte, string, error) {
	var object configMap
	if err := c.do(ctx, http.MethodGet, slot, nil, &object); err != nil {
		return nil, "", err
	}
	if object.Metadata.ResourceVersion == "" {
		return nil, "", errors.New("usage report ConfigMap has no version")
	}
	return object.BinaryData[usagereport.Key], object.Metadata.ResourceVersion, nil
}

func (c configMaps) write(ctx context.Context, slot int, raw []byte, version string) error {
	// A nil slice encodes as null, which a merge patch takes as "remove this key".
	patch, err := json.Marshal(map[string]any{
		"metadata":   map[string]string{"resourceVersion": version},
		"binaryData": map[string][]byte{usagereport.Key: raw},
	})
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPatch, slot, patch, nil)
}

func (c configMaps) do(ctx context.Context, method string, slot int, body []byte, out any) error {
	name := usagereport.ConfigMapName(c.instance, slot)
	resp, err := c.cluster.Do(ctx, method, "configmaps/"+name, "application/merge-patch+json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s of usage report ConfigMap %s returned HTTP %d", method, name, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

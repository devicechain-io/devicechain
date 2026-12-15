// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// Fingerprint the running artifact once, including builds without VCS
// metadata. Session identity is diagnostic and never grants authority.
var ownerBuild = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil)[:6])
})

func (rdb *RdbManager) poolParameters(kind string, extra map[string]string) map[string]string {
	if rdb.applyGrantsTo != "" {
		kind = "migrate"
	}
	return ownerParameters(rdb.Microservice.FunctionalArea, kind, extra)
}

// Apply after caller extras. An invalid or missing UID cannot borrow a
// client default from PGAPPNAME. Keep all 128 bits under PostgreSQL's limit.
func ownerParameters(area, kind string, extra map[string]string) map[string]string {
	var code string
	switch area {
	case "device-management":
		code = "dm"
	case "command-delivery":
		code = "cd"
	case "update-management":
		code = "ota"
	default:
		return extra
	}
	uid := os.Getenv("DC_POD_UID")
	id, err := uuid.Parse(uid)
	name := "dc1/" + code + "/unattributed/" + kind
	if err == nil && id != uuid.Nil && id.String() == uid {
		if build := ownerBuild(); build != "" {
			name = "dc1/" + code + "/" + build + "/" + strings.ReplaceAll(uid, "-", "") + "/" + kind
		}
	}
	if len(name) > 63 {
		name = "dc1/" + code + "/unattributed"
	}
	extra["application_name"] = name
	return extra
}

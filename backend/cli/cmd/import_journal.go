// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
)

var errApproval = errors.New("cannot confirm destination approval")

// The lock spans comparison and publication. A check can verify an approval,
// but only an explicit match to the reviewed digest can create one.
func confirmImport(path, approve, current string) error {
	if current == "" || (approve != "" && approve != current) {
		return errApproval
	}
	lock, err := lockJournal(path)
	if err != nil {
		return errApproval
	}
	defer lock.Close()
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && approve != "" {
		if saveJournal(path, current) != nil {
			return errApproval
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errApproval
	}
	f, err := os.Open(path)
	if err != nil {
		return errApproval
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, 128))
	want, _ := json.Marshal(current)
	if err != nil || string(body) != string(want)+"\n" {
		return errApproval
	}
	return nil
}

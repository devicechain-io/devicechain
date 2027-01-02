// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

var errApproval = errors.New("cannot confirm destination approval")

// Resolve the parent even for a new journal. Compare directory identities so
// aliases of the export and its descendants cannot receive the lock either.
func importJournalPath(export, path string) (string, error) {
	root, err := os.Stat(export)
	if err != nil || !root.IsDir() {
		return "", errApproval
	}
	parent, name := filepath.Split(path)
	resolved, err := filepath.EvalSymlinks(parent + ".")
	if err != nil || name == "" || name == "." || name == ".." {
		return "", errApproval
	}
	dir, err := filepath.Abs(resolved)
	if err != nil {
		return "", errApproval
	}
	for p := dir; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() || os.SameFile(root, info) {
			return "", errApproval
		}
		if filepath.Dir(p) == p {
			return filepath.Join(dir, name), nil
		}
	}
}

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
	info, err := lstatPinned(path)
	if errors.Is(err, os.ErrNotExist) && approve != "" {
		if saveJournal(path, current) != nil {
			return errApproval
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errApproval
	}
	f, err := openJournalFile(path, info, os.O_RDONLY)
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

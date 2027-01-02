// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/devicechain-io/dcctl/importer"
)

var errApproval = errors.New("destination approval missing or changed")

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
	return withImportJournal(path, approve, func(j *importer.Journal) error {
		if current != j.Approval {
			return errApproval
		}
		return nil
	})
}

func withImportJournal(path, approve string, use func(*importer.Journal) error) error {
	lock, err := lockJournal(path)
	if err != nil {
		return errApproval
	}
	defer lock.Close()
	info, err := lstatPinned(path)
	if errors.Is(err, os.ErrNotExist) && approve != "" {
		if saveJournal(path, approve) != nil {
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
	const limit = 32 << 20
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if f.Close() != nil || err != nil || len(body) > limit {
		return errApproval
	}
	var j importer.Journal
	var record any = &j
	if json.Unmarshal(body, &j.Approval) == nil {
		record = j.Approval // original digest-only approval
	} else if json.Unmarshal(body, &j) != nil || !j.ValidRun() {
		return errApproval
	}
	want, _ := json.Marshal(record)
	if j.Approval == "" || !bytes.Equal(body, append(want, '\n')) {
		return errApproval
	}
	return use(&j)
}

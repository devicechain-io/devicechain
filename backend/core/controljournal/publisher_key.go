// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// A Kubernetes Running status can lag arbitrarily many restarts, and a process
// cannot read its own container ID on a cgroup v2 node. So each process leaves
// its key ID in two places, which the chart pins:
//
//   - a file on a volume that lives as long as the pod. The next process reads
//     which process came before it.
//   - the termination message. The kubelet copies it into the pod status beside
//     the ID of the container that wrote it.
//
// A status that is up to date for this process shows the previous process as the
// container that ended last. A status that lags shows an earlier one, or none.
//
// The key ID is the hash of a public key, already stored and logged. Knowing it
// gives no right: every exchange also needs a signature by the private key,
// which never leaves the process.
var (
	publisherKeyDir      = "/var/run/devicechain/publisher"
	publisherTermination = "/dev/termination-log"

	publisherKey       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	publisherContainer = regexp.MustCompile(`^(containerd|cri-o|docker)://[a-f0-9]{64}$`)
)

// recordPublisherKey returns the key recorded before this one, and records this
// one. The volume comes first. A crash between the two writes then leaves a key
// that no status shows, so the next process is refused and the one after it is
// not. In the other order the next process could accept the crashed container's
// ID as its own.
//
// A container that dies before this runs leaves no trace. The process after it
// can then register that container's ID while the status lags. Its own end never
// matches such a registration, so that boot blocks. It is never cleared early.
func recordPublisherKey(dir, termination, key string) (string, error) {
	path := filepath.Join(dir, "key")
	previous, readErr := os.ReadFile(path)
	if errors.Is(readErr, fs.ErrNotExist) {
		previous, readErr = nil, nil
	} else if readErr == nil && !publisherKey.Match(previous) {
		readErr = fmt.Errorf("%s does not hold a key ID", path)
	}
	if err := writeKey(path+".new", key, os.O_CREATE); err != nil {
		return "", err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return "", err
	}
	// The kubelet made this file. One created here would never reach the status.
	if err := writeKey(termination, key, 0); err != nil {
		return "", err
	}
	if readErr != nil {
		return "", readErr // recorded all the same, so the next process can start
	}
	return string(previous), nil
}

func writeKey(path, key string, flag int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|flag, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(key)
	return errors.Join(err, f.Sync(), f.Close())
}

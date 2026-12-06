// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

// The spool is where a download stages its complete signed file before the first response
// byte is written. The chart gives device-management a dedicated disk-backed emptyDir with a
// size limit and names it through these two variables. They are read here, by this area only,
// and never through the shared instance document: a previous-release pod parses that
// document strictly and would refuse a key it does not know.
const (
	SpoolDirEnv   = "DC_EVIDENCE_SPOOL_DIR"
	SpoolBytesEnv = "DC_EVIDENCE_SPOOL_BYTES"
)

// MaxActive is how many downloads one replica stages at once. Each holds one database
// connection while it captures (the pool's default is 20, which posting and settlement
// share) and one spool slot of at most bulkevidence.MaxFileSize bytes until its response
// ends. A tenant holds at most one of them.
const MaxActive = 2

// MinSpoolBytes fits every slot at the file ceiling plus 32 MiB of filesystem headroom.
// Filesystem quota accounting counts unlinked files while they are open. The margin keeps
// two full slots plus filesystem overhead below the emptyDir size limit, which can trigger
// pod eviction if exceeded. Keep the chart's evidenceSpoolMiB minimum in sync.
const MinSpoolBytes = MaxActive*bulkevidence.MaxFileSize + (32 << 20)

// spoolPattern names staged files, so a restart can find and remove what a previous
// container left behind (an emptyDir outlives a container restart in the same pod).
const spoolPattern = "dc-bulk-evidence-*"

var (
	// ErrSpoolNotConfigured reports a deployment that named no spool: downloads are refused
	// with EVIDENCE_UNAVAILABLE rather than staged somewhere unbounded.
	ErrSpoolNotConfigured = errors.New("evidence spool is not configured")
	errSpoolSlotFull      = fmt.Errorf("%w: staged evidence exceeds its spool slot", bulkevidence.ErrLimit)
)

// Spool is a validated private staging directory.
type Spool struct {
	dir string
	// slot bounds one staged file. It is bulkevidence.MaxFileSize in production; tests
	// lower it to exercise the bound without writing 128 MiB.
	slot int64
	// live counts staged files not yet discarded. An unlinked file has no name to list, so
	// this is how a test proves every path released what it staged.
	live atomic.Int64
}

// SpoolFromEnv opens the spool the chart configured, or reports why there is none.
func SpoolFromEnv(getenv func(string) string) (*Spool, error) {
	dir := getenv(SpoolDirEnv)
	if dir == "" {
		return nil, ErrSpoolNotConfigured
	}
	capacity, err := strconv.ParseInt(getenv(SpoolBytesEnv), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s must be the spool's size in bytes: %w", SpoolBytesEnv, err)
	}
	return OpenSpool(dir, capacity)
}

// OpenSpool validates dir as a writable private spool of capacity bytes and removes any file a
// previous process staged there.
func OpenSpool(dir string, capacity int64) (*Spool, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, fmt.Errorf("evidence spool %q must be a clean absolute path", dir)
	}
	if capacity < MinSpoolBytes {
		return nil, fmt.Errorf("evidence spool holds %d bytes; %d downloads at the %d-byte file ceiling plus filesystem headroom need %d bytes",
			capacity, MaxActive, bulkevidence.MaxFileSize, MinSpoolBytes)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("evidence spool: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("evidence spool %q is not a directory", dir)
	}
	stale, err := filepath.Glob(filepath.Join(dir, spoolPattern))
	if err != nil {
		return nil, err
	}
	for _, name := range stale {
		if err := os.Remove(name); err != nil {
			return nil, fmt.Errorf("evidence spool: removing a stale staged file: %w", err)
		}
	}
	s := &Spool{dir: dir, slot: bulkevidence.MaxFileSize}
	probe, err := s.create()
	if err != nil {
		return nil, fmt.Errorf("evidence spool is not writable: %w", err)
	}
	_, err = probe.Write([]byte{0})
	probe.discard()
	if err != nil {
		return nil, fmt.Errorf("evidence spool is not writable: %w", err)
	}
	return s, nil
}

// spoolFile is one staged download. Its writes are counted against the slot, so a staged
// file can never outgrow its share of the volume, whatever the writer above it does.
//
// The file is a named field, not embedded: an embedded *os.File would promote WriteString
// and ReadFrom, and io.WriteString or io.Copy would then write around the count.
type spoolFile struct {
	file    *os.File
	written int64
	slot    int64
	spool   *Spool
	done    atomic.Bool
}

// create makes a private (0600) file and, where the platform allows it, unlinks it at once:
// the kernel then frees the space when the descriptor closes, including when the process
// dies mid-download, and no other process can open it by name.
func (s *Spool) create() (*spoolFile, error) {
	f, err := os.CreateTemp(s.dir, spoolPattern)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Remove(f.Name()); err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			return nil, err
		}
	}
	s.live.Add(1)
	return &spoolFile{file: f, slot: s.slot, spool: s}, nil
}

func (f *spoolFile) Write(p []byte) (int, error) {
	if f.written+int64(len(p)) > f.slot {
		return 0, errSpoolSlotFull
	}
	n, err := f.file.Write(p)
	f.written += int64(n)
	return n, err
}

// discard closes the file and removes it if it still has a name.
func (f *spoolFile) discard() {
	if f.done.Swap(true) {
		return
	}
	f.spool.live.Add(-1)
	_ = f.file.Close()
	if runtime.GOOS == "windows" {
		_ = os.Remove(f.file.Name())
	}
}

// entries lists what is staged in the spool now; tests use it to prove cleanup.
func (s *Spool) entries() ([]string, error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, de := range des {
		if strings.HasPrefix(de.Name(), "dc-bulk-evidence-") {
			out = append(out, de.Name())
		}
	}
	return out, nil
}

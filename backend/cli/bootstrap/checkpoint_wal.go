// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func verifyWALCoverage(first, last string, segmentBytes uint64, objects map[string]bool) error {
	if segmentBytes < 1<<20 || segmentBytes > 1<<30 || segmentBytes&(segmentBytes-1) != 0 {
		return fmt.Errorf("invalid WAL segment size %d", segmentBytes)
	}
	perLog := (uint64(1) << 32) / segmentBytes
	index := func(name string) (string, uint64, error) {
		if len(name) != 24 {
			return "", 0, fmt.Errorf("invalid WAL segment %q", name)
		}
		timeline, left := name[:8], name[8:16]
		_, tlErr := strconv.ParseUint(timeline, 16, 32)
		log, logErr := strconv.ParseUint(left, 16, 32)
		seg, segErr := strconv.ParseUint(name[16:], 16, 32)
		if tlErr != nil || logErr != nil || segErr != nil || seg >= perLog || timeline == "00000000" {
			return "", 0, fmt.Errorf("invalid WAL segment %q", name)
		}
		return timeline, log*perLog + seg, nil
	}
	timeline, start, err := index(first)
	if err != nil {
		return err
	}
	endTimeline, end, err := index(last)
	if err != nil {
		return err
	}
	if timeline != endTimeline || start > end {
		return fmt.Errorf("WAL coverage from %s to %s needs a base backup on the cutoff timeline", first, last)
	}
	for seq := start; seq <= end; seq++ {
		name := fmt.Sprintf("%s%08X%08X", timeline, seq/perLog, seq%perLog)
		if !objects[name] {
			return fmt.Errorf("off-cluster WAL segment %s is missing", name)
		}
	}
	return nil
}

type checkpointArchive struct {
	store          *s3ArchiveStore
	bucket, server string
}

func (a checkpointArchive) object(ctx context.Context, key string) (io.ReadCloser, error) {
	object, err := a.store.api.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(a.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	return object.Body, nil
}

func (a checkpointArchive) baseBackup(ctx context.Context, cutoff time.Time) (string, error) {
	prefixes, err := a.store.ListPrefixes(ctx, a.bucket, a.server+"/base/")
	if err != nil {
		return "", err
	}
	slices.Sort(prefixes)
	slices.Reverse(prefixes)
	for _, prefix := range prefixes {
		r, err := a.object(ctx, prefix+"backup.info")
		if err != nil {
			return "", err
		}
		info := make(map[string]string)
		scan := bufio.NewScanner(io.LimitReader(r, 1<<20))
		for scan.Scan() {
			if key, value, ok := strings.Cut(scan.Text(), "="); ok {
				info[key] = value
			}
		}
		r.Close()
		if err := scan.Err(); err != nil {
			return "", err
		}
		if info["status"] != "DONE" {
			continue
		}
		stamp := strings.Replace(info["end_time"], " ", "T", 1)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return "", fmt.Errorf("unreadable Barman base backup end_time: %w", err)
		}
		if !at.After(cutoff) && info["begin_wal"] != "" {
			objects, err := a.store.List(ctx, a.bucket, prefix+"data.tar")
			if err != nil {
				return "", err
			}
			if slices.ContainsFunc(objects, func(o archiveObject) bool {
				suffix := strings.TrimPrefix(o.Key, prefix+"data.tar")
				return o.Size > 0 && slices.Contains([]string{"", ".gz", ".bz2", ".snappy", ".zst", ".lz4", ".xz"}, suffix)
			}) {
				return info["begin_wal"], nil
			}
		}
	}
	return "", fmt.Errorf("no completed off-cluster Barman base backup through the cutoff")
}

func (a checkpointArchive) verifyWAL(ctx context.Context, at time.Time, last string, segmentBytes uint64) error {
	first, err := a.baseBackup(ctx, at)
	if err != nil {
		return err
	}
	prefix := a.server + "/wals/"
	if len(last) != 24 {
		return fmt.Errorf("invalid cutoff WAL segment %q", last)
	}
	prefix += last[:8]
	for {
		entries, err := a.store.List(ctx, a.bucket, prefix)
		if err != nil {
			return err
		}
		objects := make(map[string]bool)
		for _, entry := range entries {
			name := path.Base(entry.Key)
			seg, ext, _ := strings.Cut(name, ".")
			if entry.Size > 0 && len(seg) == 24 && path.Dir(entry.Key) == a.server+"/wals/"+seg[:16] &&
				slices.Contains([]string{"", "gz", "bz2", "snappy", "zst", "lz4", "xz"}, ext) {
				objects[seg] = true
			}
		}
		err = verifyWALCoverage(first, last, segmentBytes, objects)
		if err == nil {
			return nil
		}
		// Allow the archiver to upload the latest segment after pg_switch_wal.
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", err, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

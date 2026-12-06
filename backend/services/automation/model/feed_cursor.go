// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrInvalidFeedCursor = errors.New("invalid intent event cursor")
	ErrExpiredFeedCursor = errors.New("intent event cursor expired; explicitly restart the feed")
)

const feedCursorAAD = "devicechain/automation/intent-events/v1"
const maxFeedCursorLength = 2048

// FeedCursors seals with the first key and accepts both during a rotation.
type FeedCursors struct{ keys []cipher.AEAD }

func NewFeedCursors(keyring string) (*FeedCursors, error) {
	keys := strings.Split(strings.TrimSpace(keyring), ",")
	if len(keys) > 2 {
		return nil, errors.New("automation: supply at most two feed cursor keys")
	}
	c := &FeedCursors{keys: make([]cipher.AEAD, 0, len(keys))}
	for _, key := range keys {
		raw, err := hex.DecodeString(strings.TrimSpace(key))
		if err != nil || len(raw) != 32 {
			return nil, errors.New("automation: each feed cursor key must be 32 bytes encoded in hex")
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
		c.keys = append(c.keys, aead)
	}
	return c, nil
}

type feedCheckpoint struct {
	Tenant       string
	IntentID     uint
	Position     JournalPosition
	CoverageFrom time.Time
	ExpiresAt    time.Time
}

func (c *FeedCursors) seal(checkpoint feedCheckpoint) (string, error) {
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	token := "v1." + base64.RawURLEncoding.EncodeToString(c.keys[0].Seal(nil, nil, raw, []byte(feedCursorAAD)))
	if len(token) > maxFeedCursorLength {
		return "", errors.New("automation: intent event cursor exceeds the size limit")
	}
	return token, nil
}

func (c *FeedCursors) open(token string) (feedCheckpoint, error) {
	if len(token) > maxFeedCursorLength {
		return feedCheckpoint{}, ErrInvalidFeedCursor
	}
	encoded, ok := strings.CutPrefix(token, "v1.")
	if !ok {
		return feedCheckpoint{}, ErrInvalidFeedCursor
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return feedCheckpoint{}, ErrInvalidFeedCursor
	}
	for _, key := range c.keys {
		data, err := key.Open(nil, nil, raw, []byte(feedCursorAAD))
		if err != nil {
			continue
		}
		var checkpoint feedCheckpoint
		if err := json.Unmarshal(data, &checkpoint); err != nil {
			return feedCheckpoint{}, ErrInvalidFeedCursor
		}
		return checkpoint, nil
	}
	return feedCheckpoint{}, ErrInvalidFeedCursor
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	maxIdentifierBytes = 1024
	maxDepth           = 32
)

type reader struct {
	*jsontext.Decoder
}

// Only return a projection once the bounded stream has ended cleanly.
// Keep decoder and reader errors (which can contain input) private.
func document[T any](r io.Reader, limit int64, parse func(*reader) (*T, error)) (*T, error) {
	input := &io.LimitedReader{R: r, N: limit + 1}
	p := &reader{jsontext.NewDecoder(input)}
	result, err := parse(p)
	if err == nil {
		if _, end := p.ReadToken(); end != io.EOF {
			err = errors.New("trailing data or read failure")
		}
	}
	if input.N == 0 {
		return nil, fmt.Errorf("byte %d: document exceeds byte limit", limit+1)
	}
	if err != nil {
		return nil, fmt.Errorf("byte %d: %w", p.InputOffset(), err)
	}
	return result, nil
}

// jsontext checks decoded member uniqueness and UTF-8. Read only the tokens
// allowed at each level so malformed nested values cannot build a generic tree.
func (p *reader) object(field func(string) error) error {
	if p.StackDepth() >= maxDepth || !p.take('{') {
		return errors.New("expected object")
	}
	for p.PeekKind() != '}' {
		name, err := p.ReadToken()
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("truncated object")
		}
		if err != nil || name.Kind() != '"' {
			return errors.New("invalid or duplicate field")
		}
		if err := field(name.String()); err != nil {
			return err
		}
	}
	if !p.take('}') {
		return errors.New("truncated object")
	}
	return nil
}

func (p *reader) take(kind jsontext.Kind) bool {
	t, err := p.ReadToken()
	return err == nil && t.Kind() == kind
}

func (p *reader) text(dst *string) error {
	if err := p.optional(dst); err != nil {
		return err
	}
	if strings.TrimSpace(*dst) == "" {
		return errors.New("expected nonempty string")
	}
	return nil
}

// optional also takes a blank string, which generators write for "not stated". Outer spaces
// are dropped: they would make one identifier look like two.
func (p *reader) optional(dst *string) error {
	t, err := p.ReadToken()
	if err != nil || t.Kind() != '"' {
		return errors.New("expected string")
	}
	if len(t.String()) > maxIdentifierBytes || strings.ContainsRune(t.String(), 0) {
		return errors.New("invalid identifier")
	}
	*dst = strings.TrimSpace(t.String())
	return nil
}

func (p *reader) array(element func() error) error {
	if p.StackDepth() >= maxDepth || !p.take('[') {
		return errors.New("expected array within depth limit")
	}
	for p.PeekKind() != ']' {
		if err := element(); err != nil {
			return err
		}
	}
	if !p.take(']') {
		return errors.New("truncated array")
	}
	return nil
}

// Walk ignored fields too, including references, so they obey the same limits.
func (p *reader) skip() error {
	switch p.PeekKind() {
	case '{':
		return p.object(func(string) error { return p.skip() })
	case '[':
		return p.array(p.skip)
	default:
		if _, err := p.ReadToken(); err != nil {
			return errors.New("invalid JSON value")
		}
		return nil
	}
}

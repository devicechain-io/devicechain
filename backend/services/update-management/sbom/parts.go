// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"errors"
	"io"
	"strings"
)

const (
	MaxPartsBytes = 5 << 20
	maxComponents = 10_000
)

// Parts preserves repeated components. len(Entries) includes unmatched entries.
type Parts struct {
	Format     string
	Entries    []Entry
	Identified int
}

type Entry struct {
	Ordinal         int
	Name            string
	Version         string
	PackageURL      string
	UnmatchedReason string
}

type inventory struct {
	*reader
	Parts
	versions map[string]string
}

// ParseParts projects the component inventory in document order. References
// are data only. Nothing outside this stream participates in validation.
func ParseParts(r io.Reader) (*Parts, error) {
	return document(r, MaxPartsBytes, project)
}

func project(d *reader) (*Parts, error) {
	p := inventory{reader: d, versions: make(map[string]string)}
	var format, spec, spdx string
	var components, packages bool
	err := p.object(func(field string) error {
		switch field {
		case "bomFormat":
			return p.text(&format)
		case "specVersion":
			return p.text(&spec)
		case "spdxVersion":
			return p.text(&spdx)
		case "components":
			components = true
			return p.array(func() error { return p.component(false) })
		case "packages":
			packages = true
			return p.array(func() error { return p.component(true) })
		default:
			return p.skip()
		}
	})
	if err != nil {
		return nil, err
	}
	switch {
	case components && !packages && spdx == "" && format == "CycloneDX" && (spec == "1.5" || spec == "1.6"):
		p.Format = format + " " + spec
	case packages && !components && format == "" && spec == "" && spdx == "SPDX-2.3":
		p.Format = spdx
	default:
		return nil, errors.New("unsupported or incomplete parts list")
	}
	return &p.Parts, nil
}

func (p *inventory) component(spdx bool) error {
	if len(p.Entries) >= maxComponents {
		return errors.New("too many components")
	}
	// Reserve the parent's position before walking children, even when the
	// children precede the parent's identifiers in the object.
	e := Entry{Ordinal: len(p.Entries)}
	p.Entries = append(p.Entries, e)
	var id string
	var pkg packageID
	err := p.object(func(field string) error {
		switch field {
		case "name":
			return p.text(&e.Name)
		case "SPDXID", "bom-ref":
			if spdx == (field == "SPDXID") {
				return p.text(&id)
			}
		case "versionInfo", "version":
			if spdx == (field == "versionInfo") {
				if err := p.optional(&e.Version); err != nil {
					return err
				}
				if strings.TrimSpace(e.Version) == "" || spdx && e.Version == "NOASSERTION" {
					e.Version = ""
				}
				return nil
			}
		case "group":
			var group string
			return p.optional(&group)
		case "purl":
			if !spdx {
				var raw string
				if err := p.text(&raw); err != nil {
					return err
				}
				var err error
				pkg, err = parsePackage(raw)
				return err
			}
		case "components":
			if !spdx {
				return p.array(func() error { return p.component(false) })
			}
		case "externalRefs":
			if spdx {
				return p.array(func() error { return p.reference(&pkg) })
			}
		}
		return p.skip()
	})
	if err != nil {
		return err
	}
	if e.Name == "" {
		return errors.New("missing component name")
	}
	switch {
	case pkg.key == "":
		e.UnmatchedReason = "missing_purl"
	case pkg.version == "":
		e.UnmatchedReason = "missing_version"
	case e.Version != "" && e.Version != pkg.version && (pkg.epoch == "" || e.Version != pkg.epoch+":"+pkg.version):
		return errors.New("conflicting component version")
	default:
		e.Version = pkg.version
		e.PackageURL = pkg.key
		p.Identified++
	}
	if id != "" && e.Version != "" {
		if old := p.versions[id]; old != "" && old != e.Version {
			return errors.New("conflicting versions for component identifier")
		}
		p.versions[id] = e.Version
	}
	p.Entries[e.Ordinal] = e
	return nil
}

// Keep one identity per package. Equivalent repeated references are harmless.
func (p *inventory) reference(pkg *packageID) error {
	var kind, locator string
	err := p.object(func(field string) error {
		switch field {
		case "referenceType":
			return p.text(&kind)
		case "referenceLocator":
			return p.text(&locator)
		default:
			return p.skip()
		}
	})
	if err != nil {
		return err
	}
	if kind == "" || locator == "" {
		return errors.New("incomplete package reference")
	}
	if kind == "purl" {
		next, err := parsePackage(locator)
		if err != nil {
			return err
		}
		if pkg.key != "" && *pkg != next {
			return errors.New("conflicting package references")
		}
		*pkg = next
	}
	return nil
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"fmt"
	"regexp"
	"time"

	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/operators"
)

// MaxProfileWindows bounds distinct (metric, duration) pairs per profile.
const MaxProfileWindows = 8

// WindowAverage identifies a shared read, independent of the spelling of its duration.
type WindowAverage struct {
	Metric string
	Length time.Duration
}

// Window returns the average this formula needs, if any. The enclosing Step names its reader.
func (f *Formula) Window() (WindowAverage, bool) {
	return f.window, f.window.Length != 0
}

// Only whole minutes or hours, as in window.avg(temp, "15m").
var windowLength = regexp.MustCompile(`^[1-9][0-9]{0,3}[mh]$`)

func (w *allowlist) average(args []celast.Expr) {
	if w.window.Length != 0 {
		w.fail("only one window.avg call is allowed per formula")
		return
	}
	key, ok := windowMetric(args[0])
	if !ok {
		w.fail("window.avg reads one measured metric, as window.avg(temp, \"15m\")")
		return
	}
	i, known := w.env.index[key]
	switch {
	case !known:
		w.fail("%q is not a declared metric of this profile", key)
	case i >= w.env.measured:
		w.fail("window.avg requires a measured metric, but %q is calculated", key)
	case w.env.inputs[i].Type == Boolean:
		w.fail("window.avg requires a number, but %q is BOOLEAN", key)
	default:
		raw, literal := stringLiteral(args[1])
		length, err := time.ParseDuration(raw)
		if !literal || !windowLength.MatchString(raw) || err != nil || length > 24*time.Hour {
			w.fail("window.avg needs a literal duration in whole minutes or hours from 1m through 24h")
			return
		}
		w.window = WindowAverage{Metric: key, Length: length}
		w.refs[i] = struct{}{}
	}
}

// windowMetric accepts exactly a key, m.key or m["key"]. The average itself is a DOUBLE.
func windowMetric(e celast.Expr) (string, bool) {
	switch e.Kind() {
	case celast.IdentKind:
		return e.AsIdent(), isTopLevel(e.AsIdent())
	case celast.SelectKind:
		s := e.AsSelect()
		return s.FieldName(), isM(s.Operand()) && !s.IsTestOnly()
	case celast.CallKind:
		if c := e.AsCall(); c.FunctionName() == operators.Index && len(c.Args()) == 2 && isM(c.Args()[0]) {
			return stringLiteral(c.Args()[1])
		}
	}
	return "", false
}

// checkWindows counts pairs in key order. Keep the original set of windowed
// keys so a dependency is refused even if its own formula also fails a check.
func checkWindows(steps []Step) {
	windowed := make(map[string]bool)
	for _, s := range steps {
		if s.Formula != nil {
			if _, ok := s.Formula.Window(); ok {
				windowed[s.Key] = true
			}
		}
	}
	if len(windowed) == 0 {
		return
	}
	pairs := make(map[WindowAverage]struct{})
	for i := range steps {
		s := &steps[i]
		if s.Formula == nil {
			continue
		}
		for _, key := range s.deps {
			if windowed[key] {
				s.Err = fmt.Errorf("calculated metric %q cannot read windowed metric %q", s.Key, key)
				break
			}
		}
		if avg, ok := s.Formula.Window(); ok && s.Err == nil {
			pairs[avg] = struct{}{}
			if len(pairs) > MaxProfileWindows {
				s.Err = fmt.Errorf("calculated metric %q exceeds the profile maximum of %d distinct windows", s.Key, MaxProfileWindows)
				delete(pairs, avg)
			}
		}
		if s.Err != nil {
			s.Formula, s.deps = nil, nil
		}
	}
}

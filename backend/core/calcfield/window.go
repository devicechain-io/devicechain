// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common"
	celast "github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/operators"
	"github.com/google/cel-go/parser"
)

// Time functions: `window.avg(temp, "10m")` reads the recent past of one metric of the same
// device, up to and including the reading the formula is evaluated for.
//
// The formula itself stays stateless. A time function is rewritten while parsing into a typed
// lookup (the way device.k is one), so nothing in the evaluator knows about time: the caller
// keeps the window (WindowState), asks it for the value of each of Formula.Windows and hands
// those over with the sample (Sample.UseWindows). A window with no value to give is a missing
// input like any other, and `has(window.avg(temp, "10m"))` tests for it.

// VarWindow is the name the time functions are called on.
const VarWindow = "window"

// varWindows is the map a time function is rewritten to read. No source can name it: `@` is not
// part of a CEL identifier.
const varWindows = "@window"

// WindowFunc is one time function. The set is closed.
type WindowFunc string

const (
	// WindowAvg, WindowMin and WindowMax are the mean, smallest and largest value in the window.
	WindowAvg WindowFunc = "avg"
	WindowMin WindowFunc = "min"
	WindowMax WindowFunc = "max"
	// WindowChange is the newest value in the window minus the oldest. It needs two values.
	WindowChange WindowFunc = "change"
	// WindowLast is the newest value in the window: a metric another message carried recently.
	WindowLast WindowFunc = "last"
)

var windowFuncs = []WindowFunc{WindowAvg, WindowMin, WindowMax, WindowChange, WindowLast}

const (
	// MinWindow and MaxWindow bound a window's length, which is a whole number of minutes.
	MinWindow = time.Minute
	MaxWindow = 24 * time.Hour
	// MaxWindows is how many distinct time functions one formula may use.
	MaxWindows = 4
	// MaxProfileWindows is how many distinct (metric, length) windows the formulas of one profile
	// may read together. Each is state held per device.
	MaxProfileWindows = 8
)

// Window is one metric's window: what state is kept for. Time functions over the same metric and
// length share it.
type Window struct {
	Metric string
	Length time.Duration
}

// WindowRead is one time function a formula uses.
type WindowRead struct {
	Func WindowFunc
	Window
}

// String is the read as an author writes it.
func (r WindowRead) String() string {
	metric := r.Metric
	if !isTopLevel(metric) {
		metric = VarM + "[" + strconv.Quote(metric) + "]"
	}
	return fmt.Sprintf("%s.%s(%s, %q)", VarWindow, r.Func, metric, FormatWindowLength(r.Length))
}

// Value is the read's value for one sample, for Sample.UseWindows.
func (r WindowRead) Value(v float64) Constant { return NewConstant(r.key(), v) }

// key names the read in varWindows. The metric comes last because it may hold any character.
func (r WindowRead) key() string {
	return fmt.Sprintf("%s|%d|%s", r.Func, int64(r.Length/time.Second), r.Metric)
}

func parseWindowKey(key string) (WindowRead, bool) {
	part := strings.SplitN(key, "|", 3)
	if len(part) != 3 {
		return WindowRead{}, false
	}
	secs, err := strconv.ParseInt(part[1], 10, 64)
	if err != nil {
		return WindowRead{}, false
	}
	return WindowRead{Func: WindowFunc(part[0]),
		Window: Window{Metric: part[2], Length: time.Duration(secs) * time.Second}}, true
}

var windowLength = regexp.MustCompile(`^([1-9][0-9]{0,3})([mh])$`)

// ParseWindowLength reads a window length, minutes ("10m") or hours ("2h").
func ParseWindowLength(s string) (time.Duration, error) {
	m := windowLength.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("the window %q must be a number of minutes or hours, such as \"10m\" or \"2h\"", s)
	}
	n, _ := strconv.Atoi(m[1])
	d := time.Duration(n) * time.Minute
	if m[2] == "h" {
		d = time.Duration(n) * time.Hour
	}
	if d > MaxWindow {
		return 0, fmt.Errorf("the window %q is longer than the maximum of 24h", s)
	}
	return d, nil
}

// FormatWindowLength is the shortest text ParseWindowLength reads back as d.
func FormatWindowLength(d time.Duration) string {
	if d%time.Hour == 0 {
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	}
	return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
}

// windowMacros rewrite window.<func>(metric, "length") into a field of varWindows.
func windowMacros() cel.EnvOption {
	macros := make([]parser.Macro, len(windowFuncs))
	for i, fn := range windowFuncs {
		macros[i] = parser.NewReceiverMacro(string(fn), 2, expandWindow(fn))
	}
	return cel.Macros(macros...)
}

func expandWindow(fn WindowFunc) parser.MacroExpander {
	return func(eh parser.ExprHelper, target celast.Expr, args []celast.Expr) (celast.Expr, *common.Error) {
		if target.Kind() != celast.IdentKind || target.AsIdent() != VarWindow {
			return nil, nil // some other x.avg(a, b), refused as any unknown method is
		}
		metric, ok := windowMetric(args[0])
		if !ok {
			return nil, eh.NewError(args[0].ID(), fmt.Sprintf("%s.%s reads one metric, as %s.%s(temp, \"10m\")", VarWindow, fn, VarWindow, fn))
		}
		text, ok := stringLiteral(args[1])
		if !ok {
			return nil, eh.NewError(args[1].ID(), "the window must be written out, as \"10m\" or \"2h\"")
		}
		length, err := ParseWindowLength(text)
		if err != nil {
			return nil, eh.NewError(args[1].ID(), err.Error())
		}
		r := WindowRead{Func: fn, Window: Window{Metric: metric, Length: length}}
		return eh.NewSelect(eh.NewIdent(varWindows), r.key()), nil
	}
}

// windowMetric is the metric a time function names: temp, m.temp or m["temp"].
func windowMetric(e celast.Expr) (string, bool) {
	switch e.Kind() {
	case celast.IdentKind:
		return e.AsIdent(), true
	case celast.SelectKind:
		if s := e.AsSelect(); isM(s.Operand()) && !s.IsTestOnly() {
			return s.FieldName(), true
		}
	case celast.CallKind:
		if c := e.AsCall(); c.FunctionName() == operators.Index && len(c.Args()) == 2 && isM(c.Args()[0]) {
			return stringLiteral(c.Args()[1])
		}
	}
	return "", false
}

// errWindowedConstants is why a formula may not mix the two: a window is evaluated apart from the
// reading's own resolution, where the device's constants are read.
var errWindowedConstants = errors.New("a formula with a time function cannot read device constants; " +
	"put the constant in another calculated metric and use the time function over that")

// CheckProfileWindows refuses a profile whose formulas read more than MaxProfileWindows windows
// between them.
func CheckProfileWindows(formulas []*Formula) error {
	if n := len(ProfileWindows(formulas)); n > MaxProfileWindows {
		return fmt.Errorf("the profile's calculated metrics use %d different windows (a metric and a length) together, above the maximum of %d",
			n, MaxProfileWindows)
	}
	return nil
}

// ProfileWindows is every distinct window the formulas read, in the order they first name it.
func ProfileWindows(formulas []*Formula) []Window {
	var out []Window
	seen := map[Window]struct{}{}
	for _, f := range formulas {
		for _, r := range f.windows {
			if _, dup := seen[r.Window]; !dup {
				seen[r.Window] = struct{}{}
				out = append(out, r.Window)
			}
		}
	}
	return out
}

// WindowSteps is how many equal steps a window is divided into. It moves one step at a time, so
// at any instant it covers between WindowSteps-1 and WindowSteps steps: the last 9.5 to 10
// minutes of a "10m" window. In exchange a window costs at most WindowSteps small buckets,
// however often the device reports.
const WindowSteps = 20

// WindowBucket is the values of one step. First and Last are the oldest and newest by the time of
// their readings, which FirstAt and LastAt give as nanoseconds into the step.
type WindowBucket struct {
	Step            int64
	Count           int64
	Sum, Min, Max   float64
	First, Last     float64
	FirstAt, LastAt int64
}

// WindowState is one window of one device: its non-empty steps, oldest first. The zero value is an
// empty window.
//
// Values may be added in any order of time. The state is a function of the values and the order
// they are added in, so adding the same ones again after a restart gives the same results. A value
// that comes late counts from then on, and the value read at its own time covers the steps still
// held, exact to one step.
type WindowState []WindowBucket

// windowStep is the step at falls in and how far into it that is.
func windowStep(length time.Duration, at time.Time) (step, offset int64) {
	size := int64(length / WindowSteps)
	step, offset = at.UnixNano()/size, at.UnixNano()%size
	if offset < 0 {
		step, offset = step-1, offset+size
	}
	return step, offset
}

// Add records a value and drops the steps that have left the window. It refuses, reporting false,
// a value that is a whole window older than the newest, that is not finite or that the store could
// not hold (StoredMagnitude).
func (w *WindowState) Add(length time.Duration, at time.Time, v float64) bool {
	if math.IsNaN(v) || math.Abs(v) >= StoredMagnitude {
		return false
	}
	n, off := windowStep(length, at)
	b := *w
	i := len(b) // where step n is, or belongs
	for i > 0 && b[i-1].Step >= n {
		i--
	}
	if k := len(b); k > 0 && n <= b[k-1].Step-WindowSteps {
		return false
	}
	if i == len(b) || b[i].Step != n {
		b = slices.Insert(b, i, WindowBucket{Step: n, Min: v, Max: v, First: v, Last: v, FirstAt: off, LastAt: off})
	}
	x := &b[i]
	x.Count++
	x.Sum += v
	x.Min, x.Max = min(x.Min, v), max(x.Max, v)
	if off < x.FirstAt {
		x.First, x.FirstAt = v, off
	}
	if off >= x.LastAt {
		x.Last, x.LastAt = v, off
	}
	live, _ := b.span(b[len(b)-1].Step)
	*w = slices.Delete(b, 0, live)
	return true
}

// span is the buckets inside the window that ends in step n.
func (w WindowState) span(n int64) (from, to int) {
	for from < len(w) && w[from].Step <= n-WindowSteps {
		from++
	}
	for to = len(w); to > from && w[to-1].Step > n; to-- {
	}
	return from, to
}

// Value is what fn gives at the instant at, or false when the window holds too few values.
func (w WindowState) Value(fn WindowFunc, length time.Duration, at time.Time) (float64, bool) {
	n, _ := windowStep(length, at)
	from, to := w.span(n)
	b := w[from:to]
	if len(b) == 0 {
		return 0, false
	}
	first, last := b[0], b[len(b)-1]
	switch fn {
	case WindowLast:
		return last.Last, true
	case WindowChange:
		if len(b) == 1 && first.Count < 2 {
			return 0, false
		}
		return last.Last - first.First, true
	case WindowMin, WindowMax:
		v := first
		for _, x := range b[1:] {
			v.Min, v.Max = min(v.Min, x.Min), max(v.Max, x.Max)
		}
		if fn == WindowMin {
			return v.Min, true
		}
		return v.Max, true
	case WindowAvg:
		var sum float64
		var count int64
		for _, x := range b {
			sum += x.Sum
			count += x.Count
		}
		return sum / float64(count), true
	}
	return 0, false
}

// Windows is a fixed list of time functions and the distinct windows behind them. It holds no
// state: the caller keeps one []WindowState per device, from New.
type Windows struct {
	Reads    []WindowRead
	distinct []Window
	columns  []windowColumns // of each distinct window
	at       []int           // the window of each read
}

// NewWindows prepares reads for Add and Values.
func NewWindows(reads []WindowRead) *Windows {
	w := &Windows{Reads: reads, at: make([]int, len(reads))}
	for i, r := range reads {
		n := slices.Index(w.distinct, r.Window)
		if n < 0 {
			n = len(w.distinct)
			w.distinct = append(w.distinct, r.Window)
			w.columns = append(w.columns, 0)
		}
		w.at[i] = n
		w.columns[n] |= columnsOf[r.Func]
	}
	return w
}

// New is the empty state of one device.
func (w *Windows) New() []WindowState { return make([]WindowState, len(w.distinct)) }

// Add records one sample's readings, given by reading, at the instant at. A reading that is not
// a number is left out. late reports that the reading was a whole window
// older than the newest of one of them, which did not take it.
func (w *Windows) Add(state []WindowState, at time.Time, reading func(metric string) (string, bool)) (late bool) {
	for i, x := range w.distinct {
		if raw, ok := reading(x.Metric); ok {
			if v, err := strconv.ParseFloat(raw, 64); err == nil {
				if !state[i].Add(x.Length, at, v) && math.Abs(v) < StoredMagnitude {
					late = true
				}
			}
		}
	}
	return late
}

// Values is the value of each of Reads at the instant at, nil where its window has none to give.
func (w *Windows) Values(state []WindowState, at time.Time) []*float64 {
	out := make([]*float64, len(w.Reads))
	for i, r := range w.Reads {
		if v, ok := state[w.at[i]].Value(r.Func, r.Length, at); ok {
			out[i] = &v
		}
	}
	return out
}

// Constants is Values as Sample.UseWindows takes them.
func (w *Windows) Constants(values []*float64) []Constant {
	out := make([]Constant, 0, len(values))
	for i, v := range values {
		if v != nil {
			out = append(out, w.Reads[i].Value(*v))
		}
	}
	return out
}

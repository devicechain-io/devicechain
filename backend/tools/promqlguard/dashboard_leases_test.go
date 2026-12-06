// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package promqlguard_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb/chunkenc"
	"github.com/prometheus/prometheus/util/annotations"
	"gopkg.in/yaml.v3"
)

type leaseSeriesSet struct {
	series []storage.Series
	next   int
}

func (s *leaseSeriesSet) Next() bool                      { s.next++; return s.next <= len(s.series) }
func (s *leaseSeriesSet) At() storage.Series              { return s.series[s.next-1] }
func (*leaseSeriesSet) Err() error                        { return nil }
func (*leaseSeriesSet) Warnings() annotations.Annotations { return nil }

// Run the existing promtool fixture format with Prometheus's actual engine, so
// the normal Go gate also exercises the dashboard without requiring Docker.
// These instant fixtures deliberately use one sample per series at time zero.
func TestDashboardLeaseQueries(t *testing.T) {
	runDashboardFixture(t, "messaging.json", []int{103, 109}, "prometheus-dashboard-leases-tests.yaml", nil)
}

// The ingest panel for a capture incident without an estimate shows the
// deficit of the NEWEST such incident, whichever pod exports it: after a
// sampler handover the old pod can still export an older incident's deficit.
func TestDashboardCaptureGapUnestimatedQuery(t *testing.T) {
	runDashboardFixture(t, "ingest.json", []int{141}, "prometheus-dashboard-capture-gap-tests.yaml",
		map[string]string{"$__range_s": "3600"})
}

// runDashboardFixture evaluates every query of a fixture file against the
// named panels, after substituting the namespace and any Grafana variables.
func runDashboardFixture(t *testing.T, boardFile string, panels []int, fixtureFile string, vars map[string]string) {
	t.Helper()
	root := filepath.Join("..", "..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "deploy/helm/devicechain/dashboards", boardFile))
	if err != nil {
		t.Fatal(err)
	}
	var board struct {
		Panels []struct {
			ID      int `json:"id"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &board); err != nil {
		t.Fatal(err)
	}
	queries := map[string]bool{}
	for _, panel := range board.Panels {
		if !slices.Contains(panels, panel.ID) {
			continue
		}
		if len(panel.Targets) != 1 {
			t.Fatalf("panel %d needs one query", panel.ID)
		}
		expr := strings.ReplaceAll(panel.Targets[0].Expr, "$namespace", "dci-devicechain")
		for name, value := range vars {
			expr = strings.ReplaceAll(expr, name, value)
		}
		queries[expr] = true
	}
	if len(queries) != len(panels) {
		t.Fatalf("every panel of %v must be tested", panels)
	}
	raw, err = os.ReadFile(filepath.Join(root, "hack/testdata", fixtureFile))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Tests []struct {
			Name  string `yaml:"name"`
			Input []struct {
				Series string  `yaml:"series"`
				Values float64 `yaml:"values"`
			} `yaml:"input_series"`
			Queries []struct {
				Expr     string `yaml:"expr"`
				EvalTime string `yaml:"eval_time"`
				Samples  []struct {
					Labels string  `yaml:"labels"`
					Value  float64 `yaml:"value"`
				} `yaml:"exp_samples"`
			} `yaml:"promql_expr_test"`
		} `yaml:"tests"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(raw)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Tests) < 2 {
		t.Fatal("missing scenarios")
	}
	engine := promql.NewEngine(promql.EngineOpts{MaxSamples: 100000, Timeout: time.Second})
	t.Cleanup(func() { _ = engine.Close() })
	for _, tc := range fixture.Tests {
		t.Run(tc.Name, func(t *testing.T) {
			var series []storage.Series
			for _, input := range tc.Input {
				ls, err := parser.NewParser(parser.Options{}).ParseMetric(input.Series)
				if err != nil {
					t.Fatal(err)
				}
				chunk := chunkenc.NewXORChunk()
				appender, err := chunk.Appender()
				if err != nil {
					t.Fatal(err)
				}
				appender.Append(0, 0, input.Values)
				series = append(series, &storage.SeriesEntry{Lset: ls, SampleIteratorFn: chunk.Iterator})
			}
			slices.SortFunc(series, func(a, b storage.Series) int { return labels.Compare(a.Labels(), b.Labels()) })
			store := &storage.MockQueryable{MockQuerier: &storage.MockQuerier{SelectMockFunction: func(_ bool, _ *storage.SelectHints, matchers ...*labels.Matcher) storage.SeriesSet {
				var selected []storage.Series
				for _, s := range series {
					matches := true
					for _, m := range matchers {
						if !m.Matches(s.Labels().Get(m.Name)) {
							matches = false
							break
						}
					}
					if matches {
						selected = append(selected, s)
					}
				}
				return &leaseSeriesSet{series: selected}
			}}}
			seen := map[string]bool{}
			for _, test := range tc.Queries {
				if test.EvalTime != "0m" {
					t.Fatal("instant fixtures must evaluate at 0m")
				}
				if !queries[test.Expr] {
					t.Fatalf("fixture must evaluate a current dashboard query: %s", test.Expr)
				}
				seen[test.Expr] = true
				query, err := engine.NewInstantQuery(context.Background(), store, nil, test.Expr, time.Unix(0, 0))
				if err != nil {
					t.Fatal(err)
				}
				defer query.Close()
				result := query.Exec(context.Background())
				vector, err := result.Vector()
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]float64{}
				for _, sample := range vector {
					got[sample.Metric.String()] = sample.F
				}
				want := map[string]float64{}
				for _, sample := range test.Samples {
					ls, err := parser.NewParser(parser.Options{}).ParseMetric(sample.Labels)
					if err != nil {
						t.Fatal(err)
					}
					want[ls.String()] = sample.Value
				}
				if len(got) != len(want) {
					t.Errorf("query %s: got %v, want %v", test.Expr, got, want)
					continue
				}
				for ls, value := range want {
					if actual, ok := got[ls]; !ok || actual != value {
						t.Errorf("query %s: got %v, want %v", test.Expr, got, want)
						break
					}
				}
			}
			if len(seen) != len(panels) {
				t.Fatal("each scenario must exercise every panel")
			}
		})
	}
}

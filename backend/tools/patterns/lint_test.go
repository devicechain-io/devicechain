// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func lintOf(t *testing.T, root string) (fail, notes []string) {
	t.Helper()
	found, err := LintTree(root)
	if err != nil {
		t.Fatal(err)
	}
	fail, notes, err = LintVerdict(root, found)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func wantAll(t *testing.T, got []string, subs ...string) {
	t.Helper()
	joined := strings.Join(got, "\n")
	for _, s := range subs {
		if !strings.Contains(joined, s) {
			t.Fatalf("no finding contains %q; got:\n%s", s, joined)
		}
	}
}

func wantNone(t *testing.T, got []string) {
	t.Helper()
	if len(got) != 0 {
		t.Fatalf("unexpected findings:\n%s", strings.Join(got, "\n"))
	}
}

// ---- duration arithmetic ----

func TestDurationArithmeticPlantedViolations(t *testing.T) {
	for name, expr := range map[string]string{
		"plain":      "time.Duration(c.TimeoutSeconds) * time.Second",
		"reversed":   "time.Second * time.Duration(c.TimeoutSeconds)",
		"scaled":     "2 * time.Duration(c.a.TimeoutMs) * time.Millisecond",
		"deref":      "time.Duration(*c.DrainSeconds) * time.Second",
		"parens":     "(time.Duration(c.Minutes)) * time.Minute",
		"inside add": "base + time.Duration(c.Hours)*time.Hour",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "backend/services/svc/x.go", "package svc\n\nimport \"time\"\n\nfunc f(c cfg, base time.Duration) time.Duration { return "+expr+" }\n")
			fail, _ := lintOf(t, root)
			wantAll(t, fail, "backend/services/svc/x.go:5:", "[duration-arithmetic]", "checked duration helper", "in f:")
		})
	}
}

func TestDurationArithmeticLegitimateShapesPass(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x.go", `package svc

import "time"

const retries = 3

func a(n int) time.Duration      { return time.Duration(n) * time.Second }
func b() time.Duration           { return 5 * time.Second }
func c(c cfg) time.Duration      { return time.Duration(c.X) + time.Second }
func d(c cfg) time.Duration      { return time.Duration(c.X) * time.Nanosecond }
func e(c cfg) int64              { return int64(c.X) * 1000 }
func f(c cfg) time.Duration      { return c.Timeout() * time.Second }
func g(c cfg) time.Duration      { return time.Duration(c.Window.Seconds()) }
`)
	write(t, root, "backend/services/svc/x_test.go", "package svc\n\nimport \"time\"\n\nvar _ = time.Duration(cfg.X) * time.Second\n")
	fail, _ := lintOf(t, root)
	wantNone(t, fail)
}

// ---- time.Sleep in tests ----

func TestTestSleepPlantedViolations(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x_test.go", `package svc

import (
	"testing"
	"time"
)

func TestA(t *testing.T) {
	go work()
	time.Sleep(50 * time.Millisecond)
}

func TestB(t *testing.T) {
	t.Run("sub", func(t *testing.T) {
		time.Sleep(time.Second)
	})
}

func helper() {
	time.Sleep(time.Millisecond)
}
`)
	fail, _ := lintOf(t, root)
	wantAll(t, fail, "x_test.go:10:", "in TestA:", "x_test.go:15:", "in TestB:", "x_test.go:20:", "in helper:", "require.Eventually")
	if len(fail) != 3 {
		t.Fatalf("want 3 findings, got %d:\n%s", len(fail), strings.Join(fail, "\n"))
	}
}

func TestTestSleepLegitimateUsesPass(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x_test.go", `package svc

import (
	"testing"
	"time"
)

func TestPoll(t *testing.T) {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSimulatedWork(t *testing.T) {
	stub := func() { time.Sleep(50 * time.Millisecond) }
	go func() { time.Sleep(time.Second); close(ch) }()
	run(stub)
}

func TestNegativeWait(t *testing.T) {
	// sleep-ok: nothing may be published inside the window
	time.Sleep(100 * time.Millisecond)
	time.Sleep(100 * time.Millisecond) // sleep-ok: same window
}
`)
	fail, _ := lintOf(t, root)
	wantNone(t, fail)
}

func TestSleepOutsideTestFilesIsNotThisChecksBusiness(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x.go", "package svc\n\nimport \"time\"\n\nfunc f() { time.Sleep(time.Second) }\n")
	fail, _ := lintOf(t, root)
	wantNone(t, fail)
}

// ---- IN lists ----

func TestInListPlantedViolations(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x.go", `package svc

func plucked(db *gorm.DB) error {
	var ids []uint
	if err := db.Model(&D{}).Pluck("id", &ids).Error; err != nil {
		return err
	}
	return db.Where("device_id IN ?", ids).Delete(&L{}).Error
}

func appended(db *gorm.DB, rows []R) error {
	var tokens []string
	for _, r := range rows {
		tokens = append(tokens, r.Token)
	}
	var out []D
	return db.Find(&out, "token in ?", tokens).Error
}

func collected(db *gorm.DB, m map[string]bool) error {
	keys := slices.Sorted(maps.Keys(m))
	return db.Where("(token) IN (?)", keys).Delete(&D{}).Error
}
`)
	fail, _ := lintOf(t, root)
	wantAll(t, fail, "x.go:8:", "in plucked:", "x.go:17:", "in appended:", "x.go:22:", "in collected:",
		"rdb.MaxLookupKeys", "api_x509_revocation_kicks.go", "rdb.FindByKeys")
	if len(fail) != 3 {
		t.Fatalf("want 3 findings, got %d:\n%s", len(fail), strings.Join(fail, "\n"))
	}
}

func TestInListLegitimateShapesPass(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x.go", `package svc

func chunked(db *gorm.DB) error {
	var ids []uint
	db.Model(&D{}).Pluck("id", &ids)
	for chunk := range slices.Chunk(ids, rdb.MaxLookupKeys) {
		if err := db.Where("device_id IN ?", chunk).Delete(&L{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func supplied(db *gorm.DB, tokens []string) error {
	var out []D
	return db.Find(&out, "token in ?", tokens).Error
}

func literal(db *gorm.DB) error {
	var out []D
	return db.Find(&out, "kind IN ?", []string{"a", "b"}).Error
}

func notAnIn(db *gorm.DB, rows []R) error {
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return db.Where("name = ?", names[0]).Delete(&D{}).Error
}
`)
	fail, _ := lintOf(t, root)
	wantNone(t, fail)
}

// ---- allowlist ----

func TestAllowlistSilencesExistingSitesAndGatesNewOnes(t *testing.T) {
	root := t.TempDir()
	src := "package svc\n\nimport \"time\"\n\nfunc f(c cfg) time.Duration { return time.Duration(c.A) * time.Second }\n"
	write(t, root, "backend/services/svc/x.go", src)
	write(t, root, allowlistPath, "# existing\nduration-arithmetic backend/services/svc/x.go f 1\n")
	fail, notes := lintOf(t, root)
	wantNone(t, fail)
	wantNone(t, notes)

	// A second site in the same function is new code.
	write(t, root, "backend/services/svc/x.go", strings.Replace(src, "return time.Duration(c.A) * time.Second", "return time.Duration(c.A)*time.Second + time.Duration(c.B)*time.Minute", 1))
	fail, _ = lintOf(t, root)
	wantAll(t, fail, "lists 1 site(s) in f, found 2", "[duration-arithmetic]")

	// A new function is not covered by the entry for another one.
	write(t, root, "backend/services/svc/x.go", src+"\nfunc g(c cfg) time.Duration { return time.Duration(c.A) * time.Hour }\n")
	fail, _ = lintOf(t, root)
	wantAll(t, fail, "in g:")
}

func TestMigratedSiteIsANoteNotAFailure(t *testing.T) {
	root := t.TempDir()
	write(t, root, "backend/services/svc/x.go", "package svc\n\nfunc f() {}\n")
	write(t, root, allowlistPath, "duration-arithmetic backend/services/svc/x.go f 2\n")
	fail, notes := lintOf(t, root)
	wantNone(t, fail)
	wantAll(t, notes, "lists 2 site(s), found 0")
}

func TestMalformedAllowlistIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"short":     "duration-arithmetic backend/x.go f\n",
		"bad count": "duration-arithmetic backend/x.go f zero\n",
		"duplicate": "duration-arithmetic backend/x.go f 1\nduration-arithmetic backend/x.go f 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, allowlistPath, body)
			if _, err := readAllowlist(root); err == nil {
				t.Fatal("accepted a malformed allowlist")
			}
		})
	}
}

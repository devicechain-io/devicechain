// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import "math/big"

// Rule gives probabilities for the metric test alone, before operational holds.
type Rule struct {
	Pairs, MaxWorse      int
	FalseStop, FalsePass *big.Rat
}

// Table chooses the largest passing count with at most 5% false passes.
func Table() []Rule {
	var rules []Rule
	for _, n := range []int{20, 40, 60} {
		k := 0
		for cdf(n, k+1, big.NewRat(3, 10)).Cmp(big.NewRat(1, 20)) <= 0 {
			k++
		}
		stop := new(big.Rat).Sub(big.NewRat(1, 1), cdf(n, k, big.NewRat(1, 10)))
		rules = append(rules, Rule{n, k, stop, cdf(n, k, big.NewRat(3, 10))})
	}
	return rules
}

// Sum P(X <= k) with a common denominator. Each successive numerator
// replaces one failure with a success and adjusts the binomial coefficient.
func cdf(n, k int, p *big.Rat) *big.Rat {
	q := new(big.Int).Sub(p.Denom(), p.Num())
	term := new(big.Int).Exp(q, big.NewInt(int64(n)), nil)
	sum := new(big.Int).Set(term)
	for i := 0; i < k; i++ {
		term.Mul(term, big.NewInt(int64(n-i)))
		term.Mul(term, p.Num())
		term.Quo(term, big.NewInt(int64(i+1)))
		term.Quo(term, q)
		sum.Add(sum, term)
	}
	return new(big.Rat).SetFrac(sum, new(big.Int).Exp(p.Denom(), big.NewInt(int64(n)), nil))
}

// Interval is the equal-tailed exact 95% Clopper-Pearson interval.
type Interval struct{ Low, High float64 }

// Invert the 2.5% lower tail. Reflect failures for the other endpoint.
func upper(n, k int) float64 {
	if k == n {
		return 1
	}
	lo, hi := 0.0, 1.0
	for range 53 {
		mid := (lo + hi) / 2
		if cdf(n, k, new(big.Rat).SetFloat64(mid)).Cmp(big.NewRat(1, 40)) > 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

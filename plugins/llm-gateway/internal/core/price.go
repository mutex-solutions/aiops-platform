// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"math/big"
	"regexp"

	limiter "github.com/mutex-solutions/aiops-platform/sdk/def/limiter/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
)

// Price is that of a model: millionths of a dollar for a million tokens.
type Price struct{ Input, Cached, Output int64 }

// MicroUSD reads an amount of dollars, as an operator writes one, as millionths of a dollar.
func MicroUSD(s string) (int64, error) {
	m := regexp.MustCompile(`^([0-9]{1,9})(?:\.([0-9]{1,6}))?$`).FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New(`is no amount of dollars such as "0.40", with at most six decimals`)
	}
	var n int64
	for _, d := range m[1] + (m[2] + "000000")[:6] {
		n = 10*n + int64(d-'0')
	}
	return n, nil
}

// Unit is what the budget of a day counts at the price p.
func (p Price) Unit() llm.Unit {
	if p == (Price{}) {
		return llm.Runs
	}
	return llm.USD
}

// cost is what u costs, rounded up to a millionth of a dollar.
func (p Price) cost(u llmproviders.Usage) int64 {
	sum := new(big.Int)
	for _, x := range [][2]int64{{u.InputTokens - u.CachedTokens, p.Input}, {u.CachedTokens, p.Cached}, {u.OutputTokens, p.Output}} {
		sum.Add(sum, new(big.Int).Mul(big.NewInt(x[0]), big.NewInt(x[1])))
	}
	sum.Add(sum, big.NewInt(1e6-1)).Quo(sum, big.NewInt(1e6))
	if !sum.IsInt64() || sum.Int64() > limiter.MaxLimit {
		return limiter.MaxLimit
	}
	return sum.Int64()
}

// most is the highest price of a request with in tokens at most and an answer of out at most.
func (p Price) most(in, out int64) int64 {
	if p.Cached > p.Input {
		p.Input = p.Cached
	}
	return p.cost(llmproviders.Usage{InputTokens: in, OutputTokens: out})
}

// framing bounds what the template of a model adds to the text of a request: the marks around each
// message, and the instructions that come with tools.
const framing, toolFraming = 16, 256

// tokensAtMost is what a request may have at most, whose text has size bytes: no token holds less
// than a byte of it.
func tokensAtMost(r *llm.Request, size int64) int64 {
	size += framing * int64(len(r.Messages)+2)
	if len(r.Tools) > 0 {
		size += toolFraming + framing*int64(len(r.Tools))
	}
	return size
}

// usable reports whether the count of a provider is one: none is negative or absurd, and a request
// has a token at least.
func usable(u *llmproviders.Usage) bool {
	const absurd = 1 << 40
	return u != nil && u.CachedTokens >= 0 && u.InputTokens > 0 && u.InputTokens >= u.CachedTokens && u.OutputTokens >= 0 && u.InputTokens < absurd && u.OutputTokens < absurd
}

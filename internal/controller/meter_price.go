package controller

import (
	"strings"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/ledger"
)

// CallCost prices one model call in USD at the built-in list prices, and says whether its model has a price.
// The model priced is the one that answered, else the one asked for less its engine's prefix. A ledger line's
// input is the whole prompt, cache reads and writes included, so the ordinary input is what is left once both
// are taken out; each part is charged once at its own rate, and a long-prompt rate is chosen from this call
// alone. An unpriced call is 0 and false: it is counted apart, never as free.
func CallCost(l ledger.Line) (usd float64, priced bool) {
	model := l.ResponseModel
	if model == "" {
		model = l.RequestModel
		if prefix, rest, ok := strings.Cut(model, ":"); ok && prefix == l.Engine && l.Engine != "" {
			model = rest
		}
	}
	if !cost.Priced(model) {
		return 0, false
	}
	ordinary := max(l.InputTokens-l.CacheRead-l.CacheWrite, 0)
	return cost.CalculateRequest(model, ordinary, l.OutputTokens, l.CacheRead, l.CacheWrite), true
}

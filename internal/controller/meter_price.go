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
	p := CallPrice(l)
	return p.USD, p.Priced
}

// Price is one call's price: USD at list prices; Priced, whether its model has a price; Floor, whether part of it
// was a guess at the cheaper end (cache writes whose lifetime the ledger did not record, priced at the five-minute
// rate), so the real cost may be higher.
type Price struct {
	USD    float64
	Priced bool
	Floor  bool
}

// CallPrice prices one call as CallCost does, with cache writes at the rate of the lifetime the ledger recorded.
func CallPrice(l ledger.Line) Price {
	model := l.ResponseModel
	if model == "" {
		model = l.RequestModel
		if prefix, rest, ok := strings.Cut(model, ":"); ok && prefix == l.Engine && l.Engine != "" {
			model = rest
		}
	}
	if !cost.Priced(model) {
		return Price{}
	}
	ordinary := max(l.InputTokens-l.CacheRead-l.CacheWrite, 0)
	write1h := int64(0)
	if l.CacheWrite1h != nil {
		write1h = min(max(*l.CacheWrite1h, 0), l.CacheWrite)
	}
	p := Price{
		USD:    cost.CalculateRequestSplit(model, ordinary, l.OutputTokens, l.CacheRead, l.CacheWrite-write1h, write1h),
		Priced: true,
		Floor:  l.CacheWrite > 0 && l.CacheWrite1h == nil,
	}
	// Advisor calls are reported apart and priced at the advisor model's rates. A part that cannot be priced (no
	// price for the model, or calls on more than one model) leaves the price a floor rather than calling it free.
	// The advisor's cache writes carry no lifetime split, so they are priced at the five-minute rate.
	if l.AdvisorCalls > 0 {
		if cost.Priced(l.AdvisorModel) {
			ordinary := max(l.AdvisorInputTokens-l.AdvisorCacheRead-l.AdvisorCacheWrite, 0)
			p.USD += cost.CalculateRequestSplit(l.AdvisorModel, ordinary, l.AdvisorOutputTokens, l.AdvisorCacheRead, l.AdvisorCacheWrite, 0)
			p.Floor = p.Floor || l.AdvisorCacheWrite > 0
		} else {
			p.Floor = true
		}
	}
	return p
}

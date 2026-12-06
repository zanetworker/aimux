package parts

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Budget is what an engine may spend in a calendar period (docs/superpowers/specs/2026-12-01-engine-budgets.md):
// money (Limit, in Currency, USD unless stated; another currency needs USDRate, one USD in it, set by the owner)
// or Tokens (input and output, cached reads included), per day, week or month on the machine's clock. WarnAt is
// the share at which the screens and a notification say it is near (0.8 when left out). It never stops a call:
// refusing at the limit is not built yet, so the setting for it is not accepted.
type Budget struct {
	Limit    float64
	Tokens   int64
	Currency string // money budgets only
	USDRate  float64
	Per      string // day, week or month
	WarnAt   float64
}

// The periods a budget is counted over.
const (
	PerDay   = "day"
	PerWeek  = "week"
	PerMonth = "month"
)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// budget reads an engine's budget. A mistake is a problem at its line; the budget is then nil.
func (s *Settings) budget(path string, node *yaml.Node) *Budget {
	if node.Kind != yaml.MappingNode {
		s.problem(path, node, "a budget is written as its settings, such as {limit: 300, per: month}")
		return nil
	}
	before := len(s.problems)
	out := Budget{WarnAt: 0.8}
	stated := map[string]*yaml.Node{}
	s.twice(path, node)
	for i := 0; i+1 < len(node.Content); i += 2 {
		field, value := node.Content[i].Value, node.Content[i+1]
		stated[field] = value
		at := path + "." + field
		var text string
		if value.Kind != yaml.ScalarNode || value.Decode(&text) != nil {
			s.problem(at, value, "write one value here")
			continue
		}
		switch field {
		case "limit":
			n, err := strconv.ParseFloat(text, 64)
			if err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) {
				s.problem(at, value, "a limit is an amount of money above zero, such as 300")
				continue
			}
			out.Limit = n
		case "tokens":
			n, ok := TokenCount(text)
			if !ok {
				s.problem(at, value, "tokens is a count above zero, such as 50M or 250k")
				continue
			}
			out.Tokens = n
		case "per":
			if text != PerDay && text != PerWeek && text != PerMonth {
				s.problem(at, value, "a budget is per day, week or month")
				continue
			}
			out.Per = text
		case "warn_at":
			n, err := strconv.ParseFloat(strings.TrimSuffix(text, "%"), 64)
			if err != nil || n <= 0 || n >= 100 {
				s.problem(at, value, "warn_at is a share between 0%% and 100%%, such as 80%%")
				continue
			}
			out.WarnAt = n / 100
		case "currency":
			if !currencyCode.MatchString(text) {
				s.problem(at, value, "a currency is a three-letter code, such as USD or EUR")
				continue
			}
			out.Currency = text
		case "usd_rate":
			n, err := strconv.ParseFloat(text, 64)
			if err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) {
				s.problem(at, value, "usd_rate is what one US dollar is in the budget's currency, above zero")
				continue
			}
			out.USDRate = n
		case "at_limit":
			s.problem(at, value, "a budget only warns for now: refusing calls at the limit is not built yet")
		default:
			s.problem(at, node.Content[i], "%q is not a setting of a budget", plain(field))
		}
	}
	switch {
	case stated["limit"] != nil && stated["tokens"] != nil:
		s.problem(path, node, "a budget is money (limit) or tokens, not both")
	case stated["limit"] == nil && stated["tokens"] == nil:
		s.problem(path, node, "a budget needs a limit (money) or tokens")
	}
	if stated["per"] == nil {
		s.problem(path+".per", node, "say what the budget is per: day, week or month")
	}
	if stated["tokens"] != nil {
		for _, field := range []string{"currency", "usd_rate"} {
			if v := stated[field]; v != nil {
				s.problem(path+"."+field, v, "a token budget has no currency")
			}
		}
	} else {
		if out.Currency == "" && stated["currency"] == nil {
			out.Currency = "USD"
		}
		switch {
		case out.Currency == "USD" && stated["usd_rate"] != nil:
			s.problem(path+".usd_rate", stated["usd_rate"], "usd_rate is for a budget in another currency than USD")
		case out.Currency != "" && out.Currency != "USD" && stated["usd_rate"] == nil:
			s.problem(path+".usd_rate", node, "a budget in another currency than USD needs usd_rate: what one US dollar is in it")
		}
	}
	if len(s.problems) > before {
		return nil
	}
	return &out
}

// TokenCount reads 50M, 250k or 1200 as a count above zero.
func TokenCount(text string) (int64, bool) {
	scale := int64(1)
	switch {
	case strings.HasSuffix(text, "M"):
		scale, text = 1_000_000, strings.TrimSuffix(text, "M")
	case strings.HasSuffix(text, "k"):
		scale, text = 1_000, strings.TrimSuffix(text, "k")
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) || n*float64(scale) > math.MaxInt64/2 {
		return 0, false
	}
	return int64(n * float64(scale)), true
}

// SetBudget gives an engine of the file a budget, replacing one it has, written on one line. A budget that
// would not be valid is refused and nothing is written.
func SetBudget(file, engine string, b Budget) error {
	return change(file, func(s Settings) ([]step, error) {
		// Only an engine the file states: naming another, even a built-in one, would change which engines the
		// proxy runs (a stated list is the whole list), which a budget must never do.
		e, stated := s.Parts[proxyPart].Engines[engine]
		if !stated {
			return nil, fmt.Errorf("the file states no engine called %s; add it under parts.inference-proxy.engines first (aimux engine enable %s for a built-in one)", plain(engine), plain(engine))
		}
		var steps []step
		if e.Budget != nil {
			steps = append(steps, step{budgetPath(engine), nil}) // the editor adds a budget, never rewrites one in place
		}
		var flow Flow
		if b.Tokens > 0 {
			flow = append(flow, Pair{"tokens", int(b.Tokens)})
		} else {
			flow = append(flow, Pair{"limit", number(b.Limit)})
		}
		flow = append(flow, Pair{"per", b.Per})
		if b.WarnAt > 0 && b.WarnAt != 0.8 {
			flow = append(flow, Pair{"warn_at", strconv.FormatFloat(b.WarnAt*100, 'f', -1, 64) + "%"})
		}
		if b.Currency != "" && b.Currency != "USD" {
			flow = append(flow, Pair{"currency", b.Currency})
		}
		if b.USDRate > 0 {
			flow = append(flow, Pair{"usd_rate", number(b.USDRate)})
		}
		return append(steps, step{budgetPath(engine), flow}), nil
	})
}

// ClearBudget takes an engine's budget out of the file.
func ClearBudget(file, engine string) error {
	return change(file, func(s Settings) ([]step, error) {
		if e, stated := s.Parts[proxyPart].Engines[engine]; !stated || e.Budget == nil {
			return nil, fmt.Errorf("%s has no budget in the file", plain(engine))
		}
		return []step{{budgetPath(engine), nil}}, nil
	})
}

func budgetPath(engine string) []string {
	return []string{"parts", proxyPart, "engines", engine, "budget"}
}

// number is a value for the file: a whole number as one, any other as its shortest text.
func number(n float64) any {
	if n == float64(int64(n)) {
		return int(n)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

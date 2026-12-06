package cmd

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/parts"
)

// readBudgets is every budgeted engine of the config file and how far it is into its period, from the ledger:
// what aimux cost, aimux engine list and GET /api/budgets show. No budget is an empty list.
func readBudgets(home string, now time.Time) ([]controller.BudgetState, error) {
	if home == "" {
		return nil, errors.New("the home folder is not known, so the config file cannot be found; set HOME")
	}
	s, err := parts.Load(filepath.Join(home, ".aimux", "config.yaml"))
	if err != nil {
		return nil, err
	}
	// A budget with a mistake is not dropped as if there were none: it is the error.
	for _, p := range s.Validate() {
		if strings.Contains(p.Path, ".budget") {
			return nil, fmt.Errorf("line %d: %s: %s", p.Line, p.Path, p.Message)
		}
	}
	budgets := map[string]parts.Budget{}
	proxy := s.Parts["inference-proxy"]
	for name := range proxy.Engines {
		if b := proxy.Engine(name).Budget; b != nil {
			budgets[name] = *b
		}
	}
	return controller.Budgets(filepath.Join(home, ".aimux", "ledger"), budgets, now)
}

// budgetLine says where one budget stands, in a line: spent of limit this period, the share, where it warns or
// that it is past that, and when it starts again. ≥ when the spend may be higher than what was priced.
func budgetLine(b controller.BudgetState) string {
	amount := func(n float64) string {
		if b.Unit == controller.BudgetTokens {
			return costCount(int64(n))
		}
		if b.Currency == "USD" || b.Currency == "" {
			return fmt.Sprintf("$%.2f", n)
		}
		return fmt.Sprintf("%.2f %s", n, b.Currency)
	}
	spent := amount(b.Spent)
	if b.Floor {
		spent = "≥" + spent
	}
	limit := amount(b.Limit)
	if b.Unit == controller.BudgetTokens {
		limit += " tokens"
	}
	period := map[string]string{parts.PerDay: "today", parts.PerWeek: "this week", parts.PerMonth: "this month"}[b.Per]
	line := fmt.Sprintf("%s: %s of %s %s (%.0f%%)", b.Engine, spent, limit, period, b.Share*100)
	switch b.State {
	case controller.BudgetReached:
		line += " · reached"
	case controller.BudgetWarn:
		line += " · past its warning"
	default:
		line += " · warns at " + amount(b.Limit*b.WarnAt)
	}
	return line + " · starts again " + b.ResetsAt.Local().Format("Jan 2")
}

// writeBudgets prints a line per budget, or nothing when there are none.
func writeBudgets(out io.Writer, budgets []controller.BudgetState) {
	for _, b := range budgets {
		_, _ = fmt.Fprintln(out, budgetLine(b))
	}
}

func newEngineBudgetCmd(env frontEnv) *cobra.Command {
	var per, currency string
	var usdRate, warnAt float64
	var tokens, clear bool
	cmd := &cobra.Command{
		Use:   "budget <engine> [<amount>]",
		Short: "Give an engine a budget per day, week or month, or --clear it",
		Long: "A budget says what an engine may spend in a calendar period on this machine's clock: a day from midnight,\n" +
			"a week from Monday, a month from the 1st. The amount is US dollars at list prices unless --currency says\n" +
			"another (then --usd-rate, what one dollar is in it, is required), or tokens with --tokens (50M, 250k).\n" +
			"It warns at --warn-at percent (80 when left out): aimux cost, aimux engine list and GET /api/budgets\n" +
			"say so. It never stops a call. It counts what passed the model proxy, the spend through this engine; the\n" +
			"provider's own bill can count more. The config file is changed and nothing restarts.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(c *cobra.Command, a []string) error {
			c.SilenceUsage = true
			if env.Home == "" {
				return errors.New("the home folder is not known, so the config file cannot be found; set HOME")
			}
			file := filepath.Join(env.Home, ".aimux", "config.yaml")
			engine := a[0]
			switch {
			case clear && len(a) == 2:
				return errors.New("--clear takes no amount")
			case clear:
				if err := parts.ClearBudget(file, engine); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(c.OutOrStdout(), "%s has no budget now.\n", engine)
				return nil
			case len(a) == 1:
				return errors.New("say the amount, such as: aimux engine budget " + engine + " 300")
			}
			b := parts.Budget{Per: per, Currency: strings.ToUpper(currency), USDRate: usdRate}
			if warnAt != 0 {
				b.WarnAt = warnAt / 100
			}
			if tokens {
				n, ok := parts.TokenCount(a[1])
				if !ok {
					return errors.New("tokens is a count above zero, such as 50M or 250k")
				}
				b.Tokens = n
			} else {
				n, err := strconv.ParseFloat(a[1], 64)
				if err != nil || n <= 0 {
					return fmt.Errorf("the amount is money above zero, such as 300 (or tokens with --tokens)")
				}
				b.Limit = n
			}
			if err := parts.SetBudget(file, engine, b); err != nil {
				return err
			}
			states, err := readBudgets(env.Home, time.Now())
			if err != nil {
				return err
			}
			for _, st := range states {
				if st.Engine == engine {
					_, _ = fmt.Fprintln(c.OutOrStdout(), budgetLine(st))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&per, "per", parts.PerMonth, "day, week or month")
	cmd.Flags().BoolVar(&tokens, "tokens", false, "the amount is tokens (50M, 250k), not money")
	cmd.Flags().StringVar(&currency, "currency", "", "the budget's currency when not USD, such as EUR")
	cmd.Flags().Float64Var(&usdRate, "usd-rate", 0, "what one US dollar is in --currency; required with it")
	cmd.Flags().Float64Var(&warnAt, "warn-at", 0, "the percent of the budget at which it warns (80 when left out)")
	cmd.Flags().BoolVar(&clear, "clear", false, "take the engine's budget out")
	return cmd
}

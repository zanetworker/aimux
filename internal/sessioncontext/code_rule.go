package sessioncontext

import "strings"

// codeExchange stands in for an exchange left out because it holds code.
const codeExchange = "[exchange with code omitted]"

// hasCode reports whether text (line endings already normalized) may hold
// code: a fence marker (``` or ~~~) anywhere, or a line with a tab or a
// run of 4 or more spaces anywhere in it. It does not parse Markdown:
// indented code inside lists, quotes or any mix of them always has one of
// these, so no container edge case can let a block through. Some prose is
// dropped too, which is the intended trade.
func hasCode(text string) bool {
	if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		return true
	}
	return strings.Contains(text, "\t") || strings.Contains(text, "    ")
}

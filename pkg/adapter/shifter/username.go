package shifter

import (
	"strings"

	"github.com/AwaludinAR/rexy/pkg/grammar"
)

// Username builds the username Shifter expects. The caller passes the label as
// the subaccount, so spec.Label is ignored.
func Username(account string, spec grammar.Spec, subaccount string) string {
	var b strings.Builder
	b.WriteString("customer-")
	b.WriteString(account)
	b.WriteString("-subaccount-")
	b.WriteString(subaccount)
	if tokens := spec.Tokens(); len(tokens) > 0 {
		b.WriteByte('-')
		b.WriteString(strings.Join(tokens, "-"))
	}
	return b.String()
}

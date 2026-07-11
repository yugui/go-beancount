package print

import (
	"context"
	"fmt"
	"os"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/core/printer"
	"github.com/yugui/go-beancount/pkg/ledger/postproc"
)

func init() {
	postproc.Register("beansprout.plugins.print", postproc.PluginFunc(apply))
	postproc.Register("github.com/yugui/go-beancount/pkg/ledger/postproc/sprout/print", postproc.PluginFunc(apply))
}

// apply writes options and every directive to os.Stderr, then returns the
// ledger unchanged. See the package godoc for the deliberate os.Stderr
// deviation and upstream attribution.
func apply(ctx context.Context, in postproc.Input) (postproc.Result, error) {
	if err := ctx.Err(); err != nil {
		return postproc.Result{}, err
	}

	for _, e := range in.Options.Snapshot() {
		var val any
		switch e.Kind {
		case ast.KindString:
			val = e.String()
		case ast.KindBool:
			val = e.Bool()
		case ast.KindDecimal:
			val = e.Decimal()
		case ast.KindStringList:
			val = e.StringList()
		case ast.KindInt:
			val = e.Int()
		case ast.KindDecimalMap:
			val = e.DecimalMap()
		case ast.KindIntMap:
			val = e.IntMap()
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", e.Key, val)
	}

	if in.Directives != nil {
		for _, d := range in.Directives {
			_ = printer.Fprint(os.Stderr, d)
		}
	}

	return postproc.Result{}, nil
}

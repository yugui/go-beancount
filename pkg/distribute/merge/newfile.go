package merge

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/yugui/go-beancount/internal/atomicfile"
	"github.com/yugui/go-beancount/internal/formatopt"
	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/core/printer"
	"github.com/yugui/go-beancount/pkg/distribute/comment"
)

// mergeNewFile creates plan.Path from scratch, sorting the inserts according
// to plan.Order (stable, so same-date inserts retain input order) and
// emitting them with B/N spacing applied between consecutive directives.
// The first insert starts at byte 0 with no leading blank lines; the file
// ends with exactly one newline (printer-supplied).
func mergeNewFile(plan Plan) (Stats, error) {
	inserts := make([]Insert, len(plan.Inserts))
	copy(inserts, plan.Inserts)
	sort.SliceStable(inserts, func(i, j int) bool {
		return lessByOrder(plan.Order, inserts[i].Directive.DirDate(), inserts[j].Directive.DirDate())
	})

	var buf bytes.Buffer
	for i, ins := range inserts {
		if i > 0 {
			// Inter-insert padding: there is no existing side, so X=0.
			buf.WriteString(paddingFor(plan.InsertBlankLinesBetweenDirectives, plan.BlankLinesBetweenDirectives, 0))
		}
		if err := printInsert(&buf, plan, ins); err != nil {
			return Stats{Path: plan.Path}, err
		}
	}

	if dir := filepath.Dir(plan.Path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return Stats{Path: plan.Path}, fmt.Errorf("merge: creating parent directories for %q: %w", plan.Path, err)
		}
	}
	if err := atomicfile.Write(plan.Path, buf.Bytes()); err != nil {
		return Stats{Path: plan.Path}, fmt.Errorf("merge: writing %q: %w", plan.Path, err)
	}
	written, commented := tallyInserts(inserts)
	return Stats{Path: plan.Path, Written: written, Commented: commented}, nil
}

// printInsert resolves the per-insert format options against
// formatopt.Default(), overrides the two spacing fields with the
// plan's values (file-level spacing belongs to the Plan), and prints
// the directive to w. The printer emits a trailing newline. Commented
// inserts are rendered through comment.Emit with the insert's Prefix.
//
// When ins.StripMetaKeys is non-empty the directive is deep-cloned and
// the listed metadata keys are removed before printing. The original
// AST is never mutated.
func printInsert(w *bytes.Buffer, plan Plan, ins Insert) error {
	d := ast.StripMetaKeys(ins.Directive, ins.StripMetaKeys)
	if ins.Commented {
		prefix := ins.Prefix
		if prefix == "" {
			prefix = "; "
		}
		if err := comment.Emit(w, d, prefix); err != nil {
			return fmt.Errorf("merge: printing commented directive: %w", err)
		}
		return nil
	}
	eff := formatopt.Resolve(ins.Format)
	eff.BlankLinesBetweenDirectives = plan.BlankLinesBetweenDirectives
	eff.InsertBlankLinesBetweenDirectives = plan.InsertBlankLinesBetweenDirectives
	if err := printer.Fprint(w, d, optsAsClosures(eff)...); err != nil {
		return fmt.Errorf("merge: printing directive: %w", err)
	}
	return nil
}

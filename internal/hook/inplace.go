package hook

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/xrchitron/berth/internal/jobkey"
)

// RewriteOptions controls how heavy calls in a shell command are wrapped.
type RewriteOptions struct {
	Binary     string        // executable inserted before "run"; defaults to "berth"
	Source     string        // agent source tag ("claude", "codex", "agy", "orca")
	Cwd        string        // working directory for package.json and .orca/berth.json lookup
	Wait       time.Duration // optional --wait duration added to rewritten calls
	Timeout    time.Duration // optional --timeout duration added to rewritten calls
	DisableEnv bool          // true when BERTH_DISABLE=1 is set in the process environment
}

// RewriteResult is returned by Rewrite.
type RewriteResult struct {
	Command   string
	Rewritten bool
	Classes   []string
}

type prefixEdit struct {
	offset int
	prefix string
	class  string
}

// ResolveHookBinary returns "berth" when PATH resolves to the running executable,
// otherwise the running executable path so hooks installed in $BERTH_HOME/bin/berth
// invoke the exact binary even when $BERTH_HOME/bin is absent from PATH or shadowed.
func ResolveHookBinary() string {
	exe, exeErr := os.Executable()
	if looked, err := exec.LookPath("berth"); err == nil {
		if exeErr != nil || exe == "" || sameExecutableFile(looked, exe) {
			return "berth"
		}
	}
	if exeErr == nil && exe != "" {
		return exe
	}
	return "berth"
}

func sameExecutableFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// Rewrite parses command as a Bash script and inserts `berth run ... -- ` immediately before
// heavy simple calls (*syntax.CallExpr), preserving surrounding syntax byte-for-byte.
// On parse error, self-invocation, or BERTH_DISABLE=1 it fails open and returns command unchanged.
func Rewrite(command string, opts RewriteOptions) RewriteResult {
	unchanged := RewriteResult{Command: command, Rewritten: false}
	if opts.DisableEnv || strings.TrimSpace(command) == "" {
		return unchanged
	}

	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil {
		return unchanged
	}
	if astHasSelfOrDisable(file) {
		return unchanged
	}

	bin := opts.Binary
	if bin == "" {
		bin = "berth"
	}
	cache := newResolverCache()

	var edits []prefixEdit
	walkScriptCalls(file, opts.Cwd, func(call *syntax.CallExpr, curCwd string) {
		argv := callExprArgv(call)
		if len(argv) == 0 {
			return
		}
		class, heavy := classifyArgv(argv, curCwd, cache, 0, nil)
		if !heavy {
			return
		}
		offset := int(call.Args[0].Pos().Offset())
		if offset < 0 || offset > len(command) {
			return
		}
		prefix := buildRunPrefix(bin, class, opts.Source, argv, opts.Wait, opts.Timeout)
		edits = append(edits, prefixEdit{
			offset: offset,
			prefix: prefix,
			class:  class,
		})
	})

	if len(edits) == 0 {
		return unchanged
	}

	// Collect classes in source order before sorting edits in reverse for splicing.
	sort.Slice(edits, func(i, j int) bool {
		return edits[i].offset < edits[j].offset
	})
	deduped := edits[:0]
	for _, e := range edits {
		if len(deduped) > 0 && deduped[len(deduped)-1].offset == e.offset {
			continue
		}
		deduped = append(deduped, e)
	}
	classes := make([]string, len(deduped))
	for i, e := range deduped {
		classes[i] = e.class
	}

	out := command
	for i := len(deduped) - 1; i >= 0; i-- {
		e := deduped[i]
		out = out[:e.offset] + e.prefix + out[e.offset:]
	}

	return RewriteResult{
		Command:   out,
		Rewritten: true,
		Classes:   classes,
	}
}

func buildRunPrefix(bin, class, source string, argv []string, wait, timeout time.Duration) string {
	var b strings.Builder
	if bin == "berth" {
		b.WriteString("berth")
	} else {
		b.WriteString(shellQuote(bin))
	}
	b.WriteString(" run --class ")
	b.WriteString(class)
	if source != "" {
		b.WriteString(" --source ")
		if isSimpleToken(source) {
			b.WriteString(source)
		} else {
			b.WriteString(shellQuote(source))
		}
	}
	if asLabel := jobkey.NormalizeLabel(strings.Join(argv, " ")); asLabel != "" {
		b.WriteString(" --as ")
		b.WriteString(shellQuote(asLabel))
	}
	if wait > 0 {
		b.WriteString(" --wait ")
		b.WriteString(formatSecondsFlag(wait))
	}
	if timeout > 0 {
		b.WriteString(" --timeout ")
		b.WriteString(formatSecondsFlag(timeout))
	}
	b.WriteString(" -- ")
	return b.String()
}

func formatSecondsFlag(d time.Duration) string {
	secs := int(d.Seconds())
	if secs <= 0 {
		secs = 1
	}
	return fmt.Sprintf("%ds", secs)
}

// shellQuote wraps s in POSIX single quotes if needed (always single-quoted when non-trivial).
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isSimpleToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// astHasSelfOrDisable returns true if the AST already invokes berth/heavy-run
// or assigns BERTH_DISABLE=1 anywhere in the command.
func astHasSelfOrDisable(file *syntax.File) bool {
	found := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if found || node == nil {
			return false
		}
		switch n := node.(type) {
		case *syntax.Assign:
			if n.Name != nil && n.Name.Value == "BERTH_DISABLE" {
				if val, ok := wordLiteral(n.Value); ok && (val == "1" || strings.EqualFold(val, "true")) {
					found = true
					return false
				}
			}
		case *syntax.CallExpr:
			argv := callExprArgv(n)
			if len(argv) > 0 {
				if isSelfCommand(argv[0]) {
					found = true
					return false
				}
				unwrapped, _ := unwrapCommand(argv, "")
				if len(unwrapped) > 0 && isSelfCommand(unwrapped[0]) {
					found = true
					return false
				}
				// Handle `export BERTH_DISABLE=1` or `env BERTH_DISABLE=1 ...`.
				for _, tok := range argv {
					if tok == "BERTH_DISABLE=1" || strings.EqualFold(tok, "BERTH_DISABLE=true") {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

// walkScriptCalls traverses statements in execution order while tracking `cd <dir>`
// per scope so subshells do not leak directory changes into outer commands.
func walkScriptCalls(file *syntax.File, startCwd string, fn func(call *syntax.CallExpr, curCwd string)) {
	cwd := startCwd
	for _, stmt := range file.Stmts {
		cwd = walkStmt(stmt, cwd, fn)
	}
}

func walkStmt(stmt *syntax.Stmt, cwd string, fn func(*syntax.CallExpr, string)) string {
	if stmt == nil || stmt.Cmd == nil {
		return cwd
	}
	return walkCmd(stmt.Cmd, cwd, fn)
}

func walkCmd(cmd syntax.Command, cwd string, fn func(*syntax.CallExpr, string)) string {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		argv := callExprArgv(c)
		if len(argv) >= 2 && argv[0] == "cd" {
			target := ""
			for _, a := range argv[1:] {
				if a == "--" {
					continue
				}
				if strings.HasPrefix(a, "-") && a != "-" {
					continue
				}
				target = a
				break
			}
			if target != "" {
				return resolveCwd(cwd, target)
			}
			return cwd
		}
		fn(c, cwd)
		return cwd

	case *syntax.BinaryCmd:
		nextCwd := walkStmt(c.X, cwd, fn)
		if c.Op == syntax.Pipe || c.Op == syntax.PipeAll {
			// Pipeline stages run in subshells; directory changes do not propagate.
			_ = walkStmt(c.Y, cwd, fn)
			return cwd
		}
		return walkStmt(c.Y, nextCwd, fn)

	case *syntax.Subshell:
		subCwd := cwd
		for _, s := range c.Stmts {
			subCwd = walkStmt(s, subCwd, fn)
		}
		return cwd

	case *syntax.Block:
		cur := cwd
		for _, s := range c.Stmts {
			cur = walkStmt(s, cur, fn)
		}
		return cur

	case *syntax.IfClause:
		for cur := c; cur != nil; cur = cur.Else {
			condCwd := cwd
			for _, s := range cur.Cond {
				condCwd = walkStmt(s, condCwd, fn)
			}
			thenCwd := condCwd
			for _, s := range cur.Then {
				thenCwd = walkStmt(s, thenCwd, fn)
			}
		}
		return cwd

	case *syntax.WhileClause:
		loopCwd := cwd
		for _, s := range c.Cond {
			loopCwd = walkStmt(s, loopCwd, fn)
		}
		for _, s := range c.Do {
			loopCwd = walkStmt(s, loopCwd, fn)
		}
		return cwd

	case *syntax.ForClause:
		loopCwd := cwd
		for _, s := range c.Do {
			loopCwd = walkStmt(s, loopCwd, fn)
		}
		return cwd

	case *syntax.CaseClause:
		for _, item := range c.Items {
			itemCwd := cwd
			for _, s := range item.Stmts {
				itemCwd = walkStmt(s, itemCwd, fn)
			}
		}
		return cwd

	case *syntax.TimeClause:
		return walkStmt(c.Stmt, cwd, fn)

	case *syntax.FuncDecl:
		_ = walkStmt(c.Body, cwd, fn)
		return cwd
	}
	return cwd
}

func callExprArgv(call *syntax.CallExpr) []string {
	if call == nil || len(call.Args) == 0 {
		return nil
	}
	argv := make([]string, 0, len(call.Args))
	for _, w := range call.Args {
		s, ok := wordLiteral(w)
		if !ok {
			s = wordFallbackText(w)
		}
		argv = append(argv, s)
	}
	return argv
}

func wordLiteral(w *syntax.Word) (string, bool) {
	if w == nil {
		return "", false
	}
	var b strings.Builder
	for _, p := range w.Parts {
		switch part := p.(type) {
		case *syntax.Lit:
			b.WriteString(part.Value)
		case *syntax.SglQuoted:
			b.WriteString(part.Value)
		case *syntax.DblQuoted:
			for _, dp := range part.Parts {
				lit, ok := dp.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

func wordFallbackText(w *syntax.Word) string {
	var b strings.Builder
	_ = syntax.NewPrinter().Print(&b, w)
	return b.String()
}

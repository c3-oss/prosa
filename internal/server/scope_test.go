package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ofSessions finds SQL that reads or changes something of sessions.
var ofSessions = regexp.MustCompile(`(?i)\b(FROM|JOIN|INTO|UPDATE|USING)\s+(ONLY\s+)?(sessions|turns|session_\w+|sync_state|storage_problems|storage_copies)\b`)

// TestQueriesOfSessionsGoThroughTheScope reads the code of the server. Whatever runs
// SQL about sessions has an auth.Reader for it, or withoutScope says why nobody gets
// something there that they may not see.
func TestQueriesOfSessionsGoThroughTheScope(t *testing.T) {
	t.Parallel()
	for name := range sqlOutsideTheScope(t, ".") {
		assert.Contains(t, withoutScope, name, "read sessions through an auth.Reader, which readAtOnce gives. Where that cannot be, say why in withoutScope")
	}
}

func TestTheListOfQueriesWithoutTheScopeIsCurrent(t *testing.T) {
	t.Parallel()
	found := sqlOutsideTheScope(t, ".")
	for name := range withoutScope {
		assert.True(t, found[name], "%s has no such query any more", name)
	}
}

func TestSQLOutsideTheScopeIsFound(t *testing.T) {
	t.Parallel()
	require.Equal(t, map[string]bool{"testdata.direct": true, "testdata.H.Method": true, "testdata.variable": true, "testdata.text": true, "testdata.helper": true, "testdata.inner": true},
		sqlOutsideTheScope(t, "testdata"))
}

// sqlOutsideTheScope are the functions that give SQL about sessions to a pool or a
// transaction.
func sqlOutsideTheScope(t *testing.T, dir string) map[string]bool {
	t.Helper()
	decls := map[string][]ast.Decl{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == "testdata" && path != dir {
			return filepath.SkipDir
		}
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err == nil {
			decls[file.Name.Name] = append(decls[file.Name.Name], file.Decls...)
		}
		return err
	}))
	out := map[string]bool{}
	for pkg, list := range decls {
		texts := map[string]bool{} // constants and functions that are SQL about sessions, and run none
		for before := -1; before != len(texts); {
			before = len(texts)
			for _, decl := range list {
				if name := declared(decl); mentions(decl, texts) && len(runs(decl)) == 0 {
					texts[name] = true
				}
			}
		}
		for _, decl := range list {
			loose := mentions(decl, texts)
			for _, run := range runs(decl) {
				if about := mentions(run.sql, texts) || (loose && !literal(run.sql)); about && !run.reader {
					out[pkg+"."+declared(decl)] = true
				}
			}
		}
	}
	return out
}

func declared(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil {
			return d.Name.Name
		}
		of := d.Recv.List[0].Type
		if star, ok := of.(*ast.StarExpr); ok {
			of = star.X
		}
		return of.(*ast.Ident).Name + "." + d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			if v, ok := spec.(*ast.ValueSpec); ok {
				return v.Names[0].Name
			}
		}
	}
	return ""
}

// mentions is whether there is SQL about sessions in n, or the name of a text that is.
func mentions(n ast.Node, texts map[string]bool) (yes bool) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if sql, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil {
				yes = yes || ofSessions.MatchString(sql)
			}
		case *ast.Ident:
			yes = yes || texts[n.Name]
		}
		return !yes
	})
	return yes
}

func literal(n ast.Node) bool {
	_, ok := n.(*ast.BasicLit)
	return ok
}

// run is a call that gives SQL to a database.
type run struct {
	sql    ast.Expr
	reader bool // to an auth.Reader
}

// runs are the calls db.Query(ctx, sql) and helper(ctx, db, sql) in a declaration.
func runs(decl ast.Decl) (out []run) {
	var above []ast.Node
	ast.Inspect(decl, func(n ast.Node) bool {
		if n == nil {
			above = above[:len(above)-1]
			return true
		}
		above = append(above, n)
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		method, isMethod := call.Fun.(*ast.SelectorExpr)
		switch {
		case isMethod && method.Sel.Name == "Queue":
			out = append(out, run{sql: call.Args[0]})
		case len(call.Args) < 2:
		case isMethod && slices.Contains([]string{"Query", "QueryRow", "Exec"}, method.Sel.Name):
			out = append(out, run{sql: call.Args[1], reader: isReader(method.X, above)})
		case len(call.Args) > 2:
			if ctx, ok := call.Args[0].(*ast.Ident); ok && ctx.Name == "ctx" {
				for _, arg := range call.Args[2:] {
					if _, inside := arg.(*ast.FuncLit); !inside && mentions(arg, nil) {
						out = append(out, run{sql: arg, reader: isReader(call.Args[1], above)})
					}
				}
			}
		}
		return true
	})
	return out
}

// isReader is whether an expression is a parameter of the functions around it that
// is an auth.Reader. above are the nodes around it, the innermost last.
func isReader(x ast.Expr, above []ast.Node) bool {
	if call, ok := x.(*ast.CallExpr); ok { // scope.Reader(tx)
		method, ok := call.Fun.(*ast.SelectorExpr)
		return ok && method.Sel.Name == "Reader"
	}
	name, ok := x.(*ast.Ident)
	if !ok {
		return false
	}
	for _, n := range slices.Backward(above) {
		var params *ast.FieldList
		switch f := n.(type) {
		case *ast.FuncDecl:
			params = f.Type.Params
		case *ast.FuncLit:
			params = f.Type.Params
		default:
			continue
		}
		for _, field := range params.List {
			for _, param := range field.Names {
				if param.Name == name.Name {
					of, ok := field.Type.(*ast.SelectorExpr)
					return ok && of.Sel.Name == "Reader"
				}
			}
		}
	}
	return false
}

// withoutScope says why it is right that these functions give SQL about sessions to a
// pool or a transaction.
var withoutScope = byName(map[string]string{
	"A push writes sessions of its caller, and reads what it replaces. readStored refuses those of anyone else.": `
		handlers.SessionsHandler.tryPush handlers.SessionsHandler.isNamed handlers.readStored handlers.keepApart handlers.upsertSession
		handlers.replaceSessionUsage handlers.replaceSessionRequests handlers.replaceSessionTools handlers.replaceSessionKinds
		handlers.replaceTurns handlers.recordSync`,
	"The parent of a pushed session can be of anybody. Only its tag and its place in the live events change.": `
		handlers.reconcileOrchestratorKinds handlers.touchSync`,
	"Who may read a session changes with these, also for what it started in another organization.": `
		handlers.SessionsHandler.SetPrivate handlers.inheritPrivate`,
	"The device is told of the sessions of its person in every organization, and of others no more than a refused push says.": `
		handlers.SessionsHandler.Manifest handlers.SessionsHandler.takenByOthers`,
	"The query names the organization of the caller, and the person or the device that it is about.": `
		handlers.DevicesHandler.Rename handlers.change.deleteSessions`,
	"These IDs go through sessionFeed.readable before anyone hears of them.": `
		handlers.sessionFeed.changed`,
	"Get and ConfirmRaw ask about one session, after they found it through the scope.": `
		rawstore.Files.Confirm rawstore.Files.Trouble rawstore.Files.changed`,
	"The storage works on the files of everybody. What it finds goes to the log and to the owner of the server.": `
		rawstore.Files.AcceptLoss rawstore.Files.Clean rawstore.Files.Copies rawstore.Files.Holdings rawstore.Files.Outlook
		rawstore.Files.Routine rawstore.Files.StoredSince rawstore.Files.Tell rawstore.Files.check rawstore.Files.discard
		rawstore.Files.putBack rawstore.Files.report rawstore.Files.shift rawstore.Files.troubles
		rawstore.Place.begin rawstore.Place.expected rawstore.Place.sample
		rawstore.names rawstore.settle rawstore.run.check rawstore.run.clean rawstore.run.cleanOne rawstore.run.list
		rawstore.run.moveAll rawstore.run.recount rawstore.run.sweepOnce`,
})

func byName(reasons map[string]string) map[string]string {
	out := map[string]string{}
	for why, names := range reasons {
		for _, name := range strings.Fields(names) {
			out[name] = why
		}
	}
	return out
}

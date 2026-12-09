// Command tree-fields checks that every function that reads or writes a
// menu tree field, parent or children, runs with Menu.m held. The tree
// fields are guarded by Menu.m alone, not by MenuItem.m, which is what
// lets removeSubtree clear them without locking each descendant.
//
// A function holds Menu.m when it calls menu.lock(), item.menu.lock(),
// menu.m.Lock(), or menu.m.RLock(). A function that does not is
// covered when it has callers in the package and every caller holds
// Menu.m or is covered. An exported function that does not hold Menu.m
// has callers outside the package, so it is never covered. Calls are
// matched by name, so a name shared by two functions counts every call
// to either; that can only make the check stricter. A function's calls
// to itself are not callers.
//
// It prints one line per tree-field function and exits 1 when any of them
// is not covered.
//
// usage: go run tree-fields/main.go PACKAGE_DIR
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var treeFields = map[string]bool{"parent": true, "children": true}

type fn struct {
	name    string // Recv.Name or Name
	short   string
	holds   bool
	touches bool
	callees map[string]bool
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: tree-fields PACKAGE_DIR")
		os.Exit(2)
	}
	files, err := filepath.Glob(filepath.Join(os.Args[1], "*.go"))
	if err != nil {
		panic(err)
	}
	fset := token.NewFileSet()
	var fns []*fn
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fns = append(fns, inspect(fd))
		}
	}

	callers := map[string][]*fn{}
	for _, f := range fns {
		for c := range f.callees {
			if c != f.short {
				callers[c] = append(callers[c], f)
			}
		}
	}

	// Greatest fixed point, so mutual recursion such as buildLayout and
	// buildChildren is covered when its outside callers are.
	covered := map[*fn]bool{}
	for _, f := range fns {
		covered[f] = f.holds || (len(callers[f.short]) > 0 && !ast.IsExported(f.short))
	}
	for changed := true; changed; {
		changed = false
		for _, f := range fns {
			if !covered[f] || f.holds {
				continue
			}
			for _, c := range callers[f.short] {
				if !covered[c] {
					covered[f] = false
					changed = true
					break
				}
			}
		}
	}

	var lines []string
	bad := false
	for _, f := range fns {
		if !f.touches {
			continue
		}
		how := "uncovered"
		switch {
		case f.holds:
			how = "locks"
		case covered[f]:
			how = "callers"
		default:
			bad = true
		}
		lines = append(lines, fmt.Sprintf("%s %s", f.name, how))
	}
	sort.Strings(lines)
	for _, l := range lines {
		fmt.Println(l)
	}
	if bad {
		os.Exit(1)
	}
}

func inspect(fd *ast.FuncDecl) *fn {
	f := &fn{short: fd.Name.Name, name: fd.Name.Name, callees: map[string]bool{}}
	if fd.Recv != nil && len(fd.Recv.List) == 1 {
		t := fd.Recv.List[0].Type
		if s, ok := t.(*ast.StarExpr); ok {
			t = s.X
		}
		if id, ok := t.(*ast.Ident); ok {
			f.name = id.Name + "." + fd.Name.Name
		}
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			switch fun := n.Fun.(type) {
			case *ast.Ident:
				f.callees[fun.Name] = true
			case *ast.SelectorExpr:
				f.callees[fun.Sel.Name] = true
				if locksMenu(fun) {
					f.holds = true
				}
			}
		case *ast.SelectorExpr:
			if treeFields[n.Sel.Name] {
				f.touches = true
			}
		}
		return true
	})
	return f
}

// endsInMenu reports whether e is menu or X.menu.
func endsInMenu(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name == "menu"
	case *ast.SelectorExpr:
		return e.Sel.Name == "menu"
	}
	return false
}

func locksMenu(sel *ast.SelectorExpr) bool {
	switch sel.Sel.Name {
	case "lock":
		return endsInMenu(sel.X)
	case "Lock", "RLock":
		m, ok := sel.X.(*ast.SelectorExpr)
		return ok && m.Sel.Name == "m" && endsInMenu(m.X)
	}
	return false
}

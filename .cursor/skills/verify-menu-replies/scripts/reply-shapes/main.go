// Command reply-shapes reads the package's *dbusmenu methods that take a
// dbus.Message, the methods claimMenuReplies hands the reply to, and
// prints how each one returns. verify-menu-replies turns the result into
// two model constants.
//
//	method NAME locked=BOOL via-reply=BOOL
//
// locked is true when the method takes menu.m with Lock or RLock and
// defers the matching unlock before any return, so a reply written by a
// return statement is written under menu.m. via-reply is true when every
// return either returns a reply or reply2 call, or returns a non-nil
// error in its last result, so every success is written by the method.
//
// usage: go run reply-shapes/main.go PACKAGE_DIR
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

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: reply-shapes PACKAGE_DIR")
		os.Exit(2)
	}
	files, err := filepath.Glob(filepath.Join(os.Args[1], "*.go"))
	if err != nil {
		panic(err)
	}
	fset := token.NewFileSet()
	var lines []string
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
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !fn.Name.IsExported() || !isDbusmenuMethod(fn) || !takesMessage(fn) {
				continue
			}
			lines = append(lines, fmt.Sprintf("method %s locked=%t via-reply=%t", fn.Name.Name, locked(fn), viaReply(fn)))
		}
	}
	sort.Strings(lines)
	for _, l := range lines {
		fmt.Println(l)
	}
}

func isDbusmenuMethod(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "dbusmenu"
}

func takesMessage(fn *ast.FuncDecl) bool {
	for _, p := range fn.Type.Params.List {
		if sel, ok := p.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Message" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "dbus" {
				return true
			}
		}
	}
	return false
}

// menuMCall reports the method name when e is menu.m.NAME().
func menuMCall(e ast.Expr) string {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	m, ok := sel.X.(*ast.SelectorExpr)
	if !ok || m.Sel.Name != "m" {
		return ""
	}
	if x, ok := m.X.(*ast.Ident); !ok || x.Name != "menu" {
		return ""
	}
	return sel.Sel.Name
}

func hasReturn(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			found = true
		}
		return !found
	})
	return found
}

func locked(fn *ast.FuncDecl) bool {
	stmts := fn.Body.List
	for i := 0; i+1 < len(stmts); i++ {
		if hasReturn(stmts[i]) {
			return false
		}
		es, ok := stmts[i].(*ast.ExprStmt)
		if !ok {
			continue
		}
		lock := menuMCall(es.X)
		if lock != "Lock" && lock != "RLock" {
			continue
		}
		ds, ok := stmts[i+1].(*ast.DeferStmt)
		if !ok {
			return false
		}
		unlock := menuMCall(ds.Call)
		return (lock == "Lock" && unlock == "Unlock") || (lock == "RLock" && unlock == "RUnlock")
	}
	return false
}

func viaReply(fn *ast.FuncDecl) bool {
	ok := true
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if !returnOK(n) {
				ok = false
			}
		}
		return true
	})
	return ok
}

func returnOK(r *ast.ReturnStmt) bool {
	if len(r.Results) == 1 {
		if call, ok := r.Results[0].(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && (id.Name == "reply" || id.Name == "reply2") {
				return true
			}
		}
	}
	if len(r.Results) == 0 {
		return false
	}
	last := r.Results[len(r.Results)-1]
	id, isIdent := last.(*ast.Ident)
	return !(isIdent && id.Name == "nil")
}

// Command reply-shapes reads the package's exported methods that take a
// dbus.Message on *dbusmenu, *menuPropsStore, and *itemPropsStore, the
// methods claimReplies hands the reply to, and prints how each one
// replies. verify-menu-replies turns the result into two model constants.
//
//	method RECEIVER.NAME locked=BOOL via-reply=BOOL
//
// locked is true when the method takes its lock (menu.m on *dbusmenu, p.mu
// on the stores) with Lock or RLock and defers the matching unlock before
// any return that can succeed or top-level sendReply call, so its reply is
// written under that lock. via-reply is true when every return either returns a reply
// or reply2 call, returns a non-nil error in its last result, or follows
// a top-level sendReply call, so every success is written by the method.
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
			if !ok || fn.Body == nil || !fn.Name.IsExported() || !takesMessage(fn) {
				continue
			}
			recv, field := receiver(fn)
			if field == "" {
				continue
			}
			lines = append(lines, fmt.Sprintf("method %s.%s locked=%t via-reply=%t", recv, fn.Name.Name, locked(fn, field), viaReply(fn)))
		}
	}
	sort.Strings(lines)
	for _, l := range lines {
		fmt.Println(l)
	}
}

// lockFields is the field holding the lock each replying receiver
// type takes.
var lockFields = map[string]string{
	"dbusmenu":       "m",
	"menuPropsStore": "mu",
	"itemPropsStore": "mu",
}

// receiver returns the receiver's type name and its lock field, or an
// empty field for a type that is not a replying receiver.
func receiver(fn *ast.FuncDecl) (string, string) {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return "", ""
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return "", ""
	}
	id, ok := star.X.(*ast.Ident)
	if !ok {
		return "", ""
	}
	return id.Name, lockFields[id.Name]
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

// lockCall reports the method name when e is RECV.FIELD.NAME(), with
// RECV the method's receiver variable.
func lockCall(e ast.Expr, recv, field string) string {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	m, ok := sel.X.(*ast.SelectorExpr)
	if !ok || m.Sel.Name != field {
		return ""
	}
	if x, ok := m.X.(*ast.Ident); !ok || x.Name != recv {
		return ""
	}
	return sel.Sel.Name
}

// isSendReply reports whether s is a top-level sendReply(...) call.
func isSendReply(s ast.Stmt) bool {
	es, ok := s.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := es.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "sendReply"
}

// hasSuccessReturn reports whether n holds a return that can succeed:
// anything but a return of a non-nil error with no reply call.
func hasSuccessReturn(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			found = !errorReturn(n)
		}
		return !found
	})
	return found
}

func isReplyCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && (id.Name == "reply" || id.Name == "reply2")
}

// errorReturn reports whether r returns a non-nil error in its last
// result without a reply call.
func errorReturn(r *ast.ReturnStmt) bool {
	if len(r.Results) == 0 || (len(r.Results) == 1 && isReplyCall(r.Results[0])) {
		return false
	}
	id, isIdent := r.Results[len(r.Results)-1].(*ast.Ident)
	return !(isIdent && id.Name == "nil")
}

func locked(fn *ast.FuncDecl, field string) bool {
	if len(fn.Recv.List[0].Names) != 1 {
		return false
	}
	recv := fn.Recv.List[0].Names[0].Name
	stmts := fn.Body.List
	for i := 0; i+1 < len(stmts); i++ {
		if hasSuccessReturn(stmts[i]) || isSendReply(stmts[i]) {
			return false
		}
		es, ok := stmts[i].(*ast.ExprStmt)
		if !ok {
			continue
		}
		lock := lockCall(es.X, recv, field)
		if lock != "Lock" && lock != "RLock" {
			continue
		}
		ds, ok := stmts[i+1].(*ast.DeferStmt)
		if !ok {
			return false
		}
		unlock := lockCall(ds.Call, recv, field)
		return (lock == "Lock" && unlock == "Unlock") || (lock == "RLock" && unlock == "RUnlock")
	}
	return false
}

func viaReply(fn *ast.FuncDecl) bool {
	ok := true
	for _, s := range fn.Body.List {
		if isSendReply(s) {
			return ok
		}
		ast.Inspect(s, func(n ast.Node) bool {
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
	}
	return ok
}

func returnOK(r *ast.ReturnStmt) bool {
	return (len(r.Results) == 1 && isReplyCall(r.Results[0])) || errorReturn(r)
}

package tray

// verify-menu-tree: the menu tree (Menu.nodes, Menu.children, each
// MenuItem's parent, children, and children-display) stays well formed
// under every sequence of tree calls up to the bound, including calls on
// a *MenuItem the app still holds after Remove. See
// .cursor/skills/verify-menu-tree/SKILL.md.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var fvTreeLabels = [...]string{"a", "b"}

func fvTreeMaxItems() int {
	if s := os.Getenv("FV_MAX_ITEMS"); s != "" {
		n, err := strconv.Atoi(s)
		if err == nil {
			return n
		}
	}
	return 3
}

func fvTreeSpec() *fvSpec {
	maxItems := fvTreeMaxItems()
	return &fvSpec{
		Name:     "menu tree",
		MaxDepth: 5,
		Enabled: func(w *fvWorld) []fvOp {
			n := len(w.items)
			var ops []fvOp
			if n < maxItems {
				for p := -1; p < n; p++ {
					ops = append(ops, fvOp{Kind: "AddChild", A: p, B: n})
				}
			}
			for i := range n {
				ops = append(ops,
					fvOp{Kind: "Remove", A: i},
					fvOp{Kind: "SetLabel", A: i, Arg: 0},
					fvOp{Kind: "SetLabel", A: i, Arg: 1},
					fvOp{Kind: "RequestActivation", A: i},
				)
				for d := -1; d < n; d++ {
					ops = append(ops, fvOp{Kind: "AppendChild", A: d, B: i})
				}
				for j := range n {
					ops = append(ops, fvOp{Kind: "MoveBefore", A: i, B: j})
				}
			}
			return ops
		},
		Apply: func(w *fvWorld, op fvOp) fvResult {
			switch op.Kind {
			case "AddChild":
				var c *MenuItem
				var err error
				if op.A < 0 {
					c, err = w.menu.AddChild(MenuItemLabel("a"))
				} else {
					c, err = w.items[op.A].AddChild(MenuItemLabel("a"))
				}
				if c != nil {
					w.items = append(w.items, c)
				}
				return fvResult{Child: c, Err: err}
			case "Remove":
				return fvResult{Err: w.items[op.A].Remove()}
			case "SetLabel":
				return fvResult{Err: w.items[op.A].SetProps(MenuItemLabel(fvTreeLabels[op.Arg]))}
			case "RequestActivation":
				return fvResult{Err: w.items[op.A].RequestActivation(0)}
			case "AppendChild":
				if op.A < 0 {
					return fvResult{Err: w.menu.AppendChild(w.items[op.B])}
				}
				return fvResult{Err: w.items[op.A].AppendChild(w.items[op.B])}
			case "MoveBefore":
				return fvResult{Err: w.items[op.A].MoveBefore(w.items[op.B])}
			}
			panic("unknown op " + op.Kind)
		},
		Describe: func(op fvOp) string {
			switch op.Kind {
			case "AddChild":
				return fmt.Sprintf("%s, _ := %s.AddChild(MenuItemLabel(\"a\"))", fvItemName(op.B), fvNodeName(op.A))
			case "Remove":
				return fvItemName(op.A) + ".Remove()"
			case "SetLabel":
				return fmt.Sprintf("%s.SetProps(MenuItemLabel(%q))", fvItemName(op.A), fvTreeLabels[op.Arg])
			case "RequestActivation":
				return fvItemName(op.A) + ".RequestActivation(0)"
			case "AppendChild":
				return fmt.Sprintf("%s.AppendChild(%s)", fvNodeName(op.A), fvItemName(op.B))
			case "MoveBefore":
				return fmt.Sprintf("%s.MoveBefore(%s)", fvItemName(op.A), fvItemName(op.B))
			}
			return op.Kind
		},
		Fingerprint: fvTreeFingerprint,
		Checks: []fvCheck{
			{Name: "NodesReachable", State: fvNodesReachable},
			{Name: "NoDanglingChildIDs", State: fvNoDanglingChildIDs},
			{Name: "RemovedHasNoParent", State: fvRemovedHasNoParent},
			{Name: "Acyclic", State: fvAcyclic},
			{Name: "ParentChildAgree", State: fvParentChildAgree},
			{Name: "ChildrenDisplayMatchesChildren", State: fvChildrenDisplayMatches},
			{Name: "RemovedIsInert", Step: fvRemovedIsInert},
			{Name: "CycleMoveRejected", Step: fvCycleMoveRejected},
			{Name: "RemovedNotActivated", Step: fvRemovedNotActivated},
		},
		Known: map[string]string{
			"RemovedNotActivated": "RequestActivation takes no lock and does not check Menu.nodes",
		},
	}
}

func TestFVMenuTree(t *testing.T) {
	if !fvRun(t, fvTreeSpec()) {
		t.Fail()
	}
}

// fvTreeFingerprint keeps only the tree and the labels.
func fvTreeFingerprint(w *fvWorld) string {
	var b strings.Builder
	ids := make([]int, 0, len(w.menu.nodes))
	for id := range w.menu.nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	fmt.Fprintf(&b, "nodes=%v root=%v\n", ids, w.menu.children)
	for i, it := range w.items {
		fmt.Fprintf(&b, "%s parent=%d kids=%v cd=%q props=%s label=%q\n",
			fvItemName(i), it.parent, it.children, it.childrenDisplay, fvCanon(it.props), it.label)
	}
	return b.String()
}

// below is every id reachable from the root through children lists,
// skipping ids missing from Menu.nodes the way buildChildren does.
func fvBelowRoot(w *fvWorld) map[int]bool {
	seen := map[int]bool{0: true}
	queue := []int{0}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		kids := w.menu.children
		if id != 0 {
			kids = w.menu.nodes[id].children
		}
		for _, k := range kids {
			if w.menu.nodes[k] != nil && !seen[k] {
				seen[k] = true
				queue = append(queue, k)
			}
		}
	}
	return seen
}

func fvNodesReachable(w *fvWorld) error {
	below := fvBelowRoot(w)
	for id := range w.menu.nodes {
		if !below[id] {
			return fmt.Errorf("id %d is in Menu.nodes but not reachable from the root", id)
		}
	}
	return nil
}

func fvNoDanglingChildIDs(w *fvWorld) error {
	check := func(owner string, kids []int) error {
		for _, k := range kids {
			if w.menu.nodes[k] == nil {
				return fmt.Errorf("%s lists child id %d, which is not in Menu.nodes", owner, k)
			}
		}
		return nil
	}
	if err := check("Menu.children", w.menu.children); err != nil {
		return err
	}
	for id, it := range w.menu.nodes {
		if err := check(fmt.Sprintf("item %d", id), it.children); err != nil {
			return err
		}
	}
	return nil
}

func fvRemovedHasNoParent(w *fvWorld) error {
	for i, it := range w.items {
		if !fvLive(w, it) && it.getParent() != nil {
			return fmt.Errorf("%s was removed but getParent() is non-nil", fvItemName(i))
		}
	}
	return nil
}

func fvAcyclic(w *fvWorld) error {
	for id, it := range w.menu.nodes {
		visited := map[int]bool{}
		for cur := it; cur != nil; {
			if visited[cur.id] {
				return fmt.Errorf("walking parents from item %d revisits item %d", id, cur.id)
			}
			visited[cur.id] = true
			if cur.parent == 0 {
				break
			}
			cur = w.menu.nodes[cur.parent]
		}
	}
	return nil
}

func fvParentChildAgree(w *fvWorld) error {
	for id, it := range w.menu.nodes {
		kids := w.menu.children
		owner := "Menu.children"
		if it.parent != 0 {
			p := w.menu.nodes[it.parent]
			if p == nil {
				return fmt.Errorf("item %d has parent %d, which is not in Menu.nodes", id, it.parent)
			}
			kids = p.children
			owner = fmt.Sprintf("item %d's children", it.parent)
		}
		if n := countInt(kids, id); n != 1 {
			return fmt.Errorf("item %d has parent %d, but %s lists it %d times", id, it.parent, owner, n)
		}
	}
	for _, k := range w.menu.children {
		if c := w.menu.nodes[k]; c != nil && c.parent != 0 {
			return fmt.Errorf("Menu.children lists item %d, whose parent is %d", k, c.parent)
		}
	}
	for id, it := range w.menu.nodes {
		for _, k := range it.children {
			if c := w.menu.nodes[k]; c != nil && c.parent != id {
				return fmt.Errorf("item %d lists child %d, whose parent is %d", id, k, c.parent)
			}
		}
	}
	return nil
}

func countInt(s []int, v int) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}

func fvChildrenDisplayMatches(w *fvWorld) error {
	for id, it := range w.menu.nodes {
		want := ""
		if len(it.children) > 0 {
			want = "submenu"
		}
		if it.childrenDisplay != want {
			return fmt.Errorf("item %d has %d children but childrenDisplay %q", id, len(it.children), it.childrenDisplay)
		}
		if v, ok := it.props["children-display"]; ok && v != want {
			return fmt.Errorf("item %d has %d children but props[\"children-display\"] = %v", id, len(it.children), v)
		} else if !ok && want != "" {
			return fmt.Errorf("item %d has children but no children-display property", id)
		}
	}
	return nil
}

// fvTouchesRemoved reports whether op names a held item that was
// already removed, as receiver, child, or sibling.
func fvTouchesRemoved(w *fvWorld, op fvOp) bool {
	dead := func(i int) bool { return i >= 0 && i < len(w.items) && !fvLive(w, w.items[i]) }
	switch op.Kind {
	case "AddChild", "Remove", "SetLabel":
		return dead(op.A)
	case "AppendChild", "MoveBefore":
		return dead(op.A) || dead(op.B)
	}
	return false
}

func fvRemovedIsInert(before, after *fvWorld, op fvOp, s fvStep) error {
	if !fvTouchesRemoved(before, op) {
		return nil
	}
	if op.Kind == "AddChild" && s.Result.Child != nil {
		return errors.New("AddChild on a removed item returned a child")
	}
	if s.BeforePrint != s.AfterPrint {
		return fmt.Errorf("a call on a removed item changed the menu:\n    before %s    after  %s", s.BeforePrint, s.AfterPrint)
	}
	if len(s.Sent) > 0 {
		return fmt.Errorf("a call on a removed item sent %s", s.Sent[0].Member)
	}
	return nil
}

func fvCycleMoveRejected(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "AppendChild" && op.Kind != "MoveBefore" {
		return nil
	}
	if fvTouchesRemoved(before, op) {
		return nil
	}
	moving := before.items[op.B]
	var dst menuNode
	if op.Kind == "AppendChild" {
		dst = fvParentNode(before, op.A)
		if op.A >= 0 && !fvLive(before, before.items[op.A]) {
			return nil
		}
	} else {
		moving = before.items[op.A]
		if op.A == op.B {
			if s.BeforePrint != s.AfterPrint || s.Result.Err != nil || len(s.Sent) > 0 {
				return errors.New("MoveBefore(item, item) was not a no-op")
			}
			return nil
		}
		dst = before.items[op.B].getParent()
	}
	if dst == nil || !isAncestorByIDs(before, moving, dst) {
		return nil
	}
	if !errors.Is(s.Result.Err, errCycleMove) {
		return fmt.Errorf("a move of item %d under itself or a descendant returned %v, not errCycleMove", moving.id, s.Result.Err)
	}
	if s.BeforePrint != s.AfterPrint || len(s.Sent) > 0 {
		return errors.New("a rejected cycle move changed the menu or sent a signal")
	}
	return nil
}

// isAncestorByIDs walks item.parent ids, independent of the code's
// isAncestor, so a broken isAncestor cannot hide its own bug.
func isAncestorByIDs(w *fvWorld, ancestor *MenuItem, node menuNode) bool {
	id := node.getID()
	for steps := 0; id != 0 && steps <= len(w.items); steps++ {
		if id == ancestor.id {
			return true
		}
		n := w.menu.nodes[id]
		if n == nil {
			return false
		}
		id = n.parent
	}
	return false
}

func fvRemovedNotActivated(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "RequestActivation" || fvLive(before, before.items[op.A]) {
		return nil
	}
	for _, sig := range s.Sent {
		if sig.Member == "com.canonical.dbusmenu.ItemActivationRequested" {
			return fmt.Errorf("RequestActivation on removed item %d sent ItemActivationRequested %s", before.items[op.A].id, sig.Text)
		}
	}
	return nil
}

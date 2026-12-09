package tray

// verify-layout-cache: Menu.layoutCache, layoutCacheValid, dirty, and
// revision. GetLayout(0, -1) may answer from the cache, and AboutToShow
// tells a host whether a submenu it already fetched is out of date, so
// both must agree with the tree as it is now. See
// .cursor/skills/verify-layout-cache/SKILL.md.

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

var fvCacheLabels = [...]string{"a", "b"}

// GetLayout arguments the harness sends: depth -1 (all), 1 (one
// level, as libdbusmenu-qt asks), and 0 (the node alone).
var fvCacheDepths = [...]int{-1, 1, 0}

func fvCacheSpec() *fvSpec {
	maxItems := 3
	if s := os.Getenv("FV_MAX_ITEMS"); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			maxItems = n
		}
	}
	return &fvSpec{
		Name:     "layout cache",
		MaxDepth: 6,
		Enabled: func(w *fvWorld) []fvOp {
			n := len(w.items)
			var ops []fvOp
			if n < maxItems {
				for p := -1; p < n; p++ {
					ops = append(ops, fvOp{Kind: "AddChild", A: p, B: n})
				}
			}
			for d := range fvCacheDepths {
				ops = append(ops, fvOp{Kind: "GetLayout", A: -1, Arg: d})
			}
			for i := range n {
				ops = append(ops,
					fvOp{Kind: "Remove", A: i},
					fvOp{Kind: "SetLabel", A: i, Arg: 0},
					fvOp{Kind: "SetLabel", A: i, Arg: 1},
					fvOp{Kind: "GetLayout", A: i, Arg: 0},
					fvOp{Kind: "GetLayout", A: i, Arg: 1},
				)
				for d := -1; d < n; d++ {
					ops = append(ops, fvOp{Kind: "AppendChild", A: d, B: i})
				}
				for j := range n {
					if j != i {
						ops = append(ops, fvOp{Kind: "MoveBefore", A: i, B: j})
					}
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
				return fvResult{Err: w.items[op.A].SetProps(MenuItemLabel(fvCacheLabels[op.Arg]))}
			case "AppendChild":
				if op.A < 0 {
					return fvResult{Err: w.menu.AppendChild(w.items[op.B])}
				}
				return fvResult{Err: w.items[op.A].AppendChild(w.items[op.B])}
			case "MoveBefore":
				return fvResult{Err: w.items[op.A].MoveBefore(w.items[op.B])}
			case "GetLayout":
				id := 0
				if op.A >= 0 {
					id = w.items[op.A].id
				}
				depth := fvCacheDepths[op.Arg]
				_, layout, derr := (*dbusmenu)(w.menu).GetLayout(dbus.Message{}, id, depth, nil)
				if derr != nil {
					return fvResult{Err: derr}
				}
				fvRecordServed(w, layout, depth)
				return fvResult{Value: layout}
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
				return fmt.Sprintf("%s.SetProps(MenuItemLabel(%q))", fvItemName(op.A), fvCacheLabels[op.Arg])
			case "AppendChild":
				return fmt.Sprintf("%s.AppendChild(%s)", fvNodeName(op.A), fvItemName(op.B))
			case "MoveBefore":
				return fmt.Sprintf("%s.MoveBefore(%s)", fvItemName(op.A), fvItemName(op.B))
			case "GetLayout":
				id := "0"
				if op.A >= 0 {
					id = fvItemName(op.A) + ".id"
				}
				return fmt.Sprintf("host calls GetLayout(%s, %d, nil)", id, fvCacheDepths[op.Arg])
			}
			return op.Kind
		},
		Fingerprint: func(w *fvWorld) string {
			var b strings.Builder
			b.WriteString(fvTreePrint(w))
			ids := make([]int, 0, len(w.aux))
			for id := range w.aux {
				ids = append(ids, id)
			}
			sort.Ints(ids)
			for _, id := range ids {
				fmt.Fprintf(&b, "served %d: %s\n", id, w.aux[id])
			}
			return b.String()
		},
		Checks: []fvCheck{
			{Name: "CacheHitIsFresh", State: fvCacheHitIsFresh},
			{Name: "GetLayoutIsFresh", Step: fvGetLayoutIsFresh},
			{Name: "NoMissedRefresh", State: fvNoMissedRefresh},
			{Name: "AboutToShowGroupAcceptsRoot", State: fvAboutToShowGroupAcceptsRoot},
			{Name: "AboutToShowGroupMatchesAboutToShow", State: fvAboutToShowGroupMatches},
			{Name: "LayoutChangeBumpsRevision", Step: fvLayoutChangeBumpsRevision},
		},
	}
}

func TestFVLayoutCache(t *testing.T) {
	if !fvRun(t, fvCacheSpec()) {
		t.Fail()
	}
}

// fvFreshLayout is what GetLayout(id, depth) must return, built from the
// tree and item.props with no cache. id 0 is the root.
func fvFreshLayout(w *fvWorld, id, depth int) menuLayout {
	var kids []int
	l := menuLayout{ID: id}
	if id == 0 {
		l.Properties = rootLayoutProps
		kids = w.menu.children
	} else {
		it := w.menu.nodes[id]
		l.Properties = fvFreshProps(it)
		kids = it.children
	}
	if depth == 0 {
		return l
	}
	for _, k := range kids {
		if c := w.menu.nodes[k]; c != nil {
			l.Children = append(l.Children, dbus.MakeVariant(fvFreshLayout(w, k, depth-1)))
		}
	}
	return l
}

// fvRenderLayout renders a layout tree for comparison.
func fvRenderLayout(l menuLayout) string {
	var b strings.Builder
	var walk func(l menuLayout)
	walk = func(l menuLayout) {
		fmt.Fprintf(&b, "(%d %s [", l.ID, fvRenderProps(l.Properties))
		for _, c := range l.Children {
			walk(c.Value().(menuLayout))
		}
		b.WriteString("])")
	}
	walk(l)
	return b.String()
}

// fvLevel renders what GetLayout(id, 1) shows of id's submenu: its
// children and their properties.
func fvLevel(l menuLayout) string {
	var b strings.Builder
	for _, c := range l.Children {
		cl := c.Value().(menuLayout)
		fmt.Fprintf(&b, "%d{%s}", cl.ID, fvRenderProps(cl.Properties))
	}
	return b.String()
}

// fvRecordServed notes, for every node whose submenu a GetLayout reply
// carried, what that submenu looked like. buildChildren clears the
// node's dirty bit on the same nodes: depth != 0.
func fvRecordServed(w *fvWorld, l menuLayout, depth int) {
	if depth == 0 {
		return
	}
	w.aux[l.ID] = fvLevel(l)
	for _, c := range l.Children {
		fvRecordServed(w, c.Value().(menuLayout), depth-1)
	}
}

func fvCacheHitIsFresh(w *fvWorld) error {
	if !w.menu.layoutCacheValid || len(w.menu.dirty) > 0 {
		return nil
	}
	got := fvRenderLayout(w.menu.layoutCache)
	want := fvRenderLayout(fvFreshLayout(w, 0, -1))
	if got != want {
		return fmt.Errorf("GetLayout(0, -1) would answer from the cache\n    cache %s\n    tree  %s", got, want)
	}
	return nil
}

func fvGetLayoutIsFresh(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "GetLayout" || s.Result.Err != nil {
		return nil
	}
	id := 0
	if op.A >= 0 {
		id = before.items[op.A].id
	}
	want := fvRenderLayout(fvFreshLayout(before, id, fvCacheDepths[op.Arg]))
	got := fvRenderLayout(s.Result.Value.(menuLayout))
	if got != want {
		return fmt.Errorf("GetLayout returned a stale layout\n    reply %s\n    tree  %s", got, want)
	}
	return nil
}

// fvCheckedIDs is the root, every held item, and an id never handed out.
func fvCheckedIDs(w *fvWorld) []int {
	ids := []int{0}
	for _, it := range w.items {
		ids = append(ids, it.id)
	}
	return append(ids, w.menu.id+1)
}

func fvNoMissedRefresh(w *fvWorld) error {
	for _, id := range fvCheckedIDs(w) {
		served, ok := w.aux[id]
		if !ok || (id != 0 && w.menu.nodes[id] == nil) {
			continue
		}
		now := fvLevel(fvFreshLayout(w, id, 1))
		if now == served {
			continue
		}
		need := fvAboutToShow(w, id)
		if !need {
			return fmt.Errorf("submenu %d changed since the host last fetched it, but AboutToShow(%d) is false\n    fetched %s\n    now     %s", id, id, served, now)
		}
	}
	return nil
}

// fvAboutToShow asks AboutToShow(id) as a check. AboutToShow can emit
// LayoutUpdated, and a check must not change what the world has sent.
func fvAboutToShow(w *fvWorld, id int) bool {
	n := len(w.sent)
	need, _ := (*dbusmenu)(w.menu).AboutToShow(dbus.Message{}, id)
	w.sent = w.sent[:n]
	return need
}

func fvAboutToShowGroupAcceptsRoot(w *fvWorld) error {
	dm := (*dbusmenu)(w.menu)
	updates, invalid, _ := dm.AboutToShowGroup([]int{0})
	need := fvAboutToShow(w, 0)
	if slices.Contains(invalid, 0) {
		return fmt.Errorf("AboutToShowGroup([0]) reports 0 as invalid")
	}
	if len(updates) != 1 || updates[0].ID != 0 || updates[0].NeedUpdate != need {
		return fmt.Errorf("AboutToShowGroup([0]) = %v, but AboutToShow(0) = %v", updates, need)
	}
	return nil
}

func fvAboutToShowGroupMatches(w *fvWorld) error {
	dm := (*dbusmenu)(w.menu)
	ids := fvCheckedIDs(w)
	updates, invalid, _ := dm.AboutToShowGroup(ids)
	var wantUpdates []menuUpdate
	var wantInvalid []int
	for _, id := range ids {
		if id != 0 && w.menu.nodes[id] == nil {
			wantInvalid = append(wantInvalid, id)
			continue
		}
		need := fvAboutToShow(w, id)
		wantUpdates = append(wantUpdates, menuUpdate{ID: id, NeedUpdate: need})
	}
	if fmt.Sprint(updates) != fmt.Sprint(wantUpdates) || fmt.Sprint(invalid) != fmt.Sprint(wantInvalid) {
		return fmt.Errorf("AboutToShowGroup(%v) = %v, %v; AboutToShow and Menu.nodes say %v, %v", ids, updates, invalid, wantUpdates, wantInvalid)
	}
	return nil
}

func fvLayoutChangeBumpsRevision(before, after *fvWorld, op fvOp, s fvStep) error {
	shape := func(w *fvWorld) string {
		var b strings.Builder
		fmt.Fprint(&b, w.menu.children)
		ids := make([]int, 0, len(w.menu.nodes))
		for id := range w.menu.nodes {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			fmt.Fprintf(&b, " %d:%v", id, w.menu.nodes[id].children)
		}
		return b.String()
	}
	changed := shape(before) != shape(after)
	bumped := after.menu.revision != before.menu.revision
	switch {
	case changed && !bumped:
		return fmt.Errorf("the tree changed from %s to %s without a new revision", shape(before), shape(after))
	case !changed && bumped && op.Kind == "SetLabel":
		return fmt.Errorf("SetProps changed Menu.revision without changing the tree")
	}
	return nil
}

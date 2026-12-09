package tray

// Bounded exhaustive exploration of the real Menu, MenuItem, and Item
// code. It is shared by the verify-menu-tree, verify-layout-cache,
// verify-menuitem-props, and verify-values-and-handlers skills, whose
// scripts add this file and their own harness to the package with
// go test -overlay through .cursor/fv/fv-harness. It is not built by
// go test ./... because it lives under .cursor/.
//
// A state is what a sequence of API calls leaves behind. The explorer
// replays every sequence from a fresh world, so nothing is cloned or
// modeled: each step runs the package's own code. It walks breadth
// first and skips a state whose fingerprint it has seen, so the first
// violation it records for a property has a shortest call sequence.

import (
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deedles.dev/tray/internal/set"
	"github.com/godbus/dbus/v5"
)

// fvOp is one API call with its arguments fixed. A and B index
// fvWorld.items, the *MenuItem pointers the app holds, removed ones
// included. Arg selects one of a skill's fixed argument values.
type fvOp struct {
	Kind string
	A, B int
	Arg  int
}

// fvSignal is one signal the item wrote to its connection, captured by
// the connection's outgoing interceptor before godbus encodes it. Body
// is the message body as sent. Text renders it at send time, in case
// the code later changes a value the body points to.
type fvSignal struct {
	Member string
	Body   []any
	Text   string
}

type fvWorld struct {
	conn  *dbus.Conn
	item  *Item
	menu  *Menu
	items []*MenuItem
	sent  []fvSignal
	// aux is harness state a skill keeps across calls, such as what a
	// host was last told. Fingerprints should include it.
	aux map[int]string
	// log records what handlers a harness installed were called with.
	// Fingerprints should leave it out, since it only grows.
	log []string
	// steps counts the calls applied so far.
	steps int
	// last is what the last op returned, for step checks.
	last fvResult
}

type fvResult struct {
	Child *MenuItem
	Err   error
	Value any
}

func fvNewWorld() *fvWorld {
	w := &fvWorld{aux: make(map[int]string)}
	local, remote := net.Pipe()
	go io.Copy(io.Discard, remote)
	conn, err := dbus.NewConn(local, dbus.WithOutgoingInterceptor(func(msg *dbus.Message) {
		if msg.Type != dbus.TypeSignal {
			return
		}
		iface, _ := msg.Headers[dbus.FieldInterface].Value().(string)
		member, _ := msg.Headers[dbus.FieldMember].Value().(string)
		// Render the body now: it may alias maps the code keeps.
		w.sent = append(w.sent, fvSignal{Member: iface + "." + member, Body: msg.Body, Text: fvCanon(msg.Body)})
	}))
	if err != nil {
		panic(err)
	}
	w.conn = conn
	w.item = &Item{conn: conn}
	if err := w.item.exportProps(); err != nil {
		panic(err)
	}
	w.menu = &Menu{
		item:  w.item,
		nodes: make(map[int]*MenuItem),
		dirty: make(set.Set[int]),
	}
	w.item.menu = w.menu
	if err := w.menu.exportProps(); err != nil {
		panic(err)
	}
	return w
}

func (w *fvWorld) close() {
	w.conn.Close()
}

// fvCanon renders v as a deterministic string. fmt sorts map keys.
func fvCanon(v any) string {
	return fmt.Sprintf("%#v", v)
}

// fvSpec is what a skill hands the explorer.
type fvSpec struct {
	// Name labels the report.
	Name string
	// MaxDepth bounds the number of calls in a sequence.
	MaxDepth int
	// Enabled lists the calls to try in a state.
	Enabled func(w *fvWorld) []fvOp
	// Apply runs one call against the real code.
	Apply func(w *fvWorld, op fvOp) fvResult
	// Describe renders a call in the code's words.
	Describe func(op fvOp) string
	// Fingerprint identifies a state. Two states with the same
	// fingerprint must behave the same under every later call.
	Fingerprint func(w *fvWorld) string
	// Checks are the properties.
	Checks []fvCheck
	// Known maps a property the current code is known to break to a
	// one-line reason. The run expects it to fail.
	Known map[string]string
}

// fvCheck is one property. State runs on every reached state. Step runs
// on every call, with the state before and after it.
type fvCheck struct {
	Name  string
	State func(w *fvWorld) error
	Step  func(before, after *fvWorld, op fvOp, s fvStep) error
}

// fvStep is what one call did.
type fvStep struct {
	BeforePrint, AfterPrint string
	Sent                    []fvSignal
	Result                  fvResult
}

type fvViolation struct {
	trace []fvOp
	err   error
}

func (spec *fvSpec) replay(seq []fvOp) *fvWorld {
	w := fvNewWorld()
	for _, op := range seq {
		w.last = spec.apply(w, op)
		w.steps++
	}
	return w
}

// errFVPanic marks a call that panicked. The explorer reports it as a
// NoPanic violation and does not expand the state.
type errFVPanic struct{ v any }

func (e errFVPanic) Error() string { return fmt.Sprintf("panic: %v", e.v) }

func (spec *fvSpec) apply(w *fvWorld, op fvOp) (r fvResult) {
	defer func() {
		if v := recover(); v != nil {
			r = fvResult{Err: errFVPanic{v}}
		}
	}()
	return spec.Apply(w, op)
}

// fvRun explores spec and reports each property. It returns false when
// a property fails that is not known, or a known one now holds.
func fvRun(t *testing.T, spec *fvSpec) bool {
	t.Helper()

	if d := os.Getenv("FV_MAX_DEPTH"); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil {
			t.Fatalf("FV_MAX_DEPTH: %v", err)
		}
		spec.MaxDepth = n
	}
	only := os.Getenv("FV_ONLY")

	checks := spec.Checks
	if only != "" {
		checks = slices.DeleteFunc(slices.Clone(checks), func(c fvCheck) bool { return c.Name != only })
		if len(checks) == 0 && only != "NoPanic" {
			t.Fatalf("FV_ONLY=%s names no property", only)
		}
	}

	found := make(map[string]fvViolation)
	record := func(name string, trace []fvOp, err error) {
		if err == nil {
			return
		}
		if _, ok := found[name]; ok {
			return
		}
		found[name] = fvViolation{trace: slices.Clone(trace), err: err}
	}

	seen := make(set.Set[string])
	{
		w := spec.replay(nil)
		seen.Add(spec.Fingerprint(w))
		for _, c := range checks {
			if c.State != nil {
				record(c.Name, nil, c.State(w))
			}
		}
		w.close()
	}

	states, steps := 1, 0
	frontier := [][]fvOp{nil}
	for depth := 0; depth < spec.MaxDepth && len(frontier) > 0; depth++ {
		var next [][]fvOp
		for _, seq := range frontier {
			probe := spec.replay(seq)
			ops := spec.Enabled(probe)
			probe.close()
			for _, op := range ops {
				before := spec.replay(seq)
				after := spec.replay(seq)
				s := fvStep{BeforePrint: spec.Fingerprint(after)}
				after.sent = nil
				s.Result = spec.apply(after, op)
				after.last = s.Result
				after.steps++
				s.Sent = after.sent
				s.AfterPrint = spec.Fingerprint(after)
				steps++

				trace := append(slices.Clone(seq), op)
				// A state that breaks a property nobody expects to
				// fail is not expanded: a broken tree can make the
				// next call loop forever, as a parent cycle does.
				broken := false
				for _, c := range checks {
					var errs [2]error
					if c.Step != nil {
						errs[0] = c.Step(before, after, op, s)
					}
					if c.State != nil {
						errs[1] = c.State(after)
					}
					record(c.Name, trace, errs[0])
					record(c.Name, trace, errs[1])
					if _, known := spec.Known[c.Name]; errs[1] != nil && !known {
						broken = true
					}
				}
				if p, ok := s.Result.Err.(errFVPanic); ok {
					record("NoPanic", trace, p)
					broken = true
				}
				before.close()
				after.close()

				if !broken && !seen.Contains(s.AfterPrint) {
					seen.Add(s.AfterPrint)
					states++
					next = append(next, trace)
				}
			}
		}
		frontier = next
	}

	fmt.Printf("%s: %d distinct states, %d calls checked, depth %d\n", spec.Name, states, steps, spec.MaxDepth)

	ok := true
	names := make([]string, 0, len(checks)+1)
	for _, c := range checks {
		names = append(names, c.Name)
	}
	if only == "" || only == "NoPanic" {
		names = append(names, "NoPanic")
	}
	var passed []string
	for _, name := range names {
		v, failed := found[name]
		reason, known := spec.Known[name]
		if only != "" {
			known = false
		}
		switch {
		case failed && known:
			fmt.Printf("KNOWN FINDING still present: %s (%s)\n%s", name, reason, spec.trace(v))
		case failed:
			fmt.Printf("FAIL  %s\n%s", name, spec.trace(v))
			ok = false
		case known:
			fmt.Printf("FIXED? %s now holds. Confirm the fix with a test, then remove it from Known and from the findings in SKILL.md.\n", name)
			ok = false
		default:
			passed = append(passed, name)
		}
	}
	if len(passed) > 0 {
		fmt.Printf("PASS  %s\n", strings.Join(passed, " "))
	}
	return ok
}

func (spec *fvSpec) trace(v fvViolation) string {
	var b strings.Builder
	if len(v.trace) == 0 {
		b.WriteString("  in the initial state\n")
	}
	for i, op := range v.trace {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, spec.Describe(op))
	}
	fmt.Fprintf(&b, "  broken: %v\n", v.err)
	return b.String()
}

// Helpers shared by the skills' harnesses.

// fvItemName names a held *MenuItem by creation order.
func fvItemName(i int) string {
	return "i" + strconv.Itoa(i+1)
}

// fvTreePrint renders the menu tree, every held item's fields, and the
// layout bookkeeping, for fingerprints. Menu.revision only grows, so it
// is left out; nothing the skills check reads its absolute value.
func fvTreePrint(w *fvWorld) string {
	var b strings.Builder
	m := w.menu
	ids := make([]int, 0, len(m.nodes))
	for id := range m.nodes {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	dirty := make([]int, 0, len(m.dirty))
	for id := range m.dirty {
		dirty = append(dirty, id)
	}
	sort.Ints(dirty)
	fmt.Fprintf(&b, "nodes=%v root=%v dirty=%v cache=%v next=%d\n", ids, m.children, dirty, m.layoutCacheValid, m.id)
	for i, it := range w.items {
		v := "nil"
		if p := it.variants.Load(); p != nil {
			v = fvCanon(*p)
		}
		fmt.Fprintf(&b, "%s id=%d parent=%d kids=%v cd=%q props=%s typed=%s handler=%v variants=%s\n",
			fvItemName(i), it.id, it.parent, it.children, it.childrenDisplay, fvCanon(it.props),
			fvTyped(it), it.handler != nil, v)
	}
	return b.String()
}

func fvTyped(it *MenuItem) string {
	return fmt.Sprintf("%q/%q/%v/%v/%q/%x/%v/%q/%d/vendor=%v",
		it.typ, it.label, it.enabled, it.visible, it.iconName, it.iconData,
		it.shortcut, it.toggleType, it.toggleState, it.hasVendorProps)
}

// fvLive reports whether the held item is still in Menu.nodes.
func fvLive(w *fvWorld, it *MenuItem) bool {
	return w.menu.nodes[it.id] == it
}

// fvParentNode resolves an op index to a menuNode: -1 is the Menu.
func fvParentNode(w *fvWorld, i int) menuNode {
	if i < 0 {
		return w.menu
	}
	return w.items[i]
}

func fvNodeName(i int) string {
	if i < 0 {
		return "menu"
	}
	return fvItemName(i)
}

// fvFreshProps builds an item's properties from item.props, without
// MenuItem.variants.
func fvFreshProps(it *MenuItem) map[string]dbus.Variant {
	m := make(map[string]dbus.Variant, len(it.props))
	for k, v := range it.props {
		m[k] = makeMenuPropVariant(k, v)
	}
	return m
}

// fvRenderProps renders a property map with sorted keys.
func fvRenderProps(m map[string]dbus.Variant) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s;", k, fvVariantText(m[k]))
	}
	return b.String()
}

// fvVariantText renders a variant. Variant.String panics on a named
// string type such as MenuType, which the encoder accepts.
func fvVariantText(v dbus.Variant) string {
	return fmt.Sprintf("@%s %#v", v.Signature(), v.Value())
}

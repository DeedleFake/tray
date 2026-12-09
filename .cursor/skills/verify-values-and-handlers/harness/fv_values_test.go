package tray

// verify-values-and-handlers: the small value domains the API exposes
// (Status, Category, MenuStatus, TextDirection, MenuType,
// MenuToggleType, MenuToggleState, MenuEventID) and the three handler
// slots (Item.handler, Menu.handler, MenuItem.handler), each either nil
// or set. See .cursor/skills/verify-values-and-handlers/SKILL.md.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

var errFVHandler = errors.New("handler error")

// fvItemHandler logs each call. fail makes every call return an error.
type fvItemHandler struct {
	w    *fvWorld
	fail bool
}

func (h fvItemHandler) call(name string) error {
	h.w.log = append(h.w.log, "item."+name)
	if h.fail {
		return errFVHandler
	}
	return nil
}

func (h fvItemHandler) ContextMenu(x, y int) error                      { return h.call("ContextMenu") }
func (h fvItemHandler) Activate(x, y int) error                         { return h.call("Activate") }
func (h fvItemHandler) SecondaryActivate(x, y int) error                { return h.call("SecondaryActivate") }
func (h fvItemHandler) Scroll(delta int, orientation Orientation) error { return h.call("Scroll") }

func fvMenuHandler(w *fvWorld, owner string, fail bool) MenuEventHandler {
	return func(id MenuEventID, data any, ts uint32) error {
		w.log = append(w.log, owner+"."+string(id))
		if fail {
			return errFVHandler
		}
		return nil
	}
}

// Spec values, from the StatusNotifierItem and dbusmenu specifications.
var (
	fvSpecStatus        = []string{"Passive", "Active", "NeedsAttention"}
	fvSpecCategory      = []string{"ApplicationStatus", "Communications", "SystemServices", "Hardware"}
	fvSpecMenuStatus    = []string{"normal", "notice"}
	fvSpecTextDirection = []string{"ltr", "rtl"}
	fvSpecMenuType      = []string{"standard", "separator"}
	fvSpecToggleType    = []string{"", "checkmark", "radio"}
	fvSpecEventIDs      = []string{"clicked", "hovered", "opened", "closed"}

	fvStatuses   = []Status{Passive, Active, NeedsAttention}
	fvCategories = []Category{ApplicationStatus, Communications, SystemServices, Hardware}
	fvMenuStatus = []MenuStatus{Normal, Notice}
	fvTextDirs   = []TextDirection{LeftToRight, RightToLeft}
	fvToggleSt   = []MenuToggleState{Off, On, -1}
	fvToggleTy   = []MenuToggleType{NonToggleable, Checkmark, Radio}
	fvHostCalls  = []string{"Activate", "SecondaryActivate", "ContextMenu", "Scroll"}
	// Handler slot values: nil, a handler, a handler that fails.
	fvHandlerKinds = []string{"nil", "ok", "fail"}
)

func fvValuesSpec() *fvSpec {
	return &fvSpec{
		Name:     "values and handlers",
		MaxDepth: 4,
		Enabled: func(w *fvWorld) []fvOp {
			var ops []fvOp
			if len(w.items) == 0 {
				ops = append(ops, fvOp{Kind: "AddChild"})
			} else {
				ops = append(ops, fvOp{Kind: "Remove"})
				for k := range fvHandlerKinds {
					ops = append(ops, fvOp{Kind: "MenuItemHandler", Arg: k})
				}
				for v := range fvToggleSt {
					ops = append(ops, fvOp{Kind: "MenuItemToggleState", Arg: v})
				}
				for v := range fvToggleTy {
					ops = append(ops, fvOp{Kind: "MenuItemToggleType", Arg: v})
				}
			}
			for k := range fvHandlerKinds {
				ops = append(ops, fvOp{Kind: "ItemHandler", Arg: k}, fvOp{Kind: "ItemMenuHandler", Arg: k})
			}
			for c := range fvHostCalls {
				ops = append(ops, fvOp{Kind: "HostCall", Arg: c})
			}
			ops = append(ops, fvOp{Kind: "Event", A: 0}, fvOp{Kind: "Event", A: 99}, fvOp{Kind: "EventGroup"})
			if len(w.items) > 0 {
				ops = append(ops, fvOp{Kind: "Event", A: 1})
			}
			for v := range fvStatuses {
				ops = append(ops, fvOp{Kind: "ItemStatus", Arg: v})
			}
			for v := range fvCategories {
				ops = append(ops, fvOp{Kind: "ItemCategory", Arg: v})
			}
			for v := range fvMenuStatus {
				ops = append(ops, fvOp{Kind: "ItemMenuStatus", Arg: v})
			}
			for v := range fvTextDirs {
				ops = append(ops, fvOp{Kind: "ItemMenuTextDirection", Arg: v})
			}
			return ops
		},
		Apply: fvValuesApply,
		Describe: func(op fvOp) string {
			h := func() string {
				switch fvHandlerKinds[op.Arg] {
				case "nil":
					return "nil"
				case "ok":
					return "h"
				}
				return "hFails"
			}
			switch op.Kind {
			case "AddChild":
				return `i1, _ := menu.AddChild(MenuItemLabel("a"))`
			case "Remove":
				return "i1.Remove()"
			case "MenuItemHandler":
				return fmt.Sprintf("i1.SetProps(MenuItemHandler(%s))", h())
			case "MenuItemToggleState":
				return fmt.Sprintf("i1.SetProps(MenuItemToggleState(%d))", fvToggleSt[op.Arg])
			case "MenuItemToggleType":
				return fmt.Sprintf("i1.SetProps(MenuItemToggleType(%q))", fvToggleTy[op.Arg])
			case "ItemHandler":
				return fmt.Sprintf("item.SetProps(ItemHandler(%s))", h())
			case "ItemMenuHandler":
				return fmt.Sprintf("item.SetProps(ItemMenuHandler(%s))", h())
			case "HostCall":
				return fmt.Sprintf("host calls StatusNotifierItem.%s", fvHostCalls[op.Arg])
			case "Event":
				return fmt.Sprintf("host calls Event(%s, \"clicked\", ...)", fvEventTarget(op.A))
			case "EventGroup":
				return `host calls EventGroup([(0, "clicked"), (i1.id, "clicked"), (99, "clicked")])`
			case "ItemStatus":
				return fmt.Sprintf("item.SetProps(ItemStatus(%s))", fvStatuses[op.Arg])
			case "ItemCategory":
				return fmt.Sprintf("item.SetProps(ItemCategory(%s))", fvCategories[op.Arg])
			case "ItemMenuStatus":
				return fmt.Sprintf("item.SetProps(ItemMenuStatus(%q))", fvMenuStatus[op.Arg])
			case "ItemMenuTextDirection":
				return fmt.Sprintf("item.SetProps(ItemMenuTextDirection(%q))", fvTextDirs[op.Arg])
			}
			return op.Kind
		},
		Fingerprint: func(w *fvWorld) string {
			var b strings.Builder
			fmt.Fprintf(&b, "item=%v menu=%v ", w.item.handler.Load() != nil, w.menu.handler != nil)
			fmt.Fprintf(&b, "props=%s menuprops=%s ", fvRenderProps(w.item.props.state.Load().all()), fvRenderProps(w.menu.props.state.Load().all()))
			b.WriteString(fvTreePrint(w))
			// Which slot holds a failing handler matters to later calls.
			fmt.Fprintf(&b, "aux=%v", w.aux)
			return b.String()
		},
		Checks: []fvCheck{
			{Name: "SpecValues", State: fvSpecValues},
			{Name: "Defaults", State: fvDefaults},
			{Name: "HandlerCalledIffSet", Step: fvHandlerCalledIffSet},
			{Name: "ItemPropSignals", Step: fvItemPropSignals},
			{Name: "ToggleStateIndependentOfType", Step: fvToggleStateIndependent},
		},
	}
}

func TestFVValuesAndHandlers(t *testing.T) {
	if !fvRun(t, fvValuesSpec()) {
		t.Fail()
	}
}

// aux keys: which handler kind each slot holds.
const (
	fvAuxItem = iota
	fvAuxMenu
	fvAuxMenuItem
)

func fvEventTarget(a int) string {
	switch a {
	case 0:
		return "0"
	case 1:
		return "i1.id"
	}
	return "99"
}

func fvValuesApply(w *fvWorld, op fvOp) fvResult {
	dm := (*dbusmenu)(w.menu)
	sni := (*statusNotifierItem)(w.item)
	kind := ""
	if op.Kind == "ItemHandler" || op.Kind == "ItemMenuHandler" || op.Kind == "MenuItemHandler" {
		kind = fvHandlerKinds[op.Arg]
	}
	switch op.Kind {
	case "AddChild":
		c, err := w.menu.AddChild(MenuItemLabel("a"))
		if c != nil {
			w.items = append(w.items, c)
		}
		return fvResult{Child: c, Err: err}
	case "Remove":
		return fvResult{Err: w.items[0].Remove()}
	case "MenuItemHandler":
		var h MenuEventHandler
		if kind != "nil" {
			h = fvMenuHandler(w, "i1", kind == "fail")
		}
		err := w.items[0].SetProps(MenuItemHandler(h))
		if err == nil {
			w.aux[fvAuxMenuItem] = kind
		}
		return fvResult{Err: err}
	case "MenuItemToggleState":
		return fvResult{Err: w.items[0].SetProps(MenuItemToggleState(fvToggleSt[op.Arg]))}
	case "MenuItemToggleType":
		return fvResult{Err: w.items[0].SetProps(MenuItemToggleType(fvToggleTy[op.Arg]))}
	case "ItemHandler":
		var h Handler
		if kind != "nil" {
			h = fvItemHandler{w: w, fail: kind == "fail"}
		}
		w.aux[fvAuxItem] = kind
		return fvResult{Err: w.item.SetProps(ItemHandler(h))}
	case "ItemMenuHandler":
		var h MenuEventHandler
		if kind != "nil" {
			h = fvMenuHandler(w, "menu", kind == "fail")
		}
		w.aux[fvAuxMenu] = kind
		return fvResult{Err: w.item.SetProps(ItemMenuHandler(h))}
	case "HostCall":
		var derr *dbus.Error
		switch fvHostCalls[op.Arg] {
		case "Activate":
			derr = sni.Activate(1, 2)
		case "SecondaryActivate":
			derr = sni.SecondaryActivate(1, 2)
		case "ContextMenu":
			derr = sni.ContextMenu(1, 2)
		case "Scroll":
			derr = sni.Scroll(1, Vertical)
		}
		return fvResult{Err: fvErr(derr)}
	case "Event":
		id := op.A
		if id == 1 {
			id = w.items[0].id
		}
		return fvResult{Err: fvErr(dm.Event(id, Clicked, dbus.MakeVariant(""), 0))}
	case "EventGroup":
		ids := []int{0, 99}
		if len(w.items) > 0 {
			ids = []int{0, w.items[0].id, 99}
		}
		var evs []menuEvent
		for _, id := range ids {
			evs = append(evs, menuEvent{ID: id, EventID: Clicked, Data: dbus.MakeVariant("")})
		}
		failed, derr := dm.EventGroup(evs)
		return fvResult{Err: fvErr(derr), Value: failed}
	case "ItemStatus":
		return fvResult{Err: w.item.SetProps(ItemStatus(fvStatuses[op.Arg]))}
	case "ItemCategory":
		return fvResult{Err: w.item.SetProps(ItemCategory(fvCategories[op.Arg]))}
	case "ItemMenuStatus":
		return fvResult{Err: w.item.SetProps(ItemMenuStatus(fvMenuStatus[op.Arg]))}
	case "ItemMenuTextDirection":
		return fvResult{Err: w.item.SetProps(ItemMenuTextDirection(fvTextDirs[op.Arg]))}
	}
	panic("unknown op " + op.Kind)
}

// fvErr turns a nil *dbus.Error into a nil error.
func fvErr(e *dbus.Error) error {
	if e == nil {
		return nil
	}
	return e
}

// fvSpecValues checks constants, so it only needs the first state.
func fvSpecValues(w *fvWorld) error {
	if w.steps > 0 {
		return nil
	}
	pairs := []struct {
		what string
		got  []string
		spec []string
	}{
		{"Status", fvStrings(fvStatuses), fvSpecStatus},
		{"Category", fvStrings(fvCategories), fvSpecCategory},
		{"MenuStatus", fvStrings(fvMenuStatus), fvSpecMenuStatus},
		{"TextDirection", fvStrings(fvTextDirs), fvSpecTextDirection},
		{"MenuType", fvStrings([]MenuType{Standard, Separator}), fvSpecMenuType},
		{"MenuToggleType", fvStrings(fvToggleTy), fvSpecToggleType},
		{"MenuEventID", fvStrings([]MenuEventID{Clicked, Hovered, Opened, Closed}), fvSpecEventIDs},
	}
	for _, p := range pairs {
		if !slices.Equal(p.got, p.spec) {
			return fmt.Errorf("%s constants are %q, the spec says %q", p.what, p.got, p.spec)
		}
	}
	if Off != 0 || On != 1 {
		return fmt.Errorf("Off and On are %d and %d, the dbusmenu spec says 0 and 1", Off, On)
	}
	for s := MenuToggleState(-3); s <= 3; s++ {
		if s.Indeterminate() != (s != 0 && s != 1) {
			return fmt.Errorf("MenuToggleState(%d).Indeterminate() = %v", s, s.Indeterminate())
		}
	}
	for _, id := range fvSpecEventIDs {
		if _, _, ok := MenuEventID(id).ParseVendor(); ok {
			return fmt.Errorf("ParseVendor treats the standard event %q as a vendor event", id)
		}
	}
	for _, c := range [][2]string{{"kde", "hint"}, {"org.example", "x-y"}} {
		v, e, ok := MenuEventID(vendorPropName(c[0], c[1])).ParseVendor()
		if !ok || v != c[0] || e != c[1] {
			return fmt.Errorf("ParseVendor(%q) = %q, %q, %v", vendorPropName(c[0], c[1]), v, e, ok)
		}
	}
	return nil
}

func fvStrings[T ~string](s []T) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = string(v)
	}
	return out
}

func fvDefaults(w *fvWorld) error {
	if w.steps > 0 {
		return nil
	}
	is := defaultItemState()
	ms := defaultMenuState()
	if is.status != Active || is.category != ApplicationStatus || ms.status != Normal || ms.textDirection != LeftToRight {
		return fmt.Errorf("defaults are Status %q, Category %q, menu Status %q, TextDirection %q", is.status, is.category, ms.status, ms.textDirection)
	}
	if w.item.Handler() != nil || w.menu.handler != nil {
		return errors.New("a new Item or Menu has a handler")
	}
	return nil
}

func fvHandlerCalledIffSet(before, after *fvWorld, op fvOp, s fvStep) error {
	var targets []string
	switch op.Kind {
	case "HostCall":
		targets = []string{"item"}
	case "Event":
		switch op.A {
		case 0:
			targets = []string{"menu"}
		case 1:
			targets = []string{"i1"}
		default:
			targets = []string{"none"}
		}
	case "EventGroup":
		targets = []string{"menu", "i1", "none"}
	default:
		return nil
	}
	kinds := map[string]string{
		"item": before.aux[fvAuxItem],
		"menu": before.aux[fvAuxMenu],
		"i1":   before.aux[fvAuxMenuItem],
	}
	if len(before.items) == 0 || !fvLive(before, before.items[0]) {
		kinds["i1"] = "nil"
	}
	newLog := after.log[len(before.log):]
	wantCalls, wantFail := 0, false
	var failedIDs []int
	for _, t := range targets {
		k := kinds[t]
		if k == "" {
			k = "nil"
		}
		if t == "i1" && len(before.items) == 0 {
			continue
		}
		if k != "nil" {
			wantCalls++
		}
		if k == "fail" {
			wantFail = true
			switch t {
			case "menu":
				failedIDs = append(failedIDs, 0)
			case "i1":
				failedIDs = append(failedIDs, before.items[0].id)
			}
		}
	}
	if len(newLog) != wantCalls {
		return fmt.Errorf("handler slots %v: the call ran %d handlers %v, want %d", kinds, len(newLog), newLog, wantCalls)
	}
	if (s.Result.Err != nil) != wantFail {
		return fmt.Errorf("handler slots %v: the call returned %v", kinds, s.Result.Err)
	}
	if op.Kind == "EventGroup" {
		got, _ := s.Result.Value.([]int)
		if fmt.Sprint(got) != fmt.Sprint(failedIDs) {
			return fmt.Errorf("EventGroup reported failed ids %v, want %v", got, failedIDs)
		}
	}
	return nil
}

// fvItemPropSignals: setting a Status, Category, or menu property
// stores it, and sends PropertiesChanged on each interface that carries
// it, plus NewStatus on both item interfaces for Status.
func fvItemPropSignals(before, after *fvWorld, op fvOp, s fvStep) error {
	var key, want string
	var ifaces []string
	newStatus := false
	switch op.Kind {
	case "ItemStatus":
		key, want, ifaces, newStatus = "Status", string(fvStatuses[op.Arg]), []string{itemInter, itemInter2}, true
		if got := string(after.item.Status()); got != want {
			return fmt.Errorf("Item.Status() = %q", got)
		}
	case "ItemCategory":
		key, want, ifaces = "Category", string(fvCategories[op.Arg]), []string{itemInter, itemInter2}
		if got := string(after.item.Category()); got != want {
			return fmt.Errorf("Item.Category() = %q", got)
		}
	case "ItemMenuStatus":
		key, want, ifaces = "Status", string(fvMenuStatus[op.Arg]), []string{menuInter}
		if got := string(after.menu.Status()); got != want {
			return fmt.Errorf("Menu.Status() = %q", got)
		}
	case "ItemMenuTextDirection":
		key, want, ifaces = "TextDirection", string(fvTextDirs[op.Arg]), []string{menuInter}
		if got := string(after.menu.TextDirection()); got != want {
			return fmt.Errorf("Menu.TextDirection() = %q", got)
		}
	default:
		return nil
	}
	seen := map[string]bool{}
	news := 0
	for _, sig := range s.Sent {
		switch sig.Member {
		case "org.freedesktop.DBus.Properties.PropertiesChanged":
			iface, _ := sig.Body[0].(string)
			changed, _ := sig.Body[1].(map[string]dbus.Variant)
			if v, ok := changed[key]; ok && fmt.Sprint(v.Value()) == want {
				seen[iface] = true
			}
		case itemInter + ".NewStatus", itemInter2 + ".NewStatus":
			news++
		}
	}
	for _, iface := range ifaces {
		if !seen[iface] {
			return fmt.Errorf("no PropertiesChanged on %s carried %s = %q; sent %v", iface, key, want, s.Sent)
		}
	}
	if newStatus && news != 2 {
		return fmt.Errorf("ItemStatus sent NewStatus %d times, want once on each item interface", news)
	}
	if !newStatus && news != 0 {
		return fmt.Errorf("%s sent NewStatus", op.Kind)
	}
	return nil
}

// fvToggleStateIndependent: the dbusmenu spec lets toggle-state carry a
// value whatever toggle-type is, and the library does not tie them.
func fvToggleStateIndependent(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "MenuItemToggleState" || !fvLive(before, before.items[0]) {
		return nil
	}
	want := fvToggleSt[op.Arg]
	if got := after.items[0].ToggleState(); got != want {
		return fmt.Errorf("toggle-type %q: ToggleState() = %d after setting %d", before.items[0].ToggleType(), got, want)
	}
	if before.items[0].ToggleType() != after.items[0].ToggleType() {
		return errors.New("setting toggle-state changed toggle-type")
	}
	return nil
}

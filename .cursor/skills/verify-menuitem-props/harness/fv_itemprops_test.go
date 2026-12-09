package tray

// verify-menuitem-props: each MenuItem keeps its properties twice, as
// typed fields and in item.props, plus a lazy variants cache and the
// menu's shared propBuf scratch space. Every SetProps must keep the
// three in step and tell the host exactly what changed. See
// .cursor/skills/verify-menuitem-props/SKILL.md.

import (
	"errors"
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

// fvPropChoice is one fixed argument to SetProps.
type fvPropChoice struct {
	name  string
	props []MenuItemProp
}

var (
	fvHandler = func(MenuEventID, any, uint32) error { return nil }

	fvPropChoices = []fvPropChoice{
		{`MenuItemLabel("a")`, []MenuItemProp{MenuItemLabel("a")}},
		{`MenuItemLabel("b")`, []MenuItemProp{MenuItemLabel("b")}},
		{`MenuItemEnabled(false)`, []MenuItemProp{MenuItemEnabled(false)}},
		{`MenuItemEnabled(true)`, []MenuItemProp{MenuItemEnabled(true)}},
		{`MenuItemVisible(false)`, []MenuItemProp{MenuItemVisible(false)}},
		{`MenuItemVisible(true)`, []MenuItemProp{MenuItemVisible(true)}},
		{`MenuItemType(Separator)`, []MenuItemProp{MenuItemType(Separator)}},
		{`MenuItemType(Standard)`, []MenuItemProp{MenuItemType(Standard)}},
		{`MenuItemToggleType(Checkmark)`, []MenuItemProp{MenuItemToggleType(Checkmark)}},
		{`MenuItemToggleType(Radio)`, []MenuItemProp{MenuItemToggleType(Radio)}},
		{`MenuItemToggleType(NonToggleable)`, []MenuItemProp{MenuItemToggleType(NonToggleable)}},
		{`MenuItemToggleState(On)`, []MenuItemProp{MenuItemToggleState(On)}},
		{`MenuItemToggleState(Off)`, []MenuItemProp{MenuItemToggleState(Off)}},
		{`MenuItemToggleState(-1)`, []MenuItemProp{MenuItemToggleState(-1)}},
		{`MenuItemIconName("x")`, []MenuItemProp{MenuItemIconName("x")}},
		{`MenuItemIconName("")`, []MenuItemProp{MenuItemIconName("")}},
		{`MenuItemShortcut([][]string{{"Control", "a"}})`, []MenuItemProp{MenuItemShortcut([][]string{{"Control", "a"}})}},
		{`MenuItemShortcut(nil)`, []MenuItemProp{MenuItemShortcut(nil)}},
		{`MenuItemVendorProp("v", "k", 1)`, []MenuItemProp{MenuItemVendorProp("v", "k", 1)}},
		{`MenuItemVendorProp("v", "k", 2)`, []MenuItemProp{MenuItemVendorProp("v", "k", 2)}},
		{`MenuItemHandler(h)`, []MenuItemProp{MenuItemHandler(fvHandler)}},
		{`MenuItemHandler(nil)`, []MenuItemProp{MenuItemHandler(nil)}},
		{`MenuItemIconData(1x1 image)`, []MenuItemProp{MenuItemIconData(image.NewRGBA(image.Rect(0, 0, 1, 1)))}},
		{`MenuItemIconData(0x0 image)`, []MenuItemProp{MenuItemIconData(image.NewRGBA(image.Rectangle{}))}},
		{`MenuItemLabel("b"), MenuItemEnabled(false)`, []MenuItemProp{MenuItemLabel("b"), MenuItemEnabled(false)}},
		{`MenuItemVendorProp("v", "k", 1), MenuItemVendorProp("v", "k", 2)`, []MenuItemProp{MenuItemVendorProp("v", "k", 1), MenuItemVendorProp("v", "k", 2)}},
	}

	// fvPropDefaults is what newItem leaves in the typed fields, which
	// is also what a host assumes for a property it was never sent.
	fvPropDefaults = map[string]any{
		"type":             Standard,
		"label":            "",
		"enabled":          true,
		"visible":          true,
		"icon-name":        "",
		"icon-data":        []byte(nil),
		"shortcut":         [][]string(nil),
		"toggle-type":      NonToggleable,
		"toggle-state":     MenuToggleState(-1),
		"children-display": "",
	}
)

func fvTypedValue(it *MenuItem, key string) any {
	switch key {
	case "type":
		return it.typ
	case "label":
		return it.label
	case "enabled":
		return it.enabled
	case "visible":
		return it.visible
	case "icon-name":
		return it.iconName
	case "icon-data":
		return it.iconData
	case "shortcut":
		return it.shortcut
	case "toggle-type":
		return it.toggleType
	case "toggle-state":
		return it.toggleState
	case "children-display":
		return it.childrenDisplay
	}
	panic(key)
}

func fvItemPropsSpec() *fvSpec {
	const maxItems = 2
	return &fvSpec{
		Name:     "menu item properties",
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
				ops = append(ops, fvOp{Kind: "Remove", A: i})
				for c := range fvPropChoices {
					ops = append(ops, fvOp{Kind: "SetProps", A: i, Arg: c})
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
					c, err = w.menu.AddChild(MenuItemLabel("a"), MenuItemEnabled(true))
				} else {
					c, err = w.items[op.A].AddChild(MenuItemLabel("a"), MenuItemEnabled(true))
				}
				if c != nil {
					w.items = append(w.items, c)
				}
				return fvResult{Child: c, Err: err}
			case "Remove":
				return fvResult{Err: w.items[op.A].Remove()}
			case "SetProps":
				return fvResult{Err: w.items[op.A].SetProps(fvPropChoices[op.Arg].props...)}
			}
			panic("unknown op " + op.Kind)
		},
		Describe: func(op fvOp) string {
			switch op.Kind {
			case "AddChild":
				return fmt.Sprintf("%s, _ := %s.AddChild(MenuItemLabel(\"a\"), MenuItemEnabled(true))", fvItemName(op.B), fvNodeName(op.A))
			case "Remove":
				return fvItemName(op.A) + ".Remove()"
			case "SetProps":
				return fmt.Sprintf("%s.SetProps(%s)", fvItemName(op.A), fvPropChoices[op.Arg].name)
			}
			return op.Kind
		},
		Fingerprint: fvTreePrint,
		Checks: []fvCheck{
			{Name: "VariantsMatchProps", State: fvVariantsMatchProps},
			{Name: "TypedFieldsMatchProps", State: fvTypedFieldsMatchProps},
			{Name: "PropBufReset", State: fvPropBufReset},
			{Name: "SignalCarriesChange", Step: fvSignalCarriesChange},
			{Name: "NoSignalWithoutChange", Step: fvNoSignalWithoutChange},
			{Name: "FailedPropIsNoop", Step: fvFailedPropIsNoop},
		},
	}
}

func TestFVMenuItemProps(t *testing.T) {
	if !fvRun(t, fvItemPropsSpec()) {
		t.Fail()
	}
}

func fvVariantsMatchProps(w *fvWorld) error {
	for i, it := range w.items {
		p := it.variants.Load()
		if p == nil {
			continue
		}
		got, want := fvRenderProps(*p), fvRenderProps(fvFreshProps(it))
		if got != want {
			return fmt.Errorf("%s's variants cache is stale\n    cache %s\n    props %s", fvItemName(i), got, want)
		}
	}
	return nil
}

func fvTypedFieldsMatchProps(w *fvWorld) error {
	for i, it := range w.items {
		for key, def := range fvPropDefaults {
			typed := fvTypedValue(it, key)
			v, ok := it.props[key]
			if !ok {
				v = def
			}
			if !reflect.DeepEqual(typed, v) {
				where := "the default"
				if ok {
					where = "item.props"
				}
				return fmt.Errorf("%s: typed field %q is %#v, %s says %#v", fvItemName(i), key, typed, where, v)
			}
		}
		vendor := false
		for key := range it.props {
			if strings.HasPrefix(key, "x-") {
				vendor = true
			}
		}
		if vendor != it.hasVendorProps {
			return fmt.Errorf("%s: hasVendorProps is %v, item.props has vendor keys: %v", fvItemName(i), it.hasVendorProps, vendor)
		}
	}
	return nil
}

func fvPropBufReset(w *fvWorld) error {
	b := w.menu.propBuf
	if b.MenuItem != nil || b.dirtyMask != 0 || b.dirtyVendor != nil || b.errs != nil {
		return fmt.Errorf("Menu.propBuf still holds %+v after the call", b)
	}
	return nil
}

// fvChanged lists, per item id, the property keys whose value differs
// between two worlds that ran the same calls up to the last one.
func fvChanged(before, after *fvWorld) map[int][]string {
	out := make(map[int][]string)
	for i, a := range after.items {
		var bp map[string]any
		if i < len(before.items) {
			bp = before.items[i].props
		}
		for k, v := range a.props {
			if old, ok := bp[k]; !ok || !reflect.DeepEqual(old, v) {
				out[a.id] = append(out[a.id], k)
			}
		}
	}
	return out
}

// fvSentRows collects the ItemsPropertiesUpdated rows the call sent.
func fvSentRows(s fvStep) ([]menuUpdatedProps, error) {
	var rows []menuUpdatedProps
	for _, sig := range s.Sent {
		if sig.Member != "com.canonical.dbusmenu.ItemsPropertiesUpdated" {
			continue
		}
		switch r := sig.Body[0].(type) {
		case []menuUpdatedProps:
			rows = append(rows, r...)
		default:
			return nil, fmt.Errorf("ItemsPropertiesUpdated carries %T", sig.Body[0])
		}
	}
	return rows, nil
}

func fvSignalCarriesChange(before, after *fvWorld, op fvOp, s fvStep) error {
	rows, err := fvSentRows(s)
	if err != nil {
		return err
	}
	sent := make(map[int]map[string]dbus.Variant)
	for _, r := range rows {
		it := after.menu.nodes[r.ID]
		if it == nil {
			return fmt.Errorf("ItemsPropertiesUpdated names item %d, which is not in the menu", r.ID)
		}
		if sent[r.ID] == nil {
			sent[r.ID] = make(map[string]dbus.Variant)
		}
		for k, v := range r.Props {
			cur, ok := it.props[k]
			if !ok {
				return fmt.Errorf("ItemsPropertiesUpdated sends %q for item %d, which has no such property", k, r.ID)
			}
			if want := makeMenuPropVariant(k, cur); fvVariantText(v) != fvVariantText(want) {
				return fmt.Errorf("ItemsPropertiesUpdated sends item %d %q = %s, item.props has %s", r.ID, k, fvVariantText(v), fvVariantText(want))
			}
			sent[r.ID][k] = v
		}
	}
	for id, keys := range fvChanged(before, after) {
		if after.menu.nodes[id] == nil {
			continue
		}
		for _, k := range keys {
			if _, ok := sent[id][k]; !ok {
				return fmt.Errorf("item %d's %q changed, but no ItemsPropertiesUpdated carried it (sent %v)", id, k, rows)
			}
		}
	}
	return nil
}

// fvNoSignalWithoutChange covers calls with one setter. Each setter
// compares its value with the item's current one, so a call such as
// SetProps(MenuItemLabel("b"), MenuItemLabel("a")) on an item labelled
// "a" does send "a" again. That repeat is correct and harmless, and
// SignalCarriesChange still checks its value.
func fvNoSignalWithoutChange(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "SetProps" || len(fvPropChoices[op.Arg].props) != 1 || len(fvChanged(before, after)) > 0 {
		return nil
	}
	for _, sig := range s.Sent {
		return fmt.Errorf("a SetProps that changed no property sent %s %s", sig.Member, sig.Text)
	}
	// A handler is not a property, so setting one changes the item
	// without changing item.props.
	if s.BeforePrint != s.AfterPrint && !strings.HasPrefix(fvPropChoices[op.Arg].name, "MenuItemHandler(") {
		return fmt.Errorf("a SetProps that changed no property changed the item:\n    before %s    after  %s", s.BeforePrint, s.AfterPrint)
	}
	return nil
}

func fvFailedPropIsNoop(before, after *fvWorld, op fvOp, s fvStep) error {
	if op.Kind != "SetProps" || fvPropChoices[op.Arg].name != `MenuItemIconData(0x0 image)` {
		return nil
	}
	if !fvLive(before, before.items[op.A]) {
		return nil
	}
	if s.Result.Err == nil {
		return errors.New("SetProps with an icon that cannot be encoded returned nil")
	}
	if s.BeforePrint != s.AfterPrint || len(s.Sent) > 0 {
		return errors.New("SetProps with an icon that cannot be encoded changed the item or sent a signal")
	}
	return nil
}

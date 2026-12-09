package tray

import (
	"image"
	"image/color"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

func TestPrecomputedSignaturesMatchGodbus(t *testing.T) {
	cases := []struct {
		name string
		got  dbus.Signature
		want dbus.Signature
	}{
		{"string", sigString, dbus.SignatureOf("")},
		{"bool", sigBool, dbus.SignatureOf(false)},
		{"int32", sigInt32, dbus.SignatureOf(int32(0))},
		{"uint32", sigUint32, dbus.SignatureOf(uint32(0))},
		{"objectPath", sigObjectPath, dbus.SignatureOf(menuPath)},
		{"signature", sigSignature, dbus.SignatureOf(sigString)},
		{"bytes", sigBytes, dbus.SignatureOf([]byte(nil))},
		{"stringSlice", sigStringSlice, dbus.SignatureOf([]string(nil))},
		{"shortcut", sigShortcut, dbus.SignatureOf([][]string(nil))},
		{"pixmaps", sigPixmaps, dbus.SignatureOf([]Pixmap(nil))},
		{"tooltip", sigToolTip, dbus.SignatureOf(tooltip{})},
		{"menuLayout", sigMenuLayout, dbus.SignatureOf(menuLayout{})},
		{"getLayoutReply", sigGetLayoutReply, dbus.SignatureOf(uint32(0), menuLayout{})},
		{"getGroupPropsReply", sigGetGroupPropsReply, dbus.SignatureOf([]menuProps(nil))},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestItemPropsStoreErrorsAndRoundTrip(t *testing.T) {
	item := newTestItem(t)

	if _, err := item.props.Get(dbus.Message{}, "org.example.Wrong", "Title"); err != prop.ErrIfaceNotFound {
		t.Fatalf("Get bad iface err = %v, want %v", err, prop.ErrIfaceNotFound)
	}
	if _, err := item.props.Get(dbus.Message{}, itemInter, "NoSuchProp"); err != prop.ErrPropNotFound {
		t.Fatalf("Get bad prop err = %v, want %v", err, prop.ErrPropNotFound)
	}
	if _, err := item.props.GetAll(dbus.Message{}, "org.example.Wrong"); err != prop.ErrIfaceNotFound {
		t.Fatalf("GetAll bad iface err = %v, want %v", err, prop.ErrIfaceNotFound)
	}
	if err := item.props.Set("org.example.Wrong", "Title", dbus.MakeVariant("x")); err != prop.ErrIfaceNotFound {
		t.Fatalf("Set bad iface err = %v, want %v", err, prop.ErrIfaceNotFound)
	}
	if err := item.props.Set(itemInter, "NoSuchProp", dbus.MakeVariant("x")); err != prop.ErrPropNotFound {
		t.Fatalf("Set bad prop err = %v, want %v", err, prop.ErrPropNotFound)
	}
	if err := item.props.Set(itemInter, "Title", dbus.MakeVariant("x")); err != prop.ErrReadOnly {
		t.Fatalf("Set readonly err = %v, want %v", err, prop.ErrReadOnly)
	}

	img := makeTestNRGBA(4, 4)
	if err := item.SetProps(
		ItemCategory(Communications),
		ItemID("dev.deedles.test"),
		ItemTitle("My Title"),
		ItemStatus(NeedsAttention),
		ItemWindowID(42),
		ItemIconName("my-icon"),
		ItemIconPixmap(img),
		ItemIconAccessibleDesc("desc"),
		ItemOverlayIconName("overlay"),
		ItemOverlayIconPixmap(img),
		ItemAttentionIconName("attn"),
		ItemAttentionIconPixmap(img),
		ItemAttentionMovieName("movie"),
		ItemToolTip("tip-icon", []image.Image{img}, "Tip Title", "Tip Desc"),
		ItemIsMenu(true),
	); err != nil {
		t.Fatal(err)
	}

	if got := item.Category(); got != Communications {
		t.Fatalf("Category = %q", got)
	}
	if got := item.ID(); got != "dev.deedles.test" {
		t.Fatalf("ID = %q", got)
	}
	if got := item.Title(); got != "My Title" {
		t.Fatalf("Title = %q", got)
	}
	if got := item.Status(); got != NeedsAttention {
		t.Fatalf("Status = %q", got)
	}
	if got := item.WindowID(); got != 42 {
		t.Fatalf("WindowID = %d", got)
	}
	if got := item.IconName(); got != "my-icon" {
		t.Fatalf("IconName = %q", got)
	}
	if got := item.IconPixmap(); len(got) != 1 || got[0].Bounds() != image.Rect(0, 0, 4, 4) {
		t.Fatalf("IconPixmap = %#v", got)
	}
	if got := item.IconAccessibleDesc(); got != "desc" {
		t.Fatalf("IconAccessibleDesc = %q", got)
	}
	if got := item.OverlayIconName(); got != "overlay" {
		t.Fatalf("OverlayIconName = %q", got)
	}
	if got := item.OverlayIconPixmap(); len(got) != 1 {
		t.Fatalf("OverlayIconPixmap len = %d", len(got))
	}
	if got := item.AttentionIconName(); got != "attn" {
		t.Fatalf("AttentionIconName = %q", got)
	}
	if got := item.AttentionIconPixmap(); len(got) != 1 {
		t.Fatalf("AttentionIconPixmap len = %d", len(got))
	}
	if got := item.AttentionMovieName(); got != "movie" {
		t.Fatalf("AttentionMovieName = %q", got)
	}
	tipIcon, tipPix, tipTitle, tipDesc := item.ToolTip()
	if tipIcon != "tip-icon" || len(tipPix) != 1 || tipTitle != "Tip Title" || tipDesc != "Tip Desc" {
		t.Fatalf("ToolTip = (%q, %d, %q, %q)", tipIcon, len(tipPix), tipTitle, tipDesc)
	}
	if !item.IsMenu() {
		t.Fatal("IsMenu = false")
	}

	all1, derr := item.props.GetAll(dbus.Message{}, itemInter)
	if derr != nil {
		t.Fatal(derr)
	}
	all2, derr := item.props.GetAll(dbus.Message{}, itemInter2)
	if derr != nil {
		t.Fatal(derr)
	}
	if len(all1) != 16 || len(all2) != 16 {
		t.Fatalf("GetAll len = %d, %d; want 16", len(all1), len(all2))
	}
	if got, derr := item.props.Get(dbus.Message{}, itemInter2, "Title"); derr != nil || got.Value() != "My Title" {
		t.Fatalf("Get Title = (%v, %v)", got, derr)
	}
	if got, derr := item.props.Get(dbus.Message{}, itemInter, "Menu"); derr != nil || got.Value() != menuPath {
		t.Fatalf("Get Menu = (%v, %v)", got, derr)
	}
}

func TestMenuLayoutCacheInvalidation(t *testing.T) {
	menu, _ := newCaptureMenu(t)
	dm := (*dbusmenu)(menu)

	a, err := menu.AddChild(MenuItemLabel("A"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := menu.AddChild(MenuItemLabel("B"))
	if err != nil {
		t.Fatal(err)
	}

	// First GetLayout populates cache; second hits cache.
	rev1, l1, derr := dm.GetLayout(dbus.Message{}, 0, -1, nil)
	if derr != nil {
		t.Fatal(derr)
	}
	rev2, l2, derr := dm.GetLayout(dbus.Message{}, 0, -1, nil)
	if derr != nil {
		t.Fatal(derr)
	}
	if rev1 != rev2 || !slices.Equal(layoutChildIDs(l1.Children), []int{a.id, b.id}) || !slices.Equal(layoutChildIDs(l2.Children), []int{a.id, b.id}) {
		t.Fatalf("cached layout mismatch: rev=(%d,%d) kids=(%v,%v)", rev1, rev2, layoutChildIDs(l1.Children), layoutChildIDs(l2.Children))
	}

	// SetProps must invalidate cache.
	if err := a.SetProps(MenuItemLabel("A2")); err != nil {
		t.Fatal(err)
	}
	_, l3, derr := dm.GetLayout(dbus.Message{}, 0, -1, nil)
	if derr != nil {
		t.Fatal(derr)
	}
	firstChild := l3.Children[0].Value().(menuLayout)
	if got := firstChild.Properties["label"].Value(); got != "A2" {
		t.Fatalf("after SetProps label = %v, want A2", got)
	}

	// MoveBefore must invalidate cache.
	if err := b.MoveBefore(a); err != nil {
		t.Fatal(err)
	}
	_, l4, derr := dm.GetLayout(dbus.Message{}, 0, -1, nil)
	if derr != nil {
		t.Fatal(derr)
	}
	if got := layoutChildIDs(l4.Children); !slices.Equal(got, []int{b.id, a.id}) {
		t.Fatalf("after MoveBefore kids = %v, want [%d %d]", got, b.id, a.id)
	}

	// Remove must invalidate cache.
	if err := b.Remove(); err != nil {
		t.Fatal(err)
	}
	_, l5, derr := dm.GetLayout(dbus.Message{}, 0, -1, nil)
	if derr != nil {
		t.Fatal(derr)
	}
	if got := layoutChildIDs(l5.Children); !slices.Equal(got, []int{a.id}) {
		t.Fatalf("after Remove kids = %v, want [%d]", got, a.id)
	}
}

func TestMenuItemPropsAndIconDataRoundTrip(t *testing.T) {
	menu, _ := newCaptureMenu(t)
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.SetNRGBA(2, 3, color.NRGBA{R: 10, G: 20, B: 30, A: 255})

	sc := [][]string{{"Control", "Alt", "q"}}
	mi, err := menu.AddChild(
		MenuItemType(Standard),
		MenuItemLabel("Item"),
		MenuItemEnabled(false),
		MenuItemVisible(false),
		MenuItemIconName("icon-x"),
		MenuItemIconData(img),
		MenuItemShortcut(sc),
		MenuItemToggleType(Radio),
		MenuItemToggleState(On),
		MenuItemVendorProp("kde", "custom", "val"),
	)
	if err != nil {
		t.Fatal(err)
	}

	if mi.Type() != Standard || mi.Label() != "Item" || mi.Enabled() || mi.Visible() ||
		mi.IconName() != "icon-x" || mi.ToggleType() != Radio || mi.ToggleState() != On {
		t.Fatalf("unexpected getter values")
	}
	if got := mi.Shortcut(); len(got) != 1 || !slices.Equal(got[0], sc[0]) {
		t.Fatalf("Shortcut = %#v", got)
	}
	if v, ok := mi.VendorProp("kde", "custom"); !ok || v != "val" {
		t.Fatalf("VendorProp = (%v, %v)", v, ok)
	}
	if _, ok := mi.VendorProp("kde", "missing"); ok {
		t.Fatal("missing VendorProp returned ok")
	}
	decoded, err := mi.IconData()
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds() != img.Bounds() {
		t.Fatalf("decoded bounds = %v, want %v", decoded.Bounds(), img.Bounds())
	}
	if got := decoded.At(2, 3); toARGB32(got) != toARGB32(img.At(2, 3)) {
		t.Fatalf("decoded pixel = %v, want %v", got, img.At(2, 3))
	}
}

package tray

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math/bits"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
)

type menuUpdatedProps struct {
	ID    int
	Props map[string]dbus.Variant
}

type menuRemovedProps struct {
	ID    int
	Props []string
}

var (
	noRemovedProps         = []menuRemovedProps(nil)
	childrenDisplaySubmenu = map[string]dbus.Variant{
		"children-display": dbus.MakeVariantWithSignature("submenu", sigString),
	}
	childrenDisplayEmpty = map[string]dbus.Variant{
		"children-display": dbus.MakeVariantWithSignature("", sigString),
	}
)

const (
	menuItemBitType uint16 = 1 << iota
	menuItemBitLabel
	menuItemBitEnabled
	menuItemBitVisible
	menuItemBitIconName
	menuItemBitIconData
	menuItemBitShortcut
	menuItemBitToggleType
	menuItemBitToggleState
)

type pngEncoderBufferPool struct {
	pool sync.Pool
}

func (p *pngEncoderBufferPool) Get() *png.EncoderBuffer {
	buf, _ := p.pool.Get().(*png.EncoderBuffer)
	return buf
}

func (p *pngEncoderBufferPool) Put(b *png.EncoderBuffer) {
	p.pool.Put(b)
}

var menuIconPNGEncoder = png.Encoder{
	CompressionLevel: png.BestSpeed,
	BufferPool:       &pngEncoderBufferPool{},
}

func makeMenuPropVariant(name string, val any) dbus.Variant {
	switch name {
	case "label", "type", "icon-name", "toggle-type", "children-display":
		return dbus.MakeVariantWithSignature(val, sigString)
	case "enabled", "visible":
		return dbus.MakeVariantWithSignature(val, sigBool)
	case "toggle-state":
		return dbus.MakeVariantWithSignature(val, sigInt32)
	case "icon-data":
		return dbus.MakeVariantWithSignature(val, sigBytes)
	case "shortcut":
		return dbus.MakeVariantWithSignature(val, sigShortcut)
	default:
		return dbus.MakeVariant(val)
	}
}

// MenuItem is a single item in the menu of the tray item. The item
// can be a regular single item or can be a sub-menu containing more
// items, recursively.
//
// MenuItems are created by calling the AddChild method on either the
// [Menu] or on another MenuItem.
type MenuItem struct {
	menu   *Menu
	id     int
	parent int

	m        sync.RWMutex
	props    map[string]any
	variants atomic.Pointer[map[string]dbus.Variant]
	children []int
	handler  MenuEventHandler

	typ             MenuType
	label           string
	enabled         bool
	visible         bool
	iconName        string
	iconData        []byte
	shortcut        [][]string
	toggleType      MenuToggleType
	toggleState     MenuToggleState
	childrenDisplay string
	hasVendorProps  bool
}

func (menu *Menu) newItem(parent int, propCap int) *MenuItem {
	menu.id++
	item := MenuItem{
		menu:        menu,
		id:          menu.id,
		parent:      parent,
		props:       make(map[string]any, max(propCap, 2)),
		typ:         Standard,
		enabled:     true,
		visible:     true,
		toggleState: -1,
	}

	menu.nodes[item.id] = &item

	return &item
}

func (item *MenuItem) snapshotVariants() map[string]dbus.Variant {
	if cached := item.variants.Load(); cached != nil {
		return *cached
	}
	if len(item.props) == 0 {
		return emptyVariantMap
	}
	m := make(map[string]dbus.Variant, len(item.props))
	for k, v := range item.props {
		m[k] = makeMenuPropVariant(k, v)
	}
	item.variants.Store(&m)
	return m
}

func (item *MenuItem) childrenDisplayProps() map[string]dbus.Variant {
	if item.childrenDisplay != "" {
		return childrenDisplaySubmenu
	}
	return childrenDisplayEmpty
}

func (menu *Menu) emitUpdatedRows(rows []menuUpdatedProps) error {
	return menu.item.conn.Emit(
		menuPath,
		"com.canonical.dbusmenu.ItemsPropertiesUpdated",
		rows,
		noRemovedProps,
	)
}

// AddChild creates a new MenuItem with the given properties and
// appends it as the last child of the root of the menu hierarchy.
func (menu *Menu) AddChild(props ...MenuItemProp) (*MenuItem, error) {
	defer menu.lock()()

	child := menu.newItem(0, len(props))
	defer child.lock()()

	dirtyMask, dirtyVendor, err := child.applyProps(props)
	err = joinErr(err, menu.updateLayout(menu))
	err = joinErr(err, child.emitPropertiesUpdated(dirtyMask, dirtyVendor))

	menu.setChildren(append(menu.children, child.id))

	return child, err
}

// AddChild creates a new MenuItem with the given properties and
// append it as the last child of the MenuItem that it is called on.
// If the receiver MenuItem has no children before this, it will
// automatically be converted into a sub-menu MenuItem.
func (item *MenuItem) AddChild(props ...MenuItemProp) (*MenuItem, error) {
	defer item.menu.lock()()
	defer item.lock()()
	if _, ok := item.menu.nodes[item.id]; !ok {
		return nil, nil
	}

	child := item.menu.newItem(item.id, len(props))
	defer child.lock()()

	dirtyMask, dirtyVendor, err := child.applyProps(props)

	parentDirty := item.setChildren(append(item.children, child.id))

	err = joinErr(err, item.menu.updateLayout(item))
	hasChildDirty := dirtyMask != 0 || len(dirtyVendor) > 0
	if hasChildDirty && parentDirty {
		item.menu.dirty.Add(child.parent)
		item.menu.dirty.Add(item.parent)
		rows := [2]menuUpdatedProps{
			{ID: child.id, Props: child.buildUpdatedMap(dirtyMask, dirtyVendor)},
			{ID: item.id, Props: item.childrenDisplayProps()},
		}
		err = joinErr(err, item.menu.emitUpdatedRows(rows[:]))
	} else if hasChildDirty {
		err = joinErr(err, child.emitPropertiesUpdated(dirtyMask, dirtyVendor))
	} else if parentDirty {
		err = joinErr(err, item.emitChildrenDisplayUpdated())
	}

	return child, err
}

// Remove removes item from the menu hierarchy completely. If its
// parent is another MenuItem and item is its only child, the parent
// is converted from a sub-menu item back into a regular one.
func (item *MenuItem) Remove() error {
	defer item.menu.lock()()

	parent := item.getParent()
	if parent == nil {
		return nil
	}
	if parent != item.menu {
		defer parent.lock()()
	}

	parentDirty := parent.setChildren(sliceRemove(parent.getChildren(), item.id))

	item.parent = 0
	item.removeSubtree()

	err := item.menu.updateLayout(parent)
	if parentDirty {
		if p, ok := parent.(*MenuItem); ok {
			err = joinErr(err, p.emitChildrenDisplayUpdated())
		}
	}
	return err
}

// removeSubtree detaches item and every descendant from Menu.nodes.
// The caller must hold the menu lock and must already have removed item
// from its parent's children list.
func (item *MenuItem) removeSubtree() {
	for _, id := range item.getChildren() {
		if child, ok := item.menu.nodes[id]; ok {
			child.removeSubtree()
		}
	}
	item.children = nil
	item.parent = 0
	delete(item.menu.nodes, item.id)
	item.menu.dirty.Remove(item.id)
}

func appendChild(menu *Menu, dst menuNode, child *MenuItem) error {
	defer menu.lock()()

	if dst != menu {
		if _, ok := menu.nodes[dst.getID()]; !ok {
			return nil
		}
	}

	parent := child.getParent()
	if parent == nil {
		// TODO: Allow appending children who have previously been removed?
		return nil
	}
	if isAncestor(child, dst) {
		return errCycleMove
	}

	if dst != menu {
		defer dst.lock()()
	}
	if parent != dst && parent != menu {
		defer parent.lock()()
	}

	parentDirty := parent.setChildren(sliceRemove(parent.getChildren(), child.id))
	dstDirty := dst.setChildren(append(dst.getChildren(), child.id))
	child.parent = dst.getID()

	var ups [2]menuNode
	ups[0] = dst
	updates := ups[:1]
	if parent != dst {
		ups[1] = parent
		updates = ups[:2]
	}
	err := menu.updateLayout(updates...)
	err = joinErr(err, emitChildrenDisplayBatch(menu, parent, parentDirty, dst, dstDirty))
	return err
}

func emitChildrenDisplayBatch(menu *Menu, first menuNode, firstDirty bool, second menuNode, secondDirty bool) error {
	var rows [2]menuUpdatedProps
	n := 0
	if firstDirty {
		if p, ok := first.(*MenuItem); ok {
			menu.dirty.Add(p.parent)
			rows[n] = menuUpdatedProps{ID: p.id, Props: p.childrenDisplayProps()}
			n++
		}
	}
	if secondDirty {
		if d, ok := second.(*MenuItem); ok {
			menu.dirty.Add(d.parent)
			rows[n] = menuUpdatedProps{ID: d.id, Props: d.childrenDisplayProps()}
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return menu.emitUpdatedRows(rows[:n])
}

// AppendChild makes child the last child of the root of the menu
// hiearchy, moving it from wherever it currently is. The same rules
// about sub-menu conversion apply as they do in both [AddChild] and
// [Remove].
func (menu *Menu) AppendChild(child *MenuItem) error {
	return appendChild(menu, menu, child)
}

// AppendChild makes child the last child of item, moving it from
// wherever it currently is. The same rules about sub-menu conversion
// apply as they do in both [AddChild] and [Remove].
func (item *MenuItem) AppendChild(child *MenuItem) error {
	return appendChild(item.menu, item, child)
}

// MoveBefore makes item the previous sibling of sibling. If
// necessary, this method will transfer item from its current parent
// to sibling's parent.
func (item *MenuItem) MoveBefore(sibling *MenuItem) error {
	defer item.menu.lock()()

	if item == sibling {
		return nil
	}

	dst := sibling.getParent()
	src := item.getParent()
	if dst == nil || src == nil {
		// TODO: Allow moving children who have previously been removed?
		return nil
	}
	if isAncestor(item, dst) {
		return errCycleMove
	}

	if dst != item.menu {
		defer dst.lock()()
	}
	if src != dst && src != item.menu {
		defer src.lock()()
	}

	srcDirty := src.setChildren(sliceRemove(src.getChildren(), item.id))
	dstChildren := dst.getChildren()
	i := slices.Index(dstChildren, sibling.id)
	if i < 0 {
		i = len(dstChildren)
	}
	dstDirty := dst.setChildren(slices.Insert(dstChildren, i, item.id))
	item.parent = dst.getID()

	var ups [2]menuNode
	ups[0] = dst
	updates := ups[:1]
	if src != dst {
		ups[1] = src
		updates = ups[:2]
	}
	err := item.menu.updateLayout(updates...)
	err = joinErr(err, emitChildrenDisplayBatch(item.menu, src, srcDirty, dst, dstDirty))
	return err
}

func (item *MenuItem) applyProps(props []MenuItemProp) (uint16, []string, error) {
	w := &item.menu.propBuf
	w.MenuItem = item
	w.dirtyMask = 0
	w.dirtyVendor = nil
	w.errs = nil
	for _, p := range props {
		p(w)
	}
	dirtyMask := w.dirtyMask
	dirtyVendor := w.dirtyVendor
	err := w.errs
	*w = menuItemProps{}
	if dirtyMask != 0 || len(dirtyVendor) > 0 {
		item.variants.Store(nil)
		item.menu.layoutCacheValid = false
	}
	return dirtyMask, dirtyVendor, err
}

func (item *MenuItem) buildUpdatedMap(dirtyMask uint16, dirtyVendor []string) map[string]dbus.Variant {
	n := bits.OnesCount16(dirtyMask) + len(dirtyVendor)
	if n == len(item.props) {
		return item.snapshotVariants()
	}
	updated := make(map[string]dbus.Variant, n)
	if dirtyMask != 0 {
		if dirtyMask&menuItemBitType != 0 {
			updated["type"] = dbus.MakeVariantWithSignature(item.typ, sigString)
		}
		if dirtyMask&menuItemBitLabel != 0 {
			updated["label"] = dbus.MakeVariantWithSignature(item.label, sigString)
		}
		if dirtyMask&menuItemBitEnabled != 0 {
			updated["enabled"] = dbus.MakeVariantWithSignature(item.enabled, sigBool)
		}
		if dirtyMask&menuItemBitVisible != 0 {
			updated["visible"] = dbus.MakeVariantWithSignature(item.visible, sigBool)
		}
		if dirtyMask&menuItemBitIconName != 0 {
			updated["icon-name"] = dbus.MakeVariantWithSignature(item.iconName, sigString)
		}
		if dirtyMask&menuItemBitIconData != 0 {
			updated["icon-data"] = dbus.MakeVariantWithSignature(item.iconData, sigBytes)
		}
		if dirtyMask&menuItemBitShortcut != 0 {
			updated["shortcut"] = dbus.MakeVariantWithSignature(item.shortcut, sigShortcut)
		}
		if dirtyMask&menuItemBitToggleType != 0 {
			updated["toggle-type"] = dbus.MakeVariantWithSignature(item.toggleType, sigString)
		}
		if dirtyMask&menuItemBitToggleState != 0 {
			updated["toggle-state"] = dbus.MakeVariantWithSignature(item.toggleState, sigInt32)
		}
	}
	for _, name := range dirtyVendor {
		updated[name] = dbus.MakeVariant(item.props[name])
	}
	return updated
}

func (item *MenuItem) emitPropertiesUpdated(dirtyMask uint16, dirtyVendor []string) error {
	if dirtyMask == 0 && len(dirtyVendor) == 0 {
		return nil
	}

	item.menu.dirty.Add(item.parent)
	rows := [1]menuUpdatedProps{{
		ID:    item.id,
		Props: item.buildUpdatedMap(dirtyMask, dirtyVendor),
	}}
	return item.menu.emitUpdatedRows(rows[:])
}

func (item *MenuItem) emitChildrenDisplayUpdated() error {
	item.menu.dirty.Add(item.parent)
	rows := [1]menuUpdatedProps{{
		ID:    item.id,
		Props: item.childrenDisplayProps(),
	}}
	return item.menu.emitUpdatedRows(rows[:])
}

// RequestActivation sends a request to the environment that item be
// activated. What exactly this means is dependent on the environment
// and situation.
// It does nothing for an item that has been removed.
func (item *MenuItem) RequestActivation(timestamp uint32) error {
	item.menu.m.RLock()
	defer item.menu.m.RUnlock()

	if _, ok := item.menu.nodes[item.id]; !ok {
		return nil
	}
	return item.menu.item.conn.Emit(
		menuPath,
		"com.canonical.dbusmenu.ItemActivationRequested",
		item.id,
		timestamp,
	)
}

// Type returns the current value of the item's "type" property,
func (item *MenuItem) Type() MenuType {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.typ
}

// Label returns the current value of the item's "label" property.
// This is the text that should be displayed by the environment for
// the item in the menu.
func (item *MenuItem) Label() string {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.label
}

// Enabled returns the current value of the item's "enabled" property.
func (item *MenuItem) Enabled() bool {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.enabled
}

// Visible returns the current value of the item's "visible" property.
func (item *MenuItem) Visible() bool {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.visible
}

// IconName returns the current value of the item's "icon-name"
// property. This is one of two properties that determine what icon
// should be displayed in the menu by the environment, the other being
// "icon-data".
func (item *MenuItem) IconName() string {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.iconName
}

// IconData returns the current value of the item's "icon-data"
// property. This is one of two properties that determine what icon
// should be displayed in the menu by the environment, the other being
// "icon-name".
func (item *MenuItem) IconData() (image.Image, error) {
	item.m.RLock()
	defer item.m.RUnlock()

	if item.iconData == nil {
		return nil, nil
	}
	return png.Decode(bytes.NewReader(item.iconData))
}

// Shortcut returns the current value of the item's "shortcut"
// property. This is used by the environment to determine keyboard
// shortcuts and is of the form
//
//	[][]string{
//		[]string{"Control", "Alt", "e"},
//	}
func (item *MenuItem) Shortcut() [][]string {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.shortcut
}

// ToggleType returns the current value of the item's "toggle-type"
// property.
func (item *MenuItem) ToggleType() MenuToggleType {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.toggleType
}

// ToggleState returns the current value of the item's "toggle-state"
// property.
func (item *MenuItem) ToggleState() MenuToggleState {
	item.m.RLock()
	defer item.m.RUnlock()

	return item.toggleState
}

// VendorProp returns the current value of the vendor-specific custom
// property with the given vendor and property name. It returns false
// as its second return if no such property exists.
func (item *MenuItem) VendorProp(vendor, prop string) (any, bool) {
	item.m.RLock()
	defer item.m.RUnlock()

	if !item.hasVendorProps {
		return nil, false
	}
	v, ok := item.props[vendorPropName(vendor, prop)]
	return v, ok
}

// SetProps sets all of the given properties on the item.
func (item *MenuItem) SetProps(props ...MenuItemProp) error {
	defer item.menu.lock()()
	defer item.lock()()

	parent := item.getParent()
	if parent == nil {
		return fmt.Errorf("menu item %d has no parent", item.id)
	}

	dirtyMask, dirtyVendor, err := item.applyProps(props)
	err = joinErr(err, item.emitPropertiesUpdated(dirtyMask, dirtyVendor))

	return err
}

// MenuType is the possible values of the type of a menu item.
type MenuType string

const (
	Standard  MenuType = "standard"
	Separator MenuType = "separator"
)

// MenuToggleType is the types of togglability that a menu item can
// have.
type MenuToggleType string

const (
	NonToggleable MenuToggleType = ""
	Checkmark     MenuToggleType = "checkmark"
	Radio         MenuToggleType = "radio"
)

// MenuToggleState is the two main states that a togglable menu item can be in. All values other than [On] and [Off] are considered to be indeterminate.
type MenuToggleState int

const (
	Off MenuToggleState = 0
	On  MenuToggleState = 1
)

// Indeterminate returns true if state represents an indeterminate state other than [On] and [Off].
func (state MenuToggleState) Indeterminate() bool {
	return state != Off && state != On
}

type MenuItemProp func(*menuItemProps)

type menuItemProps struct {
	*MenuItem
	dirtyMask   uint16
	dirtyVendor []string
	errs        error
}

func (item *menuItemProps) markVendor(name string) {
	if !slices.Contains(item.dirtyVendor, name) {
		item.dirtyVendor = append(item.dirtyVendor, name)
	}
}

func (item *menuItemProps) catch(err error) {
	item.errs = joinErr(item.errs, err)
}

var (
	menuItemTypeStandard  MenuItemProp = func(item *menuItemProps) { item.setType(Standard) }
	menuItemTypeSeparator MenuItemProp = func(item *menuItemProps) { item.setType(Separator) }

	menuItemEnabledTrue  MenuItemProp = func(item *menuItemProps) { item.setEnabled(true) }
	menuItemEnabledFalse MenuItemProp = func(item *menuItemProps) { item.setEnabled(false) }

	menuItemVisibleTrue  MenuItemProp = func(item *menuItemProps) { item.setVisible(true) }
	menuItemVisibleFalse MenuItemProp = func(item *menuItemProps) { item.setVisible(false) }

	menuItemToggleNone      MenuItemProp = func(item *menuItemProps) { item.setToggleType(NonToggleable) }
	menuItemToggleCheckmark MenuItemProp = func(item *menuItemProps) { item.setToggleType(Checkmark) }
	menuItemToggleRadio     MenuItemProp = func(item *menuItemProps) { item.setToggleType(Radio) }

	menuItemStateOff MenuItemProp = func(item *menuItemProps) { item.setToggleState(Off) }
	menuItemStateOn  MenuItemProp = func(item *menuItemProps) { item.setToggleState(On) }
)

func (item *menuItemProps) setType(t MenuType) {
	if item.typ == t {
		return
	}
	item.typ = t
	item.props["type"] = t
	item.dirtyMask |= menuItemBitType
}

func (item *menuItemProps) setEnabled(enabled bool) {
	if item.enabled == enabled {
		return
	}
	item.enabled = enabled
	item.props["enabled"] = enabled
	item.dirtyMask |= menuItemBitEnabled
}

func (item *menuItemProps) setVisible(visible bool) {
	if item.visible == visible {
		return
	}
	item.visible = visible
	item.props["visible"] = visible
	item.dirtyMask |= menuItemBitVisible
}

func (item *menuItemProps) setToggleType(t MenuToggleType) {
	if item.toggleType == t {
		return
	}
	item.toggleType = t
	item.props["toggle-type"] = t
	item.dirtyMask |= menuItemBitToggleType
}

func (item *menuItemProps) setToggleState(state MenuToggleState) {
	if item.toggleState == state {
		return
	}
	item.toggleState = state
	item.props["toggle-state"] = state
	item.dirtyMask |= menuItemBitToggleState
}

// MenuItemType sets a MenuItem's "type" property. See
// [MenuItem.Type].
func MenuItemType(t MenuType) MenuItemProp {
	switch t {
	case Standard:
		return menuItemTypeStandard
	case Separator:
		return menuItemTypeSeparator
	default:
		return func(item *menuItemProps) {
			item.setType(t)
		}
	}
}

// MenuItemLabel sets a MenuItem's "label" property. See
// [MenuItem.Label].
func MenuItemLabel(label string) MenuItemProp {
	return func(item *menuItemProps) {
		if item.label == label {
			return
		}
		item.label = label
		item.props["label"] = label
		item.dirtyMask |= menuItemBitLabel
	}
}

// MenuItemEnabled sets a MenuItem's "enabled" property. See
// [MenuItem.Enabled].
func MenuItemEnabled(enabled bool) MenuItemProp {
	if enabled {
		return menuItemEnabledTrue
	}
	return menuItemEnabledFalse
}

// MenuItemVisible sets a MenuItem's "visible" property. See
// [MenuItem.Visible].
func MenuItemVisible(visible bool) MenuItemProp {
	if visible {
		return menuItemVisibleTrue
	}
	return menuItemVisibleFalse
}

// MenuItemIconName sets a MenuItem's "icon-name" property. See
// [MenuItem.IconName].
func MenuItemIconName(name string) MenuItemProp {
	return func(item *menuItemProps) {
		if item.iconName == name {
			return
		}
		item.iconName = name
		item.props["icon-name"] = name
		item.dirtyMask |= menuItemBitIconName
	}
}

// MenuItemIconData sets a MenuItem's "icon-data" property. See
// [MenuItem.IconData].
func MenuItemIconData(img image.Image) MenuItemProp {
	return func(item *menuItemProps) {
		var buf bytes.Buffer
		b := img.Bounds()
		if n := b.Dx()*b.Dy()/2 + 64; n > 64 {
			buf.Grow(n)
		}
		err := menuIconPNGEncoder.Encode(&buf, img)
		if err != nil {
			item.catch(err)
			return
		}

		next := buf.Bytes()
		if bytes.Equal(item.iconData, next) {
			return
		}
		item.iconData = next
		item.props["icon-data"] = next
		item.dirtyMask |= menuItemBitIconData
	}
}

// MenuItemShortcut sets a MenuItem's "shortcut" property. See
// [MenuItem.Shortcut].
func MenuItemShortcut(shortcut [][]string) MenuItemProp {
	return func(item *menuItemProps) {
		if slices.EqualFunc(item.shortcut, shortcut, slices.Equal) && (item.shortcut == nil) == (shortcut == nil) {
			return
		}
		item.shortcut = shortcut
		item.props["shortcut"] = shortcut
		item.dirtyMask |= menuItemBitShortcut
	}
}

// MenuItemToggleType sets a MenuItem's "toggle-type" property. See
// [MenuItem.ToggleType].
func MenuItemToggleType(t MenuToggleType) MenuItemProp {
	switch t {
	case NonToggleable:
		return menuItemToggleNone
	case Checkmark:
		return menuItemToggleCheckmark
	case Radio:
		return menuItemToggleRadio
	default:
		return func(item *menuItemProps) {
			item.setToggleType(t)
		}
	}
}

// MenuItemToggleState sets a MenuItem's "toggle-state" property. See
// [MenuItem.ToggleState].
func MenuItemToggleState(state MenuToggleState) MenuItemProp {
	switch state {
	case Off:
		return menuItemStateOff
	case On:
		return menuItemStateOn
	default:
		return func(item *menuItemProps) {
			item.setToggleState(state)
		}
	}
}

// MenuItemVendorProp sets a vendor-specific custom property with the
// given vendor and property name. See [MenuItem.VendorProp].
func MenuItemVendorProp(vendor, prop string, value any) MenuItemProp {
	return func(item *menuItemProps) {
		name := vendorPropName(vendor, prop)
		if cur, ok := item.props[name]; ok {
			if reflect.DeepEqual(cur, value) {
				return
			}
		}
		item.hasVendorProps = true
		item.props[name] = value
		item.markVendor(name)
	}
}

// MenuItemHandler sets the event handler for a MenuItem.
func MenuItemHandler(handler MenuEventHandler) MenuItemProp {
	return func(item *menuItemProps) {
		item.handler = handler
	}
}

func vendorPropName(vendor, prop string) string {
	return "x-" + vendor + "-" + prop
}

var errCycleMove = errors.New("cannot move menu item under itself or a descendant")

// isAncestor reports whether ancestor is node or sits above node in
// the menu tree. The caller must hold the menu lock.
func isAncestor(ancestor *MenuItem, node menuNode) bool {
	for n := node; n != nil && n != ancestor.menu; {
		item, ok := n.(*MenuItem)
		if !ok {
			return false
		}
		if item == ancestor {
			return true
		}
		n = item.getParent()
	}
	return false
}

// getParent returns the parent of item, or nil if item has been
// removed. The caller must hold the menu's lock.
func (item *MenuItem) getParent() menuNode {
	if _, ok := item.menu.nodes[item.id]; !ok {
		return nil
	}
	if item.parent == 0 {
		return item.menu
	}

	p, ok := item.menu.nodes[item.parent]
	if !ok {
		return nil
	}
	return p
}

func (item *MenuItem) lock() func() {
	item.m.Lock()
	return func() { item.m.Unlock() }
}

func (item *MenuItem) getID() int {
	return item.id
}

func (item *MenuItem) getChildren() []int {
	return item.children
}

// setChildren updates the item's children list. If this causes the
// item's "children-display" property to change (e.g. by adding the
// first child or removing the last), it returns true so that the
// caller can emit a PropertiesUpdated signal for it.
func (item *MenuItem) setChildren(c []int) bool {
	item.children = c
	item.menu.layoutCacheValid = false

	var want string
	if len(item.children) > 0 {
		want = "submenu"
	}

	if item.childrenDisplay == want {
		return false
	}
	item.childrenDisplay = want
	item.props["children-display"] = want
	item.variants.Store(nil)
	return true
}

package tray

import (
	"fmt"
	"sync"

	"deedles.dev/tray/internal/set"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	menuPath  dbus.ObjectPath = "/StatusNotifierMenu"
	menuInter string          = "com.canonical.dbusmenu"
)

// Menu is the menu for a StatusNotifierItem as specififed by the
// dbusmenu interface. An instance of it is available via [Item.Menu].
type Menu struct {
	item  *Item
	props *menuPropsStore

	m                sync.RWMutex
	id               int
	nodes            map[int]*MenuItem
	children         []int
	revision         uint32
	dirty            set.Set[int]
	handler          MenuEventHandler
	layoutCache      menuLayout
	layoutCacheValid bool
	propBuf          menuItemProps
}

func (item *Item) createMenu() error {
	item.menu = &Menu{
		item:  item,
		nodes: make(map[int]*MenuItem),
		dirty: make(set.Set[int]),
	}
	err := item.menu.export()
	if err != nil {
		return fmt.Errorf("export dbusmenu: %w", err)
	}
	return nil
}

func (menu *Menu) export() error {
	err := menu.item.conn.Export((*dbusmenu)(menu), menuPath, menuInter)
	if err != nil {
		return fmt.Errorf("export methods: %w", err)
	}

	err = menu.exportProps()
	if err != nil {
		return fmt.Errorf("export properties: %w", err)
	}

	err = menu.exportIntrospect()
	if err != nil {
		return fmt.Errorf("export introspection data: %w", err)
	}

	return nil
}

func (menu *Menu) exportProps() error {
	p := newMenuPropsStore(menu.item.conn)
	if err := menu.item.conn.Export(p, menuPath, "org.freedesktop.DBus.Properties"); err != nil {
		return err
	}
	menu.props = p
	return nil
}

func (menu *Menu) exportIntrospect() error {
	node := introspect.Node{
		Name: string(menuPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       menuInter,
				Methods:    introspect.Methods((*dbusmenu)(menu)),
				Properties: menu.props.Introspection(menuInter),
				Signals: []introspect.Signal{
					{Name: "ItemsPropertiesUpdated", Args: []introspect.Arg{
						{Name: "updatedProps", Type: "a(ia{sv})", Direction: "out"},
						{Name: "removedProps", Type: "a(ias)", Direction: "out"},
					}},
					{Name: "LayoutUpdated", Args: []introspect.Arg{
						{Name: "revision", Type: "u", Direction: "out"},
						{Name: "parent", Type: "i", Direction: "out"},
					}},
					{Name: "ItemActivationRequested", Args: []introspect.Arg{
						{Name: "id", Type: "i", Direction: "out"},
						{Name: "timestamp", Type: "u", Direction: "out"},
					}},
				},
			},
		},
	}

	return menu.item.conn.Export(introspect.NewIntrospectable(&node), menuPath, "org.freedesktop.DBus.Introspectable")
}

func (menu *Menu) updateLayout(nodes ...menuNode) error {
	if len(nodes) == 0 {
		// If this happens, it's extremely likely to be a bug.
		panic("no nodes given")
	}

	menu.revision++
	menu.layoutCacheValid = false

	var errs error
	for _, node := range nodes {
		id := node.getID()
		err := menu.item.conn.Emit(menuPath, "com.canonical.dbusmenu.LayoutUpdated", menu.revision, id)
		errs = joinErr(errs, err)
		menu.dirty.Add(id)
	}

	return errs
}

// TextDirection returns the current value of the menu's TextDirection
// property.
func (menu *Menu) TextDirection() TextDirection {
	return menu.props.state.Load().textDirection
}

// Status returns the current value of the menu's Status property.
func (menu *Menu) Status() MenuStatus {
	return menu.props.state.Load().status
}

// IconThemePath returns the current value of the menu's IconThemePath
// property.
func (menu *Menu) IconThemePath() []string {
	return menu.props.state.Load().iconThemePath
}

var (
	itemMenuTextDirLTR  ItemProp = func(item *itemProps) { item.menuState.textDirection = LeftToRight; item.menuMask |= menuPropTextDirection }
	itemMenuTextDirRTL  ItemProp = func(item *itemProps) { item.menuState.textDirection = RightToLeft; item.menuMask |= menuPropTextDirection }
	itemMenuStatusNorm  ItemProp = func(item *itemProps) { item.menuState.status = Normal; item.menuMask |= menuPropStatus }
	itemMenuStatusNotic ItemProp = func(item *itemProps) { item.menuState.status = Notice; item.menuMask |= menuPropStatus }
)

// ItemMenuTextDirection sets the item's associated menu's
// TextDirection property.
func ItemMenuTextDirection(direction TextDirection) ItemProp {
	switch direction {
	case LeftToRight:
		return itemMenuTextDirLTR
	case RightToLeft:
		return itemMenuTextDirRTL
	default:
		return func(item *itemProps) {
			item.menuState.textDirection = direction
			item.menuMask |= menuPropTextDirection
		}
	}
}

// ItemMenuStatus sets the item's associated menu's Status property.
func ItemMenuStatus(status MenuStatus) ItemProp {
	switch status {
	case Normal:
		return itemMenuStatusNorm
	case Notice:
		return itemMenuStatusNotic
	default:
		return func(item *itemProps) {
			item.menuState.status = status
			item.menuMask |= menuPropStatus
		}
	}
}

// ItemMenuIconThemePath sets the item's associated menu's
// IconThemePath property.
func ItemMenuIconThemePath(path []string) ItemProp {
	return func(item *itemProps) {
		item.menuState.iconThemePath = path
		item.menuMask |= menuPropIconThemePath
	}
}

// ItemMenuHandler sets the MenuEventHandler that is called when the
// menu receives incoming events. Generally speaking, clients will
// probably want to set handlers on [MenuItem], not on the Menu
// itself.
func ItemMenuHandler(handler MenuEventHandler) ItemProp {
	return func(item *itemProps) {
		defer item.menu.lock()()

		item.menu.handler = handler
	}
}

type menuNode interface {
	lock() func()
	getID() int
	getChildren() []int
	// setChildren updates the node's children list and reports whether
	// the node's "children-display" property changed as a result, so
	// that callers can emit the appropriate PropertiesUpdated signal.
	setChildren([]int) bool
}

func (menu *Menu) lock() func() {
	menu.m.Lock()
	return func() { menu.m.Unlock() }
}

func (menu *Menu) getID() int {
	return 0
}

func (menu *Menu) getChildren() []int {
	return menu.children
}

func (menu *Menu) setChildren(c []int) bool {
	menu.children = c
	menu.layoutCacheValid = false
	return false
}

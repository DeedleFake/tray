package tray

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

var (
	sigString             = dbus.ParseSignatureMust("s")
	sigBool               = dbus.ParseSignatureMust("b")
	sigInt32              = dbus.ParseSignatureMust("i")
	sigUint32             = dbus.ParseSignatureMust("u")
	sigObjectPath         = dbus.ParseSignatureMust("o")
	sigSignature          = dbus.ParseSignatureMust("g")
	sigBytes              = dbus.ParseSignatureMust("ay")
	sigStringSlice        = dbus.ParseSignatureMust("as")
	sigShortcut           = dbus.ParseSignatureMust("aas")
	sigPixmaps            = dbus.ParseSignatureMust("a(iiay)")
	sigToolTip            = dbus.ParseSignatureMust("(sa(iiay)ss)")
	sigMenuLayout         = dbus.ParseSignatureMust("(ia{sv}av)")
	sigGetLayoutReply     = dbus.ParseSignatureMust("u(ia{sv}av)")
	sigGetGroupPropsReply = dbus.ParseSignatureMust("a(ia{sv})")
	sigVariant            = dbus.ParseSignatureMust("v")
	sigVariantMap         = dbus.ParseSignatureMust("a{sv}")

	emptyVariantMap  = map[string]dbus.Variant{}
	emptyStringSlice = []string{}

	variantMenuPath    = dbus.MakeVariantWithSignature(menuPath, sigObjectPath)
	variantMenuVersion = dbus.MakeVariantWithSignature(int32(3), sigInt32)
)

const (
	itemPropCategory uint16 = 1 << iota
	itemPropID
	itemPropTitle
	itemPropStatus
	itemPropWindowID
	itemPropIconName
	itemPropIconPixmap
	itemPropIconAccessibleDesc
	itemPropOverlayIconName
	itemPropOverlayIconPixmap
	itemPropAttentionIconName
	itemPropAttentionIconPixmap
	itemPropAttentionMovieName
	itemPropToolTip
	itemPropItemIsMenu

	itemPropInvalidateMask = itemPropIconPixmap | itemPropOverlayIconPixmap | itemPropAttentionIconPixmap | itemPropToolTip
	itemPropScalarMask     = ^itemPropInvalidateMask
)

const (
	itemSigNewTitle uint8 = iota
	itemSigNewIcon
	itemSigNewAttentionIcon
	itemSigNewOverlayIcon
	itemSigNewToolTip
	itemSigNewStatus
)

var itemSignalNames = [6][2]string{
	itemSigNewTitle:         {itemInter + ".NewTitle", itemInter2 + ".NewTitle"},
	itemSigNewIcon:          {itemInter + ".NewIcon", itemInter2 + ".NewIcon"},
	itemSigNewAttentionIcon: {itemInter + ".NewAttentionIcon", itemInter2 + ".NewAttentionIcon"},
	itemSigNewOverlayIcon:   {itemInter + ".NewOverlayIcon", itemInter2 + ".NewOverlayIcon"},
	itemSigNewToolTip:       {itemInter + ".NewToolTip", itemInter2 + ".NewToolTip"},
	itemSigNewStatus:        {itemInter + ".NewStatus", itemInter2 + ".NewStatus"},
}

func makeIntrospectProp(name, typ string, emit prop.EmitType) introspect.Property {
	return introspect.Property{
		Name:   name,
		Type:   typ,
		Access: "read",
		Annotations: []introspect.Annotation{
			{
				Name:  "org.freedesktop.DBus.Property.EmitsChangedSignal",
				Value: emit.String(),
			},
		},
	}
}

var (
	itemPropsIntrospect = []introspect.Property{
		makeIntrospectProp("Category", "s", prop.EmitTrue),
		makeIntrospectProp("Id", "s", prop.EmitTrue),
		makeIntrospectProp("Title", "s", prop.EmitTrue),
		makeIntrospectProp("Status", "s", prop.EmitTrue),
		makeIntrospectProp("WindowId", "u", prop.EmitTrue),
		makeIntrospectProp("IconName", "s", prop.EmitTrue),
		makeIntrospectProp("IconPixmap", "a(iiay)", prop.EmitInvalidates),
		makeIntrospectProp("IconAccessibleDesc", "s", prop.EmitTrue),
		makeIntrospectProp("OverlayIconName", "s", prop.EmitTrue),
		makeIntrospectProp("OverlayIconPixmap", "a(iiay)", prop.EmitInvalidates),
		makeIntrospectProp("AttentionIconName", "s", prop.EmitTrue),
		makeIntrospectProp("AttentionIconPixmap", "a(iiay)", prop.EmitInvalidates),
		makeIntrospectProp("AttentionMovieName", "s", prop.EmitTrue),
		makeIntrospectProp("ToolTip", "(sa(iiay)ss)", prop.EmitInvalidates),
		makeIntrospectProp("ItemIsMenu", "b", prop.EmitTrue),
		makeIntrospectProp("Menu", "o", prop.EmitConst),
	}

	menuPropsIntrospect = []introspect.Property{
		makeIntrospectProp("Version", "i", prop.EmitConst),
		makeIntrospectProp("TextDirection", "s", prop.EmitTrue),
		makeIntrospectProp("Status", "s", prop.EmitTrue),
		makeIntrospectProp("IconThemePath", "as", prop.EmitTrue),
	}
)

type itemState struct {
	category            Category
	id                  string
	title               string
	status              Status
	windowID            uint32
	iconName            string
	iconPixmap          []Pixmap
	iconAccessibleDesc  string
	overlayIconName     string
	overlayIconPixmap   []Pixmap
	attentionIconName   string
	attentionIconPixmap []Pixmap
	attentionMovieName  string
	toolTip             tooltip
	itemIsMenu          bool

	allCache atomic.Pointer[map[string]dbus.Variant]
}

func defaultItemState() *itemState {
	return &itemState{
		category: ApplicationStatus,
		status:   Active,
	}
}

func (s *itemState) get(name string) (dbus.Variant, bool) {
	switch name {
	case "Category":
		return dbus.MakeVariantWithSignature(s.category, sigString), true
	case "Id":
		return dbus.MakeVariantWithSignature(s.id, sigString), true
	case "Title":
		return dbus.MakeVariantWithSignature(s.title, sigString), true
	case "Status":
		return dbus.MakeVariantWithSignature(s.status, sigString), true
	case "WindowId":
		return dbus.MakeVariantWithSignature(s.windowID, sigUint32), true
	case "IconName":
		return dbus.MakeVariantWithSignature(s.iconName, sigString), true
	case "IconPixmap":
		return dbus.MakeVariantWithSignature(s.iconPixmap, sigPixmaps), true
	case "IconAccessibleDesc":
		return dbus.MakeVariantWithSignature(s.iconAccessibleDesc, sigString), true
	case "OverlayIconName":
		return dbus.MakeVariantWithSignature(s.overlayIconName, sigString), true
	case "OverlayIconPixmap":
		return dbus.MakeVariantWithSignature(s.overlayIconPixmap, sigPixmaps), true
	case "AttentionIconName":
		return dbus.MakeVariantWithSignature(s.attentionIconName, sigString), true
	case "AttentionIconPixmap":
		return dbus.MakeVariantWithSignature(s.attentionIconPixmap, sigPixmaps), true
	case "AttentionMovieName":
		return dbus.MakeVariantWithSignature(s.attentionMovieName, sigString), true
	case "ToolTip":
		return dbus.MakeVariantWithSignature(s.toolTip, sigToolTip), true
	case "ItemIsMenu":
		return dbus.MakeVariantWithSignature(s.itemIsMenu, sigBool), true
	case "Menu":
		return variantMenuPath, true
	default:
		return dbus.Variant{}, false
	}
}

func (s *itemState) all() map[string]dbus.Variant {
	if cached := s.allCache.Load(); cached != nil {
		return *cached
	}
	m := map[string]dbus.Variant{
		"Category":            dbus.MakeVariantWithSignature(s.category, sigString),
		"Id":                  dbus.MakeVariantWithSignature(s.id, sigString),
		"Title":               dbus.MakeVariantWithSignature(s.title, sigString),
		"Status":              dbus.MakeVariantWithSignature(s.status, sigString),
		"WindowId":            dbus.MakeVariantWithSignature(s.windowID, sigUint32),
		"IconName":            dbus.MakeVariantWithSignature(s.iconName, sigString),
		"IconPixmap":          dbus.MakeVariantWithSignature(s.iconPixmap, sigPixmaps),
		"IconAccessibleDesc":  dbus.MakeVariantWithSignature(s.iconAccessibleDesc, sigString),
		"OverlayIconName":     dbus.MakeVariantWithSignature(s.overlayIconName, sigString),
		"OverlayIconPixmap":   dbus.MakeVariantWithSignature(s.overlayIconPixmap, sigPixmaps),
		"AttentionIconName":   dbus.MakeVariantWithSignature(s.attentionIconName, sigString),
		"AttentionIconPixmap": dbus.MakeVariantWithSignature(s.attentionIconPixmap, sigPixmaps),
		"AttentionMovieName":  dbus.MakeVariantWithSignature(s.attentionMovieName, sigString),
		"ToolTip":             dbus.MakeVariantWithSignature(s.toolTip, sigToolTip),
		"ItemIsMenu":          dbus.MakeVariantWithSignature(s.itemIsMenu, sigBool),
		"Menu":                variantMenuPath,
	}
	s.allCache.Store(&m)
	return m
}

type itemPropsStore struct {
	conn  *dbus.Conn
	mu    sync.RWMutex
	state atomic.Pointer[itemState]
}

func newItemPropsStore(conn *dbus.Conn) *itemPropsStore {
	p := &itemPropsStore{conn: conn}
	p.state.Store(defaultItemState())
	return p
}

func (p *itemPropsStore) Get(call dbus.Message, iface, property string) (dbus.Variant, *dbus.Error) {
	if iface != itemInter && iface != itemInter2 {
		return dbus.Variant{}, prop.ErrIfaceNotFound
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	s := p.state.Load()
	if cached := s.allCache.Load(); cached != nil {
		v, ok := (*cached)[property]
		if !ok {
			return dbus.Variant{}, prop.ErrPropNotFound
		}
		return reply(p.conn, call, hdrSigVariant, v)
	}
	v, ok := s.get(property)
	if !ok {
		return dbus.Variant{}, prop.ErrPropNotFound
	}
	return reply(p.conn, call, hdrSigVariant, v)
}

func (p *itemPropsStore) GetAll(call dbus.Message, iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != itemInter && iface != itemInter2 {
		return nil, prop.ErrIfaceNotFound
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	return reply(p.conn, call, hdrSigVariantMap, p.state.Load().all())
}

func (p *itemPropsStore) Set(iface, property string, _ dbus.Variant) *dbus.Error {
	if iface != itemInter && iface != itemInter2 {
		return prop.ErrIfaceNotFound
	}
	if _, ok := p.state.Load().get(property); !ok {
		return prop.ErrPropNotFound
	}
	return prop.ErrReadOnly
}

func (p *itemPropsStore) Introspection(iface string) []introspect.Property {
	if iface != itemInter && iface != itemInter2 {
		return nil
	}
	return itemPropsIntrospect
}

func (p *itemPropsStore) commit(mask uint16, next *itemState) error {
	// Emit under mu too, or concurrent commits can send their signals in
	// the opposite order from their stores.
	p.mu.Lock()
	defer p.mu.Unlock()

	cur := p.state.Load()
	merged := &itemState{
		category:            cur.category,
		id:                  cur.id,
		title:               cur.title,
		status:              cur.status,
		windowID:            cur.windowID,
		iconName:            cur.iconName,
		iconPixmap:          cur.iconPixmap,
		iconAccessibleDesc:  cur.iconAccessibleDesc,
		overlayIconName:     cur.overlayIconName,
		overlayIconPixmap:   cur.overlayIconPixmap,
		attentionIconName:   cur.attentionIconName,
		attentionIconPixmap: cur.attentionIconPixmap,
		attentionMovieName:  cur.attentionMovieName,
		toolTip:             cur.toolTip,
		itemIsMenu:          cur.itemIsMenu,
	}
	if mask&itemPropCategory != 0 {
		merged.category = next.category
	}
	if mask&itemPropID != 0 {
		merged.id = next.id
	}
	if mask&itemPropTitle != 0 {
		merged.title = next.title
	}
	if mask&itemPropStatus != 0 {
		merged.status = next.status
	}
	if mask&itemPropWindowID != 0 {
		merged.windowID = next.windowID
	}
	if mask&itemPropIconName != 0 {
		merged.iconName = next.iconName
	}
	if mask&itemPropIconPixmap != 0 {
		merged.iconPixmap = next.iconPixmap
	}
	if mask&itemPropIconAccessibleDesc != 0 {
		merged.iconAccessibleDesc = next.iconAccessibleDesc
	}
	if mask&itemPropOverlayIconName != 0 {
		merged.overlayIconName = next.overlayIconName
	}
	if mask&itemPropOverlayIconPixmap != 0 {
		merged.overlayIconPixmap = next.overlayIconPixmap
	}
	if mask&itemPropAttentionIconName != 0 {
		merged.attentionIconName = next.attentionIconName
	}
	if mask&itemPropAttentionIconPixmap != 0 {
		merged.attentionIconPixmap = next.attentionIconPixmap
	}
	if mask&itemPropAttentionMovieName != 0 {
		merged.attentionMovieName = next.attentionMovieName
	}
	if mask&itemPropToolTip != 0 {
		merged.toolTip = next.toolTip
	}
	if mask&itemPropItemIsMenu != 0 {
		merged.itemIsMenu = next.itemIsMenu
	}
	p.state.Store(merged)

	changed := emptyVariantMap
	if mask&itemPropScalarMask != 0 {
		changed = make(map[string]dbus.Variant, 4)
		if mask&itemPropCategory != 0 {
			changed["Category"] = dbus.MakeVariantWithSignature(merged.category, sigString)
		}
		if mask&itemPropID != 0 {
			changed["Id"] = dbus.MakeVariantWithSignature(merged.id, sigString)
		}
		if mask&itemPropTitle != 0 {
			changed["Title"] = dbus.MakeVariantWithSignature(merged.title, sigString)
		}
		if mask&itemPropStatus != 0 {
			changed["Status"] = dbus.MakeVariantWithSignature(merged.status, sigString)
		}
		if mask&itemPropWindowID != 0 {
			changed["WindowId"] = dbus.MakeVariantWithSignature(merged.windowID, sigUint32)
		}
		if mask&itemPropIconName != 0 {
			changed["IconName"] = dbus.MakeVariantWithSignature(merged.iconName, sigString)
		}
		if mask&itemPropIconAccessibleDesc != 0 {
			changed["IconAccessibleDesc"] = dbus.MakeVariantWithSignature(merged.iconAccessibleDesc, sigString)
		}
		if mask&itemPropOverlayIconName != 0 {
			changed["OverlayIconName"] = dbus.MakeVariantWithSignature(merged.overlayIconName, sigString)
		}
		if mask&itemPropAttentionIconName != 0 {
			changed["AttentionIconName"] = dbus.MakeVariantWithSignature(merged.attentionIconName, sigString)
		}
		if mask&itemPropAttentionMovieName != 0 {
			changed["AttentionMovieName"] = dbus.MakeVariantWithSignature(merged.attentionMovieName, sigString)
		}
		if mask&itemPropItemIsMenu != 0 {
			changed["ItemIsMenu"] = dbus.MakeVariantWithSignature(merged.itemIsMenu, sigBool)
		}
	}

	var invBuf [4]string
	invalidated := invBuf[:0]
	if mask&itemPropInvalidateMask != 0 {
		if mask&itemPropIconPixmap != 0 {
			invalidated = append(invalidated, "IconPixmap")
		}
		if mask&itemPropOverlayIconPixmap != 0 {
			invalidated = append(invalidated, "OverlayIconPixmap")
		}
		if mask&itemPropAttentionIconPixmap != 0 {
			invalidated = append(invalidated, "AttentionIconPixmap")
		}
		if mask&itemPropToolTip != 0 {
			invalidated = append(invalidated, "ToolTip")
		}
	} else {
		invalidated = emptyStringSlice
	}

	err0 := p.conn.Emit(itemPath, "org.freedesktop.DBus.Properties.PropertiesChanged", itemInter, changed, invalidated)
	err1 := p.conn.Emit(itemPath, "org.freedesktop.DBus.Properties.PropertiesChanged", itemInter2, changed, invalidated)
	return joinErr(err0, err1)
}

const (
	menuPropTextDirection uint8 = 1 << iota
	menuPropStatus
	menuPropIconThemePath
)

type menuState struct {
	textDirection TextDirection
	status        MenuStatus
	iconThemePath []string

	allCache atomic.Pointer[map[string]dbus.Variant]
}

func defaultMenuState() *menuState {
	return &menuState{
		textDirection: LeftToRight,
		status:        Normal,
	}
}

func (s *menuState) get(name string) (dbus.Variant, bool) {
	switch name {
	case "Version":
		return variantMenuVersion, true
	case "TextDirection":
		return dbus.MakeVariantWithSignature(s.textDirection, sigString), true
	case "Status":
		return dbus.MakeVariantWithSignature(s.status, sigString), true
	case "IconThemePath":
		return dbus.MakeVariantWithSignature(s.iconThemePath, sigStringSlice), true
	default:
		return dbus.Variant{}, false
	}
}

func (s *menuState) all() map[string]dbus.Variant {
	if cached := s.allCache.Load(); cached != nil {
		return *cached
	}
	m := map[string]dbus.Variant{
		"Version":       variantMenuVersion,
		"TextDirection": dbus.MakeVariantWithSignature(s.textDirection, sigString),
		"Status":        dbus.MakeVariantWithSignature(s.status, sigString),
		"IconThemePath": dbus.MakeVariantWithSignature(s.iconThemePath, sigStringSlice),
	}
	s.allCache.Store(&m)
	return m
}

type menuPropsStore struct {
	conn  *dbus.Conn
	mu    sync.RWMutex
	state atomic.Pointer[menuState]
}

func newMenuPropsStore(conn *dbus.Conn) *menuPropsStore {
	p := &menuPropsStore{conn: conn}
	p.state.Store(defaultMenuState())
	return p
}

func (p *menuPropsStore) Get(call dbus.Message, iface, property string) (dbus.Variant, *dbus.Error) {
	if iface != menuInter {
		return dbus.Variant{}, prop.ErrIfaceNotFound
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	s := p.state.Load()
	if cached := s.allCache.Load(); cached != nil {
		v, ok := (*cached)[property]
		if !ok {
			return dbus.Variant{}, prop.ErrPropNotFound
		}
		return reply(p.conn, call, hdrSigVariant, v)
	}
	v, ok := s.get(property)
	if !ok {
		return dbus.Variant{}, prop.ErrPropNotFound
	}
	return reply(p.conn, call, hdrSigVariant, v)
}

func (p *menuPropsStore) GetAll(call dbus.Message, iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != menuInter {
		return nil, prop.ErrIfaceNotFound
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	return reply(p.conn, call, hdrSigVariantMap, p.state.Load().all())
}

func (p *menuPropsStore) Set(iface, property string, _ dbus.Variant) *dbus.Error {
	if iface != menuInter {
		return prop.ErrIfaceNotFound
	}
	if _, ok := p.state.Load().get(property); !ok {
		return prop.ErrPropNotFound
	}
	return prop.ErrReadOnly
}

func (p *menuPropsStore) Introspection(iface string) []introspect.Property {
	if iface != menuInter {
		return nil
	}
	return menuPropsIntrospect
}

func (p *menuPropsStore) commit(mask uint8, next *menuState) error {
	// Emit under mu too, or concurrent commits can send their signals in
	// the opposite order from their stores.
	p.mu.Lock()
	defer p.mu.Unlock()

	cur := p.state.Load()
	merged := &menuState{
		textDirection: cur.textDirection,
		status:        cur.status,
		iconThemePath: cur.iconThemePath,
	}
	if mask&menuPropTextDirection != 0 {
		merged.textDirection = next.textDirection
	}
	if mask&menuPropStatus != 0 {
		merged.status = next.status
	}
	if mask&menuPropIconThemePath != 0 {
		merged.iconThemePath = slices.Clone(next.iconThemePath)
	}
	p.state.Store(merged)

	changed := make(map[string]dbus.Variant, 3)
	if mask&menuPropTextDirection != 0 {
		changed["TextDirection"] = dbus.MakeVariantWithSignature(merged.textDirection, sigString)
	}
	if mask&menuPropStatus != 0 {
		changed["Status"] = dbus.MakeVariantWithSignature(merged.status, sigString)
	}
	if mask&menuPropIconThemePath != 0 {
		changed["IconThemePath"] = dbus.MakeVariantWithSignature(merged.iconThemePath, sigStringSlice)
	}
	return p.conn.Emit(menuPath, "org.freedesktop.DBus.Properties.PropertiesChanged", menuInter, changed, emptyStringSlice)
}

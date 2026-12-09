package tray

import (
	"errors"
	"fmt"
	"image"
	"math/bits"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	itemPath dbus.ObjectPath = "/StatusNotifierItem"
)

const (
	itemInter  = "org.freedesktop.StatusNotifierItem"
	itemInter2 = "org.kde.StatusNotifierItem"
	propsInter = "org.freedesktop.DBus.Properties"
)

var (
	spaces = [...]string{"freedesktop", "kde"}
)

// Item is a single StatusNotifierItem. Each item roughly corresponds
// to a single icon in the system tray.
type Item struct {
	conn    *dbus.Conn
	props   *itemPropsStore
	menu    *Menu
	name    string
	handler atomic.Pointer[Handler]

	watcherSig  chan *dbus.Signal
	watcherDone chan struct{}
	watcherWG   sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

// New creates a new Item configured with the given props. It is
// recommended to at least set the ID and Icon properties, though
// these can be set later if preferred. The icon's behavior without
// them set will likely not be useful, however, if it isn't completely
// broken depending on the desktop environment.
func New(props ...ItemProp) (*Item, error) {
	conn, err := dbus.ConnectSessionBus(dbus.WithIncomingInterceptor(claimReplies))
	if err != nil {
		return nil, fmt.Errorf("connect to session bus: %w", err)
	}

	item := Item{
		conn: conn,
	}
	defer func() {
		if err != nil {
			_ = item.Close()
		}
	}()

	err = item.initProtoData()
	if err != nil {
		return nil, fmt.Errorf("initialize protocol data: %w", err)
	}

	err = item.export(props)
	if err != nil {
		return nil, fmt.Errorf("export StatusNotifierItem: %w", err)
	}

	return &item, nil
}

func (item *Item) initProtoData() error {
	item.name = getName()

	reply, err := item.conn.RequestName(item.name, 0)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		// This error is non-fatal. Using a name with a specific format is
		// essentially just a convention and is not necessary, so if it
		// fails, this just falls back to the connection's unique
		// identifier which is always available.
		if debugEnabled {
			logger.Warn("request name failed", "name", item.name, "reply", reply, "err", err)
		}
		item.name = item.conn.Names()[0]
	}
	if debugEnabled {
		logger.Info("names acquired", "registered", item.name, "available", item.conn.Names())
	}

	return nil
}

func (item *Item) export(props []ItemProp) error {
	err := item.conn.Export((*statusNotifierItem)(item), itemPath, itemInter)
	if err != nil {
		return fmt.Errorf("export methods as %v: %w", itemInter, err)
	}

	err = item.conn.Export((*statusNotifierItem)(item), itemPath, itemInter2)
	if err != nil {
		return fmt.Errorf("export methods as %v: %w", itemInter2, err)
	}

	err = item.exportProps()
	if err != nil {
		return fmt.Errorf("export properties: %w", err)
	}

	err = item.exportIntrospect()
	if err != nil {
		return fmt.Errorf("export introspect data: %w", err)
	}

	err = item.createMenu()
	if err != nil {
		return fmt.Errorf("create menu: %w", err)
	}

	err = item.SetProps(props...)
	if err != nil {
		return fmt.Errorf("set properties: %w", err)
	}

	// Watch before registering, or a watcher that restarts in between
	// drops the item without the NameOwnerChanged ever arriving.
	err = item.watchWatcher()
	if err != nil {
		return fmt.Errorf("watch StatusNotifierWatcher: %w", err)
	}

	return item.registerWithWatchers()
}

func watcherName(space string) string {
	return "org." + space + ".StatusNotifierWatcher"
}

func watcherOwnerMatch(space string) []dbus.MatchOption {
	return []dbus.MatchOption{
		dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, watcherName(space)),
	}
}

func (item *Item) registerWithWatchers() error {
	var errs []error
	for _, space := range spaces {
		watcher := watcherName(space)
		method := watcher + ".RegisterStatusNotifierItem"
		err := dbusCall(item.conn.Object(watcher, "/StatusNotifierWatcher"), method, 0, item.name).Store()
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("register StatusNotifierItem with %v: %w", watcher, err))
	}
	return errors.Join(errs...)
}

func (item *Item) watchWatcher() error {
	ch := make(chan *dbus.Signal, 8)
	item.conn.Signal(ch)
	for _, space := range spaces {
		if err := item.conn.AddMatchSignal(watcherOwnerMatch(space)...); err != nil {
			item.conn.RemoveSignal(ch)
			return fmt.Errorf("watch %v: %w", watcherName(space), err)
		}
	}
	item.watcherSig = ch
	item.watcherDone = make(chan struct{})
	item.watcherWG.Add(1)
	go item.serveWatcherWatch()
	return nil
}

func (item *Item) serveWatcherWatch() {
	defer item.watcherWG.Done()
	for {
		select {
		case <-item.watcherDone:
			return
		case sig, ok := <-item.watcherSig:
			if !ok {
				return
			}
			item.onWatcherNameOwnerChanged(sig)
		}
	}
}

func (item *Item) onWatcherNameOwnerChanged(sig *dbus.Signal) {
	if sig.Name != "org.freedesktop.DBus.NameOwnerChanged" || len(sig.Body) != 3 {
		return
	}
	// A watcher leaving matters too: the item falls back to the other
	// watcher if it is still running.
	name, _ := sig.Body[0].(string)
	for _, space := range spaces {
		if name != watcherName(space) {
			continue
		}
		select {
		case <-item.watcherDone:
			return
		default:
		}
		if err := item.registerWithWatchers(); err != nil && debugEnabled {
			logger.Warn("re-register StatusNotifierItem failed", "name", name, "err", err)
		}
		return
	}
}

func (item *Item) exportProps() error {
	p := newItemPropsStore(item.conn)
	if err := item.conn.Export(p, itemPath, propsInter); err != nil {
		return err
	}
	item.props = p
	return nil
}

func (item *Item) exportIntrospect() error {
	inter := func(name string) introspect.Interface {
		return introspect.Interface{
			Name:       name,
			Methods:    introspect.Methods((*statusNotifierItem)(item)),
			Properties: item.props.Introspection(name),
			Signals: []introspect.Signal{
				{Name: "NewTitle"},
				{Name: "NewIcon"},
				{Name: "NewAttentionIcon"},
				{Name: "NewOverlayIcon"},
				{Name: "NewToolTip"},
				{Name: "NewStatus"},
			},
		}
	}

	node := introspect.Node{
		Name: string(itemPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			inter(itemInter),
			inter(itemInter2),
		},
	}

	return item.conn.Export(introspect.NewIntrospectable(&node), itemPath, "org.freedesktop.DBus.Introspectable")
}

// Close closes the underlying D-Bus connection, removing the item
// from the tray. It is safe to call Close more than once. The
// behavior of any other calls to any methods either on this Item or
// on any associated Menu or MenuItem instances after calling this is
// undefined.
func (item *Item) Close() error {
	item.closeOnce.Do(func() {
		if item.watcherDone != nil {
			close(item.watcherDone)
		}
		if item.conn != nil {
			if item.watcherSig != nil {
				item.conn.RemoveSignal(item.watcherSig)
			}
			item.closeErr = item.conn.Close()
		}
		item.watcherWG.Wait()
	})
	return item.closeErr
}

func (item *Item) emitSignal(names [2]string) error {
	err0 := item.conn.Emit(itemPath, names[0])
	err1 := item.conn.Emit(itemPath, names[1])
	return joinErr(err0, err1)
}

// SetProps sets the given properties for the item, emits any
// necessary signals after setting all of them, and then returns any
// errors that happened. A non-nil error return does not necessarily
// indicate complete failure.
func (item *Item) SetProps(props ...ItemProp) error {
	w := itemProps{Item: item}
	for _, p := range props {
		p(&w)
	}

	var err error
	if w.itemMask != 0 {
		err = joinErr(err, item.props.commit(w.itemMask, &w.itemState))
	}
	if w.menuMask != 0 && item.menu != nil {
		err = joinErr(err, item.menu.props.commit(w.menuMask, &w.menuState))
	}
	for mask := w.dirtySignals; mask != 0; {
		idx := bits.TrailingZeros8(mask)
		mask &^= 1 << idx
		err = joinErr(err, item.emitSignal(itemSignalNames[idx]))
	}
	return err
}

// Category returns the current value of the Category property.
func (item *Item) Category() Category {
	return item.props.state.Load().category
}

// ID returns the current value of the Id property.
func (item *Item) ID() string {
	return item.props.state.Load().id
}

// Title returns the current value of the Title property.
func (item *Item) Title() string {
	return item.props.state.Load().title
}

// Status returns the current value of the Status property.
func (item *Item) Status() Status {
	return item.props.state.Load().status
}

// WindowID returns the current value of the WindowId property.
func (item *Item) WindowID() uint32 {
	return item.props.state.Load().windowID
}

// IconName returns the current value of the IconName property.
func (item *Item) IconName() string {
	return item.props.state.Load().iconName
}

// IconPixmap returns the current value of the IconPixmap property.
func (item *Item) IconPixmap() []image.Image {
	return fromPixmaps(item.props.state.Load().iconPixmap)
}

// IconAccessibleDesc returns the current value of the
// IconAccessibleDesc property.
func (item *Item) IconAccessibleDesc() string {
	return item.props.state.Load().iconAccessibleDesc
}

// OverlayIconName returns the current value of the OverlayIconName
// property.
func (item *Item) OverlayIconName() string {
	return item.props.state.Load().overlayIconName
}

// OverlayIconPixmap returns the current value of the
// OverlayIconPixmap property.
func (item *Item) OverlayIconPixmap() []image.Image {
	return fromPixmaps(item.props.state.Load().overlayIconPixmap)
}

// AttentionIconName returns the current value of the AttentionIconName
// property.
func (item *Item) AttentionIconName() string {
	return item.props.state.Load().attentionIconName
}

// AttentionIconPixmap returns the current value of the
// AttentionIconPixmap property.
func (item *Item) AttentionIconPixmap() []image.Image {
	return fromPixmaps(item.props.state.Load().attentionIconPixmap)
}

// AttentionMovieName returns the current value of the
// AttentionMovieName property.
func (item *Item) AttentionMovieName() string {
	return item.props.state.Load().attentionMovieName
}

// ToolTip returns the current values of the ToolTip property.
func (item *Item) ToolTip() (iconName string, iconPixmap []image.Image, title, description string) {
	tt := item.props.state.Load().toolTip
	return tt.IconName, fromPixmaps(tt.IconPixmap), tt.Title, tt.Description
}

// IsMenu returns the current value of the ItemIsMenu property.
func (item *Item) IsMenu() bool {
	return item.props.state.Load().itemIsMenu
}

// Menu returns the Menu instance associated with the Item.
func (item *Item) Menu() *Menu {
	return item.menu
}

// Handler returns the Handler that is used to handle events triggered
// by the desktop environment.
func (item *Item) Handler() Handler {
	h := item.handler.Load()
	if h == nil {
		return nil
	}
	return *h
}

// Category is the possible values of the Category Item property.
type Category string

const (
	ApplicationStatus Category = "ApplicationStatus"
	Communications    Category = "Communications"
	SystemServices    Category = "SystemServices"
	Hardware          Category = "Hardware"
)

// Status is the possible values of the Status Item property.
type Status string

const (
	Passive        Status = "Passive"
	Active         Status = "Active"
	NeedsAttention Status = "NeedsAttention"
)

// Orientation is the possible directions of a scroll event.
type Orientation string

const (
	Horizontal Orientation = "horizontal"
	Vertical   Orientation = "vertical"
)

type tooltip struct {
	IconName           string
	IconPixmap         []Pixmap
	Title, Description string
}

// ItemProp is a function that modifies the properties of an Item.
type ItemProp func(*itemProps)

type itemProps struct {
	*Item
	itemState    itemState
	itemMask     uint16
	menuState    menuState
	menuMask     uint8
	dirtySignals uint8
}

func (item *itemProps) markSignal(sig uint8) {
	item.dirtySignals |= 1 << sig
}

var (
	itemCategoryAppStatus     ItemProp = func(item *itemProps) { item.itemState.category = ApplicationStatus; item.itemMask |= itemPropCategory }
	itemCategoryComms         ItemProp = func(item *itemProps) { item.itemState.category = Communications; item.itemMask |= itemPropCategory }
	itemCategorySysServices   ItemProp = func(item *itemProps) { item.itemState.category = SystemServices; item.itemMask |= itemPropCategory }
	itemCategoryHardware      ItemProp = func(item *itemProps) { item.itemState.category = Hardware; item.itemMask |= itemPropCategory }
	itemStatusPassive         ItemProp = func(item *itemProps) { item.itemState.status = Passive; item.itemMask |= itemPropStatus; item.markSignal(itemSigNewStatus) }
	itemStatusActive          ItemProp = func(item *itemProps) { item.itemState.status = Active; item.itemMask |= itemPropStatus; item.markSignal(itemSigNewStatus) }
	itemStatusNeedsAttention  ItemProp = func(item *itemProps) { item.itemState.status = NeedsAttention; item.itemMask |= itemPropStatus; item.markSignal(itemSigNewStatus) }
	itemIsMenuTrue            ItemProp = func(item *itemProps) { item.itemState.itemIsMenu = true; item.itemMask |= itemPropItemIsMenu }
	itemIsMenuFalse           ItemProp = func(item *itemProps) { item.itemState.itemIsMenu = false; item.itemMask |= itemPropItemIsMenu }
)

// ItemCategory sets the Category property to the given value.
func ItemCategory(category Category) ItemProp {
	switch category {
	case ApplicationStatus:
		return itemCategoryAppStatus
	case Communications:
		return itemCategoryComms
	case SystemServices:
		return itemCategorySysServices
	case Hardware:
		return itemCategoryHardware
	default:
		return func(item *itemProps) {
			item.itemState.category = category
			item.itemMask |= itemPropCategory
		}
	}
}

// ItemID sets the Id property to the given value.
func ItemID(id string) ItemProp {
	return func(item *itemProps) {
		item.itemState.id = id
		item.itemMask |= itemPropID
	}
}

// ItemTitle sets the Title property to the given value.
func ItemTitle(title string) ItemProp {
	return func(item *itemProps) {
		item.itemState.title = title
		item.itemMask |= itemPropTitle
		item.markSignal(itemSigNewTitle)
	}
}

// ItemStatus sets the Status property to the given value.
func ItemStatus(status Status) ItemProp {
	switch status {
	case Passive:
		return itemStatusPassive
	case Active:
		return itemStatusActive
	case NeedsAttention:
		return itemStatusNeedsAttention
	default:
		return func(item *itemProps) {
			item.itemState.status = status
			item.itemMask |= itemPropStatus
			item.markSignal(itemSigNewStatus)
		}
	}
}

// ItemWindowID sets the WindowId property to the given value.
func ItemWindowID(id uint32) ItemProp {
	return func(item *itemProps) {
		item.itemState.windowID = id
		item.itemMask |= itemPropWindowID
	}
}

// ItemIconName sets the IconName property to the given value.
func ItemIconName(name string) ItemProp {
	return func(item *itemProps) {
		item.itemState.iconName = name
		item.itemMask |= itemPropIconName
		item.markSignal(itemSigNewIcon)
	}
}

// ItemIconPixmap sets the IconPixmap property to the given value.
func ItemIconPixmap(images ...image.Image) ItemProp {
	return func(item *itemProps) {
		item.itemState.iconPixmap = toPixmaps(images)
		item.itemMask |= itemPropIconPixmap
		item.markSignal(itemSigNewIcon)
	}
}

// ItemIconAccessibleDesc sets the IconAccessibleDesc property to the
// given value.
func ItemIconAccessibleDesc(desc string) ItemProp {
	return func(item *itemProps) {
		item.itemState.iconAccessibleDesc = desc
		item.itemMask |= itemPropIconAccessibleDesc
		item.markSignal(itemSigNewIcon)
	}
}

// ItemOverlayIconName sets the OverlayIconName property to the given
// value.
func ItemOverlayIconName(name string) ItemProp {
	return func(item *itemProps) {
		item.itemState.overlayIconName = name
		item.itemMask |= itemPropOverlayIconName
		item.markSignal(itemSigNewOverlayIcon)
	}
}

// ItemOverlayIconPixmap sets the OverlayIconPixmap property to the
// given value.
func ItemOverlayIconPixmap(images ...image.Image) ItemProp {
	return func(item *itemProps) {
		item.itemState.overlayIconPixmap = toPixmaps(images)
		item.itemMask |= itemPropOverlayIconPixmap
		item.markSignal(itemSigNewOverlayIcon)
	}
}

// ItemAttentionIconName sets the AttentionIconName property to the
// given value.
func ItemAttentionIconName(name string) ItemProp {
	return func(item *itemProps) {
		item.itemState.attentionIconName = name
		item.itemMask |= itemPropAttentionIconName
		item.markSignal(itemSigNewAttentionIcon)
	}
}

// ItemAttentionIconPixmap sets the AttentionIconPixmap property to
// the given value.
func ItemAttentionIconPixmap(images ...image.Image) ItemProp {
	return func(item *itemProps) {
		item.itemState.attentionIconPixmap = toPixmaps(images)
		item.itemMask |= itemPropAttentionIconPixmap
		item.markSignal(itemSigNewAttentionIcon)
	}
}

// ItemAttentionMovieName sets the AttentionMovieName property to the
// given value.
func ItemAttentionMovieName(name string) ItemProp {
	return func(item *itemProps) {
		item.itemState.attentionMovieName = name
		item.itemMask |= itemPropAttentionMovieName
		item.markSignal(itemSigNewAttentionIcon)
	}
}

// ItemToolTip sets the ToolTip property to the given values.
func ItemToolTip(iconName string, iconPixmap []image.Image, title, description string) ItemProp {
	return func(item *itemProps) {
		item.itemState.toolTip = tooltip{IconName: iconName, IconPixmap: toPixmaps(iconPixmap), Title: title, Description: description}
		item.itemMask |= itemPropToolTip
		item.markSignal(itemSigNewToolTip)
	}
}

// ItemIsMenu sets the ItemIsMenu property to the given value.
func ItemIsMenu(itemIsMenu bool) ItemProp {
	if itemIsMenu {
		return itemIsMenuTrue
	}
	return itemIsMenuFalse
}

// ItemHandler sets the Item's handler.
func ItemHandler(handler Handler) ItemProp {
	return func(item *itemProps) {
		p := &handler
		if handler == nil {
			p = nil
		}
		item.handler.Store(p)
	}
}

var id uint64

func getName() string {
	id := atomic.AddUint64(&id, 1)
	return "org.freedesktop.StatusNotifierItem-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatUint(id, 10)
}

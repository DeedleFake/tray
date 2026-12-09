package tray

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/godbus/dbus/v5"
)

// MenuEventHandler is a function that is called in response to events
// on both the [Menu] and on [MenuItem]. It is given a MenuEventID
// that identifies the type of event, such as [Clicked], arbitrary
// data that is associated with the event, and a timestamp. The
// timestamp corresponds to an internal time value of the sender and
// is not a specific absolute point in time.
//
// The error returned by the handler is sent as a response to the
// D-Bus call that triggered it, so in a lot of cases it is more
// useful to handle an error locally in some way and then return nil
// from the handler regardless.
//
// For the simple common case of handling specifically [Clicked]
// events, see [ClickedHandler].
type MenuEventHandler func(eventID MenuEventID, data any, timestamp uint32) error

// ClickedHandler is a convenience function that returns a
// MenuEventHandler that calls handler if and only if the event ID is
// [Clicked].
func ClickedHandler(handler func(data any, timestamp uint32) error) MenuEventHandler {
	return func(eventID MenuEventID, data any, timestamp uint32) error {
		if eventID == Clicked {
			return handler(data, timestamp)
		}
		return nil
	}
}

type dbusmenu Menu

// godbus writes a method's reply only after the method returns, which is
// after it has released its lock. A SetProps in that gap emits a newer
// ItemsPropertiesUpdated or PropertiesChanged that reaches the host
// first, and the host then applies the stale reply over it. So the
// methods whose replies carry properties write the reply themselves while
// they still hold the lock, and claimReplies stops godbus from sending a
// second one.

// flagReplyOwed is a flag bit the D-Bus spec leaves unused. It is only
// ever set in memory, on a call that claimReplies also marked
// FlagNoReplyExpected, so godbus never answers it on success.
const flagReplyOwed dbus.Flags = 0x80

// replyingMethod is a method as a call addresses it.
type replyingMethod struct {
	path   dbus.ObjectPath
	member string
}

// replyingMethods maps every exported method that takes a dbus.Message to
// the interface it is exported on. A method needs that parameter to
// address its reply, so the parameter is the opt-in, and there is no
// second list of methods to keep in sync. No two interfaces on one path
// share a member name, so a call without an interface still finds its
// method.
var replyingMethods = func() map[replyingMethod]string {
	m := make(map[replyingMethod]string)
	addMethodsTakingMessage(m, menuPath, menuInter, reflect.TypeFor[*dbusmenu]())
	addMethodsTakingMessage(m, menuPath, propsInter, reflect.TypeFor[*menuPropsStore]())
	addMethodsTakingMessage(m, itemPath, propsInter, reflect.TypeFor[*itemPropsStore]())
	return m
}()

var (
	rootLayoutProps = map[string]dbus.Variant{
		"children-display": dbus.MakeVariantWithSignature("submenu", sigString),
	}
	hdrSigLayout     = dbus.MakeVariantWithSignature(sigGetLayoutReply, sigSignature)
	hdrSigGroupProps = dbus.MakeVariantWithSignature(sigGetGroupPropsReply, sigSignature)
	hdrSigString     = dbus.MakeVariantWithSignature(sigString, sigSignature)
	hdrSigBool       = dbus.MakeVariantWithSignature(sigBool, sigSignature)
	hdrSigInt32      = dbus.MakeVariantWithSignature(sigInt32, sigSignature)
	hdrSigBytes      = dbus.MakeVariantWithSignature(sigBytes, sigSignature)
	hdrSigShortcut   = dbus.MakeVariantWithSignature(sigShortcut, sigSignature)
	hdrSigVariant    = dbus.MakeVariantWithSignature(sigVariant, sigSignature)
	hdrSigVariantMap = dbus.MakeVariantWithSignature(sigVariantMap, sigSignature)
)

func addMethodsTakingMessage(m map[replyingMethod]string, path dbus.ObjectPath, iface string, t reflect.Type) {
	msg := reflect.TypeFor[dbus.Message]()
	for method := range t.Methods() {
		for in := range method.Type.Ins() {
			if in == msg {
				m[replyingMethod{path: path, member: method.Name}] = iface
				break
			}
		}
	}
}

// claimReplies is the connection's incoming interceptor. godbus runs it
// on the reader goroutine before dispatching the call, so it must not
// take any lock.
func claimReplies(msg *dbus.Message) {
	if msg.Type != dbus.TypeMethodCall || msg.Flags&dbus.FlagNoReplyExpected != 0 {
		return
	}
	path, _ := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	member, _ := msg.Headers[dbus.FieldMember].Value().(string)
	want, ok := replyingMethods[replyingMethod{path: path, member: member}]
	if !ok {
		return
	}
	if iface, ok := msg.Headers[dbus.FieldInterface].Value().(string); ok && iface != want {
		return
	}
	msg.Flags |= dbus.FlagNoReplyExpected | flagReplyOwed
}

// reply sends v as the reply to call and returns it, so that the reply
// body is always exactly what the method returns. The caller must hold
// the lock that orders the reply against the signals it races with.
func reply[T any](conn *dbus.Conn, call dbus.Message, sig dbus.Variant, v T) (T, *dbus.Error) {
	if call.Flags&flagReplyOwed != 0 {
		sendReply(conn, call, sig, v)
	}
	return v, nil
}

func reply2[T, U any](conn *dbus.Conn, call dbus.Message, sig dbus.Variant, v T, u U) (T, U, *dbus.Error) {
	if call.Flags&flagReplyOwed != 0 {
		sendReply(conn, call, sig, v, u)
	}
	return v, u, nil
}

// sendReply builds the reply the same way godbus's handleCall does.
// Errors stay with godbus, which sends them regardless of the flags.
func sendReply(conn *dbus.Conn, call dbus.Message, sig dbus.Variant, body ...any) {
	if call.Flags&flagReplyOwed == 0 {
		return
	}
	h := make(map[dbus.HeaderField]dbus.Variant, 3)
	h[dbus.FieldReplySerial] = dbus.MakeVariantWithSignature(call.Serial(), sigUint32)
	h[dbus.FieldSignature] = sig
	if s, ok := call.Headers[dbus.FieldSender]; ok {
		h[dbus.FieldDestination] = s
	}
	c := conn.Send(&dbus.Message{Type: dbus.TypeMethodReply, Headers: h, Body: body}, nil)
	if c.Err != nil && debugEnabled {
		logger.Error("write reply", "err", c.Err)
	}
}

func (menu *dbusmenu) buildLayout(item *MenuItem, depth int, props []string) menuLayout {
	if item == nil {
		return menuLayout{
			ID:         0,
			Properties: rootLayoutProps,
			Children:   menu.buildChildren(item, depth, props),
		}
	}

	item.m.RLock()
	defer item.m.RUnlock()

	return menuLayout{
		ID:         item.id,
		Properties: item.snapshotVariants(), // Always include all properties; workaround for possible bug in the GNOME extension.
		Children:   menu.buildChildren(item, depth, props),
	}
}

func (menu *dbusmenu) buildChildren(parent *MenuItem, depth int, props []string) []dbus.Variant {
	if depth == 0 { // -1 is infinite, so check is exactly to 0.
		return nil
	}

	var parentID int
	ids := menu.children
	if parent != nil {
		parentID = parent.id
		ids = parent.children
	}

	menu.dirty.Remove(parentID)

	if len(ids) == 0 {
		return nil
	}

	children := make([]dbus.Variant, 0, len(ids))
	for _, id := range ids {
		child := menu.nodes[id]
		if child != nil {
			children = append(children, dbus.MakeVariantWithSignature(menu.buildLayout(child, depth-1, props), sigMenuLayout))
		}
	}

	return children
}

func (menu *dbusmenu) GetLayout(call dbus.Message, parentID int, recursionDepth int, propertyNames []string) (uint32, menuLayout, *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "GetLayout", "parentID", parentID, "propertyNames", propertyNames)
	}

	// TODO: Find a way to do this without locking it.
	menu.m.Lock()
	defer menu.m.Unlock()

	var parent *MenuItem
	if parentID != 0 {
		parent = menu.nodes[parentID]
		if parent == nil {
			return menu.revision, menuLayout{}, dbus.MakeFailedError(fmt.Errorf("unknown node with ID %v", parentID))
		}
	} else if recursionDepth < 0 && menu.layoutCacheValid && len(menu.dirty) == 0 {
		return reply2(menu.item.conn, call, hdrSigLayout, menu.revision, menu.layoutCache)
	}

	layout := menu.buildLayout(parent, recursionDepth, propertyNames)
	if parent == nil && recursionDepth < 0 {
		menu.layoutCache = layout
		menu.layoutCacheValid = true
	}

	return reply2(menu.item.conn, call, hdrSigLayout, menu.revision, layout)
}

func (menu *dbusmenu) GetGroupProperties(call dbus.Message, ids []int, propertyNames []string) ([]menuProps, *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "GetGroupProperties", "ids", ids, "propertyNames", propertyNames)
	}

	menu.m.RLock()
	defer menu.m.RUnlock()

	var r []menuProps
	if len(ids) == 0 {
		r = make([]menuProps, 0, len(menu.nodes))
		for _, item := range menu.nodes {
			item.m.RLock()
			r = append(r, menuProps{
				ID:         item.id,
				Properties: item.snapshotVariants(), // Always include all properties; workaround for possible bug in the GNOME extension.
			})
			item.m.RUnlock()
		}
	} else {
		r = make([]menuProps, 0, len(ids))
		for _, id := range ids {
			item := menu.nodes[id]
			if item == nil {
				continue
			}
			item.m.RLock()
			r = append(r, menuProps{
				ID:         item.id,
				Properties: item.snapshotVariants(), // Always include all properties; workaround for possible bug in the GNOME extension.
			})
			item.m.RUnlock()
		}
	}
	return reply(menu.item.conn, call, hdrSigGroupProps, r)
}

func menuPropHeaderSig(name string, val any) dbus.Variant {
	switch name {
	case "label", "type", "icon-name", "toggle-type", "children-display":
		return hdrSigString
	case "enabled", "visible":
		return hdrSigBool
	case "toggle-state":
		return hdrSigInt32
	case "icon-data":
		return hdrSigBytes
	case "shortcut":
		return hdrSigShortcut
	default:
		return dbus.MakeVariantWithSignature(dbus.SignatureOf(val), sigSignature)
	}
}

func (menu *dbusmenu) GetProperty(call dbus.Message, id int, name string) (any, *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "GetProperty", "id", id, "name", name)
	}

	menu.m.RLock()
	defer menu.m.RUnlock()

	item := menu.nodes[id]
	if item == nil {
		return nil, dbus.MakeFailedError(fmt.Errorf("menu item with ID %v not found", id))
	}

	item.m.RLock()
	defer item.m.RUnlock()

	v := item.props[name]
	if v == nil {
		return nil, dbus.MakeFailedError(fmt.Errorf("property %q not found", name))
	}

	var sig dbus.Variant
	if call.Flags&flagReplyOwed != 0 {
		sig = menuPropHeaderSig(name, v)
	}
	return reply(menu.item.conn, call, sig, v)
}

func (menu *dbusmenu) getHandler(id int) MenuEventHandler {
	menu.m.RLock()
	defer menu.m.RUnlock()

	if id == 0 {
		return menu.handler
	}

	item := menu.nodes[id]
	if item == nil {
		return nil
	}

	item.m.RLock()
	defer item.m.RUnlock()

	return item.handler
}

func (menu *dbusmenu) event(id int, eventID MenuEventID, data dbus.Variant, timestamp uint32) error {
	h := menu.getHandler(id)
	if h == nil {
		return nil
	}

	return h(eventID, data.Value(), timestamp)
}

func (menu *dbusmenu) Event(id int, eventID MenuEventID, data dbus.Variant, timestamp uint32) *dbus.Error {
	if debugEnabled {
		logger.Info("menu method", "name", "Event", "id", id, "eventID", eventID, "data", data, "timestamp", timestamp)
	}

	err := menu.event(id, eventID, data, timestamp)
	if err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

func (menu *dbusmenu) EventGroup(events []menuEvent) ([]int, *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "EventGroup", "events", events)
	}

	var ids []int
	var errs error
	for _, event := range events {
		err := menu.event(event.ID, event.EventID, event.Data, event.Timestamp)
		if err != nil {
			ids = append(ids, event.ID)
			errs = joinErr(errs, err)
		}
	}

	if errs != nil {
		return ids, dbus.MakeFailedError(errs)
	}

	return ids, nil
}

func (menu *dbusmenu) AboutToShow(call dbus.Message, id int) (bool, *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "AboutToShow", "id", id)
	}

	menu.m.RLock()
	defer menu.m.RUnlock()

	needUpdate := menu.dirty.Contains(id)
	sendReply(menu.item.conn, call, hdrSigBool, needUpdate)

	// libdbusmenuqt refreshes a menu after a true reply or when the menu
	// is empty, and then ignores the next LayoutUpdated for it, expecting
	// that signal to answer AboutToShow. Send it here, after the reply, so
	// that it doesn't swallow the signal of a real change instead.
	var node menuNode
	if id == 0 {
		node = (*Menu)(menu)
	} else if item := menu.nodes[id]; item != nil {
		node = item
	}
	if node != nil && (needUpdate || len(node.getChildren()) == 0) {
		err := menu.item.conn.Emit(menuPath, "com.canonical.dbusmenu.LayoutUpdated", menu.revision, id)
		if err != nil && debugEnabled {
			logger.Error("emit LayoutUpdated after AboutToShow", "id", id, "err", err)
		}
	}

	return needUpdate, nil
}

func (menu *dbusmenu) AboutToShowGroup(ids []int) (updates []menuUpdate, invalid []int, derr *dbus.Error) {
	if debugEnabled {
		logger.Info("menu method", "name", "AboutToShowGroup", "ids", ids)
	}

	menu.m.RLock()
	defer menu.m.RUnlock()

	updates = make([]menuUpdate, 0, len(ids))
	for _, id := range ids {
		if id != 0 {
			item := menu.nodes[id]
			if item == nil {
				invalid = append(invalid, id)
				continue
			}
		}

		updates = append(updates, menuUpdate{
			ID:         id,
			NeedUpdate: menu.dirty.Contains(id),
		})
	}

	return updates, invalid, nil
}

// TextDirection represents the possible configurations a menu's text
// direction.
type TextDirection string

const (
	LeftToRight TextDirection = "ltr"
	RightToLeft TextDirection = "rtl"
)

// MenuStatus is the possible statuses of a menu.
type MenuStatus string

const (
	Normal MenuStatus = "normal"
	Notice MenuStatus = "notice"
)

// MenuEventID is an identifier for the type of event that is being
// sent to a menu's event handler. The values defined in this package
// are not the only possible values. In particular, the spec defines a
// format for vendor-specific custom values. These can be parsed with
// the [ParseVendor] method.
type MenuEventID string

const (
	Clicked MenuEventID = "clicked"
	Hovered MenuEventID = "hovered"
	Opened  MenuEventID = "opened"
	Closed  MenuEventID = "closed"
)

// ParseVendor parses a vendor-specific custom event ID. If id
// contains such a value, it returns the vendor and event names as
// parsed from it. If it does not contain such a value, the returned
// bool will be false.
func (id MenuEventID) ParseVendor() (vendor, event string, ok bool) {
	e, ok := strings.CutPrefix(string(id), "x-")
	if !ok {
		return "", string(id), false
	}

	vendor, e, ok = strings.Cut(e, "-")
	if !ok {
		return "", string(id), false
	}

	return vendor, e, true
}

type menuLayout struct {
	ID         int
	Properties map[string]dbus.Variant
	Children   []dbus.Variant
}

type menuProps struct {
	ID         int
	Properties map[string]dbus.Variant
}

type menuEvent struct {
	ID        int
	EventID   MenuEventID
	Data      dbus.Variant
	Timestamp uint32
}

type menuUpdate struct {
	ID         int
	NeedUpdate bool
}

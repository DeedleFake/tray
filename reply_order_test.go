package tray

import (
	"bufio"
	"context"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"deedles.dev/tray/internal/set"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
)

// sendStall holds back the next message the item sends that matches,
// inside godbus's write path, before the bytes reach the socket. With the
// fixes that is while the sender still holds the lock that orders it.
type sendStall struct {
	m       sync.Mutex
	match   func(*dbus.Message) bool
	held    chan struct{}
	release chan struct{}
}

func (s *sendStall) arm(match func(*dbus.Message) bool) {
	s.m.Lock()
	defer s.m.Unlock()
	s.match = match
	s.held = make(chan struct{})
	s.release = make(chan struct{})
}

func (s *sendStall) intercept(msg *dbus.Message) {
	s.m.Lock()
	match := s.match
	stall := match != nil && match(msg)
	if stall {
		s.match = nil
	}
	held, release := s.held, s.release
	s.m.Unlock()
	if !stall {
		return
	}
	close(held)
	<-release
}

func (s *sendStall) waitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-s.held:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled message was never sent")
	}
}

func isReply(msg *dbus.Message) bool { return msg.Type == dbus.TypeMethodReply }

func isSignal(name string) func(*dbus.Message) bool {
	return func(msg *dbus.Message) bool { return msg.Type == dbus.TypeSignal && member(msg) == name }
}

// hostView records every message the host receives, in arrival order.
type hostView struct {
	m     sync.Mutex
	msgs  []*dbus.Message
	calls []uint32
}

// sent records the serial of each method call the host sends.
func (h *hostView) sent(msg *dbus.Message) {
	if msg.Type != dbus.TypeMethodCall || member(msg) == "AddMatch" {
		return
	}
	h.m.Lock()
	defer h.m.Unlock()
	h.calls = append(h.calls, msg.Serial())
}

// lastCall returns the serial of the last method call the host sent.
func (h *hostView) lastCall() uint32 {
	h.m.Lock()
	defer h.m.Unlock()
	return h.calls[len(h.calls)-1]
}

func (h *hostView) record(msg *dbus.Message) {
	h.m.Lock()
	defer h.m.Unlock()
	h.msgs = append(h.msgs, msg)
}

func (h *hostView) snapshot() []*dbus.Message {
	h.m.Lock()
	defer h.m.Unlock()
	return slices.Clone(h.msgs)
}

func member(msg *dbus.Message) string {
	m, _ := msg.Headers[dbus.FieldMember].Value().(string)
	return m
}

func replySerial(msg *dbus.Message) uint32 {
	s, _ := msg.Headers[dbus.FieldReplySerial].Value().(uint32)
	return s
}

// replies returns the replies the host got to the call with serial.
func (h *hostView) replies(serial uint32) []*dbus.Message {
	var r []*dbus.Message
	for _, msg := range h.snapshot() {
		if (msg.Type == dbus.TypeMethodReply || msg.Type == dbus.TypeError) && replySerial(msg) == serial {
			r = append(r, msg)
		}
	}
	return r
}

func (h *hostView) layoutUpdates() int {
	var n int
	for _, msg := range h.snapshot() {
		if msg.Type == dbus.TypeSignal && member(msg) == "LayoutUpdated" {
			n++
		}
	}
	return n
}

// labels applies signals and replies in arrival order, the way the GNOME
// AppIndicator extension does, and returns the label it ends up showing.
func (h *hostView) labels() map[int]string {
	labels := make(map[int]string)
	apply := func(id int32, props map[string]dbus.Variant) {
		if label, ok := props["label"].Value().(string); ok {
			labels[int(id)] = label
		}
	}
	var walk func(node []any)
	walk = func(node []any) {
		apply(node[0].(int32), node[1].(map[string]dbus.Variant))
		for _, child := range node[2].([]dbus.Variant) {
			walk(child.Value().([]any))
		}
	}
	for _, msg := range h.snapshot() {
		sig, _ := msg.Headers[dbus.FieldSignature].Value().(dbus.Signature)
		switch {
		case msg.Type == dbus.TypeSignal && member(msg) == "ItemsPropertiesUpdated":
			for _, row := range msg.Body[0].([][]any) {
				apply(row[0].(int32), row[1].(map[string]dbus.Variant))
			}
		case msg.Type == dbus.TypeMethodReply && sig.String() == "a(ia{sv})":
			for _, row := range msg.Body[0].([][]any) {
				apply(row[0].(int32), row[1].(map[string]dbus.Variant))
			}
		case msg.Type == dbus.TypeMethodReply && sig.String() == "u(ia{sv}av)":
			walk(msg.Body[1].([]any))
		}
	}
	return labels
}

func startBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not found")
	}
	cmd := exec.Command(daemon, "--session", "--nofork", "--print-address", "--address=unix:dir="+t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

// newHostedMenu connects the item the way New does, plus a send stall,
// and returns the host's objects for the menu and the item.
func newHostedMenu(t *testing.T, stall *sendStall) (menu *Menu, menuObj, itemObj dbus.BusObject, view *hostView) {
	t.Helper()
	addr := startBus(t)
	item := &Item{}
	conn, err := dbus.Connect(addr,
		dbus.WithIncomingInterceptor(claimMenuReplies),
		dbus.WithOutgoingInterceptor(stall.intercept),
	)
	if err != nil {
		t.Fatal(err)
	}
	item.conn = conn

	view = &hostView{}
	host, err := dbus.Connect(addr, dbus.WithIncomingInterceptor(view.record), dbus.WithOutgoingInterceptor(view.sent))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		host.Close()
		conn.Close()
	})
	for _, iface := range []string{menuInter, "org.freedesktop.DBus.Properties"} {
		err = host.AddMatchSignal(dbus.WithMatchSender(conn.Names()[0]), dbus.WithMatchInterface(iface))
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := item.exportProps(); err != nil {
		t.Fatal(err)
	}
	item.menu = &Menu{item: item, nodes: make(map[int]*MenuItem), dirty: make(set.Set[int])}
	if err := item.menu.export(); err != nil {
		t.Fatal(err)
	}
	return item.menu, host.Object(conn.Names()[0], menuPath), host.Object(conn.Names()[0], itemPath), view
}

// replyingArgs has valid arguments for every member of replyingMethods,
// for a menu whose only item has ID 1. TestMenuRepliesOnce fails when a
// member is missing, so opting a method in forces a test for it.
var replyingArgs = map[string][]any{
	"GetLayout":          {int32(0), int32(-1), []string{}},
	"GetGroupProperties": {[]int32{1}, []string{}},
	"GetProperty":        {int32(1), "label"},
}

// TestSetPropsBeforeUnwrittenReply holds a props reply in godbus's write
// path and runs SetProps meanwhile. SetProps must wait for the reply, and
// the host must get the reply before the newer signal and end up showing
// the new label.
func TestSetPropsBeforeUnwrittenReply(t *testing.T) {
	for method, args := range replyingArgs {
		t.Run(method, func(t *testing.T) {
			stall := &sendStall{}
			menu, obj, _, view := newHostedMenu(t, stall)

			item, err := menu.AddChild(MenuItemLabel("Ticks: 1"))
			if err != nil {
				t.Fatal(err)
			}
			for view.labels()[item.id] != "Ticks: 1" {
				time.Sleep(time.Millisecond)
			}
			layoutUpdates := view.layoutUpdates()

			stall.arm(isReply)
			call := obj.Go(menuInter+"."+method, 0, nil, args...)
			serial := view.lastCall()
			stall.waitHeld(t)

			done := make(chan error, 1)
			go func() { done <- item.SetProps(MenuItemLabel("Ticks: 2")) }()
			select {
			case err := <-done:
				t.Fatalf("SetProps returned (%v) while the reply was unwritten", err)
			case <-time.After(50 * time.Millisecond):
			}
			close(stall.release)

			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("SetProps never returned")
			}
			select {
			case <-call.Done:
			case <-time.After(5 * time.Second):
				t.Fatal("reply never arrived")
			}
			if call.Err != nil {
				t.Fatal(call.Err)
			}

			var replyAt, signalAt = -1, -1
			for i := time.Now(); signalAt < 0 && time.Since(i) < 5*time.Second; time.Sleep(10 * time.Millisecond) {
				for j, msg := range view.snapshot() {
					switch {
					case msg.Type == dbus.TypeMethodReply && replySerial(msg) == serial:
						replyAt = j
					case msg.Type == dbus.TypeSignal && member(msg) == "ItemsPropertiesUpdated" && j > replyAt && replyAt >= 0:
						signalAt = j
					}
				}
			}
			if replyAt < 0 || signalAt < 0 {
				t.Fatalf("reply at %d, newer signal at %d", replyAt, signalAt)
			}
			if got := len(view.replies(serial)); got != 1 {
				t.Fatalf("got %d replies, want 1", got)
			}
			if method != "GetProperty" {
				if got := view.labels()[item.id]; got != "Ticks: 2" {
					t.Fatalf("host shows %q, want %q", got, "Ticks: 2")
				}
			}
			if n := view.layoutUpdates(); n != layoutUpdates {
				t.Fatalf("label change sent %d LayoutUpdated signals", n-layoutUpdates)
			}
		})
	}
}

// callTimeout calls method and fails the call after 2 seconds, so a
// method that never replies fails the test instead of hanging it.
func callTimeout(obj dbus.BusObject, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return obj.CallWithContext(ctx, method, 0, args...)
}

// TestMenuRepliesOnce checks every method in replyingMethods: one reply
// when a reply is expected, whose signature matches introspection, and
// none when the caller set NoReplyExpected.
func TestMenuRepliesOnce(t *testing.T) {
	outs := make(map[string]string)
	for _, m := range introspect.Methods((*dbusmenu)(nil)) {
		var sig strings.Builder
		for _, a := range m.Args {
			if a.Direction == "out" {
				sig.WriteString(a.Type)
			}
		}
		outs[m.Name] = sig.String()
	}

	for name := range replyingMethods {
		args, ok := replyingArgs[name]
		if !ok {
			t.Fatalf("%v writes its own reply but has no entry in replyingArgs", name)
		}
		t.Run(name, func(t *testing.T) {
			menu, obj, _, view := newHostedMenu(t, &sendStall{})
			if _, err := menu.AddChild(MenuItemLabel("x")); err != nil {
				t.Fatal(err)
			}

			call := callTimeout(obj, menuInter+"."+name, args...)
			if call.Err != nil {
				t.Fatal(call.Err)
			}
			serial := view.lastCall()
			// A second call as a barrier for duplicate replies.
			if err := callTimeout(obj, menuInter+"."+name, args...).Err; err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
			r := view.replies(serial)
			if len(r) != 1 {
				t.Fatalf("got %d replies, want 1", len(r))
			}
			sig, _ := r[0].Headers[dbus.FieldSignature].Value().(dbus.Signature)
			if name != "GetProperty" && sig.String() != outs[name] { // GetProperty's `any` is sent as its dynamic type, as before
				t.Fatalf("reply signature %q, introspection says %q", sig, outs[name])
			}

			before := len(view.snapshot())
			obj.Go(menuInter+"."+name, dbus.FlagNoReplyExpected, nil, args...)
			if err := callTimeout(obj, menuInter+"."+name, args...).Err; err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
			var n int
			for _, msg := range view.snapshot()[before:] {
				if msg.Type == dbus.TypeMethodReply {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("NoReplyExpected call got a reply (%d replies, want 1 for the barrier)", n)
			}
		})
	}
}

// propChange returns the value of name in a PropertiesChanged signal, or
// false when msg is not one or does not carry name.
func propChange(msg *dbus.Message, name string) (any, bool) {
	if msg.Type != dbus.TypeSignal || member(msg) != "PropertiesChanged" {
		return nil, false
	}
	v, ok := msg.Body[1].(map[string]dbus.Variant)[name]
	return v.Value(), ok
}

// TestConcurrentSetPropsSignalInCommitOrder holds the first SetProps's
// PropertiesChanged in godbus's write path while a second SetProps sets
// the same property. The second must wait, so the host's last
// PropertiesChanged carries the stored value.
func TestConcurrentSetPropsSignalInCommitOrder(t *testing.T) {
	stall := &sendStall{}
	menu, _, _, view := newHostedMenu(t, stall)
	item := menu.item

	stall.arm(isSignal("PropertiesChanged"))
	first := make(chan error, 1)
	go func() { first <- item.SetProps(ItemTitle("1")) }()
	stall.waitHeld(t)

	second := make(chan error, 1)
	go func() { second <- item.SetProps(ItemTitle("2")) }()
	select {
	case err := <-second:
		t.Fatalf("second SetProps returned (%v) while the first one's PropertiesChanged was unwritten", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(stall.release)
	for _, ch := range []chan error{first, second} {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}

	var titles []any
	deadline := time.Now().Add(5 * time.Second)
	for len(titles) < 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		titles = titles[:0]
		for _, msg := range view.snapshot() {
			if v, ok := propChange(msg, "Title"); ok {
				titles = append(titles, v)
			}
		}
	}
	if len(titles) != 4 {
		t.Fatalf("got %d Title changes, want 4 (two per interface)", len(titles))
	}
	if last, stored := titles[len(titles)-1], item.Title(); last != stored {
		t.Fatalf("host's last PropertiesChanged has Title %v, the item has %q", last, stored)
	}
}

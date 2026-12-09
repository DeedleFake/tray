package tray

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func listBusNames(t *testing.T, conn *dbus.Conn) []string {
	t.Helper()
	var names []string
	if err := conn.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestFailedNewClosesConn(t *testing.T) {
	addr := startBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)

	probe, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })

	before := make(map[string]struct{})
	for _, name := range listBusNames(t, probe) {
		before[name] = struct{}{}
	}

	item, err := New()
	if err == nil {
		_ = item.Close()
		t.Fatal("New succeeded without a StatusNotifierWatcher")
	}
	if item != nil {
		t.Fatalf("New returned %v with error %v", item, err)
	}

	var leaked []string
	for _, name := range listBusNames(t, probe) {
		if _, ok := before[name]; ok {
			continue
		}
		leaked = append(leaked, name)
	}
	if len(leaked) != 0 {
		t.Fatalf("failed New left bus names %v", leaked)
	}
	for _, name := range listBusNames(t, probe) {
		if strings.HasPrefix(name, "org.freedesktop.StatusNotifierItem-") {
			t.Fatalf("failed New left well-known name %s", name)
		}
	}
}

const (
	fdWatcherName  = "org.freedesktop.StatusNotifierWatcher"
	kdeWatcherName = "org.kde.StatusNotifierWatcher"
)

type fakeWatcher struct {
	registered chan string
	// beforeReply, if set, runs inside RegisterStatusNotifierItem
	// before the reply is sent.
	beforeReply func()
}

func (w *fakeWatcher) RegisterStatusNotifierItem(service string) *dbus.Error {
	if w.beforeReply != nil {
		w.beforeReply()
	}
	w.registered <- service
	return nil
}

// startWatcher claims name with a fake watcher. beforeReply may be nil.
func startWatcher(t *testing.T, addr, name string, beforeReply func(*dbus.Conn)) (*fakeWatcher, *dbus.Conn) {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	w := &fakeWatcher{registered: make(chan string, 8)}
	if beforeReply != nil {
		w.beforeReply = func() { beforeReply(conn) }
	}
	if err := conn.Export(w, "/StatusNotifierWatcher", name); err != nil {
		t.Fatal(err)
	}
	reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request %s: reply=%v err=%v", name, reply, err)
	}
	return w, conn
}

func waitRegistered(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case name := <-ch:
		return name
	case <-time.After(5 * time.Second):
		t.Fatal("RegisterStatusNotifierItem was not called")
		return ""
	}
}

func waitNameOwner(t *testing.T, conn *dbus.Conn, name string, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var owned bool
		if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&owned); err != nil {
			t.Fatal(err)
		}
		if owned == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s owner=%v", name, want)
}

func TestItemReregistersWhenWatcherRestarts(t *testing.T) {
	addr := startBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)

	probe, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })

	first, firstConn := startWatcher(t, addr, kdeWatcherName, nil)
	item, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = item.Close() })
	waitRegistered(t, first.registered)

	if err := firstConn.Close(); err != nil {
		t.Fatal(err)
	}
	waitNameOwner(t, probe, kdeWatcherName, false)

	second, _ := startWatcher(t, addr, kdeWatcherName, nil)
	waitNameOwner(t, probe, kdeWatcherName, true)
	waitRegistered(t, second.registered)
}

func TestCloseStopsWatcherWatch(t *testing.T) {
	addr := startBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)

	probe, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })

	first, firstConn := startWatcher(t, addr, kdeWatcherName, nil)
	item, err := New()
	if err != nil {
		t.Fatal(err)
	}
	waitRegistered(t, first.registered)

	if err := item.Close(); err != nil {
		t.Fatal(err)
	}
	if err := item.Close(); err != nil {
		t.Fatal(err)
	}

	if err := firstConn.Close(); err != nil {
		t.Fatal(err)
	}
	waitNameOwner(t, probe, kdeWatcherName, false)

	second, _ := startWatcher(t, addr, kdeWatcherName, nil)
	waitNameOwner(t, probe, kdeWatcherName, true)
	select {
	case name := <-second.registered:
		t.Fatalf("RegisterStatusNotifierItem called after Close: %s", name)
	case <-time.After(500 * time.Millisecond):
	}
}

// TestItemReregistersWhenWatcherRestartsDuringRegister restarts the
// watcher while it handles the item's first RegisterStatusNotifierItem,
// before it replies. New must already be watching, so the item registers
// with the new watcher.
func TestItemReregistersWhenWatcherRestartsDuringRegister(t *testing.T) {
	addr := startBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)

	var restart sync.Once
	restarted := make(chan *fakeWatcher, 1)
	first, _ := startWatcher(t, addr, kdeWatcherName, func(conn *dbus.Conn) {
		restart.Do(func() {
			if _, err := conn.ReleaseName(kdeWatcherName); err != nil {
				t.Error(err)
			}
			// RequestName returns after the bus has sent NameOwnerChanged.
			second, _ := startWatcher(t, addr, kdeWatcherName, nil)
			restarted <- second
		})
	})
	item, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = item.Close() })
	waitRegistered(t, first.registered)
	waitRegistered(t, (<-restarted).registered)
}

// TestItemFallsBackWhenWatcherLeaves registers with the freedesktop
// watcher while the KDE one is also up, then stops the freedesktop one.
// The item must register with the KDE watcher.
func TestItemFallsBackWhenWatcherLeaves(t *testing.T) {
	addr := startBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)

	probe, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })

	fd, fdConn := startWatcher(t, addr, fdWatcherName, nil)
	kde, _ := startWatcher(t, addr, kdeWatcherName, nil)
	item, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = item.Close() })
	waitRegistered(t, fd.registered)

	if err := fdConn.Close(); err != nil {
		t.Fatal(err)
	}
	waitNameOwner(t, probe, fdWatcherName, false)
	waitRegistered(t, kde.registered)
}

package tray

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"testing"

	"deedles.dev/tray/internal/set"
	"github.com/godbus/dbus/v5"
)

func newBenchItem(b *testing.B) *Item {
	b.Helper()

	local, remote := net.Pipe()
	go io.Copy(io.Discard, remote)

	conn, err := dbus.NewConn(local)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		conn.Close()
		remote.Close()
	})

	item := Item{conn: conn}
	if err := item.exportProps(); err != nil {
		b.Fatal(err)
	}
	item.menu = &Menu{
		item:  &item,
		nodes: make(map[int]*MenuItem),
		dirty: make(set.Set[int]),
	}
	if err := item.menu.exportProps(); err != nil {
		b.Fatal(err)
	}
	return &item
}

func makeTestNRGBA(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x * 7),
				G: uint8(y * 11),
				B: uint8((x + y) * 3),
				A: uint8((x*y)%256),
			})
		}
	}
	return img
}

func makeTestRGBA(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			a := uint8((x*y)%255 + 1)
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(uint16(x*7) * uint16(a) / 255),
				G: uint8(uint16(y*11) * uint16(a) / 255),
				B: uint8(uint16((x+y)*3) * uint16(a) / 255),
				A: a,
			})
		}
	}
	return img
}

func makeTestPaletted(w, h int) *image.Paletted {
	pal := make(color.Palette, 256)
	for i := range pal {
		pal[i] = color.NRGBA{R: uint8(i), G: uint8(255 - i), B: uint8(i * 3), A: uint8(i)}
	}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for y := range h {
		for x := range w {
			img.SetColorIndex(x, y, uint8((x+y)%256))
		}
	}
	return img
}

func makeTestGray(w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetGray(x, y, color.Gray{Y: uint8((x + y) % 256)})
		}
	}
	return img
}

type customImage struct {
	*image.NRGBA
}

func BenchmarkToPixmap(b *testing.B) {
	b.Run("NRGBA_32x32", func(b *testing.B) {
		img := makeTestNRGBA(32, 32)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("NRGBA_128x128", func(b *testing.B) {
		img := makeTestNRGBA(128, 128)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("RGBA_128x128", func(b *testing.B) {
		img := makeTestRGBA(128, 128)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("Paletted_128x128", func(b *testing.B) {
		img := makeTestPaletted(128, 128)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("Gray_128x128", func(b *testing.B) {
		img := makeTestGray(128, 128)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("Custom_128x128", func(b *testing.B) {
		img := customImage{makeTestNRGBA(128, 128)}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(img)
		}
	})
	b.Run("PixmapPtr_128x128", func(b *testing.B) {
		pm := ToPixmap(makeTestNRGBA(128, 128))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = ToPixmap(&pm)
		}
	})
}

func BenchmarkItemSetProps(b *testing.B) {
	b.Run("Title", func(b *testing.B) {
		item := newBenchItem(b)
		titles := [2]string{"Trayscale - Connected", "Trayscale - Disconnected"}
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			_ = item.SetProps(ItemTitle(titles[i&1]))
			i++
		}
	})
	b.Run("MultipleProps", func(b *testing.B) {
		item := newBenchItem(b)
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			st := Active
			if i&1 == 1 {
				st = NeedsAttention
			}
			_ = item.SetProps(
				ItemTitle("Trayscale"),
				ItemStatus(st),
				ItemIconName("trayscale"),
				ItemToolTip("", nil, "Trayscale", "Connected"),
			)
			i++
		}
	})
	b.Run("IconPixmap_NRGBA_32x32", func(b *testing.B) {
		item := newBenchItem(b)
		img := makeTestNRGBA(32, 32)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = item.SetProps(ItemIconPixmap(img))
		}
	})
	b.Run("IconPixmap_Pixmap_32x32", func(b *testing.B) {
		item := newBenchItem(b)
		pm := ToPixmap(makeTestNRGBA(32, 32))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = item.SetProps(ItemIconPixmap(&pm))
		}
	})
	b.Run("IconPixmap_Pixmap_128x128", func(b *testing.B) {
		item := newBenchItem(b)
		pm := ToPixmap(makeTestNRGBA(128, 128))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = item.SetProps(ItemIconPixmap(&pm))
		}
	})
}

func BenchmarkItemGetters(b *testing.B) {
	item := newBenchItem(b)
	pm := ToPixmap(makeTestNRGBA(32, 32))
	_ = item.SetProps(
		ItemID("dev.deedles.Trayscale"),
		ItemTitle("Trayscale"),
		ItemStatus(Active),
		ItemIconPixmap(&pm),
		ItemToolTip("icon", nil, "Title", "Desc"),
	)

	b.Run("Title", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = item.Title()
		}
	})
	b.Run("IconPixmap", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = item.IconPixmap()
		}
	})
	b.Run("PropsGet", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = item.props.Get(dbus.Message{}, itemInter, "Title")
		}
	})
	b.Run("PropsGetAll", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = item.props.GetAll(dbus.Message{}, itemInter)
		}
	})
}

func buildBenchMenu(b *testing.B, topLevel, subItems int) (*Menu, []*MenuItem) {
	b.Helper()
	item := newBenchItem(b)
	menu := item.menu
	var all []*MenuItem
	for i := range topLevel {
		parent, err := menu.AddChild(
			MenuItemLabel(fmt.Sprintf("Item %d", i)),
			MenuItemEnabled(true),
			MenuItemToggleType(Checkmark),
			MenuItemToggleState(Off),
		)
		if err != nil {
			b.Fatal(err)
		}
		all = append(all, parent)
		for j := range subItems {
			child, err := parent.AddChild(
				MenuItemLabel(fmt.Sprintf("Sub %d-%d", i, j)),
				MenuItemEnabled(j%2 == 0),
			)
			if err != nil {
				b.Fatal(err)
			}
			all = append(all, child)
		}
	}
	return menu, all
}

func BenchmarkMenuItemSetProps(b *testing.B) {
	b.Run("Changed", func(b *testing.B) {
		item := newBenchItem(b)
		mi, _ := item.menu.AddChild(
			MenuItemLabel("Ticks: 0"),
			MenuItemToggleType(Checkmark),
			MenuItemToggleState(Off),
		)
		labels := [2]string{"Ticks: 1", "Ticks: 2"}
		states := [2]MenuToggleState{On, Off}
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			_ = mi.SetProps(
				MenuItemLabel(labels[i&1]),
				MenuItemToggleState(states[i&1]),
			)
			i++
		}
	})
	b.Run("Unchanged", func(b *testing.B) {
		item := newBenchItem(b)
		mi, _ := item.menu.AddChild(
			MenuItemLabel("Static"),
			MenuItemEnabled(true),
			MenuItemVisible(true),
			MenuItemToggleState(Off),
		)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_ = mi.SetProps(
				MenuItemLabel("Static"),
				MenuItemEnabled(true),
				MenuItemVisible(true),
				MenuItemToggleState(Off),
			)
		}
	})
	b.Run("IconData_32x32", func(b *testing.B) {
		item := newBenchItem(b)
		mi, _ := item.menu.AddChild(MenuItemLabel("WithIcon"))
		img1 := makeTestNRGBA(32, 32)
		img2 := makeTestNRGBA(32, 32)
		img2.Pix[0] ^= 0xff
		imgs := [2]image.Image{img1, img2}
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			_ = mi.SetProps(MenuItemIconData(imgs[i&1]))
			i++
		}
	})
}

func BenchmarkMenuItemGetters(b *testing.B) {
	item := newBenchItem(b)
	mi, _ := item.menu.AddChild(
		MenuItemLabel("Hello"),
		MenuItemEnabled(true),
		MenuItemToggleType(Checkmark),
		MenuItemToggleState(On),
		MenuItemVendorProp("kde", "foo", "bar"),
	)
	b.Run("Label", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = mi.Label()
		}
	})
	b.Run("Enabled", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = mi.Enabled()
		}
	})
	b.Run("VendorProp", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = mi.VendorProp("kde", "foo")
		}
	})
}

func BenchmarkMenuStructural(b *testing.B) {
	b.Run("AddAndRemove", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 50, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			mi, _ := menu.AddChild(MenuItemLabel("Temp"), MenuItemEnabled(true))
			_ = mi.Remove()
		}
	})
	b.Run("AppendChild", func(b *testing.B) {
		item := newBenchItem(b)
		menu := item.menu
		a, _ := menu.AddChild(MenuItemLabel("a"))
		p, _ := menu.AddChild(MenuItemLabel("b"))
		child, _ := a.AddChild(MenuItemLabel("child"))
		dst := [2]*MenuItem{a, p}
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			_ = dst[i&1].AppendChild(child)
			i++
		}
	})
	b.Run("MoveBefore", func(b *testing.B) {
		menu, items := buildBenchMenu(b, 50, 0)
		_ = menu
		first := items[0]
		last := items[len(items)-1]
		b.ReportAllocs()
		b.ResetTimer()
		i := 0
		for b.Loop() {
			if i&1 == 0 {
				_ = last.MoveBefore(first)
			} else {
				_ = first.MoveBefore(last)
			}
			i++
		}
	})
}

func BenchmarkDBusMenu(b *testing.B) {
	replyCall := dbus.Message{
		Type:  dbus.TypeMethodCall,
		Flags: flagReplyOwed,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldSender: dbus.MakeVariant(":1.42"),
		},
	}

	b.Run("GetLayout_Small_NoSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 6, 1)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _, _ = dm.GetLayout(dbus.Message{}, 0, -1, nil)
		}
	})
	b.Run("GetLayout_Small_WithSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 6, 1)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _, _ = dm.GetLayout(replyCall, 0, -1, nil)
		}
	})
	b.Run("GetLayout_Medium_NoSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 10, 5)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _, _ = dm.GetLayout(dbus.Message{}, 0, -1, nil)
		}
	})
	b.Run("GetLayout_Medium_WithSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 10, 5)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _, _ = dm.GetLayout(replyCall, 0, -1, nil)
		}
	})
	b.Run("GetGroupProperties_All_50_NoSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 10, 4)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _ = dm.GetGroupProperties(dbus.Message{}, nil, nil)
		}
	})
	b.Run("GetGroupProperties_All_50_WithSend", func(b *testing.B) {
		menu, _ := buildBenchMenu(b, 10, 4)
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _ = dm.GetGroupProperties(replyCall, nil, nil)
		}
	})
	b.Run("GetGroupProperties_Subset_10_NoSend", func(b *testing.B) {
		menu, items := buildBenchMenu(b, 10, 4)
		ids := make([]int, 10)
		for i := range ids {
			ids[i] = items[i*5].id
		}
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _ = dm.GetGroupProperties(dbus.Message{}, ids, nil)
		}
	})
	b.Run("GetProperty_NoSend", func(b *testing.B) {
		menu, items := buildBenchMenu(b, 10, 0)
		dm := (*dbusmenu)(menu)
		id := items[0].id
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _ = dm.GetProperty(dbus.Message{}, id, "label")
		}
	})
	b.Run("AboutToShowGroup_20", func(b *testing.B) {
		menu, items := buildBenchMenu(b, 20, 0)
		ids := make([]int, 0, 21)
		ids = append(ids, 0)
		for _, it := range items {
			ids = append(ids, it.id)
		}
		dm := (*dbusmenu)(menu)
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			_, _, _ = dm.AboutToShowGroup(ids)
		}
	})
	b.Run("ClaimReplies_Match", func(b *testing.B) {
		msg := &dbus.Message{
			Type: dbus.TypeMethodCall,
			Headers: map[dbus.HeaderField]dbus.Variant{
				dbus.FieldPath:      dbus.MakeVariant(menuPath),
				dbus.FieldInterface: dbus.MakeVariant(menuInter),
				dbus.FieldMember:    dbus.MakeVariant("GetLayout"),
			},
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			msg.Flags = 0
			claimReplies(msg)
		}
	})
	b.Run("ClaimReplies_Miss", func(b *testing.B) {
		msg := &dbus.Message{
			Type: dbus.TypeMethodCall,
			Headers: map[dbus.HeaderField]dbus.Variant{
				dbus.FieldPath:      dbus.MakeVariant(itemPath),
				dbus.FieldInterface: dbus.MakeVariant(itemInter),
				dbus.FieldMember:    dbus.MakeVariant("Activate"),
			},
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			msg.Flags = 0
			claimReplies(msg)
		}
	})
}

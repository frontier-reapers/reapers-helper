//go:build linux

package tray

import (
	"fmt"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	sniObjectPath = dbus.ObjectPath("/StatusNotifierItem")
	sniInterface  = "org.kde.StatusNotifierItem"
	menuPath      = dbus.ObjectPath("/MenuBar")
	menuInterface = "com.canonical.dbusmenu"

	menuItemShowID int32 = 1
	menuItemQuitID int32 = 2
)

type sniTooltip struct {
	IconName    string
	IconPixmap  []argbPixmap
	Title       string
	Description string
}

type statusNotifierItem struct {
	opts Options
}

func (s *statusNotifierItem) Activate(_, _ int32) *dbus.Error {
	if s.opts.OnShow != nil {
		go s.opts.OnShow()
	}
	return nil
}

func (s *statusNotifierItem) SecondaryActivate(_, _ int32) *dbus.Error {
	if s.opts.OnShow != nil {
		go s.opts.OnShow()
	}
	return nil
}

func (s *statusNotifierItem) ContextMenu(_, _ int32) *dbus.Error {
	return nil
}

func (s *statusNotifierItem) Scroll(_ int32, _ string) *dbus.Error {
	return nil
}

type dbusMenuItem struct {
	ID         int32
	Properties map[string]dbus.Variant
	Children   []dbus.Variant
}

type dbusMenuGroupProp struct {
	ID         int32
	Properties map[string]dbus.Variant
}

type dbusMenuServer struct {
	opts Options
}

func (m *dbusMenuServer) itemProperties(id int32) map[string]dbus.Variant {
	switch id {
	case 0:
		return map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		}
	case menuItemShowID:
		return map[string]dbus.Variant{
			"label":   dbus.MakeVariant("Show Reapers Helper"),
			"enabled": dbus.MakeVariant(true),
			"visible": dbus.MakeVariant(true),
		}
	case menuItemQuitID:
		return map[string]dbus.Variant{
			"label":   dbus.MakeVariant("Quit Reapers Helper"),
			"enabled": dbus.MakeVariant(true),
			"visible": dbus.MakeVariant(true),
		}
	default:
		return map[string]dbus.Variant{}
	}
}

func (m *dbusMenuServer) GetLayout(parentID int32, _ int32, _ []string) (uint32, dbusMenuItem, *dbus.Error) {
	if parentID != 0 {
		return 1, dbusMenuItem{
			ID:         parentID,
			Properties: m.itemProperties(parentID),
			Children:   []dbus.Variant{},
		}, nil
	}
	children := []dbus.Variant{
		dbus.MakeVariant(dbusMenuItem{
			ID:         menuItemShowID,
			Properties: m.itemProperties(menuItemShowID),
			Children:   []dbus.Variant{},
		}),
		dbus.MakeVariant(dbusMenuItem{
			ID:         menuItemQuitID,
			Properties: m.itemProperties(menuItemQuitID),
			Children:   []dbus.Variant{},
		}),
	}
	return 1, dbusMenuItem{
		ID:         0,
		Properties: m.itemProperties(0),
		Children:   children,
	}, nil
}

func (m *dbusMenuServer) GetGroupProperties(ids []int32, _ []string) ([]dbusMenuGroupProp, *dbus.Error) {
	out := make([]dbusMenuGroupProp, 0, len(ids))
	for _, id := range ids {
		out = append(out, dbusMenuGroupProp{
			ID:         id,
			Properties: m.itemProperties(id),
		})
	}
	return out, nil
}

func (m *dbusMenuServer) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	props := m.itemProperties(id)
	if v, ok := props[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, nil
}

func (m *dbusMenuServer) Event(id int32, eventID string, _ dbus.Variant, _ uint32) *dbus.Error {
	if eventID != "clicked" {
		return nil
	}
	switch id {
	case menuItemShowID:
		if m.opts.OnShow != nil {
			go m.opts.OnShow()
		}
	case menuItemQuitID:
		if m.opts.OnQuit != nil {
			go m.opts.OnQuit()
		}
	}
	return nil
}

func (m *dbusMenuServer) AboutToShow(_ int32) (bool, *dbus.Error) {
	return false, nil
}

func startPlatform(opts Options) (*Handle, error) {
	conn, err := dbus.SessionBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if err := conn.Hello(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	pixmaps := []argbPixmap{}
	if px, err := pngToARGBPixmap(opts.IconPNG); err == nil {
		pixmaps = append(pixmaps, px)
	}

	sni := &statusNotifierItem{opts: opts}
	if err := conn.Export(sni, sniObjectPath, sniInterface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	sniPropsSpec := prop.Map{
		sniInterface: {
			"Category":   {Value: "ApplicationStatus", Emit: prop.EmitConst},
			"Id":         {Value: "reapers-helper", Emit: prop.EmitConst},
			"Title":      {Value: opts.Title, Emit: prop.EmitConst},
			"Status":     {Value: "Active", Emit: prop.EmitTrue},
			"ItemIsMenu": {Value: false, Emit: prop.EmitConst},
			"Menu":       {Value: menuPath, Emit: prop.EmitConst},
			"IconName":   {Value: "", Emit: prop.EmitConst},
			"IconPixmap": {Value: pixmaps, Emit: prop.EmitConst},
			"ToolTip": {
				Value: sniTooltip{
					Title:       opts.Title,
					Description: opts.Tooltip,
				},
				Emit: prop.EmitConst,
			},
		},
	}
	sniProps, err := prop.Export(conn, sniObjectPath, sniPropsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	sniNode := &introspect.Node{
		Name: string(sniObjectPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       sniInterface,
				Methods:    introspect.Methods(sni),
				Properties: sniProps.Introspection(sniInterface),
			},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(sniNode), sniObjectPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	menu := &dbusMenuServer{opts: opts}
	if err := conn.Export(menu, menuPath, menuInterface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	menuPropsSpec := prop.Map{
		menuInterface: {
			"Version":       {Value: uint32(3), Emit: prop.EmitConst},
			"TextDirection": {Value: "ltr", Emit: prop.EmitConst},
			"Status":        {Value: "normal", Emit: prop.EmitConst},
		},
	}
	menuProps, err := prop.Export(conn, menuPath, menuPropsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	menuNode := &introspect.Node{
		Name: string(menuPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       menuInterface,
				Methods:    introspect.Methods(menu),
				Properties: menuProps.Introspection(menuInterface),
			},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(menuNode), menuPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	names := conn.Names()
	if len(names) == 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: empty bus name", ErrUnavailable)
	}
	watcher := conn.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher")
	if call := watcher.Call("org.kde.StatusNotifierWatcher.RegisterStatusNotifierItem", 0, names[0]); call.Err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}

	return &Handle{
		stopFn: func() {
			_ = conn.Close()
		},
	}, nil
}

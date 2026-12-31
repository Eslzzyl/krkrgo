package runtime

import (
	"errors"
	"testing"

	"github.com/eslzzyl/krkrgo/internal/tjs"
)

type recordingCursorDevice struct {
	x, y  int32
	calls int
	err   error
}

func (d *recordingCursorDevice) SetPosition(x, y int32) error {
	d.calls++
	if d.err != nil {
		return d.err
	}
	d.x, d.y = x, y
	return nil
}

type mappingCursorDevice struct {
	recordingCursorDevice
	originX, originY, scale int32
	lastWindowID            uint64
}

func (d *mappingCursorDevice) ClientToScreen(windowID uint64, x, y int32) (int32, int32) {
	d.lastWindowID = windowID
	return d.originX + x*d.scale, d.originY + y*d.scale
}

func (d *mappingCursorDevice) ScreenToClient(windowID uint64, x, y int32) (int32, int32) {
	d.lastWindowID = windowID
	return (x - d.originX) / d.scale, (y - d.originY) / d.scale
}

func TestCursorCoordinateMapper(t *testing.T) {
	services := DefaultServices()
	device := &mappingCursorDevice{originX: -300, originY: 150, scale: 2}
	services.SetCursorDevice(device)
	session := NewSession(services, 10_000)
	defer session.Close()

	if _, err := session.Evaluate(`
window = new Window();
window.setPos(100, 200);
window.setSize(320, 240);
root = new Layer(window, null);
root.setPos(5, -3);
parent = new Layer(root, null);
parent.setPos(10, 20);
layer = new Layer(parent, null);
layer.setPos(-2, 4);
`); err != nil {
		t.Fatal(err)
	}
	check := func(source, want string) {
		t.Helper()
		value, err := session.Evaluate(source)
		if err != nil || value.Text() != want {
			t.Fatalf("%s = %q, err=%v; want %q", source, value.Text(), err, want)
		}
	}
	if err := session.Input(services.MainWindow, PointerMove(20, 30)); err != nil {
		t.Fatal(err)
	}
	if device.lastWindowID != uint64(services.MainWindow) {
		t.Fatalf("input mapped window %d, want %d", device.lastWindowID, services.MainWindow)
	}
	check(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`, "-260,210")
	check(`[root.cursorX, root.cursorY, layer.cursorX, layer.cursorY].join(',')`, "20,30,12,6")

	if _, err := session.Evaluate(`layer.cursorX = 3; layer.cursorY = 4; layer.cursorX = 7; layer.cursorY = 8`); err != nil {
		t.Fatal(err)
	}
	if device.calls != 2 || device.x != -270 || device.y != 214 {
		t.Fatalf("paired writes: calls %d position (%d,%d), want 2 (-270,214)", device.calls, device.x, device.y)
	}
	if device.lastWindowID != uint64(services.MainWindow) {
		t.Fatalf("layer mapped window %d, want %d", device.lastWindowID, services.MainWindow)
	}
	check(`[layer.cursorX, layer.cursorY].join(',')`, "7,8")
	check(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`, "-270,214")

	// A desktop position remains fixed when the host's window mapping changes.
	device.originX, device.originY, device.scale = 100, -100, 4
	check(`[root.cursorX, root.cursorY, layer.cursorX, layer.cursorY].join(',')`, "-92,78,-100,54")
	if _, err := session.Evaluate(`System.setCursorPos(180, -20)`); err != nil {
		t.Fatal(err)
	}
	if device.x != 180 || device.y != -20 {
		t.Fatalf("System.setCursorPos used (%d,%d), want desktop (180,-20)", device.x, device.y)
	}
	check(`[layer.cursorX, layer.cursorY].join(',')`, "12,-4")
	check(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`, "180,-20")
	if _, err := session.Evaluate(`root.setCursorPos(-3, 5)`); err != nil {
		t.Fatal(err)
	}
	if device.x != 88 || device.y != -80 {
		t.Fatalf("root cursor desktop = (%d,%d), want (88,-80)", device.x, device.y)
	}
	check(`[root.cursorX, root.cursorY, layer.cursorX, layer.cursorY].join(',')`, "-3,5,-11,-19")
}

func TestCursorMapperInputEventsUseEventWindow(t *testing.T) {
	services := DefaultServices()
	device := &mappingCursorDevice{originX: -20, originY: 30, scale: 3}
	services.SetCursorDevice(device)
	for _, id := range []tjs.ObjectID{11, 22} {
		if err := services.RegisterWindow(id, &WindowState{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []InputKind{InputPointerMove, InputPointerDown, InputPointerUp, InputClick, InputDoubleClick, InputWheel} {
		services.updateCursorPosition(22, InputEvent{Kind: kind, X: 4, Y: -5})
		x, y := services.cursorPosition()
		if x != -8 || y != 15 || device.lastWindowID != 22 {
			t.Errorf("event %v: desktop (%d,%d), window %d; want (-8,15), window 22", kind, x, y, device.lastWindowID)
		}
	}
	services.updateCursorPosition(11, InputEvent{Kind: InputPointerMove, X: -2, Y: 3})
	x, y := services.cursorPosition()
	if x != -26 || y != 39 || device.lastWindowID != 11 {
		t.Fatalf("other window: desktop (%d,%d), window %d; want (-26,39), window 11", x, y, device.lastWindowID)
	}
	services.updateCursorPosition(22, InputEvent{Kind: InputPointerLeave, X: 100, Y: 100})
	x, y = services.cursorPosition()
	if x != -26 || y != 39 || device.lastWindowID != 11 {
		t.Fatalf("pointer leave changed position or mapping: (%d,%d), window %d", x, y, device.lastWindowID)
	}
}

func TestCursorFallbackNegativeOriginAndSaturation(t *testing.T) {
	services := DefaultServices()
	window := &WindowState{Left: -400, Top: -200, Constructed: true}
	if err := services.RegisterWindow(11, window); err != nil {
		t.Fatal(err)
	}
	root := &Layer{windowID: 11, Bounds: Rect{X: 5, Y: -3}}
	layer := &Layer{windowID: 11, Parent: root, Bounds: Rect{X: 10, Y: 20}}
	services.updateCursorPosition(11, PointerMove(30, 40))
	if x, y := services.cursorPosition(); x != -370 || y != -160 {
		t.Fatalf("fallback input desktop = (%d,%d), want (-370,-160)", x, y)
	}
	if x, y, _ := services.layerCursorPosition(layer); x != 20 || y != 20 {
		t.Fatalf("fallback nested local = (%d,%d), want (20,20)", x, y)
	}
	if err := services.setLayerCursorPosition(layer, -2, 7); err != nil {
		t.Fatal(err)
	}
	if x, y := services.cursorPosition(); x != -392 || y != -173 {
		t.Fatalf("fallback layer desktop = (%d,%d), want (-392,-173)", x, y)
	}
	window.Left, window.Top = -2147483648, 2147483647
	if err := services.setCursorPosition(2147483647, -2147483648); err != nil {
		t.Fatal(err)
	}
	if x, y, _ := services.layerCursorPosition(&Layer{windowID: 11}); x != 2147483647 || y != -2147483648 {
		t.Fatalf("fallback subtraction = (%d,%d), want saturated int32 bounds", x, y)
	}
}

func TestSystemCursorPositionTracksInputAndNativeSet(t *testing.T) {
	services := DefaultServices()
	device := &recordingCursorDevice{}
	services.SetCursorDevice(device)
	session := NewSession(services, 10_000)
	defer session.Close()

	if _, err := session.Evaluate(`window = new Window(); window.setPos(100, 200); window.setSize(320, 240)`); err != nil {
		t.Fatal(err)
	}
	window := services.Window(tjs.ObjectID(services.MainWindow))
	if window == nil {
		t.Fatal("main window was not registered")
	}
	if value, err := session.Evaluate(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`); err != nil || value.Text() != "0,0" {
		t.Fatalf("initial cursor = %q, err=%v; want 0,0", value.Text(), err)
	}
	if err := session.Input(services.MainWindow, PointerMove(13, 17)); err != nil {
		t.Fatal(err)
	}
	if value, err := session.Evaluate(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`); err != nil || value.Text() != "113,217" {
		t.Fatalf("input cursor = %q, err=%v; want 113,217", value.Text(), err)
	}
	if _, err := session.Evaluate(`System.setCursorPos(-7, 9)`); err != nil {
		t.Fatal(err)
	}
	if device.calls != 1 || device.x != -7 || device.y != 9 {
		t.Fatalf("native cursor device = calls %d position (%d,%d), want 1 (-7,9)", device.calls, device.x, device.y)
	}
	if value, err := session.Evaluate(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`); err != nil || value.Text() != "-7,9" {
		t.Fatalf("set cursor = %q, err=%v; want -7,9", value.Text(), err)
	}
}

func TestSystemSetCursorPosValidatesArgumentsAndPreservesStateOnDeviceError(t *testing.T) {
	services := DefaultServices()
	device := &recordingCursorDevice{err: UnsupportedDevice("cursor positioning")}
	services.SetCursorDevice(device)
	session := NewSession(services, 10_000)
	defer session.Close()

	if _, err := session.Evaluate(`System.setCursorPos(1)`); err == nil {
		t.Fatal("setCursorPos accepted a missing y argument")
	}
	if _, err := session.Evaluate(`System.setCursorPos(2147483648, 0)`); err == nil {
		t.Fatal("setCursorPos accepted an out-of-range x argument")
	}
	if _, err := session.Evaluate(`System.setCursorPos(1, 2)`); !errors.Is(err, ErrUnsupportedDevice) {
		t.Fatalf("setCursorPos device error = %v, want ErrUnsupportedDevice", err)
	}
	if value, err := session.Evaluate(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`); err != nil || value.Text() != "0,0" {
		t.Fatalf("cursor after failed set = %q, err=%v; want 0,0", value.Text(), err)
	}
}

func TestLayerSetCursorPosUsesWindowCursorDevice(t *testing.T) {
	services := DefaultServices()
	device := &recordingCursorDevice{}
	services.SetCursorDevice(device)
	session := NewSession(services, 10_000)
	defer session.Close()

	if _, err := session.Evaluate(`
window = new Window();
window.setPos(100, 200);
window.setSize(320, 240);
root = new Layer(window, null);
layer = new Layer(root, null);
layer.setPos(10, 20);
layer.setCursorPos(3, 4);
`); err != nil {
		t.Fatal(err)
	}
	if device.calls != 1 || device.x != 113 || device.y != 224 {
		t.Fatalf("layer cursor device = calls %d position (%d,%d), want 1 (113,224)", device.calls, device.x, device.y)
	}
	if value, err := session.Evaluate(`cursor = System.getCursorPos(); [cursor.x, cursor.y].join(',')`); err != nil || value.Text() != "113,224" {
		t.Fatalf("layer cursor position = %q, err=%v; want 113,224", value.Text(), err)
	}
	if value, err := session.Evaluate(`[layer.cursorX, layer.cursorY].join(',')`); err != nil || value.Text() != "3,4" {
		t.Fatalf("layer local cursor position = %q, err=%v; want 3,4", value.Text(), err)
	}
}

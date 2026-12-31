package host

import (
	"math"
	"testing"

	runtime "github.com/eslzzyl/krkrgo/internal/runtime"
)

type testCursorDevice struct{ x, y int32 }

func (d *testCursorDevice) SetPosition(x, y int32) error {
	d.x, d.y = x, y
	return nil
}

func TestCursorPresentationTransform(t *testing.T) {
	tests := []struct {
		name                                          string
		desktopX, desktopY, cursorX, cursorY          float64
		frameW, frameH, layoutW, layoutH, outputScale int
		nativePixelScale                              float64
		clientX, clientY, screenX, screenY            int32
	}{
		// 200-pixel horizontal bars; the anchor already includes their offset.
		{"letterbox-output-negative-monitor", -500, 350, 200, 100, 1600, 900, 800, 600, 2, 1, 200, 100, -200, 500},
		{"retina-points", 1250, -100, 100, 200, 3000, 1800, 1000, 600, 1, 2, 200, 400, 1400, 200},
		{"fractional-scale", -1700, -50, 40, 80, 1250, 750, 1000, 600, 1, 1, 80, 160, -1650, 50},
		{"fullscreen-fit", 320, 180, 160, 90, 1920, 1080, 960, 540, 1, 1, 480, 270, 960, 540},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			transform, ok := cursorPresentationTransform(tc.desktopX, tc.desktopY, tc.cursorX, tc.cursorY, tc.frameW, tc.frameH, tc.layoutW, tc.layoutH, tc.outputScale, tc.nativePixelScale)
			if !ok {
				t.Fatal("valid presentation rejected")
			}
			device := &gameCursorDevice{game: &Game{windowID: 7}, transform: transform, valid: true}
			x, y := device.ClientToScreen(7, tc.clientX, tc.clientY)
			if x != tc.screenX || y != tc.screenY {
				t.Fatalf("ClientToScreen = (%d,%d), want (%d,%d)", x, y, tc.screenX, tc.screenY)
			}
			x, y = device.ScreenToClient(7, x, y)
			if x != tc.clientX || y != tc.clientY {
				t.Fatalf("ScreenToClient = (%d,%d), want (%d,%d)", x, y, tc.clientX, tc.clientY)
			}
		})
	}
}

func TestCursorPresentationInvalidDimensions(t *testing.T) {
	if _, ok := cursorPresentationTransform(0, 0, 0, 0, 0, 600, 800, 600, 1, 1); ok {
		t.Fatal("zero framebuffer width accepted")
	}
	if _, ok := cursorPresentationTransform(0, 0, 0, 0, 800, 600, 800, 600, 1, 0); ok {
		t.Fatal("zero native pixel scale accepted")
	}
	if _, ok := cursorPresentationTransform(0, 0, math.NaN(), 0, 800, 600, 800, 600, 1, 1); ok {
		t.Fatal("uninitialized cursor sample accepted")
	}
}

func TestCursorMappingSnapshotAndWindowMove(t *testing.T) {
	native := &testCursorDevice{}
	transform, _ := cursorPresentationTransform(-100, 100, 50, 50, 800, 600, 800, 600, 1, 1)
	device := &gameCursorDevice{CursorDevice: native, game: &Game{windowID: 7}, transform: transform, valid: true}
	if err := device.SetPosition(1000, 2000); err != nil {
		t.Fatal(err)
	}
	if x, y := device.ClientToScreen(7, 0, 0); x != -150 || y != 50 {
		t.Fatalf("warp changed snapshot origin to (%d,%d)", x, y)
	}
	// A later update anchors the same logical pointer after the window moves.
	device.transform, device.valid = cursorPresentationTransform(300, -200, 50, 50, 800, 600, 800, 600, 1, 1)
	if x, y := device.ClientToScreen(7, 0, 0); x != 250 || y != -250 {
		t.Fatalf("moved window origin = (%d,%d)", x, y)
	}
}

func TestCursorMapperFallbackAndDesktopWarp(t *testing.T) {
	services := runtime.DefaultServices()
	session := runtime.NewSession(services, 1000)
	defer session.Close()
	window := runtime.NewWindow()
	window.Left, window.Top, window.BorderStyle = -30, 70, 0
	if err := services.RegisterWindow(42, window); err != nil {
		t.Fatal(err)
	}
	native := &testCursorDevice{}
	device := &gameCursorDevice{CursorDevice: native, game: &Game{session: session, windowID: 7}, transform: cursorTransform{originX: 500, originY: 600, scale: 2}, valid: true}
	if x, y := device.ClientToScreen(42, 3, 4); x != -27 || y != 74 {
		t.Fatalf("other window fallback = (%d,%d)", x, y)
	}
	device.valid = false
	if x, y := device.ScreenToClient(42, -27, 74); x != 3 || y != 4 {
		t.Fatalf("fallback inverse = (%d,%d)", x, y)
	}
	if err := device.SetPosition(-123, 456); err != nil || native.x != -123 || native.y != 456 {
		t.Fatalf("desktop warp = (%d,%d), err %v", native.x, native.y, err)
	}
	if got := cursorCoordinate(float64(math.MaxInt32) + 100); got != math.MaxInt32 {
		t.Fatalf("saturated coordinate = %d", got)
	}
}

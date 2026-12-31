//go:build windows

package host

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	runtime "github.com/eslzzyl/krkrgo/internal/runtime"
)

type windowsCursorDevice struct {
	setCursorPos *windows.LazyProc
	getCursorPos *windows.LazyProc
}

func newCursorDevice() runtime.CursorDevice {
	return &windowsCursorDevice{
		setCursorPos: windows.NewLazySystemDLL("user32.dll").NewProc("SetCursorPos"),
		getCursorPos: windows.NewLazySystemDLL("user32.dll").NewProc("GetCursorPos"),
	}
}

func (d *windowsCursorDevice) cursorPosition() (float64, float64, bool) {
	var p struct{ X, Y int32 }
	if result, _, _ := d.getCursorPos.Call(uintptr(unsafe.Pointer(&p))); result == 0 {
		return 0, 0, false
	}
	return float64(p.X), float64(p.Y), true
}

func nativeCursorPixelScale(float64) float64 { return 1 }

func (d *windowsCursorDevice) SetPosition(x, y int32) error {
	if d == nil || d.setCursorPos == nil {
		return runtime.UnsupportedDevice("cursor positioning")
	}
	if result, _, err := d.setCursorPos.Call(uintptr(int64(x)), uintptr(int64(y))); result == 0 {
		if err != nil {
			return fmt.Errorf("%w: SetCursorPos: %v", runtime.ErrUnsupportedDevice, err)
		}
		return runtime.UnsupportedDevice("cursor positioning")
	}
	return nil
}

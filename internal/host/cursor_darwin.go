//go:build darwin

package host

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"

	runtime "github.com/eslzzyl/krkrgo/internal/runtime"
)

type darwinCGPoint struct {
	x float64
	y float64
}

type darwinCursorDevice struct {
	once       sync.Once
	sampleOnce sync.Once
	warp       func(darwinCGPoint) int32
	newEvent   func(uintptr) uintptr
	location   func(uintptr) darwinCGPoint
	release    func(uintptr)
	err        error
}

func newCursorDevice() runtime.CursorDevice { return &darwinCursorDevice{} }

func (d *darwinCursorDevice) initialize() {
	handle, err := purego.Dlopen(
		"/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics",
		purego.RTLD_NOW|purego.RTLD_LOCAL,
	)
	if err != nil {
		d.err = err
		return
	}
	address, err := purego.Dlsym(handle, "CGWarpMouseCursorPosition")
	if err != nil {
		d.err = err
		return
	}
	purego.RegisterFunc(&d.warp, address)
}

func (d *darwinCursorDevice) initializeSampling() {
	graphics, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	foundation, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	for _, symbol := range []struct {
		handle uintptr
		name   string
		fn     any
	}{
		{graphics, "CGEventCreate", &d.newEvent},
		{graphics, "CGEventGetLocation", &d.location},
		{foundation, "CFRelease", &d.release},
	} {
		address, err := purego.Dlsym(symbol.handle, symbol.name)
		if err != nil {
			return
		}
		purego.RegisterFunc(symbol.fn, address)
	}
}

func (d *darwinCursorDevice) cursorPosition() (float64, float64, bool) {
	d.sampleOnce.Do(d.initializeSampling)
	if d.newEvent == nil || d.location == nil || d.release == nil {
		return 0, 0, false
	}
	event := d.newEvent(0)
	if event == 0 {
		return 0, 0, false
	}
	point := d.location(event)
	d.release(event)
	return point.x, point.y, true
}

// CoreGraphics desktop coordinates use points, whereas the framebuffer uses pixels.
func nativeCursorPixelScale(deviceScale float64) float64 { return deviceScale }

func (d *darwinCursorDevice) SetPosition(x, y int32) error {
	if d == nil {
		return runtime.UnsupportedDevice("cursor positioning")
	}
	d.once.Do(d.initialize)
	if d.err != nil || d.warp == nil {
		return fmt.Errorf("%w: CoreGraphics cursor positioning: %v", runtime.ErrUnsupportedDevice, d.err)
	}
	if result := d.warp(darwinCGPoint{x: float64(x), y: float64(y)}); result != 0 {
		return fmt.Errorf("%w: CGWarpMouseCursorPosition returned %d", runtime.ErrUnsupportedDevice, result)
	}
	return nil
}

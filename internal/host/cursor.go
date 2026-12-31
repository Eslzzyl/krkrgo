package host

import (
	"math"

	"github.com/hajimehoshi/ebiten/v2"

	runtime "github.com/eslzzyl/krkrgo/internal/runtime"
	"github.com/eslzzyl/krkrgo/internal/tjs"
)

// gameCursorDevice preserves desktop-coordinate warping while providing the
// runtime with the presentation transform for the one hosted game window.
type gameCursorDevice struct {
	runtime.CursorDevice
	game      *Game
	transform cursorTransform
	valid     bool
}

var _ runtime.CursorCoordinateMapper = (*gameCursorDevice)(nil)

type cursorTransform struct {
	originX, originY float64
	scale            float64 // native desktop units per runtime logical pixel
}

// cursorPresentationTransform uses a matching pair of native desktop and
// Ebitengine logical cursor positions as an anchor. This avoids inferring
// monitor origins or window decorations from monitor-relative WindowPosition.
func cursorPresentationTransform(desktopX, desktopY, cursorX, cursorY float64, framebufferWidth, framebufferHeight, layoutWidth, layoutHeight int, outputScale int, nativePixelScale float64) (cursorTransform, bool) {
	if framebufferWidth <= 0 || framebufferHeight <= 0 || layoutWidth <= 0 || layoutHeight <= 0 || outputScale <= 0 || nativePixelScale <= 0 || math.IsNaN(cursorX) || math.IsNaN(cursorY) || math.IsInf(cursorX, 0) || math.IsInf(cursorY, 0) {
		return cursorTransform{}, false
	}
	fit := math.Min(float64(framebufferWidth)/float64(layoutWidth), float64(framebufferHeight)/float64(layoutHeight)) / nativePixelScale
	return cursorTransform{
		originX: desktopX - cursorX*fit,
		originY: desktopY - cursorY*fit,
		scale:   fit * float64(outputScale),
	}, true
}

// refresh snapshots the mapping once before input dispatch. In particular,
// script-triggered cursor warps must not change the mapping mid-update.
func (d *gameCursorDevice) refresh() {
	if d == nil || d.game == nil {
		return
	}
	d.valid = false
	sampler, ok := d.CursorDevice.(interface {
		cursorPosition() (float64, float64, bool)
	})
	if !ok {
		return
	}
	monitor := ebiten.Monitor()
	if monitor == nil {
		return
	}
	deviceScale := monitor.DeviceScaleFactor()
	if deviceScale <= 0 {
		return
	}
	width, height := ebiten.WindowSize()
	if ebiten.IsFullscreen() {
		width, height = monitor.Size()
	}
	layoutWidth, layoutHeight := d.game.Layout(0, 0)
	x, y, ok := sampler.cursorPosition()
	if !ok {
		return
	}
	cx, cy := ebiten.CursorPositionF()
	d.transform, d.valid = cursorPresentationTransform(x, y, cx, cy,
		int(math.Round(float64(width)*deviceScale)), int(math.Round(float64(height)*deviceScale)),
		layoutWidth, layoutHeight, d.game.outputScale, nativeCursorPixelScale(deviceScale))
}

func cursorCoordinate(value float64) int32 {
	if value >= math.MaxInt32 {
		return math.MaxInt32
	}
	if value <= math.MinInt32 {
		return math.MinInt32
	}
	return int32(math.Round(value))
}

func (d *gameCursorDevice) fallback(windowID uint64) (int32, int32) {
	if d != nil && d.game != nil && d.game.session != nil && d.game.session.Services != nil {
		if window := d.game.session.Services.Window(tjs.ObjectID(windowID)); window != nil {
			r := window.ClientRect()
			return r[0], r[1]
		}
	}
	return 0, 0
}

func (d *gameCursorDevice) ClientToScreen(windowID uint64, x, y int32) (int32, int32) {
	if d != nil && d.valid && d.game != nil && windowID == d.game.windowID {
		return cursorCoordinate(d.transform.originX + float64(x)*d.transform.scale), cursorCoordinate(d.transform.originY + float64(y)*d.transform.scale)
	}
	left, top := d.fallback(windowID)
	return cursorCoordinate(float64(left) + float64(x)), cursorCoordinate(float64(top) + float64(y))
}

func (d *gameCursorDevice) ScreenToClient(windowID uint64, x, y int32) (int32, int32) {
	if d != nil && d.valid && d.game != nil && windowID == d.game.windowID {
		return cursorCoordinate((float64(x) - d.transform.originX) / d.transform.scale), cursorCoordinate((float64(y) - d.transform.originY) / d.transform.scale)
	}
	left, top := d.fallback(windowID)
	return cursorCoordinate(float64(x) - float64(left)), cursorCoordinate(float64(y) - float64(top))
}

package runtime

import (
	"testing"

	"github.com/eslzzyl/krkrgo/internal/tjs"
	"golang.org/x/image/font/basicfont"
)

func TestSessionInputDispatchesButtonLayerMouseEvents(t *testing.T) {
	session := NewSession(DefaultServices(), 50_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-input-test>", `
class TestWindow extends Window {
	function TestWindow() { super.Window(); }
	function onMouseDown(x, y, button, shift) {
		window.windowDown++;
		super.onMouseDown(...);
	}
}
class TestButton extends Layer {
	var pressed = false;
	function TestButton(win, parent) {
		super.Layer(win, parent);
		setPos(10, 10);
		setSize(10, 10);
		visible = true;
		hitThreshold = 0;
	}
	function onMouseEnter() {
		update();
		super.onMouseEnter(...);
	}
	function onMouseDown(x, y, button, shift) {
		pressed = true;
		window.downX = x;
		window.downY = y;
		super.onMouseDown(...);
	}
	function onMouseUp(x, y, button, shift) {
		if(pressed && button == 0) window.process("1.ks", "*1", true);
		pressed = false;
		super.onMouseUp(...);
	}
}
window = new TestWindow();
window.launched = "";
window.downX = -1;
window.downY = -1;
window.windowDown = 0;
window.process = function(storage, target, count) { window.launched = storage + "|" + target; };
root = new Layer(window);
root.setSize(40, 40);
root.visible = true;
button = new TestButton(window, root);
button.update();
button.update(0, 0, 0, 0);
var invalidUpdate = false;
try { button.update(0, 0, 0); } catch(e) { invalidUpdate = true; }
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	windowID := windowValue.ObjectRef().Object
	windowState := session.Services.Window(tjs.ObjectID(windowID))
	if windowState == nil {
		t.Fatal("window state missing")
	}
	hit := session.Services.Layer(tjs.ObjectID(windowState.primaryLayer)).HitTest(15, 16)
	if hit == nil {
		t.Fatal("primary layer hit test returned nil")
	}
	if err := session.Input(windowID, PointerMove(15, 16)); err != nil {
		t.Fatal(err)
	}
	if err := session.Input(windowID, PointerDown(15, 16, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := session.Input(windowID, PointerUp(15, 16, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if primary := session.Services.Layer(tjs.ObjectID(windowState.primaryLayer)); primary.CursorX != 15 || primary.CursorY != 16 {
		t.Fatalf("primary cursor = (%d, %d), want (15, 16)", primary.CursorX, primary.CursorY)
	}
	result, err := session.Evaluate(`[window.launched,window.downX,window.downY,window.windowDown,button.pressed,invalidUpdate].join('|')`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := result.Text(), "1.ks|*1|5|6|1|0|1"; got != want {
		t.Fatalf("button input result = %q, want %q", got, want)
	}
}

func TestPointerMovePreservesDeferredGPUImage(t *testing.T) {
	session := NewSession(DefaultServices(), 50_000)
	defer session.Close()
	session.Services.gpuCapture = true
	if _, err := session.executeSource("<pointer-move-gpu-image-test>", `
window = new Window();
root = new Layer(window);
root.setSize(40, 40);
root.visible = true;
source = new Layer(window, root);
source.setImageSize(2, 1);
source.fillRect(0, 0, 2, 1, 0xff204060);
source.visible = false;
image = new Layer(window, root);
image.setPos(10, 10);
image.setImageSize(10, 10);
image.visible = true;
image.stretchCopy(0, 0, 10, 10, source, 0, 0, 2, 1, stFastLinear);
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	windowState := session.Services.Window(tjs.ObjectID(windowValue.ObjectRef().Object))
	if windowState == nil {
		t.Fatal("window state missing")
	}
	imageValue, err := session.Evaluate("image")
	if err != nil {
		t.Fatal(err)
	}
	imageLayer := session.Services.Layer(tjs.ObjectID(imageValue.ObjectRef().Object))
	if imageLayer == nil || imageLayer.gpuStretch == nil {
		t.Fatal("GPU stretch was not deferred")
	}
	if err := session.Input(windowValue.ObjectRef().Object, PointerMove(12, 12)); err != nil {
		t.Fatal(err)
	}
	if imageLayer.gpuStretch == nil {
		t.Fatal("pointer move materialized the deferred GPU stretch")
	}
}

func TestPointerMovePreservesDeferredGPUImageOps(t *testing.T) {
	session := NewSession(DefaultServices(), 50_000)
	defer session.Close()
	session.Services.gpuCapture = true
	if _, err := session.executeSource("<pointer-move-gpu-image-ops-test>", `
window = new Window();
root = new Layer(window);
root.setSize(40, 40);
root.visible = true;
source = new Layer(window, root);
source.setImageSize(2, 1);
source.fillRect(0, 0, 2, 1, 0xff204060);
source.visible = false;
image = new Layer(window, root);
image.setPos(10, 10);
image.setImageSize(2, 1);
image.hitThreshold = 1;
image.visible = true;
image.copyRect(0, 0, source, 0, 0, 2, 1);
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	imageValue, err := session.Evaluate("image")
	if err != nil {
		t.Fatal(err)
	}
	imageLayer := session.Services.Layer(tjs.ObjectID(imageValue.ObjectRef().Object))
	if imageLayer == nil || len(imageLayer.gpuImageOps) != 1 {
		t.Fatalf("GPU image operations were not deferred: %#v", imageLayer)
	}
	if err := session.Input(windowValue.ObjectRef().Object, PointerMove(10, 10)); err != nil {
		t.Fatal(err)
	}
	if len(imageLayer.gpuImageOps) != 1 {
		t.Fatalf("pointer move materialized GPU image operations: %d", len(imageLayer.gpuImageOps))
	}
}

func TestLayerReleaseCaptureClearsWindowMouseCapture(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-release-capture>", `
window = new Window();
root = new Layer(window);
root.setSize(40, 40);
root.visible = true;
root.hitThreshold = 0;
button = new Layer(window, root);
button.setPos(10, 10);
button.setSize(10, 10);
button.visible = true;
button.hitThreshold = 0;
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	windowID := windowValue.ObjectRef().Object
	windowState := session.Services.Window(windowID)
	if windowState == nil {
		t.Fatal("window state missing")
	}
	if err := session.Input(uint64(windowID), PointerDown(15, 15, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if windowState.mouseCapture[0] == 0 {
		t.Fatal("mouse capture was not recorded")
	}
	if _, err := session.Evaluate("window.primaryLayer.releaseCapture()"); err != nil {
		t.Fatal(err)
	}
	if windowState.mouseCapture != [5]LayerID{} {
		t.Fatalf("mouse capture after release = %v, want empty", windowState.mouseCapture)
	}
}

func TestLayerUpdateDispatchesOnPaintAtFrameCapture(t *testing.T) {
	session := NewSession(DefaultServices(), 10_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-on-paint>", `
class PaintProbe extends Layer {
	var paints = 0;
	function PaintProbe(win) { super.Layer(win, null); setSize(4, 4); }
	function onPaint() { paints++; super.onPaint(...); }
}
window = new Window();
paintLayer = new PaintProbe(window);
paintLayer.update();
`, false); err != nil {
		t.Fatal(err)
	}
	result, err := session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Text(); got != "0" {
		t.Fatalf("onPaint before capture = %s, want 0", got)
	}
	if _, err := session.Frame(); err != nil {
		t.Fatal(err)
	}
	result, err = session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Text(); got != "1" {
		t.Fatalf("onPaint after one update = %s, want 1", got)
	}
	if _, err := session.Frame(); err != nil {
		t.Fatal(err)
	}
	result, err = session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Text(); got != "1" {
		t.Fatalf("onPaint repeated without update = %s, want 1", got)
	}
	if _, err := session.Evaluate("paintLayer.update()"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Frame(); err != nil {
		t.Fatal(err)
	}
	result, err = session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Text(); got != "2" {
		t.Fatalf("onPaint after second update = %s, want 2", got)
	}
}

func TestSessionInputRunsOnHitTestAndPreservesNestedHitState(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-on-hit-test>", `
class HitTestRoot extends Layer {
	function HitTestRoot(win) {
		super.Layer(win, null);
		setSize(20, 20);
		visible = true;
		hitThreshold = 0;
	}
	function onMouseDown(x, y, button, shift) {
		window.rootDown++;
		super.onMouseDown(...);
	}
}
class HitTestProbe extends Layer {
	function HitTestProbe(win) {
		super.Layer(win, null);
		setSize(20, 20);
		visible = true;
		hitThreshold = 0;
	}
	function onHitTest(x, y, hit) {
		return super.onHitTest(x, y, false);
	}
}
class HitTestOverlay extends Layer {
	function HitTestOverlay(win, parent) {
		super.Layer(win, parent);
		setSize(20, 20);
		visible = true;
		hitThreshold = 0;
	}
	function onHitTest(x, y, hit) {
		window.overlayHitTests++;
		window.nestedProbeRejected = probe.getLayerAt(x, y) === null;
		if(window.passThrough) return super.onHitTest(x, y, false);
	}
	function onMouseDown(x, y, button, shift) {
		window.overlayDown++;
		super.onMouseDown(...);
	}
}
window = new Window();
window.rootDown = 0;
window.overlayDown = 0;
window.overlayHitTests = 0;
window.passThrough = false;
root = new HitTestRoot(window);
probe = new HitTestProbe(window);
overlay = new HitTestOverlay(window, root);
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	windowID := uint64(windowValue.ObjectRef().Object)
	result, err := session.Evaluate("root.getLayerAt(2,2) === overlay && window.nestedProbeRejected")
	if err != nil {
		t.Fatal(err)
	}
	truth, truthErr := result.Truth()
	if truthErr != nil {
		t.Fatal(truthErr)
	}
	if !truth {
		t.Fatal("getLayerAt ignored onHitTest or nested hit-test state")
	}
	if _, err := session.Evaluate("window.passThrough = true"); err != nil {
		t.Fatal(err)
	}
	if err := session.Input(windowID, PointerDown(2, 2, 0, 0)); err != nil {
		t.Fatal(err)
	}
	result, err = session.Evaluate(`[window.rootDown,window.overlayDown,window.overlayHitTests].join('|')`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := result.Text(), "1|0|2"; got != want {
		t.Fatalf("script hit-test input result = %q, want %q", got, want)
	}
}

func TestKAGTextTagBuildsClickableProvinceGeometry(t *testing.T) {
	services := DefaultServices()
	if err := services.RegisterFontFace("LinkTest", basicfont.Face7x13); err != nil {
		t.Fatal(err)
	}
	session := NewSession(services, 50_000)
	defer session.Close()
	if _, err := session.executeSource("<kag-link-province-test>", `
Plugins.link("plugin/KAGParser.dll");
class KAGLinkLayer extends Layer {
	var clicks = 0;
	var provinceAtClick = 0;
	function KAGLinkLayer(win) {
		super.Layer(win, null);
		setSize(80, 24);
		visible = true;
		hitType = htProvince;
		font.face = "LinkTest";
		font.height = 13;
	}
	function onTag(elm) {
		if(elm.tagname == "link") linkOpen = true;
		else if(elm.tagname == "ch") {
			var cw = font.getTextWidth(elm.text);
			drawText(10 + linkWidth, 2, elm.text, 0xffffff, 255, true);
			if(linkOpen) {
				face = dfProvince;
				fillRect(10 + linkWidth, 0, cw, 14, 1);
				face = dfAuto;
			}
			linkWidth += cw;
			linkText += elm.text;
		} else if(elm.tagname == "endlink") linkOpen = false;
	}
	function onMouseDown(x, y, button, shift) {
		provinceAtClick = getProvincePixel(x, y);
		clicks++;
		super.onMouseDown(...);
	}
}
window = new Window();
linkWidth = 0;
linkText = "";
linkLayer = new KAGLinkLayer(window);
parser = new KAGParser();
parser.ignoreCR = true;
parser.loadScenario("link.ks", "[link]go[endlink]");
linkLayer.onTag(parser.getNextTag());
linkLayer.onTag(parser.getNextTag());
linkLayer.onTag(parser.getNextTag());
linkLayer.onTag(parser.getNextTag());
ignoredCR = parser.getNextTag() === void;
`, false); err != nil {
		t.Fatal(err)
	}
	widthValue, err := session.Evaluate("linkWidth")
	if err != nil {
		t.Fatal(err)
	}
	width, err := widthValue.Int()
	if err != nil || width <= 0 {
		t.Fatalf("real glyph layout width = %d, %v", width, err)
	}
	textValue, err := session.Evaluate("linkText")
	if err != nil || textValue.Text() != "go" {
		t.Fatalf("legacy ch sequence = %q, %v; want one event per character yielding go", textValue.Text(), err)
	}
	ignoredCR, err := session.Evaluate("ignoredCR")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ignoredCR.Truth(); !ok {
		t.Fatal("KAGParser.getNextTag did not honor ignoreCR=true")
	}
	layerValue, err := session.Evaluate("linkLayer")
	if err != nil {
		t.Fatal(err)
	}
	layer := services.Layer(tjs.ObjectID(layerValue.ObjectRef().Object))
	insideX, insideY := int32(10+width/2), int32(5)
	outsideX := int32(10 + width)
	inside := layer != nil && insideX < layer.ProvinceWidth && insideY < layer.ProvinceHeight &&
		layer.Province[int(insideY*layer.ProvinceWidth+insideX)] == 1
	outside := layer != nil && outsideX < layer.ProvinceWidth && insideY < layer.ProvinceHeight &&
		layer.Province[int(insideY*layer.ProvinceWidth+outsideX)] != 0
	if !inside || outside {
		t.Fatalf("text-driven Province geometry inside=%t outside=%t width=%d", inside, outside, width)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	windowID := windowValue.ObjectRef().Object
	if err := session.Input(windowID, PointerDown(int32(10+width/2), 5, 0, 0)); err != nil {
		t.Fatal(err)
	}
	clicked, err := session.Evaluate("linkLayer.clicks == 1 && linkLayer.provinceAtClick == 1")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := clicked.Truth(); !ok {
		t.Fatal("pointer-down inside the KAG text Province did not dispatch to the link layer")
	}
	if err := session.Input(windowID, PointerUp(int32(10+width/2), 5, 0, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestKAGGetNextTagEmitsLegacyTextAndRSequence(t *testing.T) {
	session := NewSession(DefaultServices(), 50_000)
	defer session.Close()
	if _, err := session.executeSource("<kag-legacy-text-test>", `
Plugins.link("plugin/KAGParser.dll");
parser = new KAGParser();
parser.ignoreCR = false;
parser.loadScenario("legacy.ks", "xy\nz");
a = parser.getNextTag();
saved = parser.store();
parser.restore(saved);
b = parser.getNextTag();
c = parser.getNextTag();
d = parser.getNextTag();
e = parser.getNextTag();
function tagName(value) { return value === void ? "void" : value.tagname; }
function textValue(value) { return value === void ? "" : value.text; }
legacyNames = [tagName(a),tagName(b),tagName(c),tagName(d),tagName(e)].join("|");
legacyText = textValue(a) + textValue(b) + textValue(c) + textValue(d) + textValue(e);
parser.ignoreCR = true;
parser.loadScenario("ignore.ks", "x\ny");
ignoredFirst = parser.getNextTag();
ignoredSecond = parser.getNextTag();
ignoredEnd = parser.getNextTag() === void;
parser.loadScenario("native-state.ks", "[locate x=1000 y=400]\n[button]");
parser.ignoreCR = true;
nativeState = parser.store();
parser.ignoreCR = false;
parser.restore(nativeState);
restoredIgnoreCR = parser.ignoreCR;
firstNativeTag = parser.getNextTag();
secondNativeTag = parser.getNextTag();
nativeTagEnd = parser.getNextTag() === void;
defaultNativeProperties = parser.processSpecialTags && !parser.multiLineTagEnabled && parser.debugLevel == 1;
parser.processSpecialTags = false;
parser.multiLineTagEnabled = true;
parser.debugLevel = 2;
setNativeProperties = !parser.processSpecialTags && parser.multiLineTagEnabled && parser.debugLevel == 2;
`, false); err != nil {
		t.Fatal(err)
	}
	for expression, want := range map[string]string{
		"legacyNames": "ch|ch|r|ch|void",
		"legacyText":  "xyz",
	} {
		value, err := session.Evaluate(expression)
		if err != nil {
			t.Fatal(err)
		}
		if value.Text() != want {
			t.Fatalf("%s = %q, want %q", expression, value.Text(), want)
		}
	}
	ignored, err := session.Evaluate(`ignoredFirst.tagname == "ch" && ignoredSecond.tagname == "ch" && ignoredEnd`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ignored.Truth(); !ok {
		t.Fatal("ignoreCR=true did not omit the line-ending r event")
	}
	nativeProperties, err := session.Evaluate(`restoredIgnoreCR && firstNativeTag.tagname == "locate" && secondNativeTag.tagname == "button" && nativeTagEnd`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := nativeProperties.Truth(); !ok {
		t.Fatal("ignoreCR did not survive restore while consecutive locate/button tags skipped the physical newline")
	}
	boundProperties, err := session.Evaluate(`defaultNativeProperties && setNativeProperties`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := boundProperties.Truth(); !ok {
		t.Fatal("KAGParser property defaults or writable native bindings differ")
	}
}

func TestDerivedLayerWithSuperConstructorMutatesNativeLayer(t *testing.T) {
	session := NewSession(DefaultServices(), 100_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-with-super-test>", `
class TestBaseLayer extends Layer {
	function TestBaseLayer(win, parent, width, height) {
		super.Layer(win, parent);
		with(super) {
			.setSize(width, height);
			.setPos(0, 0);
			.visible = 1;
			.opacity = 255;
			.fillRect(0, 0, width, height, 0);
		}
	}
}
window = new Window();
root = new TestBaseLayer(window, null, 4, 4);
child = new TestBaseLayer(window, root, 1, 1);
`, false); err != nil {
		t.Fatal(err)
	}
	rootValue, err := session.Evaluate("root")
	if err != nil {
		t.Fatal(err)
	}
	childValue, err := session.Evaluate("child")
	if err != nil {
		t.Fatal(err)
	}
	rootState := session.Services.Layer(tjs.ObjectID(rootValue.ObjectRef().Object))
	childState := session.Services.Layer(tjs.ObjectID(childValue.ObjectRef().Object))
	if rootState == nil || rootState.Bounds.Width != 4 || rootState.Bounds.Height != 4 || !rootState.Visible {
		t.Fatalf("root layer state = %+v", rootState)
	}
	if childState == nil || childState.Parent != rootState || childState.Bounds.Width != 1 ||
		childState.Bounds.Height != 1 || !childState.Visible {
		t.Fatalf("child layer state = %+v", childState)
	}
	if got := rootState.RGBA[:4]; got[0] != 0 || got[1] != 0 || got[2] != 0 {
		t.Fatalf("root fill pixel = %v, want black", got)
	}
}
func TestGetLayerAtOffLayerProbePreservesDeferredMotion(t *testing.T) {
	session := NewSession(DefaultServices(), 50_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-off-layer-motion-test>", `
window = new Window();
root = new Layer(window);
root.setSize(40, 40);
root.eventTransparent = true;
image = new Layer(window, root);
image.setPos(10, 10);
image.setSize(2, 1);
image.setImageSize(2, 1);
image.setClip(0, 0, 1, 1);
image.visible = true;
`, false); err != nil {
		t.Fatal(err)
	}
	windowValue, err := session.Evaluate("window")
	if err != nil {
		t.Fatal(err)
	}
	imageValue, err := session.Evaluate("image")
	if err != nil {
		t.Fatal(err)
	}
	imageLayer := session.Services.Layer(tjs.ObjectID(imageValue.ObjectRef().Object))
	if imageLayer == nil {
		t.Fatal("image layer state missing")
	}
	motion := &RenderMotion{Width: 2, Height: 1, Draws: []RenderMotionDraw{{
		Width: 2, Height: 1, A: 1, D: 1, Opacity: 255,
		RGBA: []byte{0x11, 0x22, 0x33, 255, 0x44, 0x55, 0x66, 255},
	}}}
	if err := imageLayer.setDeferredMotion(2, 1, motion); err != nil {
		t.Fatal(err)
	}
	// A probe inside the root but outside the image must keep the deferred
	// motion instead of rasterizing it just to be rejected.
	if result, err := session.Evaluate("root.getLayerAt(5, 5) === null && root.getLayerAt(11, 10) === null"); err != nil {
		t.Fatal(err)
	} else if truth, err := result.Truth(); err != nil {
		t.Fatal(err)
	} else if !truth {
		t.Fatal("getLayerAt(5,5) hit outside the image layer")
	}
	if imageLayer.gpuMotion == nil {
		t.Fatal("off-layer getLayerAt materialized the deferred motion")
	}
	if err := session.Input(windowValue.ObjectRef().Object, PointerMove(5, 5)); err != nil {
		t.Fatal(err)
	}
	if imageLayer.gpuMotion == nil {
		t.Fatal("off-layer pointer move materialized the deferred motion")
	}
	// Event transparency is a geometry-only rejection too.
	imageLayer.EventTransparent = true
	if result, err := session.Evaluate("root.getLayerAt(10, 10) === null"); err != nil {
		t.Fatal(err)
	} else if truth, err := result.Truth(); err != nil {
		t.Fatal(err)
	} else if !truth {
		t.Fatal("event-transparent layer accepted a hit")
	}
	if imageLayer.gpuMotion == nil {
		t.Fatal("event-transparent getLayerAt materialized the deferred motion")
	}
	// An in-image probe still consults the pixels and hits on opaque alpha.
	imageLayer.EventTransparent = false
	if result, err := session.Evaluate("root.getLayerAt(10, 10) === image"); err != nil {
		t.Fatal(err)
	} else if truth, err := result.Truth(); err != nil {
		t.Fatal(err)
	} else if !truth {
		t.Fatal("in-image getLayerAt missed the deferred motion layer")
	}
	if imageLayer.gpuMotion != motion || len(imageLayer.RGBA) != 0 {
		t.Fatalf("in-image hit state = motion:%p rgba:%v", imageLayer.gpuMotion, imageLayer.RGBA)
	}
}

func TestDeferredMotionInputHitMatchesMaterialization(t *testing.T) {
	services := DefaultServices()
	base := []RenderMotionDraw{
		{Width: 3, Height: 2, A: 1, D: 1, TX: 1, TY: 1, Opacity: 180,
			RGBA: []byte{255, 0, 0, 255, 0, 0, 0, 0, 0, 255, 0, 128, 0, 0, 0, 0, 0, 0, 255, 255, 0, 0, 0, 0}},
		{Width: 2, Height: 1, A: 1, D: 1, TX: 2, TY: 1, Opacity: 160, Blend: MotionBlendScreen,
			RGBA: []byte{10, 20, 30, 160, 20, 30, 40, 200}},
	}
	cases := []struct {
		name     string
		motion   *RenderMotion
		province bool
		retained bool
	}{
		{"translated-overlap-nearest", &RenderMotion{Scale: 2, Filter: 0, Draws: base}, false, true},
		{"translated-overlap-linear", &RenderMotion{Scale: 2, Filter: 1, Draws: base}, false, true},
		{"province", &RenderMotion{Scale: 2, Draws: base}, true, false},
		{"scaled-fallback", &RenderMotion{Draws: []RenderMotionDraw{{Width: 2, Height: 1, A: 2, D: 1, Opacity: 255, RGBA: []byte{1, 2, 3, 255, 4, 5, 6, 0}}}}, false, false},
		{"fractional-filter-fallback", &RenderMotion{Filter: 1, Draws: []RenderMotionDraw{{Width: 2, Height: 1, A: 1, D: 1, TX: 0.5, Opacity: 255, RGBA: []byte{1, 2, 3, 255, 4, 5, 6, 0}}}}, false, false},
		{"viewport-fallback", &RenderMotion{Draws: []RenderMotionDraw{{Width: 1, Height: 1, A: 1, D: 1, HasViewport: true, Opacity: 255, RGBA: []byte{1, 2, 3, 255}}}}, false, false},
		{"mesh-fallback", &RenderMotion{Draws: []RenderMotionDraw{{Width: 1, Height: 1, A: 1, D: 1, Vertices: []MotionVertex{{}}, Opacity: 255, RGBA: []byte{1, 2, 3, 255}}}}, false, false},
		{"group-fallback", &RenderMotion{Draws: base, Items: []RenderMotionItem{{Group: &RenderMotionGroup{}}}}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, threshold := range []int{1, 100, 127, 128, 159, 160, 200, 256} {
				for y := int32(0); y < 4; y++ {
					for x := int32(0); x < 5; x++ {
						makeLayer := func() *Layer {
							layer := NewLayer(0)
							layer.Opacity = 200
							layer.HitThreshold = threshold
							if err := layer.setDeferredMotion(5, 4, tc.motion); err != nil {
								t.Fatal(err)
							}
							if tc.province {
								layer.Hit = HitProvince
								layer.ProvinceWidth, layer.ProvinceHeight = 5, 4
								layer.Province = make([]byte, 20)
								layer.Province[0], layer.Province[6] = 1, 1
							}
							return layer
						}
						reference := makeLayer()
						if err := reference.materializeGPUMotion(); err != nil {
							t.Fatal(err)
						}
						want, err := services.hitTestLayer(nil, reference, x, y, nil)
						if err != nil {
							t.Fatal(err)
						}
						layer := makeLayer()
						got, err := services.hitTestLayer(nil, layer, x, y, nil)
						if err != nil {
							t.Fatal(err)
						}
						if (got != nil) != (want != nil) {
							t.Fatalf("pixel (%d,%d), threshold %d: hit=%v, materialized=%v", x, y, threshold, got != nil, want != nil)
						}
						if (layer.gpuMotion != nil) != tc.retained {
							t.Fatalf("pixel (%d,%d), threshold %d: retained=%v, want %v", x, y, threshold, layer.gpuMotion != nil, tc.retained)
						}
					}
				}
			}
		})
	}
}

func TestDeferredMotionInputHitReportsInvalidOffPixelDraw(t *testing.T) {
	layer := NewLayer(0)
	motion := &RenderMotion{Draws: []RenderMotionDraw{{Width: 1, Height: 1, A: 1, D: 1, TX: 20, Opacity: 255}}}
	if err := layer.setDeferredMotion(2, 1, motion); err != nil {
		t.Fatal(err)
	}
	if _, err := DefaultServices().hitTestLayer(nil, layer, 0, 0, nil); err == nil {
		t.Fatal("invalid off-pixel source did not report a materialization error")
	}
}

func TestDeferredMotionHitRunsOnHitTestOnlyForAcceptedPixels(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	defer session.Close()
	if _, err := session.executeSource("<motion-hit-event>", `
class MotionHitLayer extends Layer {
	function MotionHitLayer(win, parent) { super.Layer(win, parent); setSize(2, 1); visible = true; }
	function onHitTest(x, y, hit) { window.hitCalls++; return super.onHitTest(x, y, false); }
}
window = new Window();
window.hitCalls = 0;
root = new Layer(window); root.setSize(2, 1); root.eventTransparent = true;
image = new MotionHitLayer(window, root);
`, false); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("image")
	if err != nil {
		t.Fatal(err)
	}
	layer := session.Services.Layer(tjs.ObjectID(value.ObjectRef().Object))
	motion := &RenderMotion{Draws: []RenderMotionDraw{{Width: 2, Height: 1, A: 1, D: 1, Opacity: 255, RGBA: []byte{1, 2, 3, 255, 0, 0, 0, 0}}}}
	if err := layer.setDeferredMotion(2, 1, motion); err != nil {
		t.Fatal(err)
	}
	result, err := session.Evaluate("root.getLayerAt(1, 0) === null && window.hitCalls === 0 && root.getLayerAt(0, 0) === null && window.hitCalls === 1")
	if err != nil {
		t.Fatal(err)
	}
	if truth, err := result.Truth(); err != nil || !truth {
		t.Fatalf("hit callback result = %v, error = %v", truth, err)
	}
	if layer.gpuMotion != motion {
		t.Fatal("hit callback materialized deferred motion")
	}
}

func TestGetLayerAtHitsChildExtendingOutsideParent(t *testing.T) {
	session := NewSession(DefaultServices(), 20_000)
	defer session.Close()
	if _, err := session.executeSource("<layer-child-outside-parent-test>", `
window = new Window();
root = new Layer(window);
root.setSize(40, 40);
root.eventTransparent = true;
parent = new Layer(window, root);
parent.setSize(4, 4);
parent.visible = true;
child = new Layer(window, parent);
child.setPos(5, 5);
child.setSize(3, 3);
child.setImageSize(3, 3);
child.visible = true;
child.fillRect(0, 0, 3, 3, 0xff00ff00);
`, false); err != nil {
		t.Fatal(err)
	}
	for _, point := range []string{"(5, 5)", "(6, 7)", "(7, 7)"} {
		result, err := session.Evaluate("root.getLayerAt" + point + " === child")
		if err != nil {
			t.Fatal(err)
		}
		truth, err := result.Truth()
		if err != nil {
			t.Fatal(err)
		}
		if !truth {
			t.Fatalf("getLayerAt%s missed the child extending outside its parent", point)
		}
	}
	result, err := session.Evaluate("root.getLayerAt(4, 4) === null && root.getLayerAt(8, 8) === null")
	if err != nil {
		t.Fatal(err)
	}
	truth, err := result.Truth()
	if err != nil {
		t.Fatal(err)
	}
	if !truth {
		t.Fatal("getLayerAt hit outside the child extent")
	}
}

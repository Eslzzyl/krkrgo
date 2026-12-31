package runtime

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestCaptureRenderPlanTreeAndHashes(t *testing.T) {
	root := NewRootLayer(1, 32, 24)
	root.SetPosition(4, 5)
	binder := NewLayer(2)
	if err := binder.SetType(LayerBinder); err != nil {
		t.Fatal(err)
	}
	binder.SetPosition(3, 4)
	binder.SetClip(Rect{X: 1, Y: 2, Width: 5, Height: 6})
	binder.SetImagePosition(7, 8)
	child := NewLayer(3)
	if err := child.SetBounds(Rect{Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	child.SetPosition(6, 7)
	if err := child.SetRGBA(3, 3, make([]byte, 3*3*4)); err != nil {
		t.Fatal(err)
	}
	if err := child.SetImagePosition(-1, -1); err != nil {
		t.Fatal(err)
	}
	if err := binder.AddChild(child); err != nil {
		t.Fatal(err)
	}
	last := NewLayer(4)
	if err := last.SetRGBA(1, 1, []byte{40, 50, 60, 255}); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(binder); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(last); err != nil {
		t.Fatal(err)
	}
	s := DefaultServices()
	s.Root = root
	p, err := s.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if !p.StateHashValid {
		t.Fatal("captured RenderPlan did not mark StateHashValid")
	}
	if len(p.Nodes) != 4 || len(p.ChildIndices) != 3 {
		t.Fatalf("topology = %d nodes, %v", len(p.Nodes), p.ChildIndices)
	}
	for i, id := range []LayerID{1, 2, 3, 4} {
		if p.Nodes[i].ID != id {
			t.Errorf("node %d id=%d", i, id)
		}
	}
	if !bytes.Equal([]byte{2, 1, 3}, []byte{byte(p.ChildIndices[0]), byte(p.ChildIndices[1]), byte(p.ChildIndices[2])}) {
		t.Errorf("child indices=%v", p.ChildIndices)
	}
	if p.Nodes[0].ChildStart != 1 || p.Nodes[0].ChildCount != 2 || p.Nodes[1].ChildStart != 0 || p.Nodes[1].ChildCount != 1 {
		t.Errorf("child ranges=%+v %+v", p.Nodes[0], p.Nodes[1])
	}
	if p.Nodes[2].Bounds.X != 13 || p.Nodes[2].Bounds.Y != 16 || p.Nodes[2].ImageLeft != -1 || p.Nodes[2].ImageTop != -1 {
		t.Errorf("absolute/image offsets=%+v child=%+v", p.Nodes[2].Bounds, p.Nodes[2])
	}
	if !p.Nodes[1].ClipSet || p.Nodes[1].Clip != (Rect{X: 1, Y: 2, Width: 5, Height: 6}) {
		t.Errorf("clip=%+v set=%v", p.Nodes[1].Clip, p.Nodes[1].ClipSet)
	}
	oldImage, oldState := p.Nodes[2].ImageHash, p.StateHash
	child.RGBA[0]++
	p2, err := s.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if p2.Nodes[2].ImageHash == oldImage || p2.StateHash == oldState {
		t.Fatal("direct RGBA mutation did not change hashes")
	}
}
func TestCaptureRenderPlanReusesBackingStorage(t *testing.T) {
	root := NewRootLayer(1, 16, 16)
	child := NewLayer(2)
	if err := child.SetRGBA(2, 2, make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(child); err != nil {
		t.Fatal(err)
	}
	services := DefaultServices()
	services.Root = root
	var scratch RenderPlan
	first, err := services.captureRenderPlanInto(&scratch)
	if err != nil {
		t.Fatal(err)
	}
	firstNode, firstChild := &first.Nodes[0], &first.ChildIndices[0]
	second, err := services.captureRenderPlanInto(&scratch)
	if err != nil {
		t.Fatal(err)
	}
	if first.StateHashStable {
		t.Fatal("first RenderPlan capture was marked stable")
	}
	if !second.StateHashStable {
		t.Fatal("repeated RenderPlan capture was not marked stable")
	}
	if &second.Nodes[0] != firstNode {
		t.Fatal("render-plan node storage was not reused")
	}
	if &second.ChildIndices[0] != firstChild {
		t.Fatal("render-plan child-index storage was not reused")
	}
}

func TestTickForGPUPresentationDispatchesOnPaintAndCapturesFrame(t *testing.T) {
	session := NewSession(DefaultServices(), 10_000)
	defer session.Close()
	if _, err := session.executeSource("<gpu-on-paint>", `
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
	plan, err := session.TickForGPUPresentation(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Nodes) == 0 {
		t.Fatal("GPU render plan has no root node")
	}
	value, err := session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := value.Text(); got != "1" {
		t.Fatalf("GPU onPaint count = %s, want 1", got)
	}
	if _, err := session.Evaluate("paintLayer.update()"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.TickForGPUPresentation(16); err != nil {
		t.Fatal(err)
	}
	value, err = session.Evaluate("paintLayer.paints")
	if err != nil {
		t.Fatal(err)
	}
	if got := value.Text(); got != "2" {
		t.Fatalf("GPU onPaint count after second tick = %s, want 2", got)
	}
}
func TestTickForGPUPresentationReusesStaticPlanAndInvalidatesOnLayerChange(t *testing.T) {
	services := DefaultServices()
	root := NewRootLayer(1, 4, 4)
	if err := root.SetRGBA(4, 4, make([]byte, 4*4*4)); err != nil {
		t.Fatal(err)
	}
	child := NewLayer(2)
	if err := child.SetRGBA(2, 2, make([]byte, 2*2*4)); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(child); err != nil {
		t.Fatal(err)
	}
	services.SetRoot(root)
	session := NewSession(services, 10_000)
	defer session.Close()
	first, err := session.TickForGPUPresentation(0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := session.TickForGPUPresentation(16)
	if err != nil {
		t.Fatal(err)
	}
	if !second.StateHashStable || len(first.Nodes) != len(second.Nodes) ||
		&first.Nodes[0] != &second.Nodes[0] {
		t.Fatalf("static GPU plan was not reused: first=%+v second=%+v", first, second)
	}
	child.SetPosition(1, 0)
	third, err := session.TickForGPUPresentation(32)
	if err != nil {
		t.Fatal(err)
	}
	if third.StateHashStable || third.Nodes[1].Bounds.X != 1 {
		t.Fatalf("GPU plan cache did not invalidate after layer change: %+v", third.Nodes[1])
	}
}
func TestGPUPlanTracksVisibleVideoFrames(t *testing.T) {
	services := DefaultServices()
	services.SetRoot(NewRootLayer(1, 4, 2))
	session := NewSession(services, 10_000)
	defer session.Close()
	video := testVideo(t)
	if err := video.SetFrame(0); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	services.Videos[7] = video
	session.gpuCapture, services.gpuCapture = true, true
	capture := func(stable bool, count int) RenderPlan {
		t.Helper()
		if _, err := session.captureFrameFor(true, false); err != nil {
			t.Fatal(err)
		}
		plan := session.gpuPlan
		if plan.StateHashStable != stable || len(plan.Nodes) != count+1 {
			t.Fatalf("stable=%t nodes=%d, want stable=%t plus %d overlays", plan.StateHashStable, len(plan.Nodes), stable, count)
		}
		return plan
	}
	first := capture(false, 1).StateHash
	if capture(true, 1).StateHash != first {
		t.Fatal("same video frame changed the plan")
	}
	video.SetPosition(1, 0)
	if got := capture(false, 1).Nodes[1].Bounds.X; got != 1 {
		t.Fatalf("moved overlay at x=%d, want 1", got)
	}
	if err := video.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	if got := capture(false, 1).Nodes[1].RGBA[0]; got != 1 {
		t.Fatalf("stale overlay pixel %d", got)
	}
	services.Videos[3] = video
	if got := capture(false, 2).Nodes[1].ID; got != 3 {
		t.Fatalf("overlay order starts at %d, want 3", got)
	}
	capture(true, 2)
	delete(services.Videos, 7)
	capture(false, 1)
	video.SetVisible(false)
	capture(false, 0)
	capture(true, 0)
	video.SetVisible(true)
	capture(false, 1)
	if err := video.Pause(); err != nil {
		t.Fatal(err)
	}
	capture(false, 0)
}

func TestGPUPlanImageRevisionTracksLayerMutation(t *testing.T) {
	root := NewRootLayer(1, 2, 1)
	if err := root.SetRGBA(2, 1, []byte{1, 2, 3, 255, 4, 5, 6, 255}); err != nil {
		t.Fatal(err)
	}
	child := NewLayer(2)
	if err := child.SetRGBA(2, 1, []byte{10, 20, 30, 255, 40, 50, 60, 255}); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(child); err != nil {
		t.Fatal(err)
	}
	services := DefaultServices()
	services.Root = root
	services.gpuCapture = true
	first, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.SetRGBA(2, 1, []byte{99, 20, 30, 255, 40, 50, 60, 255}); err != nil {
		t.Fatal(err)
	}
	second, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if first.Nodes[1].ImageHash == second.Nodes[1].ImageHash {
		t.Fatal("GPU image revision did not change after layer mutation")
	}
}
func TestGPUPlanCacheTracksBitmapStretchSource(t *testing.T) {
	services := DefaultServices()
	root := NewRootLayer(1, 4, 1)
	if err := root.SetRGBA(4, 1, make([]byte, 4*4)); err != nil {
		t.Fatal(err)
	}
	source, err := newBitmap(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !root.deferGPUStretchCopy(nativeLayerImage{
		bitmap: source, width: 2, height: 1, pixels: source.RGBA,
	}, 4, 1, 2, 1, 1) {
		t.Fatal("bitmap GPU stretch was not deferred")
	}
	services.Root = root
	session := NewSession(services, 10_000)
	defer session.Close()
	first, err := session.TickForGPUPresentation(0)
	if err != nil {
		t.Fatal(err)
	}
	firstHash := first.Nodes[0].ImageHash
	if _, err := session.TickForGPUPresentation(16); err != nil {
		t.Fatal(err)
	}
	if !session.gpuPlan.StateHashStable {
		t.Fatal("unchanged bitmap stretch plan was not reused")
	}
	source.markDirty()
	third, err := session.TickForGPUPresentation(32)
	if err != nil {
		t.Fatal(err)
	}
	if third.StateHashStable || firstHash == third.Nodes[0].ImageHash {
		t.Fatal("bitmap stretch source mutation did not invalidate the GPU plan")
	}
}

func TestDeferredImageSourceRevisionUsesCapturedPixels(t *testing.T) {
	source, err := newBitmap(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	source.retainDeferredImageSource()
	captured := source.RGBA
	capturedRevision := source.imageRevision()
	source.ensureImageWritable()
	source.markDirty()
	if &source.RGBA[0] == &captured[0] {
		t.Fatal("bitmap writable copy did not detach the deferred source")
	}
	if got := deferredImageSourceRevision(nil, source, captured, capturedRevision); got != capturedRevision {
		t.Fatalf("detached source revision = %d, want captured revision %d", got, capturedRevision)
	}
	if got := deferredImageSourceRevision(nil, source, source.RGBA, capturedRevision); got != source.imageRevision() {
		t.Fatalf("current source revision = %d, want %d", got, source.imageRevision())
	}
}

func TestGPUStretchRenderPlanDefersAndCPUCaptureMaterializes(t *testing.T) {
	root := NewRootLayer(1, 4, 2)
	if err := root.SetRGBA(4, 2, make([]byte, 4*2*4)); err != nil {
		t.Fatal(err)
	}
	source := NewLayer(2)
	if err := source.SetRGBA(2, 1, []byte{
		10, 20, 30, 255, 40, 50, 60, 255,
	}); err != nil {
		t.Fatal(err)
	}
	if !root.deferGPUStretchCopy(nativeLayerImage{
		layer: source, width: source.ImageWidth, height: source.ImageHeight, pixels: source.RGBA,
	}, 4, 2, 2, 1, 1) {
		t.Fatal("full-image GPU stretch was not deferred")
	}
	services := DefaultServices()
	services.Root = root
	plan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Nodes) != 1 || !plan.Nodes[0].GPUStretch ||
		plan.Nodes[0].GPUStretchSourceWidth != 2 || plan.Nodes[0].GPUStretchSourceHeight != 1 ||
		!bytes.Equal(plan.Nodes[0].RGBA, source.RGBA) {
		t.Fatalf("GPU stretch render node = %+v", plan.Nodes[0])
	}
	if _, err := services.CaptureFrame(); err != nil {
		t.Fatal(err)
	}
	if root.gpuStretch != nil {
		t.Fatal("CPU capture did not materialize pending GPU stretch")
	}
}

func TestGPUMotionRenderPlanDefersAndCPUCaptureMaterializes(t *testing.T) {
	root := NewRootLayer(1, 2, 1)
	if err := root.SetRGBA(2, 1, make([]byte, 2*4)); err != nil {
		t.Fatal(err)
	}
	root.gpuMotion = &RenderMotion{
		Filter: 1,
		Draws: []RenderMotionDraw{{
			SourceKey: "test/motion",
			RGBA:      []byte{255, 0, 0, 255},
			Width:     1,
			Height:    1,
			A:         1,
			D:         1,
			Opacity:   255,
		}},
	}
	services := DefaultServices()
	services.Root = root
	services.gpuCapture = true
	gpuPlan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if gpuPlan.Nodes[0].Motion == nil || gpuPlan.Nodes[0].RGBA != nil {
		t.Fatalf("GPU motion render node = %+v", gpuPlan.Nodes[0])
	}
	services.gpuCapture = false
	cpuPlan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if cpuPlan.Nodes[0].Motion != nil || root.gpuMotion != nil ||
		cpuPlan.Nodes[0].RGBA[0] != 255 || cpuPlan.Nodes[0].RGBA[3] != 255 {
		t.Fatalf("CPU materialized motion = node:%+v rgba:%v", cpuPlan.Nodes[0], cpuPlan.Nodes[0].RGBA)
	}
}

func TestGPUClearRenderPlanUsesClearMarker(t *testing.T) {
	root := NewRootLayer(1, 1, 1)
	if err := root.SetRGBA(1, 1, []byte{32, 64, 128, 255}); err != nil {
		t.Fatal(err)
	}
	services := DefaultServices()
	services.Root = root
	services.gpuCapture = true
	root.imageClear = true
	plan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Nodes[0].ImageClear || len(plan.Nodes[0].RGBA) == 0 {
		t.Fatalf("GPU clear render node = %+v, want clear marker and borrowed base", plan.Nodes[0])
	}
	root.imageClear = false
	root.markImageDirty()
	second, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if second.Nodes[0].ImageClear {
		t.Fatalf("GPU clear marker remained after source state changed: %+v", second.Nodes[0])
	}
	root.imageClear = true
	services.gpuCapture = false
	frame, err := services.CaptureFrameBorrowed()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frame.RGBA, []byte{0, 0, 0, 0}) {
		t.Fatalf("CPU capture after GPU clear = %v, want transparent pixel", frame.RGBA)
	}
}

func TestCaptureRenderPlanTransitionMetadata(t *testing.T) {
	root := NewRootLayer(1, 2, 2)
	d := NewLayer(2)
	src := NewLayer(3)
	d.SetRGBA(2, 2, []byte{1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255})
	src.SetRGBA(2, 2, []byte{12, 11, 10, 255, 9, 8, 7, 255, 6, 5, 4, 255, 3, 2, 1, 255})
	root.AddChild(d)
	root.AddChild(src)
	d.inTransition, d.transitionMethod, d.transitionChildren = true, "universal", true
	d.transitionDestImage = []byte{1, 2}
	d.transitionSourceImage = []byte{3, 4}
	d.transitionRule = []byte{5, 6}
	d.transitionTick, d.transitionDuration = 123, 272
	d.transitionVague = 17
	d.transitionOpaque, d.transitionZeroOpaque = true, true
	s := DefaultServices()
	s.Root = root
	p, err := s.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	tr := p.Nodes[1].Transition
	if tr == nil || tr.Method != RenderTransitionUniversal || tr.Phase != 123 || tr.Vague != 17 || !tr.Opaque || !tr.ZeroDestinationOpaque || !tr.WithChildren {
		t.Fatalf("transition=%+v", tr)
	}
	if !bytes.Equal(tr.DestinationRGBA, []byte{1, 2}) || !bytes.Equal(tr.SourceRGBA, []byte{3, 4}) || !bytes.Equal(tr.Rule, []byte{5, 6}) {
		t.Fatalf("transition buffers=%+v", tr)
	}
}

func TestCaptureRenderPlanTransitionWithChildrenUsesSubtreeImages(t *testing.T) {
	root := NewRootLayer(1, 2, 2)
	destination := NewLayer(2)
	source := NewLayer(3)
	if err := destination.SetRGBA(2, 2, make([]byte, 2*2*4)); err != nil {
		t.Fatal(err)
	}
	if err := source.SetRGBA(2, 2, make([]byte, 2*2*4)); err != nil {
		t.Fatal(err)
	}
	destinationChild := NewLayer(4)
	if err := destinationChild.SetRGBA(1, 1, []byte{255, 0, 0, 255}); err != nil {
		t.Fatal(err)
	}
	sourceChild := NewLayer(5)
	if err := sourceChild.SetRGBA(1, 1, []byte{0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if !sourceChild.deferGPUCopyRect(nativeLayerImage{
		width: 1, height: 1, pixels: []byte{0, 0, 255, 255},
	}, 0, 0, 0, 0, 1, 1) {
		t.Fatal("source subtree GPU image operation was not deferred")
	}
	if err := destination.AddChild(destinationChild); err != nil {
		t.Fatal(err)
	}
	if err := source.AddChild(sourceChild); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(destination); err != nil {
		t.Fatal(err)
	}
	if err := root.AddChild(source); err != nil {
		t.Fatal(err)
	}
	destination.inTransition = true
	destination.transitionMethod = "crossfade"
	destination.transitionChildren = true
	destination.transitionSource = source
	destination.transitionStart = 0
	destination.transitionTick = 0
	destination.transitionDuration = 100
	source.transitionHidden = true

	services := DefaultServices()
	services.Root = root
	services.gpuCapture = true
	plan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	transition := plan.Nodes[1].Transition
	if transition == nil || !transition.WithChildren {
		t.Fatalf("transition = %+v", transition)
	}
	if transition.ImageWidth != 2 || transition.ImageHeight != 2 {
		t.Fatalf("transition dimensions = %dx%d", transition.ImageWidth, transition.ImageHeight)
	}
	if transition.DestinationPlan == nil || len(transition.DestinationPlan.Nodes) != 2 {
		t.Fatalf("destination subtree plan = %+v", transition.DestinationPlan)
	}
	if !bytes.Equal(transition.DestinationPlan.Nodes[1].RGBA[:4], []byte{255, 0, 0, 255}) {
		t.Fatalf("destination subtree pixel = %v", transition.DestinationPlan.Nodes[1].RGBA[:4])
	}
	if transition.SourcePlan == nil || len(transition.SourcePlan.Nodes) != 2 {
		t.Fatalf("source subtree plan = %+v", transition.SourcePlan)
	}
	sourceChildNode := transition.SourcePlan.Nodes[1]
	if len(sourceChildNode.ImageOps) != 1 || !bytes.Equal(sourceChildNode.ImageOps[0].SourceRGBA[:4], []byte{0, 0, 255, 255}) {
		t.Fatalf("source subtree image operations = %+v", sourceChildNode.ImageOps)
	}
}

func TestCaptureRenderPlanRejectsEffectAndFilter(t *testing.T) {
	for _, typ := range []LayerType{LayerEffect, LayerFilter} {
		root := NewRootLayer(1, 1, 1)
		bad := NewLayer(2)
		if err := bad.SetType(typ); err != nil {
			t.Fatal(err)
		}
		root.AddChild(bad)
		s := DefaultServices()
		s.Root = root
		_, err := s.CaptureRenderPlan()
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("type %v error=%v", typ, err)
		}
	}
}

func TestCloneRenderSubtreePlanPreservesNestedChildSlots(t *testing.T) {
	source := RenderPlan{
		Width:  4,
		Height: 4,
		Nodes: []RenderNode{
			{ID: 1, Bounds: Rect{Width: 4, Height: 4}, Visible: true, Opacity: 255, ChildStart: 2, ChildCount: 2},
			{ID: 2, Bounds: Rect{Width: 2, Height: 2}, Visible: true, Opacity: 255, ChildStart: 0, ChildCount: 2},
			{ID: 3, Bounds: Rect{Width: 1, Height: 1}, Visible: true, Opacity: 255},
			{ID: 4, Bounds: Rect{X: 2, Width: 2, Height: 2}, Visible: true, Opacity: 255},
			{ID: 5, Bounds: Rect{X: 1, Y: 1, Width: 1, Height: 1}, Visible: true, Opacity: 255},
		},
		ChildIndices: []int{2, 3, 1, 4},
	}
	clone := cloneRenderSubtreePlan(source, 0, 1)
	if clone == nil {
		t.Fatal("cloneRenderSubtreePlan returned nil")
	}
	if got, want := clone.ChildIndices, []int{2, 3, 1, 4}; !slices.Equal(got, want) {
		t.Fatalf("clone child indices = %v, want %v", got, want)
	}
	if got := clone.Nodes[0].ChildStart; got != 2 {
		t.Fatalf("clone root child start = %d, want 2", got)
	}
	if got := clone.Nodes[1].ChildStart; got != 0 {
		t.Fatalf("clone first child start = %d, want 0", got)
	}
	if clone.ChildIndices[clone.Nodes[0].ChildStart] != 1 || clone.ChildIndices[clone.Nodes[0].ChildStart+1] != 4 {
		t.Fatalf("clone root children = %v, want [1 4]", clone.ChildIndices[2:4])
	}
}

func TestCaptureRenderPlanCachedTransitionHashesTrackPhase(t *testing.T) {
	services := benchmarkTransitionRenderPlanServices(true)
	first, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	destination := services.Root.ChildAt(0)
	if destination == nil || first.Nodes[1].Transition == nil {
		t.Fatal("cached transition render plan is missing its destination node")
	}
	transition := first.Nodes[1].Transition
	if transition.DestinationHash != destination.transitionDestHash ||
		transition.SourceHash != destination.transitionSourceHash ||
		transition.RuleHash != destination.transitionRuleHash {
		t.Fatalf("cached transition hashes = (%d, %d, %d), want (%d, %d, %d)",
			transition.DestinationHash, transition.SourceHash, transition.RuleHash,
			destination.transitionDestHash, destination.transitionSourceHash, destination.transitionRuleHash)
	}
	oldImageHash := first.Nodes[1].ImageHash
	destination.transitionTick++
	second, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if second.Nodes[1].ImageHash == oldImageHash {
		t.Fatal("cached transition image hash did not change with phase")
	}
}

func benchmarkTransitionRenderPlanServices(cached bool) *Services {
	const width, height = 1280, 720
	root := NewRootLayer(1, width, height)
	destination := NewLayer(2)
	source := NewLayer(3)
	destinationPixels := make([]byte, width*height*4)
	sourcePixels := make([]byte, width*height*4)
	rule := make([]byte, width*height)
	for i := range destinationPixels {
		destinationPixels[i] = byte(i)
		sourcePixels[i] = byte(i >> 3)
	}
	for i := range rule {
		rule[i] = byte(i >> 4)
	}
	if err := destination.SetRGBA(width, height, destinationPixels); err != nil {
		panic(err)
	}
	if err := source.SetRGBA(width, height, sourcePixels); err != nil {
		panic(err)
	}
	destination.inTransition = true
	destination.transitionMethod = "universal"
	destination.transitionChildren = true
	destination.transitionDestImage = append([]byte(nil), destinationPixels...)
	destination.transitionSourceImage = append([]byte(nil), sourcePixels...)
	destination.transitionPixels = append([]byte(nil), destinationPixels...)
	destination.transitionRule = rule
	destination.transitionTick = 127
	destination.transitionDuration = 255
	destination.transitionVague = 64
	destination.transitionHashesValid = cached
	if cached {
		destination.transitionDestHash = hashTransitionBytes(destination.transitionDestImage)
		destination.transitionSourceHash = hashTransitionBytes(destination.transitionSourceImage)
		destination.transitionRuleHash = hashTransitionBytes(destination.transitionRule)
	}
	if err := root.AddChild(destination); err != nil {
		panic(err)
	}
	services := DefaultServices()
	services.Root = root
	return services
}

func BenchmarkCaptureRenderPlanUniversalTransition(b *testing.B) {
	for _, cached := range []struct {
		name  string
		value bool
	}{
		{name: "cached", value: true},
		{name: "full_hash", value: false},
	} {
		b.Run(cached.name, func(b *testing.B) {
			services := benchmarkTransitionRenderPlanServices(cached.value)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				services.TimeMS = uint64(i)
				if _, err := services.CaptureRenderPlan(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestGPUStretchPartialDestinationMaterializesAtPlanCapture(t *testing.T) {
	root := NewRootLayer(1, 8, 4)
	if err := root.SetRGBA(8, 4, make([]byte, 8*4*4)); err != nil {
		t.Fatal(err)
	}
	source := NewLayer(2)
	if err := source.SetRGBA(2, 1, []byte{
		10, 20, 30, 255, 40, 50, 60, 255,
	}); err != nil {
		t.Fatal(err)
	}
	if !root.deferGPUStretchCopyRect(nativeLayerImage{
		layer: source, width: source.ImageWidth, height: source.ImageHeight, pixels: source.RGBA,
	}, 0, 0, 4, 2, 0, 0, 2, 1, 1) {
		t.Fatal("partial-destination GPU stretch was not deferred")
	}
	if root.gpuStretch == nil {
		t.Fatal("partial-destination stretch is missing its pending copy")
	}
	services := DefaultServices()
	services.Root = root
	plan, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Nodes) != 1 || plan.Nodes[0].GPUStretch {
		t.Fatalf("partial-destination plan = %+v, want CPU materialization", plan.Nodes)
	}
	if root.gpuStretch != nil {
		t.Fatal("partial-destination pending copy was not materialized")
	}
	if !bytes.Equal(plan.Nodes[0].RGBA, root.RGBA) {
		t.Fatal("partial-destination plan RGBA differs from the materialized layer")
	}
}

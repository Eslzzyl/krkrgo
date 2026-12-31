package runtime

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"unicode/utf16"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/core"
	"github.com/eslzzyl/krkrgo/internal/tjs"
)

func writeLayerImagePNG(t *testing.T, path string) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	copy(im.Pix, []byte{1, 2, 3, 255, 10, 20, 30, 64})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	body := make([]byte, 9)
	binary.BigEndian.PutUint32(body[0:4], 6)
	binary.BigEndian.PutUint32(body[4:8], 7)
	body[8] = 0
	chunk := make([]byte, 4+4+len(body)+4)
	binary.BigEndian.PutUint32(chunk[:4], uint32(len(body)))
	copy(chunk[4:8], "oFFs")
	copy(chunk[8:8+len(body)], body)
	binary.BigEndian.PutUint32(chunk[8+len(body):], crc32.ChecksumIEEE(chunk[4:8+len(body)]))
	data = append(append(append([]byte(nil), data[:33]...), chunk...), data[33:]...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeLayerImageSolidPNG(t *testing.T, path string, pixel color.NRGBA) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	for offset := 0; offset < len(im.Pix); offset += 4 {
		copy(im.Pix[offset:offset+4], []byte{pixel.R, pixel.G, pixel.B, pixel.A})
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeLayerImagePNGSize(t *testing.T, path string, width, height int) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			im.SetNRGBA(x, y, color.NRGBA{R: uint8(x + 1), G: uint8(y + 1), B: 3, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeProvincePatternPNG(t *testing.T, path string, width, height int) {
	t.Helper()
	palette := color.Palette{color.Black, color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	im := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for y := range height {
		for x := range width {
			im.SetColorIndex(x, y, uint8((x+y*width)%3+1))
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNativeLayerLoadImagesUsesReferenceExtensionOrder(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "art", "sprite.bmp"))
	writeLayerImagePNGSize(t, filepath.Join(project, "art", "sprite.png"), 2, 1)
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("l.getMainPixel(0,0)")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.IntegerValue(), int64(0x010203); got != want {
		t.Fatalf("extensionless image = %#x, want %#x from .bmp", got, want)
	}
}

func TestSystemTouchImagesResolvesExtensionlessImage(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "art", "sprite.png"))
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`System.touchImages(['art/sprite'])`); err != nil {
		t.Fatalf("touch extensionless image: %v", err)
	}
}

func TestNativeLayerLoadImagesUsesSaveOverlayForExtensionlessImage(t *testing.T) {
	project := t.TempDir()
	saveDir := t.TempDir()
	writeLayerImageSolidPNG(t, filepath.Join(project, "art", "sprite.png"), color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	writeLayerImageSolidPNG(t, filepath.Join(saveDir, "art", "sprite.png"), color.NRGBA{R: 9, G: 8, B: 7, A: 255})
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, saveDir, core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("l.getMainPixel(0,0)")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.IntegerValue(), int64(0x090807); got != want {
		t.Fatalf("save overlay image = %#x, want %#x", got, want)
	}
}

func TestNativeLayerLoadImagesReloadsChangedLooseImage(t *testing.T) {
	project := t.TempDir()
	imagePath := filepath.Join(project, "art", "sprite.png")
	writeLayerImageSolidPNG(t, imagePath, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	writeLayerImageSolidPNG(t, imagePath, color.NRGBA{R: 90, G: 80, B: 70, A: 255})
	if _, err := session.Evaluate(`l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("l.getMainPixel(0,0)")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.IntegerValue(), int64(0x5a5046); got != want {
		t.Fatalf("updated image = %#x, want %#x", got, want)
	}
}

func TestNativeLayerLoadImagesReadsStorageAndReturnsTags(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "art", "sprite.png"))
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	if _, err := session.Evaluate(`l = new Layer()`); err != nil {
		t.Fatal(err)
	}
	info, err := session.Evaluate(`l.loadImages('art/sprite')`)
	if err != nil {
		t.Fatal(err)
	}
	if info.Kind() != tjs.KindObject || info.IsNull() {
		t.Fatalf("loadImages metadata=%v, want dictionary", info)
	}
	for source, want := range map[string]int64{
		"l.width": 2, "l.height": 1, "l.imageWidth": 2, "l.imageHeight": 1,
		"l.getMainPixel(0,0)": 0x010203, "l.getMaskPixel(0,0)": 255,
		"l.getMainPixel(1,0)": 0x0a141e, "l.getMaskPixel(1,0)": 64,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}

	if _, err := session.Evaluate(`l.loadImages(%[storage:"art/sprite"])`); err != nil {
		t.Fatalf("Layer.loadImages KAG tag object: %v", err)
	}
	for name, want := range map[string]string{"offs_x": "6", "offs_y": "7", "offs_unit": "pixel"} {
		value, err := session.VM.GetMember(info, name, session.Services, &session.Budget)
		if err != nil || value.Text() != want {
			t.Fatalf("info.%s=%q, err=%v; want %q", name, value.Text(), err, want)
		}
	}

	if _, err := session.Evaluate(`l.loadImages('art/sprite.png', 0x010203)`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{"l.getMaskPixel(0,0)": 0, "l.getMaskPixel(1,0)": 255} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}
	if _, err := session.Evaluate(`l.loadImages('art/sprite.png', 0x0a141e)`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{
		"l.getMainPixel(1,0)": 0x0a141e,
		"l.getMaskPixel(1,0)": 0,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}
}

func TestNativeLayerLoadImagesAppliesMaskAndProvinceSidecars(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "art", "sprite.png"))
	mask := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	copy(mask.Pix, []byte{10, 20, 30, 255, 40, 50, 60, 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, mask); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "art", "sprite_m.png"), encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProvincePatternPNG(t, filepath.Join(project, "art", "sprite_p.png"), 1, 1)
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{
		"l.getMaskPixel(0,0)":     30,
		"l.getMaskPixel(1,0)":     60,
		"l.getProvincePixel(0,0)": 1,
		"l.getProvincePixel(1,0)": 1,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}
}

func TestKAGImageTagHandlerLoadsAndComposesLayer(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "bg0.png"))
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	if _, err := session.executeSource("<kag-image-tag-test>", `
		root = new Layer();
		fore = new Layer(null, root);
		base = new Layer(null, fore);
		fore.visible = true;
		base.visible = true;
		fore.base = base;
		kag = new KAGParser();
		kag.loadScenario("0.ks", '[image storage="bg0" page=fore layer=base]');
		options = kag.getNextTag();
		handlerCalls = 0;
		imageTagHandler = function(options) {
			if (options.tagname == "image" && options.storage == "bg0" &&
				options.page == "fore" && options.layer == "base") {
				fore.base.loadImages(options);
				handlerCalls = handlerCalls + 1;
			}
		};
	`, false); err != nil {
		t.Fatalf("prepare CAWorks image tag handler: %v", err)
	}
	before, err := session.CaptureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.executeSource("<kag-image-tag-dispatch>", `imageTagHandler(options)`, false); err != nil {
		t.Fatalf("dispatch CAWorks image tag through TJS handler: %v", err)
	}
	for source, want := range map[string]int64{
		"handlerCalls":           1,
		"base.hasImage":          1,
		"base.getMainPixel(0,0)": 0x010203,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}

	after, err := session.CaptureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before.RGBA, after.RGBA) {
		t.Fatal("CaptureFrame did not reflect the TJS handler's Layer.loadImages call")
	}
	if got, want := after.RGBA[:4], []byte{1, 2, 3, 255}; !bytes.Equal(got, want) {
		t.Fatalf("composited image pixel = %v, want %v", got, want)
	}
}

func TestNativeLayerLoadImagesErrorsPreserveState(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "bad.png"), []byte("not a PNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "unsupported.jxr"), []byte("JXR"), 0o644); err != nil {
		t.Fatal(err)
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, "", core.DefaultLimits()), 20_000)
	if _, err := session.Evaluate(`l = new Layer()`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadImages()`); err == nil {
		t.Fatal("loadImages without storage succeeded")
	}
	if _, err := session.Evaluate(`l.loadImages('missing.png')`); !errors.Is(err, assets.ErrNotFound) {
		t.Fatalf("missing storage error=%v", err)
	}
	if _, err := session.Evaluate(`l.loadImages('unsupported.jxr')`); !errors.Is(err, assets.ErrUnsupported) {
		t.Fatalf("unsupported format error=%v", err)
	}
	if _, err := session.Evaluate(`l.loadImages('bad.png')`); !errors.Is(err, assets.ErrMalformed) {
		t.Fatalf("malformed image error=%v", err)
	}
	for source, want := range map[string]int64{"l.imageWidth": 32, "l.imageHeight": 32, "l.getMaskPixel(0,0)": 0} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}
}
func writeProvincePNG(t *testing.T, path string, width, height int) {
	t.Helper()
	palette := color.Palette{color.Black, color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}}
	im := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	if width > 0 && height > 0 {
		im.SetColorIndex(0, 0, 1)
		if width > 1 {
			im.SetColorIndex(1, 0, 2)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNativeLayerLoadProvinceImageLoadsIndexedHitData(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNG(t, filepath.Join(project, "art", "sprite.png"))
	writeProvincePNG(t, filepath.Join(project, "art", "map.png"), 2, 1)
	writeProvincePNG(t, filepath.Join(project, "art", "wrong.png"), 3, 1)
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	if _, err := session.executeSource("<load-province-image>", `l = new Layer(); l.loadImages('art/sprite')`, false); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadProvinceImage('art/map')`); err != nil {
		t.Fatal(err)
	}
	layerValue, err := session.Evaluate("l")
	if err != nil {
		t.Fatal(err)
	}
	layer := services.Layers[tjs.ObjectID(layerValue.ObjectRef().Object)]
	if layer == nil || layer.ProvinceWidth != 2 || layer.ProvinceHeight != 1 ||
		len(layer.Province) != 2 || layer.Province[0] != 1 || layer.Province[1] != 2 {
		t.Fatalf("province plane = %#v; want 2x1 [1 2]", layer)
	}
	layer.Visible = true
	layer.Hit = HitProvince
	layer.Opacity = 255
	if err := layer.SetBounds(Rect{Width: 2, Height: 1}); err != nil {
		t.Fatal(err)
	}
	if layer.HitTest(0, 0) != layer || layer.HitTest(1, 0) != layer || layer.HitTest(2, 0) != nil {
		t.Fatal("province data did not drive layer hit testing")
	}
	for source, want := range map[string]int64{
		"l.getProvincePixel(0,0)": 1,
		"l.getProvincePixel(1,0)": 2,
		"l.getProvincePixel(2,0)": 0,
		"l.getMainPixel(0,0)":     0x010203,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%d, err=%v; want %d", source, got, err, want)
		}
	}
	if _, err := session.Evaluate(`l.loadProvinceImage('art/wrong')`); !errors.Is(err, ErrProvinceSizeMismatch) {
		t.Fatalf("dimension mismatch error=%v", err)
	}
	if len(layer.Province) != 0 {
		t.Fatalf("failed province load retained province data: %v", layer.Province)
	}
	if _, err := session.Evaluate(`l.loadProvinceImage('art/missing')`); !errors.Is(err, assets.ErrNotFound) {
		t.Fatalf("missing province error=%v", err)
	}
	if _, err := session.executeSource("<load-province-image-empty>", `empty = new Layer(); empty.hasImage = false; empty.loadProvinceImage('art/map')`, false); !errors.Is(err, ErrInvalidLayer) {
		t.Fatalf("province load without main image error=%v", err)
	}
}
func TestNativeLayerLoadProvinceImageTilesToMainSize(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		want          []byte
	}{
		{name: "horizontal", width: 4, height: 2, want: []byte{1, 2, 1, 2, 3, 1, 3, 1}},
		{name: "vertical", width: 2, height: 4, want: []byte{1, 2, 3, 1, 1, 2, 3, 1}},
		{name: "both", width: 4, height: 4, want: []byte{1, 2, 1, 2, 3, 1, 3, 1, 1, 2, 1, 2, 3, 1, 3, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			writeLayerImagePNGSize(t, filepath.Join(project, "art", "sprite.png"), tc.width, tc.height)
			writeProvincePatternPNG(t, filepath.Join(project, "art", "map.png"), 2, 2)
			storage, err := assets.OpenStorage(project, core.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			services := NewServices(storage, t.TempDir(), core.DefaultLimits())
			session := NewSession(services, 20_000)
			defer session.Close()
			if _, err := session.executeSource("<province-tiling>", `l = new Layer(); l.loadImages('art/sprite'); l.loadProvinceImage('art/map')`, false); err != nil {
				t.Fatal(err)
			}
			value, err := session.Evaluate("l")
			if err != nil {
				t.Fatal(err)
			}
			layer := services.Layers[tjs.ObjectID(value.ObjectRef().Object)]
			if layer == nil || layer.ProvinceWidth != int32(tc.width) ||
				layer.ProvinceHeight != int32(tc.height) || !bytes.Equal(layer.Province, tc.want) {
				t.Fatalf("province = %dx%d %v; want %dx%d %v", layer.ProvinceWidth,
					layer.ProvinceHeight, layer.Province, tc.width, tc.height, tc.want)
			}
			layer.Visible, layer.Hit, layer.Opacity = true, HitProvince, 255
			if err := layer.SetBounds(Rect{Width: int32(tc.width), Height: int32(tc.height)}); err != nil {
				t.Fatal(err)
			}
			if layer.HitTest(0, 0) != layer {
				t.Fatal("tiled province did not drive hit testing")
			}
			root := NewRootLayer(99, int32(tc.width), int32(tc.height))
			if err := root.AddChild(layer); err != nil {
				t.Fatal(err)
			}
			compositor := Compositor{Width: int32(tc.width), Height: int32(tc.height)}
			frame, err := compositor.Compose(root)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(frame.Province, tc.want) {
				t.Fatalf("composited province = %v; want %v", frame.Province, tc.want)
			}
		})
	}
}

func TestNativeLayerLoadProvinceImageRejectsMalformedData(t *testing.T) {
	project := t.TempDir()
	writeLayerImagePNGSize(t, filepath.Join(project, "art", "sprite.png"), 2, 1)
	if err := os.MkdirAll(filepath.Join(project, "art"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "art", "malformed.png"), []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.executeSource("<province-malformed>", `l = new Layer(); l.loadImages('art/sprite')`, false); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadProvinceImage('art/malformed')`); err == nil {
		t.Fatal("malformed province image was accepted")
	}
}

func TestNativeLayerLoadImagesContentStorageSearchPathWithSidecar(t *testing.T) {
	main := layerLoadImagesPNGBytes(t,
		color.NRGBA{R: 1, G: 2, B: 3, A: 255},
		color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	mask := layerLoadImagesPNGBytes(t,
		color.NRGBA{R: 0, G: 0, B: 30, A: 255},
		color.NRGBA{R: 0, G: 0, B: 60, A: 255})
	backend := layerURIContentBackend{fstest.MapFS{
		"data/startup.tjs":      {Data: []byte("startup")},
		"data/art/sprite.png":   {Data: main},
		"data/art/sprite_m.png": {Data: mask},
	}}
	storage, err := assets.OpenContentProject("content://game", backend, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('art/sprite')`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{
		"l.getMainPixel(0,0)": 0x010203,
		"l.getMainPixel(1,0)": 0x0a141e,
		"l.getMaskPixel(0,0)": 30,
		"l.getMaskPixel(1,0)": 60,
	} {
		value, err := session.Evaluate(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		got, err := value.Int()
		if err != nil || got != want {
			t.Fatalf("%s=%#x, err=%v; want %#x", source, got, err, want)
		}
	}
}

func TestNativeLayerLoadImagesAutoPathChangeReloadsWarmedGraphic(t *testing.T) {
	project := t.TempDir()
	writeLayerImageSolidPNG(t, filepath.Join(project, "data", "sprite.png"), color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	writeLayerImageSolidPNG(t, filepath.Join(project, "alt", "sprite.png"), color.NRGBA{R: 90, G: 80, B: 70, A: 255})
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	services := NewServices(storage, t.TempDir(), core.DefaultLimits())
	session := NewSession(services, 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`Storages.addAutoPath("data/")`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`Storages.removeAutoPath("data/")`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`Storages.addAutoPath("alt/")`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("l.getMainPixel(0,0)")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.IntegerValue(), int64(0x5a5046); got != want {
		t.Fatalf("auto-path changed graphic = %#x, want %#x from alt/sprite.png", got, want)
	}
}

func TestNativeLayerLoadImagesArchiveOverrideReloadsWarmedGraphic(t *testing.T) {
	project := t.TempDir()
	writeArchive := func(name string, red uint8) {
		t.Helper()
		pixel := layerLoadImagesPNGBytes(t, color.NRGBA{R: red, A: 255})
		if err := os.WriteFile(filepath.Join(project, name), storagesTestXP3("sprite.png", pixel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeArchive("data.xp3", 1)
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	load := func(want int64) {
		t.Helper()
		value, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite'); l.getMainPixel(0,0)`)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("sprite pixel = %x, err=%v; want %x", value.IntegerValue(), err, want)
		}
	}
	load(0x010000)
	writeArchive("patch.xp3", 2)
	if _, err := session.Evaluate(`Storages.addArchive("patch.xp3")`); err != nil {
		t.Fatal(err)
	}
	load(0x020000)
}

func TestNativeLayerLoadImagesReloadsNewSaveOverlayAndReportsSidecarError(t *testing.T) {
	project, save := t.TempDir(), t.TempDir()
	main := layerLoadImagesPNGBytes(t, color.NRGBA{R: 1, A: 255})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), storagesTestXP3("sprite.png", main), 0o600); err != nil {
		t.Fatal(err)
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	session := NewSession(NewServices(storage, save, core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	writeLayerImageSolidPNG(t, filepath.Join(save, "sprite.png"), color.NRGBA{R: 9, A: 255})
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate(`l.getMainPixel(0,0)`)
	if err != nil || value.IntegerValue() != 0x090000 {
		t.Fatalf("save overlay pixel = %#x, err=%v; want 0x090000", value.IntegerValue(), err)
	}
	if err := os.WriteFile(filepath.Join(save, "sprite_m.png"), []byte("invalid image"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err == nil {
		t.Fatal("invalid newly added mask was ignored")
	}
	value, err = session.Evaluate(`l.getMainPixel(0,0)`)
	if err != nil || value.IntegerValue() != 0x090000 {
		t.Fatalf("pixel after failed load = %#x, err=%v; want 0x090000", value.IntegerValue(), err)
	}
}

func TestNativeLayerLoadImagesReloadsChangedLooseSidecars(t *testing.T) {
	project := t.TempDir()
	imagePath := filepath.Join(project, "sprite.png")
	maskPath := filepath.Join(project, "sprite_m.png")
	provincePath := filepath.Join(project, "sprite_p.png")
	writeLayerImageSolidPNG(t, imagePath, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	writeLayerImageSolidPNG(t, maskPath, color.NRGBA{B: 47, A: 255})
	writeProvincePatternPNG(t, provincePath, 1, 1)
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{"l.getMaskPixel(0,0)": 47, "l.getProvincePixel(0,0)": 1} {
		value, err := session.Evaluate(source)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("%s = %d, err=%v; want %d", source, value.IntegerValue(), err, want)
		}
	}
	writeLayerImageSolidPNG(t, maskPath, color.NRGBA{B: 83, A: 255})
	writeProvincePNG(t, provincePath, 2, 1)
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{"l.getMaskPixel(0,0)": 83, "l.getProvincePixel(1,0)": 2} {
		value, err := session.Evaluate(source)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("replaced %s = %d, err=%v; want %d", source, value.IntegerValue(), err, want)
		}
	}
}

func TestNativeLayerLoadImagesReloadsChangedContentAndSidecar(t *testing.T) {
	backend := layerURIContentBackend{fstest.MapFS{
		"data/startup.tjs":  {Data: []byte("startup")},
		"data/sprite.png":   {Data: layerLoadImagesPNGBytes(t, color.NRGBA{R: 1, A: 255})},
		"data/sprite_m.png": {Data: layerLoadImagesPNGBytes(t, color.NRGBA{B: 20, A: 255})},
	}}
	storage, err := assets.OpenContentProject("content://game", backend, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	backend.MapFS["data/sprite.png"].Data = layerLoadImagesPNGBytes(t, color.NRGBA{R: 2, A: 255})
	backend.MapFS["data/sprite_m.png"].Data = layerLoadImagesPNGBytes(t, color.NRGBA{B: 40, A: 255})
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{"l.getMainPixel(0,0)": 0x020000, "l.getMaskPixel(0,0)": 40} {
		value, err := session.Evaluate(source)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("%s = %d, err=%v; want %d", source, value.IntegerValue(), err, want)
		}
	}
}

func TestNativeLayerLoadImagesQualifiedArchivesRemainIndependent(t *testing.T) {
	project := t.TempDir()
	indexed := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	indexed.SetColorIndex(0, 0, 1)
	var province bytes.Buffer
	if err := png.Encode(&province, indexed); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		name string
		red  uint8
	}{{"a.xp3", 1}, {"b.xp3", 2}} {
		data := layerImagesTestArchive([]layerImagesArchiveEntry{
			{"sprite.png", layerLoadImagesPNGBytes(t, color.NRGBA{R: item.red, A: 255})},
			{"sprite_m.png", layerLoadImagesPNGBytes(t, color.NRGBA{B: 42, A: 255})},
			{"sprite_p.png", province.Bytes()},
		})
		if err := os.WriteFile(filepath.Join(project, item.name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	save := t.TempDir()
	session := NewSession(NewServices(storage, save, core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`a = new Layer(); b = new Layer(); c = new Layer(); a.loadImages('sprite'); b.loadImages('sprite'); c.loadImages('a.xp3>sprite'); a.setMainPixel(0,0,0x123456); a.setMaskPixel(0,0,99); a.setProvincePixel(0,0,7)`); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]int64{
		"a.getMainPixel(0,0)": 0x123456, "b.getMainPixel(0,0)": 0x020000, "c.getMainPixel(0,0)": 0x010000,
		"a.getMaskPixel(0,0)": 99, "b.getMaskPixel(0,0)": 42,
		"a.getProvincePixel(0,0)": 7, "b.getProvincePixel(0,0)": 1,
	} {
		value, err := session.Evaluate(source)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("%s = %#x, err=%v; want %#x", source, value.IntegerValue(), err, want)
		}
	}
	writePixel := func(path string, pixel color.NRGBA) {
		t.Helper()
		if err := os.WriteFile(path, layerLoadImagesPNGBytes(t, pixel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePixel(filepath.Join(project, "sprite_m.png"), color.NRGBA{B: 88, A: 255})
	if _, err := session.Evaluate(`b.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate(`b.getMaskPixel(0,0)`)
	if err != nil || value.IntegerValue() != 88 {
		t.Fatalf("loose mask over archive = %d, err=%v; want 88", value.IntegerValue(), err)
	}
	writePixel(filepath.Join(project, "sprite.png"), color.NRGBA{R: 6, A: 255})
	if _, err := session.Evaluate(`b.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err = session.Evaluate(`b.getMainPixel(0,0)`)
	if err != nil || value.IntegerValue() != 0x060000 {
		t.Fatalf("loose image over archive = %#x, err=%v; want 0x060000", value.IntegerValue(), err)
	}
	writePixel(filepath.Join(save, "sprite.png"), color.NRGBA{R: 9, A: 255})
	if _, err := session.Evaluate(`b.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err = session.Evaluate(`b.getMainPixel(0,0)`)
	if err != nil || value.IntegerValue() != 0x090000 {
		t.Fatalf("save image over archive = %#x, err=%v; want 0x090000", value.IntegerValue(), err)
	}
}

func TestNativeLayerLoadImagesProtectedArchiveReadErrorIsNotCached(t *testing.T) {
	project := t.TempDir()
	data := layerLoadImagesPNGBytes(t, color.NRGBA{R: 1, A: 255})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), storagesTestProtectedXP3("sprite.png", data, data), 0o600); err != nil {
		t.Fatal(err)
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	reads := 0
	storage.SetExtractionFilter(func(assets.ExtractionFilterInfo) error {
		reads++
		if reads > 1 {
			return errors.New("second read rejected")
		}
		return nil
	})
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer(); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Evaluate(`l.loadImages('sprite')`); err == nil || reads != 2 {
		t.Fatalf("second protected load: reads=%d, err=%v; want a second read error", reads, err)
	}
}

func TestNativeLayerLoadImagesArchiveAutoPathChanges(t *testing.T) {
	project := t.TempDir()
	data := layerImagesTestArchive([]layerImagesArchiveEntry{
		{"data/sprite.png", layerLoadImagesPNGBytes(t, color.NRGBA{R: 1, A: 255})},
		{"alt/sprite.png", layerLoadImagesPNGBytes(t, color.NRGBA{R: 2, A: 255})},
	})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	storage, err := assets.OpenStorage(project, core.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	session := NewSession(NewServices(storage, t.TempDir(), core.DefaultLimits()), 20_000)
	defer session.Close()
	session.Services.imageLookups.depth++
	defer session.Services.imageLookups.end()
	if _, err := session.Evaluate(`Storages.addAutoPath('data/'); l = new Layer(); for (var i = 0; i < 10; i++) l.loadImages('sprite'); Storages.addAutoPath('alt/'); l.loadImages('sprite')`); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate(`l.getMainPixel(0,0)`)
	if err != nil || value.IntegerValue() != 0x020000 {
		t.Fatalf("auto-path archive pixel = %#x, err=%v; want 0x020000", value.IntegerValue(), err)
	}
}

func TestNativeLayerLoadImagesColdArchiveKeepsCandidateOrder(t *testing.T) {
	project := t.TempDir()
	archive := layerImagesTestArchive([]layerImagesArchiveEntry{
		{"sprite.png", layerLoadImagesPNGBytes(t, color.NRGBA{R: 41, A: 255})},
		{"sprite_m.png", layerLoadImagesPNGBytes(t, color.NRGBA{B: 83, A: 255})},
	})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), archive, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, pixel := range map[string]color.NRGBA{
		"sprite.png":   {R: 17, A: 255},
		"sprite_m.png": {B: 31, A: 255},
	} {
		if err := os.WriteFile(filepath.Join(project, name), layerLoadImagesPNGBytes(t, pixel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	limits := core.DefaultLimits()
	storage, err := assets.OpenStorage(project, limits)
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	if err := storage.AddSearchPath("images/"); err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, t.TempDir(), limits), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer()`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		red  int64
	}{{"sprite", 41}, {"sprite.png", 17}} {
		storage.ClearGraphicCache()
		got, err := session.Evaluate(`l.loadImages('` + tc.name + `'); (l.getMainPixel(0,0) >> 16) * 256 + l.getMaskPixel(0,0)`)
		if err != nil || got.IntegerValue() != tc.red*256+83 {
			t.Fatalf("cold load %s: red and alpha = %#x, err=%v; want %d, 83", tc.name, got.IntegerValue(), err, tc.red)
		}
	}
}

func TestNativeLayerLoadImagesFindsNewSidecarsAfterWarmArchiveLookup(t *testing.T) {
	project := t.TempDir()
	save := filepath.Join(project, "savedata")
	loose := filepath.Join(project, "images", "savedata")
	for _, dir := range []string{save, loose} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	archive := layerImagesTestArchive([]layerImagesArchiveEntry{
		{"images/savedata/sprite.png", layerLoadImagesPNGBytes(t, color.NRGBA{R: 1, A: 255})},
	})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), archive, 0o600); err != nil {
		t.Fatal(err)
	}
	limits := core.DefaultLimits()
	storage, err := assets.OpenStorage(project, limits)
	if err != nil {
		t.Fatal(err)
	}
	closeArchivesOnCleanup(t, storage)
	if err := storage.AddSearchPath("images/"); err != nil {
		t.Fatal(err)
	}
	session := NewSession(NewServices(storage, save, limits), 20_000)
	defer session.Close()
	if _, err := session.Evaluate(`l = new Layer()`); err != nil {
		t.Fatal(err)
	}
	load := func(want int64) {
		t.Helper()
		value, err := session.Evaluate(`l.loadImages('savedata/sprite'); l.getMaskPixel(0,0)`)
		if err != nil || value.IntegerValue() != want {
			t.Fatalf("mask alpha = %d, err=%v; want %d", value.IntegerValue(), err, want)
		}
	}
	session.Services.imageLookups.depth++
	defer session.Services.imageLookups.end()
	for pass := range 2 {
		if pass != 0 {
			if _, err := session.Evaluate(`System.doCompact()`); err != nil {
				t.Fatal(err)
			}
		}
		for range 10 {
			load(255)
		}
	}
	writeMask := func(dir string, alpha uint8) string {
		t.Helper()
		path := filepath.Join(dir, "sprite_m.png")
		if err := os.WriteFile(path, layerLoadImagesPNGBytes(t, color.NRGBA{B: alpha, A: 255}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	writeMask(loose, 60)
	load(60)
	overlay := writeMask(save, 30)
	load(30)
	if err := os.Remove(overlay); err != nil {
		t.Fatal(err)
	}
	load(60)
}

func BenchmarkNativeLayerLoadImagesWarmArchive(b *testing.B) {
	project, save := b.TempDir(), b.TempDir()
	for _, name := range []string{"image", "fgimage", "bgimage", "system"} {
		if err := os.Mkdir(filepath.Join(project, name), 0o755); err != nil {
			b.Fatal(err)
		}
	}
	archive := layerImagesTestArchive([]layerImagesArchiveEntry{
		{"image/sprite.png", layerLoadImagesPNGBytes(b, color.NRGBA{R: 1, A: 255})},
	})
	if err := os.WriteFile(filepath.Join(project, "data.xp3"), archive, 0o600); err != nil {
		b.Fatal(err)
	}
	limits := core.DefaultLimits()
	storage, err := assets.OpenStorage(project, limits)
	if err != nil {
		b.Fatal(err)
	}
	closeArchivesOnCleanup(b, storage)
	for _, name := range []string{"image/", "fgimage/", "bgimage/", "system/"} {
		if err := storage.AddSearchPath(name); err != nil {
			b.Fatal(err)
		}
	}
	services := NewServices(storage, save, limits)
	session := NewSession(services, 20_000)
	defer session.Close()
	value, err := session.Evaluate(`new Layer()`)
	if err != nil {
		b.Fatal(err)
	}
	id := value.ObjectRef().Object
	layer := services.Layer(id)
	args := []tjs.Value{tjs.StringValue("sprite")}
	if _, err := services.layerLoadImages(session.VM, layer, id, args); err != nil {
		b.Fatal(err)
	}
	measure := func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := services.layerLoadImages(session.VM, layer, id, args); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("single", measure)
	if canWatchImagePaths {
		b.Run("in-dispatch", func(b *testing.B) {
			services.imageLookups.depth++
			defer services.imageLookups.end()
			for range 10 {
				if _, err := services.layerLoadImages(session.VM, layer, id, args); err != nil {
					b.Fatal(err)
				}
			}
			measure(b)
		})
	}
}

type layerImagesArchiveEntry struct {
	name string
	data []byte
}

func layerImagesTestArchive(entries []layerImagesArchiveEntry) []byte {
	archive := make([]byte, len(assets.MAGIC)+8)
	copy(archive, assets.MAGIC)
	var index []byte
	for _, item := range entries {
		offset := uint64(len(archive))
		archive = append(archive, item.data...)
		name := utf16.Encode([]rune(item.name))
		info := storagesTestU32(nil, 0)
		info = storagesTestU64(info, uint64(len(item.data)))
		info = storagesTestU64(info, uint64(len(item.data)))
		info = storagesTestU16(info, uint16(len(name)))
		for _, unit := range name {
			info = storagesTestU16(info, unit)
		}
		entry := storagesTestChunk(nil, "info", info)
		segment := storagesTestU32(nil, 0)
		segment = storagesTestU64(segment, offset)
		segment = storagesTestU64(segment, uint64(len(item.data)))
		segment = storagesTestU64(segment, uint64(len(item.data)))
		entry = storagesTestChunk(entry, "segm", segment)
		entry = storagesTestChunk(entry, "adlr", storagesTestU32(nil, assets.Adler32(item.data)))
		index = storagesTestChunk(index, "File", entry)
	}
	binary.LittleEndian.PutUint64(archive[len(assets.MAGIC):], uint64(len(archive)))
	archive = append(archive, 0)
	archive = storagesTestU64(archive, uint64(len(index)))
	return append(archive, index...)
}

func layerLoadImagesPNGBytes(t testing.TB, pixels ...color.NRGBA) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, len(pixels), 1))
	for i, pixel := range pixels {
		im.SetNRGBA(i, 0, pixel)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, im); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

type layerURIContentBackend struct{ fstest.MapFS }

func (b layerURIContentBackend) Open(path string) (assets.ContentFile, int64, error) {
	file, err := b.MapFS.Open(path)
	if err != nil {
		return nil, 0, err
	}
	return file.(assets.ContentFile), int64(len(b.MapFS[path].Data)), nil
}

func (b layerURIContentBackend) ReadDir(path string) ([]assets.ContentEntry, error) {
	if path == "" {
		path = "."
	}
	entries, err := b.MapFS.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]assets.ContentEntry, len(entries))
	for i, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		out[i] = contentEntryFromInfo(info)
	}
	return out, nil
}

func (b layerURIContentBackend) Stat(path string) (assets.ContentEntry, error) {
	info, err := b.MapFS.Stat(path)
	if err != nil {
		return assets.ContentEntry{}, err
	}
	return contentEntryFromInfo(info), nil
}

func contentEntryFromInfo(info os.FileInfo) assets.ContentEntry {
	return assets.ContentEntry{Name: info.Name(), IsDir: info.IsDir(), Mode: info.Mode(), Size: info.Size()}
}

package runtime

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/tjs"
)

const (
	layerLoadImagesDefaultKey uint32 = 0x1fffffff
	layerLoadImagesAutoKey    uint32 = 0x01ffffff
	layerLoadImagesPaletteKey uint32 = 0x03000000
	layerLoadImagesMatteKey   uint32 = 0x04000000
)

// The order follows krkr2's core graphic-handler registration. Extensions
// without a Go decoder remain candidates and report their decoder status.
var layerGraphicExtensions = []string{
	".pvr", ".jxr", ".bpg", ".webp", ".bmp", ".dib", ".jpeg", ".jpg", ".jif", ".png", ".tlg", ".tlg5", ".tlg6", ".gif",
}

func supportedLayerImageExtension(ext string) bool {
	switch ext {
	case ".tlg", ".tlg5", ".tlg6", ".png", ".jif", ".jpg", ".jpeg", ".dib", ".bmp", ".gif":
		return true
	default:
		return false
	}
}

func (s *Services) readLayerImage(name string) ([]byte, error) {
	overlay := s.layerImageOverlay()
	_, data, err := s.readLayerImageResolved(name, &overlay)
	return data, err
}

func (s *Services) readLayerImageResolved(name string, overlay *layerImageOverlayLookup) (string, []byte, error) {
	if name == "" {
		return "", nil, fmt.Errorf("empty storage name")
	}
	if ext := strings.ToLower(extractStorageExt(name)); ext != "" {
		data, err := s.readStorage(name)
		if err != nil {
			return "", nil, err
		}
		if !supportedLayerImageExtension(ext) {
			return "", nil, fmt.Errorf("%w: Layer.loadImages extension %q", assets.ErrUnsupported, ext)
		}
		return name, data, nil
	}

	resolved, data, err := s.readFirstLayerImage(layerImageMainCandidates(name), overlay)
	if err != nil {
		return "", nil, fmt.Errorf("Layer.loadImages graphic %q: %w", name, err)
	}
	extension := strings.ToLower(extractStorageExt(resolved))
	if !supportedLayerImageExtension(extension) {
		return "", nil, fmt.Errorf("%w: Layer.loadImages extension %q", assets.ErrUnsupported, extension)
	}
	return resolved, data, nil
}

func (s *Services) readFirstLayerImage(candidates []string, overlay *layerImageOverlayLookup) (string, []byte, error) {
	if len(candidates) == 0 {
		return "", nil, assets.ErrNotFound
	}
	if overlay.save != nil {
		for _, candidate := range candidates {
			if strings.ContainsRune(candidate, '>') {
				continue
			}
			data, err := overlay.read(candidate)
			if err == nil {
				return candidate, data, nil
			}
			if !errors.Is(err, ErrSaveNotFound) && !errors.Is(err, ErrInvalidSaveName) {
				return "", nil, err
			}
		}
	}
	if s.Storage == nil {
		return "", nil, fmt.Errorf("%w: no storage", ErrUnsupportedDevice)
	}
	return s.Storage.ReadFirstExisting(candidates)
}

func layerImageMainCandidates(name string) []string {
	if extractStorageExt(name) != "" {
		return []string{name}
	}
	candidates := make([]string, 0, len(layerGraphicExtensions))
	for _, ext := range layerGraphicExtensions {
		candidates = append(candidates, name+ext)
	}
	return candidates
}

func layerImageSidecarCandidates(name, suffix string) []string {
	ext := extractStorageExt(name)
	stem := name[:len(name)-len(ext)]
	candidates := make([]string, 0, len(layerGraphicExtensions)+1)
	if ext != "" {
		candidates = append(candidates, stem+suffix+ext)
	}
	for _, candidateExt := range layerGraphicExtensions {
		candidate := stem + suffix + candidateExt
		if len(candidates) == 0 || candidate != candidates[0] {
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

func (s *Services) readLayerImageSidecar(name, suffix string, overlay *layerImageOverlayLookup) (string, []byte, error) {
	resolved, data, err := s.readFirstLayerImage(layerImageSidecarCandidates(name, suffix), overlay)
	if err != nil {
		return "", nil, err
	}
	extension := strings.ToLower(extractStorageExt(resolved))
	if !supportedLayerImageExtension(extension) {
		return "", nil, fmt.Errorf("%w: Layer.loadImages extension %q", assets.ErrUnsupported, extension)
	}
	return resolved, data, nil
}

// layerImageOverlayLookup shares the root mapping and parent check among
// candidates in one graphics lookup. A directory snapshot can rule out names;
// present or uncertain targets still use the ordinary checked lookup.
type layerImageOverlayLookup struct {
	save          *SaveStorage
	paths         savePathResolver
	checkedParent string
	entries       map[string]struct{}
}

func (s *Services) layerImageOverlay() layerImageOverlayLookup {
	if s.SaveDir == "" {
		return layerImageOverlayLookup{}
	}
	save := s.storagesOverlaySave()
	return layerImageOverlayLookup{save: save, paths: savePathResolver{project: save.Project, root: save.Root}}
}

func (l *layerImageOverlayLookup) read(name string) ([]byte, error) {
	if l.save.Backend != nil {
		return l.save.Read(name)
	}
	normalized, path, err := l.paths.path(name)
	if err != nil {
		return nil, err
	}
	return l.save.readLocal(normalized, path)
}

// A present candidate or an uncertain lookup uses the normal reader, which
// preserves error ordering.
func (l *layerImageOverlayLookup) absent(candidates []string) bool {
	if l.save == nil {
		return true
	}
	if l.save.Backend != nil {
		return false
	}
	for _, candidate := range candidates {
		if strings.ContainsRune(candidate, '>') {
			continue
		}
		_, path, err := l.paths.path(candidate)
		if errors.Is(err, ErrInvalidSaveName) {
			continue
		}
		if err != nil {
			return false
		}
		if parent := filepath.Dir(path); parent != l.checkedParent {
			if l.save.checkParent(path) != nil {
				return false
			}
			l.checkedParent = parent
			l.entries = imageOverlayDirectory(parent)
		}
		if l.entries != nil {
			base := filepath.Base(path)
			if plainImageOverlayBasename(base) {
				if _, found := l.entries[strings.ToLower(base)]; !found {
					continue
				}
			}
		}
		_, err = l.save.target(path)
		if !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

type layerArchiveImages struct {
	main, mask, province assets.GraphicArchiveFile
}

func (s *Services) layerImageArchiveCacheKey(name string, key uint32) (assets.GraphicCacheKey, layerArchiveImages, bool) {
	if _, lzfs := lzfsStorageSource(name); lzfs || isVarStorage(name) || s.Storage == nil {
		return assets.GraphicCacheKey{}, layerArchiveImages{}, false
	}
	batch := s.activeImageLookupBatch(name)
	if batch != nil {
		if entry, ok := batch.entries[name]; ok {
			if entry.versions.Unchanged() {
				return assets.GraphicCacheKey{Name: entry.identity, ColorKey: key}, entry.files, true
			}
			batch.disable()
			batch = nil
		}
	}
	return s.probeLayerImageArchive(name, key, batch)
}

func (s *Services) probeLayerImageArchive(name string, key uint32, batch *imageLookupBatch) (assets.GraphicCacheKey, layerArchiveImages, bool) {
	overlay := s.layerImageOverlay()
	main := layerImageMainCandidates(name)
	if !overlay.absent(main) {
		return assets.GraphicCacheKey{}, layerArchiveImages{}, false
	}
	lookup := s.Storage.NewGraphicArchiveLookup()
	file, eligible := lookup.Probe(main, extractStorageExt(name) == "")
	if !eligible || !supportedLayerImageExtension(strings.ToLower(extractStorageExt(file.Name))) {
		return assets.GraphicCacheKey{}, layerArchiveImages{}, false
	}
	mask := layerImageSidecarCandidates(file.Name, "_m")
	province := layerImageSidecarCandidates(file.Name, "_p")
	if !overlay.absent(mask) || !overlay.absent(province) {
		return assets.GraphicCacheKey{}, layerArchiveImages{}, false
	}
	maskFile, maskEligible := lookup.Probe(mask, true)
	provinceFile, provinceEligible := lookup.Probe(province, true)
	if !maskEligible || !provinceEligible ||
		maskFile.Name != "" && !supportedLayerImageExtension(strings.ToLower(extractStorageExt(maskFile.Name))) ||
		provinceFile.Name != "" && !supportedLayerImageExtension(strings.ToLower(extractStorageExt(provinceFile.Name))) {
		return assets.GraphicCacheKey{}, layerArchiveImages{}, false
	}
	files := layerArchiveImages{main: file, mask: maskFile, province: provinceFile}
	identity := fmt.Sprintf("%q:%q:%q:%q:%q", name, file.Name, file.Version, maskFile.Version, provinceFile.Version)
	if batch != nil && len(batch.entries) < 256 && batch.watch.unchanged() {
		batch.entries[name] = imageLookupEntry{identity: identity, files: files, versions: lookup.Versions()}
	}
	return assets.GraphicCacheKey{Name: identity, ColorKey: key}, files, true
}

func layerImageIndexedFormat(data []byte) bool {
	if bytes.HasPrefix(data, []byte("BM")) {
		return len(data) >= 30 && binary.LittleEndian.Uint16(data[28:30]) <= 8
	}
	const pngSignature = "\x89PNG\r\n\x1a\n"
	return len(data) > 25 && bytes.HasPrefix(data, []byte(pngSignature)) && data[25] == 3
}

func applyLayerImageKey(im *assets.Image, data []byte, key uint32) error {
	if key == layerLoadImagesDefaultKey {
		return nil
	}
	pixels := im.RGBA
	switch {
	case key == layerLoadImagesAutoKey:
		rowBytes := int(im.Width) * 4
		counts := make(map[uint32]int, im.Width)
		var selected uint32
		maximum := 0
		for offset := 0; offset < rowBytes; offset += 4 {
			p := pixels[offset : offset+4]
			color := uint32(p[0])<<16 | uint32(p[1])<<8 | uint32(p[2])
			counts[color]++
			if counts[color] > maximum {
				maximum, selected = counts[color], color
			}
		}
		setLayerImageKey(pixels, selected)
	case key&0xff000000 == 0:
		setLayerImageKey(pixels, key&0x00ffffff)
	case key&0xff000000 == layerLoadImagesPaletteKey:
		if !layerImageIndexedFormat(data) {
			return nil
		}
		indexed, err := assets.DecodeIndexedImage(data)
		if err != nil {
			return err
		}
		if indexed.Width != im.Width || indexed.Height != im.Height || len(indexed.Pixels) != int(im.Width*im.Height) {
			return fmt.Errorf("%w: Layer.loadImages indexed image dimensions mismatch", assets.ErrMalformed)
		}
		for i, index := range indexed.Pixels {
			if index == uint8(key) {
				pixels[i*4+3] = 0
			} else {
				pixels[i*4+3] = 255
			}
		}
	case key&0xff000000 == layerLoadImagesMatteKey:
		matte := [3]int32{int32(key >> 16 & 0xff), int32(key >> 8 & 0xff), int32(key & 0xff)}
		for i := 0; i < len(pixels); i += 4 {
			alpha := int32(pixels[i+3])
			for channel := range 3 {
				value := int32(pixels[i+channel])
				pixels[i+channel] = uint8(matte[channel] + ((value - matte[channel]) * alpha >> 8))
			}
			pixels[i+3] = 255
		}
	}
	return nil
}

func setLayerImageKey(pixels []byte, color uint32) {
	for i := 0; i < len(pixels); i += 4 {
		p := pixels[i : i+4]
		matches := (uint32(p[0])<<16 | uint32(p[1])<<8 | uint32(p[2])) == color
		if matches {
			p[3] = 0
		} else {
			p[3] = 255
		}
	}
}

func layerImageMetadata(vm *tjs.VM, tags map[string]string) (tjs.Value, error) {
	if len(tags) == 0 {
		return tjs.NullValue, nil
	}
	result, err := vm.NewDictionary()
	if err != nil {
		return tjs.VoidValue, err
	}
	object, ok := vm.Objects.Lookup(result.ObjectRef().Object)
	if !ok {
		return tjs.VoidValue, fmt.Errorf("Layer.loadImages metadata allocation failed")
	}
	for name, value := range tags {
		if err := object.Set(name, tjs.StringValue(value)); err != nil {
			return tjs.VoidValue, err
		}
	}
	return result, nil
}

func (s *Services) layerLoadImages(vm *tjs.VM, layer *Layer, id tjs.ObjectID, args []tjs.Value) (tjs.Value, error) {
	if len(args) == 0 {
		return tjs.VoidValue, fmt.Errorf("Layer.loadImages requires a storage")
	}
	name := ""
	key := layerLoadImagesDefaultKey
	if args[0].Kind() == tjs.KindObject && !args[0].IsNull() {
		if vm == nil || vm.Objects == nil {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages requires a VM")
		}
		options, ok := vm.Objects.Lookup(args[0].ObjectRef().Object)
		if !ok || !options.IsValid() {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages requires a valid options object")
		}
		storage, ok := options.Get("storage")
		if !ok || storage.IsVoid() {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages requires a storage")
		}
		name = storage.Text()
		if value, ok := options.Get("key"); ok && !value.IsVoid() {
			n, err := value.Int()
			if err != nil {
				return tjs.VoidValue, err
			}
			key = uint32(n)
		}
	} else {
		name = args[0].Text()
	}
	if len(args) > 1 && !args[1].IsVoid() {
		n, err := args[1].Int()
		if err != nil {
			return tjs.VoidValue, err
		}
		key = uint32(n)
	}

	s.mu.RLock()
	validType := layer.Type != LayerBinder && layer.Type != LayerEffect && layer.Type != LayerFilter
	s.mu.RUnlock()
	if !validType {
		return tjs.VoidValue, fmt.Errorf("%w: layer type cannot have an image", ErrInvalidLayer)
	}

	profile := os.Getenv("KRKRGO_RENDER_STATS") != "" || os.Getenv("KRKRGO_STARTUP_TIMING") == "1"
	stallTrace := StallTraceEnabled()
	var colorKeyTime, maskTime, provinceTime, metadataTime, commitTime time.Duration
	readStarted := time.Now()
	cacheKey, files, cacheEligible := s.layerImageArchiveCacheKey(name, key)
	resolvedName := files.main.Name
	var cached assets.GraphicCacheEntry
	var cacheHit bool
	var data []byte
	var err error
	var overlay layerImageOverlayLookup
	if cacheEligible {
		cached, cacheHit = s.Storage.GraphicCacheGet(cacheKey)
		if !cacheHit {
			data, err = files.main.Read()
		}
	} else {
		overlay = s.layerImageOverlay()
		resolvedName, data, err = s.readLayerImageResolved(name, &overlay)
	}
	if err != nil {
		return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q: %w", name, err)
	}
	readTime := time.Since(readStarted)
	var decoded assets.Image
	var province []byte
	var tags map[string]string
	var width, height int32
	var decodeTime time.Duration
	if cacheHit {
		decoded = assets.Image{Width: cached.Width, Height: cached.Height, RGBA: cached.RGBA}
		province = cached.Province
		tags = cached.Metadata
		width, height = int32(decoded.Width), int32(decoded.Height)
	} else {
		decodeStarted := time.Now()
		var decodeErr error
		type layerDecodeResult struct {
			image assets.Image
			err   error
		}
		decodeDone := make(chan layerDecodeResult, 1)
		go func() {
			image, err := s.Storage.DecodeImage(data)
			decodeDone <- layerDecodeResult{image: image, err: err}
		}()
		var maskData, provinceData []byte
		var maskErr, provinceErr error
		if cacheEligible {
			maskData, maskErr = files.mask.Read()
			provinceData, provinceErr = files.province.Read()
		} else {
			_, maskData, maskErr = s.readLayerImageSidecar(resolvedName, "_m", &overlay)
			_, provinceData, provinceErr = s.readLayerImageSidecar(resolvedName, "_p", &overlay)
		}
		result := <-decodeDone
		decoded, decodeErr = result.image, result.err
		decodeTime = time.Since(decodeStarted)
		if decodeErr != nil {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q: %w", name, decodeErr)
		}
		width, height = int32(decoded.Width), int32(decoded.Height)
		if !validLayerImageSize(width, height, len(decoded.RGBA), 4) {
			return tjs.VoidValue, fmt.Errorf("%w: Layer.loadImages image dimensions %dx%d", ErrInvalidLayer, width, height)
		}
		if profile && readTime+decodeTime >= 2*time.Millisecond {
			log.Printf("krkrgo startup-image storage=%q bytes=%d decoded=%dx%d read=%s decode=%s", name, len(data), width, height, readTime, decodeTime)
		}
		if stallTrace {
			stageStarted := time.Now()
			err = applyLayerImageKey(&decoded, data, key)
			colorKeyTime = time.Since(stageStarted)
		} else {
			err = applyLayerImageKey(&decoded, data, key)
		}
		if err != nil {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q color key: %w", name, err)
		}
		var maskStarted time.Time
		if stallTrace {
			maskStarted = time.Now()
		}
		if maskErr == nil {
			mask, err := s.Storage.DecodeImage(maskData)
			if err != nil {
				return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q mask: %w", resolvedName, err)
			}
			if mask.Width != decoded.Width || mask.Height != decoded.Height {
				return tjs.VoidValue, fmt.Errorf("%w: Layer.loadImages mask %dx%d does not match image %dx%d",
					ErrInvalidLayer, mask.Width, mask.Height, decoded.Width, decoded.Height)
			}
			paletteMask := layerImageIndexedFormat(maskData)
			for i := 0; i < len(decoded.RGBA); i += 4 {
				if paletteMask {
					decoded.RGBA[i+3] = uint8((uint32(mask.RGBA[i])*77 + uint32(mask.RGBA[i+1])*150 + uint32(mask.RGBA[i+2])*29) >> 8)
				} else {
					decoded.RGBA[i+3] = mask.RGBA[i+2]
				}
			}
		} else if !errors.Is(maskErr, assets.ErrNotFound) {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q mask: %w", resolvedName, maskErr)
		}
		if stallTrace {
			maskTime = time.Since(maskStarted)
		}
		var provinceStarted time.Time
		if stallTrace {
			provinceStarted = time.Now()
		}
		if provinceErr == nil {
			indexed, err := assets.DecodeIndexedImage(provinceData)
			if err != nil {
				return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q province: %w", resolvedName, err)
			}
			if indexed.Width == 0 || indexed.Height == 0 || indexed.Width > uint32(width) || indexed.Height > uint32(height) {
				return tjs.VoidValue, fmt.Errorf("%w: Layer.loadImages province %dx%d cannot tile to image %dx%d",
					ErrProvinceSizeMismatch, indexed.Width, indexed.Height, width, height)
			}
			province = make([]byte, int(width)*int(height))
			for y := 0; y < int(height); y++ {
				sourceRow, targetRow := (y%int(indexed.Height))*int(indexed.Width), y*int(width)
				for x := 0; x < int(width); x++ {
					province[targetRow+x] = indexed.Pixels[sourceRow+x%int(indexed.Width)]
				}
			}
		} else if !errors.Is(provinceErr, assets.ErrNotFound) {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q province: %w", resolvedName, provinceErr)
		}
		if stallTrace {
			provinceTime = time.Since(provinceStarted)
		}
		var metadataStarted time.Time
		if stallTrace {
			metadataStarted = time.Now()
		}
		tags, err = assets.ImageMetadata(data)
		if err != nil {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q metadata: %w", name, err)
		}
		if stallTrace {
			metadataTime = time.Since(metadataStarted)
		}
		if cacheEligible {
			// The archive must still be the version observed before reading.
			if current, _, ok := s.probeLayerImageArchive(name, key, nil); ok && current == cacheKey {
				s.Storage.GraphicCachePut(cacheKey, assets.GraphicCacheEntry{
					Width:    decoded.Width,
					Height:   decoded.Height,
					RGBA:     decoded.RGBA,
					Province: province,
					Metadata: tags,
				})
			}
		}
	}
	result, err := layerImageMetadata(vm, tags)
	if err != nil {
		return tjs.VoidValue, err
	}

	commitStarted := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Layers[id] != layer {
		return tjs.VoidValue, fmt.Errorf("Layer.loadImages: context has no Layer native instance")
	}
	if layer.Type == LayerBinder || layer.Type == LayerEffect || layer.Type == LayerFilter {
		return tjs.VoidValue, fmt.Errorf("%w: layer type cannot have an image", ErrInvalidLayer)
	}
	if width < layer.Bounds.Width {
		layer.Bounds.Width = width
		layer.ImageLeft = 0
	}
	if height < layer.Bounds.Height {
		layer.Bounds.Height = height
		layer.ImageTop = 0
	}
	layer.ImageLeft = maxInt32(layer.ImageLeft, layer.Bounds.Width-width)
	layer.ImageTop = maxInt32(layer.ImageTop, layer.Bounds.Height-height)
	layer.ClearProvince()
	if err := layer.SetRGBAOwned(width, height, decoded.RGBA); err != nil {
		return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q: %w", name, err)
	}
	if len(province) != 0 {
		if err := layer.SetProvinceOwned(width, height, province); err != nil {
			return tjs.VoidValue, fmt.Errorf("Layer.loadImages %q: %w", name, err)
		}
	}
	resetNativeLayerClip(layer)
	layer.imageModified = true
	layer.markImageDirty()
	if stallTrace {
		commitTime = time.Since(commitStarted)
		traceStallLayerLoad(name, resolvedName, s.TimeMS, len(data), len(decoded.RGBA), width, height, readTime, decodeTime, colorKeyTime, maskTime, provinceTime, metadataTime, commitTime)
	}
	return result, nil
}

// layerLoadProvinceImage loads the palette indices as the hit-test/composition
// province plane, not as visible RGB pixels.
func (s *Services) layerLoadProvinceImage(layer *Layer, id tjs.ObjectID, args []tjs.Value) error {
	if len(args) == 0 {
		return fmt.Errorf("Layer.loadProvinceImage requires a storage")
	}
	name := args[0].Text()

	s.mu.Lock()
	if s.Layers[id] != layer {
		s.mu.Unlock()
		return fmt.Errorf("Layer.loadProvinceImage: context has no Layer native instance")
	}
	if !layer.validImage() {
		s.mu.Unlock()
		return fmt.Errorf("%w: Layer.loadProvinceImage requires a main image", ErrInvalidLayer)
	}
	width, height := layer.ImageWidth, layer.ImageHeight
	layer.Province = nil
	layer.ProvinceWidth, layer.ProvinceHeight = 0, 0
	s.mu.Unlock()

	clearProvinceOnError := func(err error) error {
		if err != nil {
			s.mu.Lock()
			if s.Layers[id] == layer {
				layer.Province = nil
				layer.ProvinceWidth, layer.ProvinceHeight = 0, 0
			}
			s.mu.Unlock()
		}
		return err
	}

	data, err := s.readLayerImage(name)
	if err != nil {
		return clearProvinceOnError(fmt.Errorf("Layer.loadProvinceImage %q: %w", name, err))
	}
	indexed, err := assets.DecodeIndexedImage(data)
	if err != nil {
		return clearProvinceOnError(fmt.Errorf("Layer.loadProvinceImage %q: %w", name, err))
	}
	if indexed.Width == 0 || indexed.Height == 0 ||
		indexed.Width > uint32(width) || indexed.Height > uint32(height) ||
		!validLayerImageSize(int32(indexed.Width), int32(indexed.Height), len(indexed.Pixels), 1) ||
		!validLayerImageSize(width, height, int(uint64(width)*uint64(height)), 1) {
		return clearProvinceOnError(fmt.Errorf("%w: Layer.loadProvinceImage %q is %dx%d, cannot tile to main image %dx%d",
			ErrProvinceSizeMismatch, name, indexed.Width, indexed.Height, width, height))
	}
	tiled := make([]byte, int(width)*int(height))
	sourceWidth, sourceHeight := int(indexed.Width), int(indexed.Height)
	for y := 0; y < int(height); y++ {
		sourceRow := (y % sourceHeight) * sourceWidth
		targetRow := y * int(width)
		for x := 0; x < int(width); x++ {
			tiled[targetRow+x] = indexed.Pixels[sourceRow+x%sourceWidth]
		}
	}
	indexed.Pixels = tiled

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Layers[id] != layer || !layer.validImage() ||
		layer.ImageWidth != width || layer.ImageHeight != height {
		layer.Province = nil
		layer.ProvinceWidth, layer.ProvinceHeight = 0, 0
		return fmt.Errorf("%w: Layer.loadProvinceImage main image changed during load", ErrInvalidLayer)
	}
	layer.Province = append(layer.Province[:0], indexed.Pixels...)
	layer.ProvinceWidth, layer.ProvinceHeight = width, height
	layer.imageModified = true
	layer.markImageDirty()
	return nil
}

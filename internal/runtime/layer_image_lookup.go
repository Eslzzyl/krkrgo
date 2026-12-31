package runtime

import (
	"path/filepath"
	"strings"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/core"
)

// imageLookupBatch shares successful archive resolutions during event
// dispatch. The ordinary lookup remains authoritative if a watched path or
// the storage search order changes, or if the filesystem cannot be watched.
type imageLookupBatch struct {
	depth, requests int
	disabled        bool
	project, save   string
	storage         *assets.Storage
	version         uint64
	watch           imagePathWatch
	entries         map[string]imageLookupEntry
}

type imageLookupEntry struct {
	identity string
	files    layerArchiveImages
	versions assets.GraphicArchiveVersions
}

func (b *imageLookupBatch) end() {
	b.depth--
	if b.depth == 0 {
		b.reset()
	}
}

func (b *imageLookupBatch) reset() {
	b.watch.close()
	*b = imageLookupBatch{depth: b.depth}
}

func (b *imageLookupBatch) disable() {
	b.reset()
	b.disabled = true
}

func (s *Services) activeImageLookupBatch(name string) *imageLookupBatch {
	b := &s.imageLookups
	if !canWatchImagePaths || b.depth == 0 || b.disabled || s.SaveBackend != nil || strings.HasPrefix(name, "/") || strings.ContainsAny(name, `\:>`) {
		return nil
	}
	if _, err := core.StorageName(name); err != nil {
		return nil
	}
	version := s.Storage.GraphicLookupVersion()
	if b.watch != nil {
		if b.storage != s.Storage || b.project != s.Storage.Project || b.save != s.SaveDir || !b.watch.unchanged() {
			b.disable()
			return nil
		}
		if b.version == version {
			return b
		}
		// Compaction and remounts invalidate the old resolution pass. A later
		// bulk load in the same event can start a fresh one.
		b.reset()
	}
	if b.watch == nil {
		// Set up OS watches for bulk script loads, not for single-image events.
		b.requests++
		if b.requests < 8 {
			return nil
		}
		if len(s.Storage.Archives) == 0 {
			b.disabled = true
			return nil
		}
		b.watch = watchImagePaths(s.Storage.Project, s.SaveDir)
		if b.watch == nil {
			b.disabled = true
			return nil
		}
		for _, archive := range s.Storage.Archives {
			if archive == nil || !layerLookupPathWithin(s.Storage.Project, archive.Path) {
				b.disable()
				return nil
			}
			canonical, err := core.ResolveExistingPath(archive.Path)
			if err != nil || !strings.EqualFold(canonical, archive.Path) {
				b.disable()
				return nil
			}
		}
		if !b.watch.unchanged() {
			b.disable()
			return nil
		}
		b.storage, b.project, b.save = s.Storage, s.Storage.Project, s.SaveDir
		b.version = version
		b.entries = make(map[string]imageLookupEntry)
	}
	return b
}

func layerLookupPathWithin(root, name string) bool {
	relative, err := filepath.Rel(root, name)
	return err == nil && filepath.IsLocal(relative)
}

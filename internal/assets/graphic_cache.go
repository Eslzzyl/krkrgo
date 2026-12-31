package assets

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

const maxGraphicCacheEntries = 4096

type graphicArchiveRevision struct {
	size, modified int64
}

// GraphicArchiveLookup shares directory and archive metadata across the image
// and its sidecars. Its lifetime is one resolution pass; start a new lookup to
// observe filesystem changes, including when revalidating after a read.
type GraphicArchiveLookup struct {
	storage   *Storage
	search    storageCandidateLookup
	revisions map[*Archive]graphicArchiveRevision
}

// GraphicArchiveVersions records the opened archive revisions used by a
// resolution. Callers must separately check for changes to path resolution.
type GraphicArchiveVersions struct {
	revisions map[*Archive]graphicArchiveRevision
}

func (l *GraphicArchiveLookup) Versions() GraphicArchiveVersions {
	return GraphicArchiveVersions{revisions: l.revisions}
}

func openedGraphicArchiveInfo(archive *Archive) (os.FileInfo, bool) {
	file, ok := archive.file.(interface{ Stat() (os.FileInfo, error) })
	if !ok {
		return nil, false
	}
	info, err := file.Stat()
	return info, err == nil && info.Mode().IsRegular()
}

func (v GraphicArchiveVersions) Unchanged() bool {
	for archive, revision := range v.revisions {
		info, ok := openedGraphicArchiveInfo(archive)
		if !ok || info.Size() != revision.size || info.ModTime().UnixNano() != revision.modified {
			return false
		}
	}
	return true
}

func (s *Storage) NewGraphicArchiveLookup() GraphicArchiveLookup {
	return GraphicArchiveLookup{storage: s}
}

// GraphicArchiveFile identifies a dependency resolved by Probe. The zero value
// denotes an absent dependency.
type GraphicArchiveFile struct {
	Name, Version string
	archive       *Archive
	member        string
}

func (f GraphicArchiveFile) Read() ([]byte, error) {
	if f.archive == nil {
		return nil, ErrNotFound
	}
	return f.archive.Read(f.member)
}

// Probe resolves image candidates without reading their bytes. Absent
// candidates and unprotected members of stable local archives are eligible.
// first selects ReadFirstExisting's candidate ordering rather than Read's.
func (l *GraphicArchiveLookup) Probe(names []string, first bool) (file GraphicArchiveFile, eligible bool) {
	s := l.storage
	if s == nil || s.backend != nil || len(names) == 0 {
		return GraphicArchiveFile{}, false
	}
	probe := func(index int, member string) bool {
		if index < 0 || index >= len(s.Archives) {
			return false
		}
		archive := s.Archives[index]
		entry, exists := archive.Entries[member]
		if !exists || entry.Encrypted {
			return false
		}
		revision, checked := l.revisions[archive]
		if !checked {
			opened, ok := openedGraphicArchiveInfo(archive)
			if !ok {
				return false
			}
			current, err := statWithIdentity(archive.Path)
			if err != nil || !os.SameFile(opened, current) {
				return false
			}
			revision = graphicArchiveRevision{size: opened.Size(), modified: opened.ModTime().UnixNano()}
			if l.revisions == nil {
				l.revisions = make(map[*Archive]graphicArchiveRevision)
			}
			l.revisions[archive] = revision
		}
		file.archive, file.member = archive, member
		file.Version = fmt.Sprintf("%d:%s:%d:%d", index, member, revision.size, revision.modified)
		return true
	}
	if first && len(s.searchPaths) > 0 {
		name, _, hit, fallback, err := s.readFirstLooseExistingWithSearchPaths(names, probe, &l.search)
		if err != nil {
			return GraphicArchiveFile{}, false
		}
		if hit {
			file.Name = name
			return file, true
		}
		if !fallback {
			return GraphicArchiveFile{}, true
		}
	}
	for _, name := range names {
		normalized, err := s.normalize(name, false)
		if err != nil {
			return GraphicArchiveFile{}, false
		}
		located, err := s.resolve(normalized, &l.search)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return GraphicArchiveFile{}, false
		}
		loose, err := s.loosePathWithLookup(located, &l.search)
		if err != nil || loose != "" {
			return GraphicArchiveFile{}, false
		}
		index, member, ok := s.archiveLocation(located)
		if !ok || !probe(index, member) {
			return GraphicArchiveFile{}, false
		}
		file.Name = name
		return file, true
	}
	return GraphicArchiveFile{}, true
}

// GraphicCacheKey identifies one fully processed graphic request.
type GraphicCacheKey struct {
	Name     string
	ColorKey uint32
	Mode     uint8
	Width    uint32
	Height   uint32
}

// GraphicCacheEntry stores the result after image, mask, province, and color-key processing.
type GraphicCacheEntry struct {
	Width    uint32
	Height   uint32
	RGBA     []byte
	Province []byte
	Metadata map[string]string
}

type graphicCacheItem struct {
	key   GraphicCacheKey
	value GraphicCacheEntry
	older *graphicCacheItem
	newer *graphicCacheItem
}

type graphicCache struct {
	mu      sync.Mutex
	entries map[GraphicCacheKey]*graphicCacheItem
	oldest  *graphicCacheItem
	newest  *graphicCacheItem
	bytes   uint64
}

func (s *Storage) GraphicCacheGet(key GraphicCacheKey) (GraphicCacheEntry, bool) {
	if s == nil || s.limits.CacheBytes == 0 {
		return GraphicCacheEntry{}, false
	}
	cache := &s.graphicCache
	cache.mu.Lock()
	item, ok := cache.entries[key]
	if !ok {
		cache.mu.Unlock()
		return GraphicCacheEntry{}, false
	}
	cache.touch(item)
	value := item.value // Entries keep immutable buffers, even after eviction.
	cache.mu.Unlock()
	return cloneGraphicCacheEntry(value), true
}

func (s *Storage) GraphicCachePut(key GraphicCacheKey, value GraphicCacheEntry) {
	if s == nil || s.limits.CacheBytes == 0 {
		return
	}
	valueBytes := graphicCacheEntryBytes(value)
	if valueBytes > s.limits.CacheBytes {
		return
	}
	value = cloneGraphicCacheEntry(value)
	cache := &s.graphicCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries == nil {
		cache.entries = make(map[GraphicCacheKey]*graphicCacheItem)
	}
	if old, ok := cache.entries[key]; ok {
		cache.unlink(old)
		delete(cache.entries, key)
		cache.bytes -= graphicCacheEntryBytes(old.value)
	}
	for len(cache.entries) >= maxGraphicCacheEntries || cache.bytes > s.limits.CacheBytes-valueBytes {
		cache.removeOldest()
	}
	item := &graphicCacheItem{key: key, value: value}
	cache.entries[key] = item
	cache.appendNewest(item)
	cache.bytes += valueBytes
}

func (cache *graphicCache) appendNewest(item *graphicCacheItem) {
	item.older = cache.newest
	item.newer = nil
	if cache.newest != nil {
		cache.newest.newer = item
	} else {
		cache.oldest = item
	}
	cache.newest = item
}

func (cache *graphicCache) touch(item *graphicCacheItem) {
	if item == cache.newest {
		return
	}
	if item.older != nil {
		item.older.newer = item.newer
	} else {
		cache.oldest = item.newer
	}
	if item.newer != nil {
		item.newer.older = item.older
	}
	cache.appendNewest(item)
}

func (cache *graphicCache) unlink(item *graphicCacheItem) {
	if item.older != nil {
		item.older.newer = item.newer
	} else {
		cache.oldest = item.newer
	}
	if item.newer != nil {
		item.newer.older = item.older
	} else {
		cache.newest = item.older
	}
	item.older = nil
	item.newer = nil
}

func (cache *graphicCache) removeOldest() {
	item := cache.oldest
	if item == nil {
		return
	}
	cache.unlink(item)
	delete(cache.entries, item.key)
	cache.bytes -= graphicCacheEntryBytes(item.value)
}

func (cache *graphicCache) clear() {
	cache.mu.Lock()
	cache.entries = nil
	cache.oldest = nil
	cache.newest = nil
	cache.bytes = 0
	cache.mu.Unlock()
}

func cloneGraphicCacheEntry(value GraphicCacheEntry) GraphicCacheEntry {
	metadata := make(map[string]string, len(value.Metadata))
	for key, item := range value.Metadata {
		metadata[key] = item
	}
	return GraphicCacheEntry{
		Width:    value.Width,
		Height:   value.Height,
		RGBA:     append([]byte(nil), value.RGBA...),
		Province: append([]byte(nil), value.Province...),
		Metadata: metadata,
	}
}

func graphicCacheEntryBytes(value GraphicCacheEntry) uint64 {
	size := uint64(len(value.RGBA) + len(value.Province))
	for key, item := range value.Metadata {
		size += uint64(len(key) + len(item))
	}
	return size
}

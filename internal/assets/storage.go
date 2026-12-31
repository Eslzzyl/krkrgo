package assets

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eslzzyl/krkrgo/internal/core"
)

// ErrUnsupportedStorageMedia identifies a storage name whose media backend is
// not available to the project-backed Go storage implementation.
var ErrUnsupportedStorageMedia = errors.New("unsupported storage media")

// Storage resolves loose files and mounted XP3 archives. Later archives and
// later search paths override earlier ones; loose files override archives.
type Storage struct {
	Project              string
	Archives             []*Archive
	Catalog              map[string]int
	limits               core.Limits
	searchPaths          []string
	imageCache           imageDecodeCache
	graphicCache         graphicCache
	graphicLookupVersion atomic.Uint64
	psbMediaMu           sync.RWMutex
	psbMediaDomains      map[string]struct{}
	psbMediaResources    map[string][]byte
	psdMediaMu           sync.RWMutex
	psdMediaLoadMu       sync.Mutex
	psdMediaDocuments    map[string]*psdMediaDocument

	filterMu           sync.RWMutex
	extractionFilter   ExtractionFilter
	directoryMu        sync.Mutex
	directories        map[string]directoryIndex
	directoryAge       uint64
	cacheProject       string
	contentDirectoryMu sync.RWMutex
	contentDirectories map[string][]ContentEntry
	backend            ContentBackend
}

const maxStorageDirectoryIndexes = 128

type directoryIndex struct {
	info    os.FileInfo
	entries map[string]directoryEntry
	age     uint64
}

type directoryEntry struct {
	name      string
	collision bool
}

// statWithIdentity records size, timestamps and identity from one handle on
// Windows. Stat alone defers its identity lookup until SameFile, which opens
// the path again and may observe a replacement instead of the reported file.
func statWithIdentity(path string) (os.FileInfo, error) {
	if runtime.GOOS == "windows" {
		if file, err := os.Open(path); err == nil {
			info, err := file.Stat()
			_ = file.Close()
			if err == nil {
				return info, nil
			}
		} else if os.IsNotExist(err) {
			return nil, err
		}
	}
	return os.Stat(path)
}

func sameDirectoryMetadata(old, current os.FileInfo) bool {
	return old.Mode() == current.Mode() && old.Size() == current.Size() &&
		old.ModTime().Equal(current.ModTime()) && os.SameFile(old, current)
}

func (s *Storage) directoryEntries(path string, info os.FileInfo) (map[string]directoryEntry, error) {
	s.directoryMu.Lock()
	if s.cacheProject != s.Project {
		s.directories = nil
		s.cacheProject = s.Project
	}
	if index, ok := s.directories[path]; ok && sameDirectoryMetadata(index.info, info) {
		s.directoryAge++
		index.age = s.directoryAge
		s.directories[path] = index
		s.directoryMu.Unlock()
		return index.entries, nil
	}
	s.directoryMu.Unlock()

	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	indexed := make(map[string]directoryEntry, len(entries))
	for _, entry := range entries {
		key := asciiLower(entry.Name())
		if previous, ok := indexed[key]; ok {
			previous.collision = true
			indexed[key] = previous
		} else {
			indexed[key] = directoryEntry{name: entry.Name()}
		}
	}

	s.directoryMu.Lock()
	if s.directories == nil {
		s.directories = make(map[string]directoryIndex)
	}
	s.directoryAge++
	s.directories[path] = directoryIndex{info: info, entries: indexed, age: s.directoryAge}
	if len(s.directories) > maxStorageDirectoryIndexes {
		oldestPath := ""
		oldestAge := ^uint64(0)
		for candidate, cached := range s.directories {
			if cached.age < oldestAge {
				oldestPath, oldestAge = candidate, cached.age
			}
		}
		delete(s.directories, oldestPath)
	}
	s.directoryMu.Unlock()
	return indexed, nil
}

// GraphicLookupVersion changes when a storage operation invalidates resolution
// indexes or changes the archive and auto-path search order.
func (s *Storage) GraphicLookupVersion() uint64 { return s.graphicLookupVersion.Load() }

func (s *Storage) clearDirectoryIndexes() {
	s.graphicLookupVersion.Add(1)
	s.directoryMu.Lock()
	s.directories = nil
	s.cacheProject = s.Project
	s.directoryMu.Unlock()
}

func OpenStorage(project string, limits core.Limits) (*Storage, error) {
	project, err := filepath.Abs(project)
	if err != nil {
		return nil, err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(project)
	if err != nil {
		return nil, err
	}
	preferredArchive := ""
	archiveDirs := []string{project}
	dataSearch := false
	if !st.IsDir() {
		if !st.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(project), ".xp3") {
			return nil, fmt.Errorf("project is not a directory or XP3 file: %s", project)
		}
		preferredArchive = project
		archiveDir := filepath.Dir(project)
		project = archiveDir
		archiveDirs = []string{archiveDir}
		if strings.EqualFold(filepath.Base(archiveDir), "data") {
			project = filepath.Dir(archiveDir)
			archiveDirs = []string{project, archiveDir}
			dataSearch = true
		}
	}
	if limits.IndexBytes == 0 || limits.FileBytes == 0 || limits.Entries == 0 {
		return nil, fmt.Errorf("%w: zero storage limit", ErrLimit)
	}
	paths := make([]string, 0)
	seenPaths := make(map[string]struct{})
	for _, archiveDir := range archiveDirs {
		entries, err := os.ReadDir(archiveDir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".xp3") {
				continue
			}
			path := filepath.Join(archiveDir, e.Name())
			if _, exists := seenPaths[path]; exists {
				continue
			}
			seenPaths[path] = struct{}{}
			paths = append(paths, path)
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		ai, an, as := archivePriority(paths[i])
		aj, bn, bs := archivePriority(paths[j])
		if ai != aj {
			return !ai
		}
		if an != bn {
			return an < bn
		}
		return as < bs
	})
	s := &Storage{Project: project, Catalog: make(map[string]int), limits: limits}
	for _, path := range paths {
		if err := s.Mount(path, limits); err != nil {
			if errors.Is(err, ErrNotArchive) {
				if path == preferredArchive {
					return nil, fmt.Errorf("open XP3 file %q: %w", path, err)
				}
				continue
			}
			return nil, err
		}
	}
	if dataSearch {
		if err := s.AddSearchPath("data/"); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func NewStorage(project string, limits core.Limits) (*Storage, error) {
	return OpenStorage(project, limits)
}

// SetExtractionFilter applies a protected XP3 entry callback to current and future mounts.
func (s *Storage) SetExtractionFilter(filter ExtractionFilter) {
	if s == nil {
		return
	}
	s.filterMu.Lock()
	s.extractionFilter = filter
	for _, archive := range s.Archives {
		if archive != nil {
			archive.SetExtractionFilter(filter)
		}
	}
	s.filterMu.Unlock()
}

func (s *Storage) Mount(path string, limits core.Limits) error {
	if s == nil {
		return fmt.Errorf("nil storage")
	}
	if s.backend != nil {
		canonical, err := s.normalizeContent(path, false)
		if err != nil {
			return err
		}
		for _, mounted := range s.Archives {
			if mounted != nil && mounted.Path == canonical {
				return nil
			}
		}
		file, length, err := s.backend.Open(canonical)
		if err != nil {
			return err
		}
		archiveStarted := time.Now()
		a, err := openArchiveFile(canonical, file, uint64(length), limits)
		if err != nil {
			if os.Getenv("KRKRGO_STARTUP_TIMING") == "1" {
				log.Printf("krkrgo-startup phase=archive-index path=%q elapsed=%s error=%v", canonical, time.Since(archiveStarted), err)
			}
			return err
		}
		s.mountArchive(a)
		return nil
	}
	canonical, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(canonical); resolveErr == nil {
		canonical = resolved
	}
	canonical = filepath.Clean(canonical)
	for _, mounted := range s.Archives {
		if mounted != nil && filepath.Clean(mounted.Path) == canonical {
			return nil
		}
	}
	archiveStarted := time.Now()
	a, err := OpenArchive(canonical, limits)
	if err != nil {
		if os.Getenv("KRKRGO_STARTUP_TIMING") == "1" {
			log.Printf("krkrgo-startup phase=archive-index path=%q elapsed=%s error=%v", canonical, time.Since(archiveStarted), err)
		}
		return err
	}
	if os.Getenv("KRKRGO_STARTUP_TIMING") == "1" {
		log.Printf("krkrgo-startup phase=archive-index path=%q elapsed=%s entries=%d", canonical, time.Since(archiveStarted), len(a.Entries))
	}
	s.mountArchive(a)
	return nil
}

func (s *Storage) mountArchive(a *Archive) {
	s.filterMu.Lock()
	a.SetExtractionFilter(s.extractionFilter)
	index := len(s.Archives)
	for name := range a.Entries {
		s.Catalog[name] = index
	}
	s.Archives = append(s.Archives, a)
	s.filterMu.Unlock()
	s.clearResolutionCaches()
}

// A new archive or auto-path can redirect a graphic name, including its
// sidecars. Decoded images keyed by content and XP3 segments stay valid.
func (s *Storage) clearResolutionCaches() {
	s.clearDirectoryIndexes()
	s.graphicCache.clear()
}

func (s *Storage) AddSearchPath(path string) error {
	if s == nil {
		return fmt.Errorf("nil storage")
	}
	if !hasStoragePathDelimiter(path) {
		return fmt.Errorf("storage search path must end with /, \\, or >")
	}
	n, err := s.normalize(path, true)
	if err != nil {
		return err
	}
	for i := len(s.searchPaths) - 1; i >= 0; i-- {
		if s.searchPaths[i] == n {
			s.searchPaths = append(s.searchPaths[:i], s.searchPaths[i+1:]...)
			break
		}
	}
	s.searchPaths = append(s.searchPaths, n)
	s.clearResolutionCaches()
	return nil
}

func (s *Storage) RemoveSearchPath(path string) error {
	if s == nil {
		return fmt.Errorf("nil storage")
	}
	if !hasStoragePathDelimiter(path) {
		return fmt.Errorf("storage search path must end with /, \\, or >")
	}
	n, err := s.normalize(path, true)
	if err != nil {
		return err
	}
	for i := len(s.searchPaths) - 1; i >= 0; i-- {
		if s.searchPaths[i] == n {
			s.searchPaths = append(s.searchPaths[:i], s.searchPaths[i+1:]...)
			s.clearResolutionCaches()
			break
		}
	}
	return nil
}

func hasStoragePathDelimiter(path string) bool {
	if path == "" {
		return false
	}
	switch path[len(path)-1] {
	case '/', '\\', '>':
		return true
	default:
		return false
	}
}

// NormalizeStorageName applies this storage's project-relative path rules,
// including normalization of archive members separated by '>'.
func (s *Storage) NormalizeStorageName(name string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("nil storage")
	}
	return s.normalize(name, false)
}

// ClearCache discards storage indexes and cached resource data.
func (s *Storage) ClearCache() {
	if s == nil {
		return
	}
	s.ClearStorageLookupCache()
	s.ClearGraphicCache()
	s.ClearPSDMediaCache()
}

// ClearStorageLookupCache releases directory indexes and mounted XP3 segments.
func (s *Storage) ClearStorageLookupCache() {
	for _, archive := range s.Archives {
		if archive != nil {
			archive.ClearCache()
		}
	}
	s.clearDirectoryIndexes()
}

// ClearGraphicCache releases decoded pixel and processed graphic entries.
func (s *Storage) ClearGraphicCache() {
	s.imageCache.clear()
	s.graphicCache.clear()
}

// FullPath returns a normalized file-media storage name. Relative names are
// rooted at the canonical project directory; it does not access the file.
func (s *Storage) FullPath(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if s == nil {
		return "", fmt.Errorf("nil storage")
	}
	if s.backend != nil {
		return s.contentFullPath(name)
	}
	if strings.IndexByte(name, 0) >= 0 {
		return "", fmt.Errorf("NUL in storage name")
	}
	name = strings.ReplaceAll(name, `\`, "/")
	outer, member, qualified := name, "", false
	if i := strings.IndexByte(name, '>'); i >= 0 {
		outer, member, qualified = name[:i], name[i+1:], true
	}
	if outer == "" {
		return "", fmt.Errorf("archive storage requires an archive name")
	}
	outer, err := s.storagePath(outer)
	if err != nil {
		return "", err
	}
	if drive, ok := localDriveName(outer); ok {
		// "file://./c:/games" keeps the volume behind the leading slash.
		outer = drive
	}
	if strings.ContainsRune(outer, ':') && !driveQualifiedPath(outer) {
		return "", fmt.Errorf("%w: file path contains a colon", ErrUnsupportedStorageMedia)
	}
	switch {
	case driveQualifiedPath(outer):
		outer = "/" + filepath.ToSlash(outer)
	case !strings.HasPrefix(outer, "/"):
		outer = filepath.ToSlash(s.Project) + "/" + outer
	}
	outer = asciiLower(outer)
	outer, err = normalizeFullComponent(filepath.ToSlash(outer), true)
	if err != nil {
		return "", err
	}
	result := "file://." + outer
	if qualified {
		if strings.ContainsRune(member, '>') {
			return "", fmt.Errorf("nested archive storage is not supported")
		}
		if strings.ContainsRune(member, ':') {
			return "", fmt.Errorf("%w: archive member path", ErrUnsupportedStorageMedia)
		}
		member, err = normalizeFullComponent(member, false)
		if err != nil {
			return "", err
		}
		member = asciiLower(member)
		result += ">" + member
	}
	return result, nil
}

// LocalName returns the operating-system path for a file-media storage name.
// Archive members cannot be passed directly to the local filesystem.
func (s *Storage) LocalName(name string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("nil storage")
	}
	if s.backend != nil && (name == s.Project || strings.HasPrefix(name, strings.TrimRight(s.Project, "/")+"/")) {
		return s.contentFullPath(name)
	}
	if strings.ContainsRune(name, '>') {
		return "", fmt.Errorf("archive members are not locally accessible")
	}
	name = strings.ReplaceAll(name, `\`, "/")
	local, err := s.storagePath(name)
	if err != nil {
		return "", err
	}
	local = filepath.FromSlash(core.LocalStorageNativePath(local))
	if s.backend != nil && !filepath.IsAbs(local) {
		return "", fmt.Errorf("%w: content URI storage path has no local path", ErrUnsupportedStorageMedia)
	}
	if !filepath.IsAbs(local) {
		local = filepath.Join(s.Project, local)
	}
	return filepath.Clean(local), nil
}

// storagePath accepts unqualified project names and the local file media
// spelling. Other media are unsupported by the project-only storage backend.
func (s *Storage) storagePath(name string) (string, error) {
	if strings.IndexByte(name, 0) >= 0 {
		return "", fmt.Errorf("%w: NUL in storage name", core.ErrInvalidStorageName)
	}
	if colon := storageMediaSeparator(name); colon >= 0 {
		media := asciiLower(name[:colon])
		if media != "file" {
			return "", fmt.Errorf("%w: %s", ErrUnsupportedStorageMedia, media)
		}
		return s.localFileMediaPath(name[colon+1:])
	}
	if strings.ContainsRune(name, ':') && !driveQualifiedPath(name) {
		return "", fmt.Errorf("%w: drive-qualified or malformed storage name", ErrUnsupportedStorageMedia)
	}
	return name, nil
}

// windowsVolumePaths reports whether absolute local paths start with a volume
// name, as they do on Windows. File-media storage names keep a leading slash,
// so a drive path appears as "/c:/games/data.xp3" inside those names.
var windowsVolumePaths = filepath.Separator == '\\'

// driveQualifiedPath reports the native Windows spelling of an absolute drive
// path, such as "c:/games" or `c:\games`.
func driveQualifiedPath(name string) bool {
	if !windowsVolumePaths || len(name) < 3 || name[1] != ':' {
		return false
	}
	return isASCIILetter(name[0]) && (name[2] == '/' || name[2] == '\\')
}

// localDriveName reports the file-media spelling of an absolute drive path,
// "/c:/games", and returns the native slash spelling "c:/games".
func localDriveName(name string) (string, bool) {
	if !windowsVolumePaths || len(name) < 4 || name[0] != '/' || name[2] != ':' || name[3] != '/' {
		return "", false
	}
	if !isASCIILetter(name[1]) {
		return "", false
	}
	return name[1:], true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func storageMediaSeparator(name string) int {
	if driveQualifiedPath(name) {
		return -1
	}
	for i := range len(name) {
		c := name[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			continue
		}
		if c == ':' && i != 0 {
			return i
		}
		return -1
	}
	return -1
}

func (s *Storage) localFileMediaPath(path string) (string, error) {
	if path == "" {
		return "/", nil
	}
	if strings.HasPrefix(path, "///") {
		return path[2:], nil
	}
	if strings.HasPrefix(path, "//") {
		authority := path[2:]
		slash := strings.IndexByte(authority, '/')
		if slash < 0 {
			return "", fmt.Errorf("%w: malformed file storage URI", core.ErrInvalidStorageName)
		}
		domain := asciiLower(authority[:slash])
		if domain != "." {
			return "", fmt.Errorf("unsupported file storage domain: %s", domain)
		}
		return authority[slash:], nil
	}
	if drive, ok := localDriveName(path); ok {
		return drive, nil
	}
	if strings.HasPrefix(path, "/") {
		return path, nil
	}
	return filepath.ToSlash(s.Project) + "/" + path, nil
}

func (s *Storage) normalize(name string, directory bool) (string, error) {
	if s != nil && s.backend != nil {
		return s.normalizeContent(name, directory)
	}
	name = strings.ReplaceAll(name, `\`, "/")
	outer, member, qualified := name, "", false
	if i := strings.IndexByte(name, '>'); i >= 0 {
		outer, member, qualified = name[:i], name[i+1:], true
	}
	var err error
	outer, err = s.storagePath(outer)
	if err != nil {
		return "", err
	}
	// The archive file path is resolved before the member is appended: a
	// Windows member separator is not a legal filename character, so a combined
	// path could not be inspected on the filesystem.
	outer, err = s.projectRelativePath(outer)
	if err != nil {
		return "", err
	}
	name = outer
	if qualified {
		name += ">" + member
	}
	if i := strings.IndexByte(name, '>'); i >= 0 {
		archive, member := name[:i], name[i+1:]
		if strings.Contains(member, ">") {
			return "", fmt.Errorf("nested archive storage is not supported")
		}
		a, err := core.StorageName(archive)
		if err != nil {
			return "", err
		}
		if directory && member == "" {
			return a + ">", nil
		}
		m, err := core.StorageName(member)
		if err != nil {
			return "", err
		}
		return a + ">" + m, nil
	}
	if directory && (name == "" || name == "." || name == "./") {
		return "", nil
	}
	return core.StorageName(name)
}

// projectRelativePath rewrites an absolute local path inside the project as a
// project-relative name; other names pass through unchanged.
func (s *Storage) projectRelativePath(name string) (string, error) {
	if relative, matched, err := core.LocalStorageRelativePath(name, s.Project); err != nil {
		return "", err
	} else if matched {
		return relative, nil
	}
	// FullPath lowercases file-media URIs for storage-name compatibility. On
	// case-sensitive volumes that can also lowercase the absolute project
	// prefix, so accept that spelling only when it still names this project.
	// Re-resolve against the canonical project root to reject symlink escapes.
	relative, matched := projectRelativePathFolded(name, s.Project)
	if !matched {
		return name, nil
	}
	candidate := filepath.Join(s.Project, filepath.FromSlash(relative))
	resolved, inProject, err := core.LocalStorageRelativePath(candidate, s.Project)
	if err != nil {
		return "", err
	}
	if !inProject {
		return "", fmt.Errorf("%w: absolute storage name %q", core.ErrInvalidStorageName, name)
	}
	return resolved, nil
}

// projectRelativePathFolded handles absolute project paths returned by
// FullPath after its storage-name case normalization. It never grants access
// outside the project; loosePath still enforces symlink containment.
func projectRelativePathFolded(name, project string) (string, bool) {
	path := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")))
	root := filepath.Clean(project)
	if !filepath.IsAbs(path) || !filepath.IsAbs(root) {
		return "", false
	}
	pathParts := strings.Split(filepath.ToSlash(path), "/")
	rootParts := strings.Split(filepath.ToSlash(root), "/")
	if len(pathParts) < len(rootParts) {
		return "", false
	}
	for i := range rootParts {
		if !strings.EqualFold(pathParts[i], rootParts[i]) {
			return "", false
		}
	}
	return filepath.ToSlash(filepath.Join(pathParts[len(rootParts):]...)), true
}

func (s *Storage) archiveIndex(name string) (int, bool) {
	archive := asciiLower(name)
	for index, candidate := range s.Archives {
		base := filepath.Base(candidate.Path)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if s.backend != nil {
			relative := filepath.ToSlash(candidate.Path)
			if archive == asciiLower(base) || archive == asciiLower(stem) || archive == asciiLower(relative) {
				return index, true
			}
			continue
		}
		relative, err := filepath.Rel(s.Project, candidate.Path)
		if err != nil {
			continue
		}
		relative = filepath.ToSlash(relative)
		if archive == asciiLower(base) || archive == asciiLower(stem) || archive == asciiLower(relative) {
			return index, true
		}
	}
	return 0, false
}

func (s *Storage) archiveLocation(name string) (int, string, bool) {
	if i := strings.IndexByte(name, '>'); i >= 0 {
		archive, member := name[:i], name[i+1:]
		index, ok := s.archiveIndex(archive)
		if !ok {
			return 0, "", false
		}
		if _, ok := s.Archives[index].Entries[member]; !ok {
			return 0, "", false
		}
		return index, member, true
	}
	idx, ok := s.Catalog[name]
	if !ok {
		return 0, "", false
	}
	return idx, name, true
}

func (s *Storage) Resolve(name string) (string, error) {
	var lookup storageCandidateLookup
	return s.resolve(name, &lookup)
}

func (s *Storage) resolve(name string, lookup *storageCandidateLookup) (string, error) {
	if resolved, found, handled, err := s.resolvePSBMedia(name); handled {
		if err != nil {
			return "", err
		}
		if !found {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return resolved, nil
	}
	if resolved, found, handled, err := s.resolvePSDMedia(name); handled {
		if err != nil {
			return "", err
		}
		if !found {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return resolved, nil
	}
	n, err := s.normalize(name, false)
	if err != nil {
		return "", err
	}
	if ok, err := s.contains(n, lookup); err != nil {
		return "", err
	} else if ok {
		return n, nil
	}
	if !strings.ContainsRune(n, '>') {
		for i := len(s.searchPaths) - 1; i >= 0; i-- {
			path := s.searchPaths[i]
			sep := "/"
			if path == "" || strings.HasSuffix(path, ">") {
				sep = ""
			}
			candidate := path + sep + n
			if ok, err := s.contains(candidate, lookup); err != nil {
				return "", err
			} else if ok {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %s", ErrNotFound, n)
}

func (s *Storage) contains(name string, lookup *storageCandidateLookup) (bool, error) {
	if _, _, ok := s.archiveLocation(name); ok {
		return true, nil
	}
	path, err := s.loosePathWithLookup(name, lookup)
	if err != nil {
		return false, err
	}
	if path != "" {
		return true, nil
	}
	return false, nil
}

// exactLoosePath accepts only canonical storage names. Failed lookups,
// non-regular files, and symlinks outside the project fall through to the
// existing case-insensitive resolver so its behavior and error reporting stay
// authoritative.
func (s *Storage) exactLoosePath(name string) (string, bool) {
	normalized, err := core.StorageName(name)
	if err != nil || normalized != name {
		return "", false
	}
	candidate := filepath.Join(s.Project, filepath.FromSlash(name))
	if _, err := os.Lstat(candidate); os.IsNotExist(err) {
		return "", false
	} else if err != nil {
		return "", false
	}
	canonical, err := core.ResolveExistingPath(candidate)
	if err != nil || !within(s.Project, canonical) {
		return "", false
	}
	st, err := os.Stat(canonical)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return canonical, true
}

// loosePath performs a case-insensitive component lookup while rechecking
// symlink targets against the canonical project root on every call. Normalized
// project-relative names first try an exact path to avoid scanning each
// directory when the on-disk spelling already matches.
func (s *Storage) loosePath(name string) (string, error) {
	return s.loosePathWithLookup(name, nil)
}

func (s *Storage) loosePathWithLookup(name string, lookup *storageCandidateLookup) (string, error) {
	if s != nil && s.backend != nil {
		path, _, found, err := s.contentLoosePath(name)
		if err != nil {
			return "", err
		}
		if !found {
			return "", nil
		}
		return path, nil
	}
	if strings.ContainsRune(name, '>') {
		return "", nil
	}
	if path, ok := s.exactLoosePath(name); ok {
		return path, nil
	}
	parts := strings.Split(name, "/")
	path := s.Project
	for _, component := range parts {
		if component == "" {
			continue
		}
		entries, err := lookup.index(s, path)
		if err != nil {
			return "", err
		}
		if entries == nil {
			return "", nil
		}
		path, err = s.resolveDirectoryComponent(path, component, name, entries)
		if errors.Is(err, ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", nil
	}
	return path, nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (s *Storage) Read(name string) ([]byte, error) {
	if data, handled, err := s.readPSBMedia(name); handled {
		return data, err
	}
	if data, handled, err := s.readPSDMedia(name); handled {
		return data, err
	}
	// The common project-root path avoids resolving a loose file once in
	// Resolve and then repeating the same filesystem checks to open/read it.
	// Search paths and archive-qualified names retain the general resolver,
	// whose ordering covers those less common cases.
	if s != nil && len(s.searchPaths) == 0 && !strings.ContainsRune(name, '>') {
		normalized, err := s.normalize(name, false)
		if err != nil {
			return nil, err
		}
		if path, err := s.loosePath(normalized); err != nil {
			return nil, err
		} else if path != "" {
			return s.readLoosePath(path)
		}
		if index, ok := s.Catalog[normalized]; ok && index >= 0 && index < len(s.Archives) {
			return s.Archives[index].Read(normalized)
		}
		return nil, fmt.Errorf("%w: %s", ErrNotFound, normalized)
	}
	resolved, err := s.Resolve(name)
	if err != nil {
		return nil, err
	}
	if path, err := s.loosePath(resolved); err != nil {
		return nil, err
	} else if path != "" {
		return s.readLoosePath(path)
	}
	idx, member, ok := s.archiveLocation(resolved)
	if !ok {
		return nil, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	return s.Archives[idx].Read(member)
}

// ReadNoSearch reads a loose project file without consulting search paths or archives.
func (s *Storage) ReadNoSearch(name string) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("nil storage")
	}
	if data, handled, err := s.readPSBMedia(name); handled {
		return data, err
	}
	if data, handled, err := s.readPSDMedia(name); handled {
		return data, err
	}
	normalized, err := s.normalize(name, false)
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(normalized, '>') {
		return nil, fmt.Errorf("%w: search-free storage requires a loose file", ErrUnsupportedStorageMedia)
	}
	path, err := s.loosePath(normalized)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, normalized)
	}
	return s.readLoosePath(path)
}

// ReadFirstExisting returns the first readable candidate in names. Local
// storage with search paths resolves loose candidates through cached directory
// indexes; URI-backed storage keeps the ordinary backend-aware Read ordering.
func (s *Storage) ReadFirstExisting(names []string) (string, []byte, error) {
	if s == nil {
		return "", nil, fmt.Errorf("nil storage")
	}
	if len(names) == 0 {
		return "", nil, ErrNotFound
	}
	if s.backend == nil && len(s.searchPaths) > 0 {
		var lookup storageCandidateLookup
		if name, data, found, fallback, err := s.readFirstLooseExistingWithSearchPaths(names, nil, &lookup); err != nil {
			return "", nil, err
		} else if found {
			return name, data, nil
		} else if !fallback {
			for _, name := range names {
				normalized, err := s.normalize(name, false)
				if err != nil || strings.ContainsRune(normalized, '>') {
					continue
				}
				if _, ok := s.Catalog[normalized]; !ok {
					continue
				}
				data, err := s.Read(normalized)
				if err == nil {
					return normalized, data, nil
				}
				if !errors.Is(err, ErrNotFound) {
					return "", nil, err
				}
			}
			return "", nil, ErrNotFound
		}
	}
	for _, name := range names {
		data, err := s.Read(name)
		if err == nil {
			return name, data, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", nil, err
		}
	}
	return "", nil, ErrNotFound
}

type storageSearchRoot struct {
	name         string
	archiveIndex int
	memberPrefix string
}

// storageCandidateLookup holds a directory view for one batch of lookups.
// directories maps normalized names to canonical paths (empty for missing).
type storageCandidateLookup struct {
	roots       []storageSearchRoot
	directories map[string]string
	entries     map[string]map[string]directoryEntry
}

// index shares directory metadata across candidate paths. A nil receiver
// resolves a single path without retaining a per-pass index.
func (l *storageCandidateLookup) index(s *Storage, path string) (map[string]directoryEntry, error) {
	if l != nil {
		if entries, checked := l.entries[path]; checked {
			return entries, nil
		}
	}
	info, err := statWithIdentity(path)
	var entries map[string]directoryEntry
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return nil, err
	case info.IsDir():
		entries, err = s.directoryEntries(path, info)
		if err != nil {
			return nil, err
		}
	}
	if l != nil {
		if l.entries == nil {
			l.entries = make(map[string]map[string]directoryEntry)
		}
		l.entries[path] = entries
	}
	return entries, nil
}

// directory reuses each resolved ancestor and its entries across search roots.
func (l *storageCandidateLookup) directory(s *Storage, name, requested string) (string, error) {
	if directory, checked := l.directories[name]; checked {
		return directory, nil
	}
	directory := s.Project
	if name != "" {
		parentName, component := "", name
		if sep := strings.LastIndexByte(name, '/'); sep >= 0 {
			parentName, component = name[:sep], name[sep+1:]
		}
		parent, err := l.directory(s, parentName, requested)
		if err != nil {
			return "", err
		}
		directory = parent
		if parent != "" && component != "" {
			directory, err = s.resolveDirectoryComponent(parent, component, requested, l.entries[parent])
			if errors.Is(err, ErrNotFound) || os.IsNotExist(err) {
				directory = ""
			} else if err != nil {
				return "", err
			}
		}
	}
	if directory != "" {
		entries, err := l.index(s, directory)
		if err != nil {
			return "", err
		}
		if entries == nil {
			directory = ""
		}
	}
	l.directories[name] = directory
	return directory, nil
}

func (s *Storage) candidateSearchRoots() []storageSearchRoot {
	roots := make([]storageSearchRoot, 1, len(s.searchPaths)+1)
	roots[0].archiveIndex = -1
	for index := len(s.searchPaths) - 1; index >= 0; index-- {
		searchPath := s.searchPaths[index]
		root := storageSearchRoot{name: searchPath, archiveIndex: -1}
		if separator := strings.IndexByte(searchPath, '>'); separator >= 0 {
			archive, ok := s.archiveIndex(searchPath[:separator])
			if !ok {
				// A search root inside an archive that is not mounted names no
				// resources; skipping it must not fall through to archive 0.
				continue
			}
			root.memberPrefix = searchPath[separator+1:]
			root.archiveIndex = archive
		}
		roots = append(roots, root)
	}
	return roots
}

func (s *Storage) readFirstLooseExistingWithSearchPaths(names []string, probe func(int, string) bool, lookup *storageCandidateLookup) (string, []byte, bool, bool, error) {
	if lookup.roots == nil {
		lookup.roots = s.candidateSearchRoots()
		lookup.directories = make(map[string]string, len(lookup.roots))
	}
	fallback := false
	for _, name := range names {
		normalized, err := s.normalize(name, false)
		if err != nil || strings.ContainsRune(normalized, '>') || filepath.IsAbs(filepath.FromSlash(normalized)) {
			fallback = true
			continue
		}
		candidateDir := path.Dir(normalized)
		if candidateDir == "." {
			candidateDir = ""
		}
		base := asciiLower(path.Base(normalized))
		for _, root := range lookup.roots {
			if root.archiveIndex >= 0 {
				member := root.memberPrefix
				if member != "" {
					member += "/"
				}
				member += normalized
				archive := s.Archives[root.archiveIndex]
				if _, ok := archive.Entries[member]; !ok {
					continue
				}
				if probe != nil {
					if !probe(root.archiveIndex, member) {
						return "", nil, false, true, ErrUnsupported
					}
					return normalized, nil, true, fallback, nil
				}
				data, err := archive.Read(member)
				if err == nil {
					return normalized, data, true, fallback, nil
				}
				if !errors.Is(err, ErrNotFound) {
					return "", nil, false, fallback, err
				}
				continue
			}
			archiveName := normalized
			if root.name != "" {
				archiveName = strings.TrimSuffix(root.name, "/") + "/" + normalized
			}
			if index, member, ok := s.archiveLocation(archiveName); ok {
				if probe != nil {
					if !probe(index, member) {
						return "", nil, false, true, ErrUnsupported
					}
					return normalized, nil, true, fallback, nil
				}
				data, err := s.Archives[index].Read(member)
				if err == nil {
					return normalized, data, true, fallback, nil
				}
				if !errors.Is(err, ErrNotFound) {
					return "", nil, false, fallback, err
				}
			}
			directoryName := candidateDir
			if root.name != "" {
				if directoryName == "" {
					directoryName = root.name
				} else {
					directoryName = root.name + "/" + directoryName
				}
			}
			directory, err := lookup.directory(s, directoryName, directoryName)
			if err != nil {
				return "", nil, false, fallback, err
			}
			if directory == "" {
				continue
			}
			entry, ok := lookup.entries[directory][base]
			if !ok {
				continue
			}
			if entry.collision {
				return "", nil, false, fallback,
					fmt.Errorf("ambiguous case-insensitive storage name: %s", normalized)
			}
			candidatePath := filepath.Join(directory, entry.name)
			canonical, err := core.ResolveExistingPath(candidatePath)
			if err != nil {
				return "", nil, false, fallback, err
			}
			if !within(s.Project, canonical) {
				return "", nil, false, fallback,
					fmt.Errorf("storage symlink escapes game directory: %s", normalized)
			}
			info, err := os.Stat(canonical)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return "", nil, false, fallback, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if probe != nil {
				return "", nil, false, true, ErrUnsupported
			}
			data, err := s.readLoosePath(canonical)
			if err != nil {
				return "", nil, false, fallback, err
			}
			return normalized, data, true, fallback, nil
		}
	}
	return "", nil, false, fallback, nil
}

func (s *Storage) readLoosePath(path string) ([]byte, error) {
	if s != nil && s.backend != nil {
		file, length, err := s.backend.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		if length < 0 || uint64(length) > s.limits.FileBytes {
			return nil, fmt.Errorf("%w: loose storage exceeds limit", ErrLimit)
		}
		data := make([]byte, int(length))
		if len(data) == 0 {
			return data, nil
		}
		read, err := file.ReadAt(data, 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if read != len(data) {
			return nil, io.ErrUnexpectedEOF
		}
		return data, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if uint64(st.Size()) > s.limits.FileBytes {
		return nil, fmt.Errorf("%w: loose storage exceeds limit", ErrLimit)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(s.limits.FileBytes)+1))
	if err != nil {
		return nil, err
	}
	if uint64(len(data)) > s.limits.FileBytes {
		return nil, fmt.Errorf("%w: loose storage exceeds limit", ErrLimit)
	}
	return data, nil
}

// PlacedPath returns the normalized file-media name of a resolved storage
// entry, or an error when the entry is missing.
func (s *Storage) PlacedPath(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	resolved, err := s.Resolve(name)
	if err != nil {
		return "", err
	}
	if p, err := s.loosePath(resolved); err != nil {
		return "", err
	} else if p != "" {
		return s.FullPath(resolved)
	}
	idx, member, ok := s.archiveLocation(resolved)
	if !ok {
		return "", fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	archivePath := s.Archives[idx].Path
	if s.backend == nil {
		var err error
		archivePath, err = filepath.Abs(archivePath)
		if err != nil {
			return "", err
		}
	}
	return s.FullPath(archivePath + ">" + member)
}

// StatSize returns the logical size of a resolved loose file or archive entry.
func (s *Storage) StatSize(name string) (uint64, error) {
	if s == nil {
		return 0, fmt.Errorf("nil storage")
	}
	if _, data, found, handled, err := s.lookupPSBMedia(name); handled {
		if err != nil {
			return 0, err
		}
		if !found {
			return 0, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return uint64(len(data)), nil
	}
	if data, handled, err := s.readPSDMedia(name); handled {
		if err != nil {
			return 0, err
		}
		return uint64(len(data)), nil
	}
	if s.backend != nil {
		resolved, err := s.Resolve(name)
		if err != nil {
			return 0, err
		}
		if path, err := s.loosePath(resolved); err != nil {
			return 0, err
		} else if path != "" {
			entry, err := s.backend.Stat(path)
			if err != nil {
				return 0, err
			}
			return uint64(entry.Size), nil
		}
		index, member, ok := s.archiveLocation(resolved)
		if !ok {
			return 0, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
		}
		entry, ok := s.Archives[index].Entries[member]
		if !ok {
			return 0, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
		}
		return entry.Size, nil
	}
	if strings.ContainsRune(name, ':') {
		outer, member, qualified := name, "", false
		if i := strings.IndexByte(name, '>'); i >= 0 {
			outer, member, qualified = name[:i], name[i+1:], true
		}
		placed, err := s.storagePath(outer)
		if err != nil {
			return 0, err
		}
		placed = core.LocalStorageNativePath(placed)
		if filepath.IsAbs(placed) {
			relative, ok := storageRelativeCaseInsensitive(placed, s.Project)
			if !ok {
				return 0, fmt.Errorf("%w: placed path is outside project", core.ErrInvalidStorageName)
			}
			name = relative
			if qualified {
				name += ">" + member
			}
		}
	}
	resolved, err := s.Resolve(name)
	if err != nil {
		return 0, err
	}
	if path, err := s.loosePath(resolved); err != nil {
		return 0, err
	} else if path != "" {
		if s.backend != nil {
			entry, err := s.backend.Stat(path)
			if err != nil {
				return 0, err
			}
			return uint64(entry.Size), nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return 0, err
		}
		return uint64(info.Size()), nil
	}
	index, member, ok := s.archiveLocation(resolved)
	if !ok {
		return 0, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	entry, ok := s.Archives[index].Entries[member]
	if !ok {
		return 0, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	return entry.Size, nil
}

// DirEntry describes one direct child of a project-local directory. Mode keeps
// the operating-system file mode so callers can derive file-type/permission
// bits, and the timestamps are Unix seconds. Symbolic-link entries report the
// link itself rather than its target, so a listing never exposes metadata that
// lives outside the project.
type DirEntry struct {
	Name    string
	IsDir   bool
	Mode    os.FileMode
	Size    int64
	ModTime int64
	Atime   int64
	Ctime   int64
}

// ReadDirNames lists the direct children of a project-local directory using
// their on-disk spelling, sorted by name. Archive-qualified directories are
// rejected because only the local file-media storage can be enumerated.
func (s *Storage) ReadDirNames(name string) ([]string, error) {
	if names, found, handled, err := s.readPSDMediaDir(name); handled {
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return names, nil
	}
	if s != nil && s.backend != nil {
		normalized, err := s.normalize(name, true)
		if err != nil {
			return nil, err
		}
		if strings.ContainsRune(normalized, '>') {
			return nil, fmt.Errorf("archive directories are not locally accessible: %s", name)
		}
		dir, err := s.contentDirectory(normalized)
		if err != nil {
			return nil, err
		}
		entries, err := s.readContentDirectory(dir)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		sort.Strings(names)
		return names, nil
	}
	dir, err := s.readDirPath(name)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// ReadDirEntries lists the direct children of a project-local directory with
// the metadata used by Storages.dirlistEx. Entries whose metadata cannot be
// read are omitted rather than failing the whole listing, matching the
// reference plugin's stat-based enumeration.
func (s *Storage) ReadDirEntries(name string) ([]DirEntry, error) {
	if names, found, handled, err := s.readPSDMediaDir(name); handled {
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		entries := make([]DirEntry, 0, len(names))
		for _, itemName := range names {
			entries = append(entries, DirEntry{Name: itemName, Mode: 0444})
		}
		return entries, nil
	}
	if s != nil && s.backend != nil {
		normalized, err := s.normalize(name, true)
		if err != nil {
			return nil, err
		}
		if strings.ContainsRune(normalized, '>') {
			return nil, fmt.Errorf("archive directories are not locally accessible: %s", name)
		}
		dir, err := s.contentDirectory(normalized)
		if err != nil {
			return nil, err
		}
		entries, err := s.readContentDirectory(dir)
		if err != nil {
			return nil, err
		}
		result := make([]DirEntry, 0, len(entries))
		for _, entry := range entries {
			mode := entry.Mode
			if mode == 0 {
				mode = 0444
				if entry.IsDir {
					mode |= os.ModeDir
				}
			}
			result = append(result, DirEntry{Name: entry.Name, IsDir: entry.IsDir, Mode: mode, Size: entry.Size, ModTime: entry.ModTime, Atime: entry.Atime, Ctime: entry.Ctime})
		}
		sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
		return result, nil
	}
	dir, err := s.readDirPath(name)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	result := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		item := DirEntry{
			Name:    entry.Name(),
			IsDir:   info.IsDir(),
			Mode:    info.Mode(),
			ModTime: info.ModTime().Unix(),
		}
		if info.Mode().IsRegular() {
			item.Size = info.Size()
		}
		item.Atime, item.Ctime = fileTimes(info, item.ModTime)
		result = append(result, item)
	}
	return result, nil
}

// readDirPath validates a storage directory name and resolves it to a
// canonical path the caller may enumerate.
func (s *Storage) readDirPath(name string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("nil storage")
	}
	if strings.ContainsRune(name, '>') {
		return "", fmt.Errorf("archive directories are not locally accessible: %s", name)
	}
	normalized, err := s.normalize(name, true)
	if err != nil {
		return "", err
	}
	canonical, _, err := s.resolveDirectory(normalized)
	return canonical, err
}

// resolveDirectory maps a normalized, project-relative directory name to its
// canonical OS path. It reuses the storage component cache for
// case-insensitive lookup and rechecks every resolved component against the
// canonical project root, so neither ".." nor a symlinked component can escape
// the project.
func (s *Storage) resolveDirectory(name string) (string, os.FileInfo, error) {
	path := s.Project
	for _, component := range strings.Split(name, "/") {
		if component == "" {
			continue
		}
		info, err := statWithIdentity(path)
		if err != nil {
			return "", nil, err
		}
		if !info.IsDir() {
			return "", nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		entries, err := s.directoryEntries(path, info)
		if err != nil {
			return "", nil, err
		}
		path, err = s.resolveDirectoryComponent(path, component, name, entries)
		if err != nil {
			return "", nil, err
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return path, info, nil
}

func (s *Storage) resolveDirectoryComponent(parent, component, name string, entries map[string]directoryEntry) (string, error) {
	entry, ok := entries[asciiLower(component)]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if entry.collision {
		return "", fmt.Errorf("ambiguous case-insensitive storage name: %s", name)
	}
	canonical, err := core.ResolveExistingPath(filepath.Join(parent, entry.name))
	if err != nil {
		return "", err
	}
	if !within(s.Project, canonical) {
		return "", fmt.Errorf("storage symlink escapes game directory: %s", name)
	}
	return canonical, nil
}

func storageRelativeCaseInsensitive(path, root string) (string, bool) {
	path = filepath.ToSlash(filepath.Clean(path))
	root = filepath.ToSlash(filepath.Clean(root))
	foldedPath, foldedRoot := asciiLower(path), asciiLower(root)
	if foldedPath == foldedRoot {
		return "", true
	}
	prefix := strings.TrimRight(foldedRoot, "/") + "/"
	if !strings.HasPrefix(foldedPath, prefix) {
		return "", false
	}
	return path[len(prefix):], true
}

func (s *Storage) Entry(name string) (string, *Entry, error) {
	resolved, err := s.Resolve(name)
	if err != nil {
		return "", nil, err
	}
	if p, err := s.loosePath(resolved); err != nil {
		return "", nil, err
	} else if p != "" {
		return "", nil, fmt.Errorf("storage is a loose file, not an archive entry")
	}
	idx, member, ok := s.archiveLocation(resolved)
	if !ok {
		return "", nil, fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	e := s.Archives[idx].Entries[member]
	return s.Archives[idx].Path, &e, nil
}

func (s *Storage) Verify(name string) error {
	resolved, err := s.Resolve(name)
	if err != nil {
		return err
	}
	if p, err := s.loosePath(resolved); err != nil {
		return err
	} else if p != "" {
		return fmt.Errorf("loose file has no XP3 checksum: %s", resolved)
	}
	idx, member, ok := s.archiveLocation(resolved)
	if !ok {
		return fmt.Errorf("%w: archive entry disappeared", ErrNotFound)
	}
	return s.Archives[idx].Verify(member)
}

// Extract writes one explicitly named resource without overwriting an existing
// file, and refuses destinations inside (or through symlinks into) Project.
func (s *Storage) Extract(name, destination string) error {
	data, err := s.Read(name)
	if err != nil {
		return err
	}
	parent := filepath.Dir(destination)
	if parent == "" {
		parent = "."
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	if within(s.Project, parent) {
		return fmt.Errorf("extraction destination must be outside the game installation")
	}
	f, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func normalizeFullComponent(path string, absolute bool) (string, error) {
	parts := make([]string, 0)
	directory := strings.HasSuffix(path, "/")
	components := strings.Split(path, "/")
	for _, part := range components {
		if part == "" {
			continue
		}
		if strings.Trim(part, ".") == "" {
			parents := len(part) - 1
			if parents > len(parts) {
				return "", fmt.Errorf("storage path escapes its root")
			}
			parts = parts[:len(parts)-parents]
			directory = true
		} else {
			parts = append(parts, part)
			directory = false
		}
	}
	result := strings.Join(parts, "/")
	if absolute {
		result = "/" + result
	}
	if (directory || strings.HasSuffix(path, "/")) && result != "" && !strings.HasSuffix(result, "/") {
		result += "/"
	}
	return result, nil
}

func archivePriority(path string) (bool, int, string) {
	name := asciiLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if !strings.HasPrefix(name, "patch") {
		return false, 0, name
	}
	n := strings.TrimPrefix(name, "patch")
	if n == "" {
		return true, 0, name
	}
	v, err := strconv.Atoi(n)
	if err != nil {
		return false, 0, name
	}
	return true, v, name
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

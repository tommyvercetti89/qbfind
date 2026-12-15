//go:build windows

package main

import (
	"bufio"
	"compress/gzip"
	"encoding/gob"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	indexCacheVersion = 2
	maxCacheReadBytes = 512 << 20 // 512 MiB gzip bomb koruması
	scanBatchSize     = 2048
)

type cachedEntry struct {
	Path    string
	Size    int64
	ModUnix int64
	IsDir   bool
}

type indexCacheFile struct {
	Version int
	Saved   time.Time
	Exclude string
	Drives  string
	Entries []cachedEntry
}

// indexCachePath, kullanıcının AppData dizini altındaki önbellek dosyasının yolunu döndürür.
func indexCachePath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "QBFind", "index.cache.gz")
}

// saveIndexCache, dizin girdilerini sıkıştırılmış kompakt ikili önbellek dosyasına atomik olarak yazar.
func saveIndexCache(entries []fileEntry) {
	path := indexCachePath()
	if path == "" || len(entries) == 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	excludeKey, drivesKey := currentFilterCacheKeys()
	compact := make([]cachedEntry, len(entries))
	for i, e := range entries {
		compact[i] = cachedEntry{
			Path:    e.Path,
			Size:    e.Size,
			ModUnix: e.ModTime.Unix(),
			IsDir:   e.IsDir,
		}
	}
	bw := bufio.NewWriterSize(f, 64*1024)
	gz, err := gzip.NewWriterLevel(bw, gzip.BestSpeed)
	if err == nil {
		err = gob.NewEncoder(gz).Encode(indexCacheFile{
			Version: indexCacheVersion,
			Saved:   time.Now(),
			Exclude: excludeKey,
			Drives:  drivesKey,
			Entries: compact,
		})
		if cerr := gz.Close(); err == nil {
			err = cerr
		}
	}
	if cerr := bw.Flush(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

// loadIndexCache, geçerli sürüm ve filtre ayarlarıyla eşleşen önbellek dosyasını okur ve bellek içi dizini oluşturur.
func loadIndexCache() ([]fileEntry, bool) {
	path := indexCachePath()
	if path == "" {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, false
	}
	defer gz.Close()
	var cache indexCacheFile
	if err := gob.NewDecoder(io.LimitReader(gz, maxCacheReadBytes)).Decode(&cache); err != nil {
		return nil, false
	}
	if cache.Version != indexCacheVersion || len(cache.Entries) == 0 {
		return nil, false
	}
	if time.Since(cache.Saved) > 30*24*time.Hour {
		return nil, false
	}
	excludeKey, drivesKey := currentFilterCacheKeys()
	if cache.Exclude != excludeKey || cache.Drives != drivesKey {
		return nil, false
	}
	entries := make([]fileEntry, len(cache.Entries))
	for i, ce := range cache.Entries {
		entries[i] = makeEntryFromCached(ce.Path, ce.Size, time.Unix(ce.ModUnix, 0), ce.IsDir)
	}
	return entries, true
}

// initIndexing, varsa geçerli önbelleği pencereyi bloklamadan yükler; yoksa tam sistem taraması başlatır.
func initIndexing() {
	startScan := atomic.LoadInt64(&scanID)
	if entries, ok := loadIndexCache(); ok {
		if atomic.LoadInt64(&scanID) != startScan {
			return
		}
		app.mu.Lock()
		if atomic.LoadInt64(&scanID) != startScan {
			app.mu.Unlock()
			return
		}
		app.entries = entries
		app.mu.Unlock()
		atomic.StoreInt64(&indexedCount, int64(len(entries)))
		atomic.StoreInt32(&scanning, 0)
		logf("index cache loaded: %d entries", len(entries))
		drives := getSelectedDrives()
		var candidates []string
		for _, root := range commonScanRoots() {
			if driveAllowedList(root, drives) {
				candidates = append(candidates, root)
			}
		}
		roots := uniquePhysicalDirs(candidates)
		watchMu.Lock()
		watchRoots = roots
		watchMu.Unlock()
		if atomic.LoadInt64(&scanID) == startScan {
			startWatchers()
		}
		debug.FreeOSMemory()
		return
	}
	if atomic.LoadInt64(&scanID) == startScan {
		startIndexing(true)
	}
}

// startIndexing, canlı izleyicileri durdurup yeni bir arka plan taraması başlatır.
func startIndexing(reset bool) {
	stopWatchers()
	id := atomic.AddInt64(&scanID, 1)
	atomic.StoreInt32(&scanning, 1)
	if reset {
		app.mu.Lock()
		app.entries = nil
		app.mu.Unlock()
		atomic.StoreInt64(&indexedCount, 0)
	}
	go scanComputer(id)
}

// scanComputer, sistem sürücülerini ve öncelikli kullanıcı klasörlerini düşük CPU yüküyle paralel olarak tarar.
func scanComputer(id int64) {
	defer func() {
		if r := recover(); r != nil {
			logPanic("scanComputer", r)
			atomic.StoreInt32(&scanning, 0)
		}
	}()
	excludes := getExcludeSegments()
	drives := getSelectedDrives()
	roots := logicalDrives(drives)
	if len(roots) == 0 {
		atomic.StoreInt32(&scanning, 0)
		return
	}
	var candidates []string
	for _, root := range commonScanRoots() {
		if driveAllowedList(root, drives) {
			candidates = append(candidates, root)
		}
	}
	quickRoots := uniquePhysicalDirs(candidates)
	watchMu.Lock()
	watchRoots = quickRoots
	watchMu.Unlock()
	quickRootSet := make(map[string]struct{}, len(candidates))
	for _, root := range candidates {
		quickRootSet[pathKey(root)] = struct{}{}
	}

	tasks := make(chan string, 256)
	var taskWG sync.WaitGroup
	var workerWG sync.WaitGroup
	workers := runtime.NumCPU() / 2
	if workers < 2 {
		workers = 2
	}
	if workers > 4 {
		workers = 4
	}

	for i := 0; i < workers; i++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			defer func() {
				if r := recover(); r != nil {
					logPanic("scanWorker", r)
				}
			}()
			batch := make([]fileEntry, 0, scanBatchSize)
			for root := range tasks {
				func() {
					defer taskWG.Done()
					walkTree(id, root, &batch, quickRootSet, excludes)
					flushBatch(id, &batch)
				}()
			}
		}()
	}

	rootBatch := make([]fileEntry, 0, scanBatchSize)
	for _, root := range quickRoots {
		if atomic.LoadInt64(&scanID) != id {
			break
		}
		taskWG.Add(1)
		tasks <- root
	}
	for _, root := range roots {
		if atomic.LoadInt64(&scanID) != id {
			break
		}
		enqueueRoot(id, root, tasks, &taskWG, &rootBatch, excludes)
		flushBatch(id, &rootBatch)
	}

	taskWG.Wait()
	close(tasks)
	workerWG.Wait()

	if atomic.LoadInt64(&scanID) == id {
		shrinkMasterEntries()
		atomic.StoreInt32(&scanning, 0)
		app.mu.RLock()
		n := len(app.entries)
		saveIndexCache(app.entries)
		app.mu.RUnlock()
		logf("scan %d complete: %d entries", id, n)
		startWatchers()
		debug.FreeOSMemory()
	}
}

// shrinkMasterEntries, tarama sonunda dilim kapasitesindeki fazla bellek boşluğunu geri kazanır.
func shrinkMasterEntries() {
	app.mu.Lock()
	defer app.mu.Unlock()
	n := len(app.entries)
	if cap(app.entries) > n+n/8+1024 {
		shrunk := make([]fileEntry, n)
		copy(shrunk, app.entries)
		app.entries = shrunk
	}
}

// enqueueRoot, sürücü kökündeki girişleri toplar ve alt klasörleri iş kuyruğuna ekler.
func enqueueRoot(id int64, root string, tasks chan<- string, taskWG *sync.WaitGroup, batch *[]fileEntry, excludes []string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, de := range entries {
		if atomic.LoadInt64(&scanID) != id {
			return
		}
		if isExcludedName(de.Name(), excludes) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(root, de.Name())
		isDir := info.IsDir()
		*batch = append(*batch, makeEntry(full, de.Name(), info, isDir))
		if len(*batch) >= scanBatchSize {
			flushBatch(id, batch)
		}
		if isDir && !isReparse(info) {
			taskWG.Add(1)
			tasks <- full
		}
	}
}

// walkTree, verilen kök klasörün alt ağacını yinelemeli yığınla tarar ve hariç tutulan klasörleri atlar.
func walkTree(id int64, root string, batch *[]fileEntry, quickRootSet map[string]struct{}, excludes []string) {
	if isExcludedName(filepath.Base(root), excludes) {
		return
	}
	stack := []string{root}
	rootKeyStr := pathKey(root)
	for len(stack) > 0 {
		if atomic.LoadInt64(&scanID) != id {
			return
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if key := pathKey(dir); key != rootKeyStr {
			if _, ok := quickRootSet[key]; ok {
				continue
			}
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if atomic.LoadInt64(&scanID) != id {
				return
			}
			if isExcludedName(de.Name(), excludes) {
				continue
			}
			info, err := de.Info()
			if err != nil {
				continue
			}
			full := filepath.Join(dir, de.Name())
			isDir := info.IsDir()
			*batch = append(*batch, makeEntry(full, de.Name(), info, isDir))
			if len(*batch) >= scanBatchSize {
				flushBatch(id, batch)
			}
			if isDir && !isReparse(info) {
				stack = append(stack, full)
			}
		}
	}
}

// baseNameSlice, yeni string tahsis etmeden dosya yolundan dosya adını alt dilim olarak çıkarır.
func baseNameSlice(path string) string {
	idx := strings.LastIndexByte(path, '\\')
	if idx >= 0 && idx+1 < len(path) {
		return path[idx+1:]
	}
	return filepath.Base(path)
}

// lowerBaseName, önceden katlanmış LowerPath içinden küçük harfli dosya adını alt dilim olarak türetir.
func lowerBaseName(lowerPath, name string) string {
	idx := strings.LastIndexByte(lowerPath, '\\')
	if idx >= 0 && idx+1 < len(lowerPath) {
		return lowerPath[idx+1:]
	}
	return searchFold(name)
}

// lowerExtension, ek tahsisat yapmadan küçük harfli dosya adından uzantıyı alt dilim olarak çıkarır.
func lowerExtension(lowerName string) string {
	for i := len(lowerName) - 1; i >= 0; i-- {
		if lowerName[i] == '.' {
			return lowerName[i:]
		}
		if lowerName[i] == '\\' || lowerName[i] == '/' {
			break
		}
	}
	return ""
}

// makeEntry, dosya bilgisinden yinelenen dize tahsisatı yapmadan fileEntry oluşturur.
func makeEntry(path string, name string, info fs.FileInfo, isDir bool) fileEntry {
	if len(name) > 0 && len(path) >= len(name) && path[len(path)-len(name):] == name {
		name = path[len(path)-len(name):]
	}
	lowerPath := searchFold(path)
	lowerName := lowerBaseName(lowerPath, name)
	lowerExt := lowerExtension(lowerName)
	return fileEntry{
		Path:      path,
		Name:      name,
		LowerPath: lowerPath,
		LowerName: lowerName,
		LowerExt:  lowerExt,
		Size:      info.Size(),
		ModTime:   info.ModTime(),
		IsDir:     isDir,
		Priority:  entryPriorityFromLower(lowerPath),
	}
}

// makeEntryFromCached, önbellekten yüklenen ham kayıttan tüm arama alanlarını türeterek fileEntry oluşturur.
func makeEntryFromCached(path string, size int64, modTime time.Time, isDir bool) fileEntry {
	name := baseNameSlice(path)
	lowerPath := searchFold(path)
	lowerName := lowerBaseName(lowerPath, name)
	lowerExt := lowerExtension(lowerName)
	return fileEntry{
		Path:      path,
		Name:      name,
		LowerPath: lowerPath,
		LowerName: lowerName,
		LowerExt:  lowerExt,
		Size:      size,
		ModTime:   modTime,
		IsDir:     isDir,
		Priority:  entryPriorityFromLower(lowerPath),
	}
}

func flushBatch(id int64, batch *[]fileEntry) {
	if len(*batch) == 0 || atomic.LoadInt64(&scanID) != id {
		*batch = (*batch)[:0]
		return
	}
	app.mu.Lock()
	app.entries = append(app.entries, (*batch)...)
	app.mu.Unlock()
	atomic.AddInt64(&indexedCount, int64(len(*batch)))
	*batch = (*batch)[:0]
}

func logicalDrives(drives []string) []string {
	mask, _, _ := procGetLogicalDrives.Call()
	var roots []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+rune(i))
		if !driveAllowedList(root, drives) {
			continue
		}
		typ, _, _ := procGetDriveType.Call(uintptr(unsafePointer(utf16Ptr(root))))
		switch typ {
		case DRIVE_FIXED, DRIVE_REMOVABLE, DRIVE_REMOTE, DRIVE_RAMDISK:
			if driveReady(root) {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

func driveAllowed(root string) bool {
	return driveAllowedList(root, getSelectedDrives())
}

func driveAllowedList(root string, drives []string) bool {
	if len(drives) == 0 || len(root) == 0 {
		return true
	}
	letter := strings.ToUpper(string(root[0]))
	for _, drive := range drives {
		if drive == letter {
			return true
		}
	}
	return false
}

func driveReady(root string) bool {
	var available uint64
	ret, _, _ := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafePointer(utf16Ptr(root))),
		uintptr(unsafe.Pointer(&available)),
		0,
		0,
	)
	return ret != 0
}

func initPathPriority() {
	priorityRootKeys = existingPathKeys(commonUserFolders())
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		userRootKeys = existingPathKeys([]string{home})
	}
	noisy := []string{
		os.Getenv("SystemRoot"),
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramW6432"),
		os.Getenv("ProgramData"),
		os.Getenv("TEMP"),
		os.Getenv("TMP"),
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		noisy = append(noisy, filepath.Join(home, "AppData"))
	}
	noisyRootKeys = existingPathKeys(noisy)
}

func commonScanRoots() []string {
	return existingDirs(commonUserFolders())
}

func uniquePhysicalDirs(paths []string) []string {
	var out []string
	var seen []fs.FileInfo
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		duplicate := false
		for _, known := range seen {
			if os.SameFile(known, info) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		seen = append(seen, info)
		out = append(out, path)
	}
	return out
}

func commonUserFolders() []string {
	var paths []string
	addPath := func(path string) {
		if path != "" {
			paths = append(paths, path)
		}
	}
	addPath(desktopPath())
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		appendKnownFolderNames(&paths, home)
	}
	if oneDrive := os.Getenv("OneDrive"); oneDrive != "" {
		appendKnownFolderNames(&paths, oneDrive)
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		addPath(filepath.Join(appData, "Microsoft", "Windows", "Start Menu"))
	}
	if programData := os.Getenv("ProgramData"); programData != "" {
		addPath(filepath.Join(programData, "Microsoft", "Windows", "Start Menu"))
	}
	return paths
}

func appendKnownFolderNames(paths *[]string, base string) {
	names := []string{
		"Desktop",
		"Masaüstü",
		"Downloads",
		"İndirilenler",
		"Documents",
		"Belgeler",
		"Pictures",
		"Resimler",
		"Music",
		"Müzik",
		"Videos",
		"Videolar",
	}
	for _, name := range names {
		*paths = append(*paths, filepath.Join(base, name))
	}
}

func existingDirs(paths []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, path := range paths {
		key := pathKey(path)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, path)
	}
	return out
}

type rootKey struct {
	exact  string
	prefix string
}

var defaultNoisySegments = [...]string{
	`\windows\`,
	`\program files\`,
	`\program files (x86)\`,
	`\programdata\`,
	`\appdata\`,
	`\node_modules\`,
	`\.git\`,
	`\system volume information\`,
	`\$recycle.bin\`,
}

func buildRootKeys(paths []string) []rootKey {
	dirs := existingDirs(paths)
	keys := make([]rootKey, 0, len(dirs))
	for _, dir := range dirs {
		exact := searchFold(filepath.Clean(dir))
		if exact == "" {
			continue
		}
		prefix := exact
		if !strings.HasSuffix(prefix, `\`) && !strings.HasSuffix(prefix, `/`) {
			prefix += `\`
		}
		keys = append(keys, rootKey{exact: exact, prefix: prefix})
	}
	return keys
}

func existingPathKeys(paths []string) []rootKey {
	return buildRootKeys(paths)
}

func entryPriority(path string) int {
	return entryPriorityFromLower(searchFold(filepath.Clean(path)))
}

func entryPriorityFromLower(lowerPath string) int {
	if lowerPath == "" {
		return 3
	}
	if isUnderAnyRootKey(lowerPath, priorityRootKeys) {
		return 0
	}
	if isUnderAnyRootKey(lowerPath, noisyRootKeys) || hasNoisySegment(lowerPath) {
		return 5
	}
	if isUnderAnyRootKey(lowerPath, userRootKeys) {
		return 1
	}
	return 3
}

// removeEntriesByPath, silinen dosya/klasör yollarını ve alt öğelerini yeni bir ana dilim tahsis etmeden yerinde sıkıştırarak dizinden çıkarır.
func removeEntriesByPath(paths []string) {
	if len(paths) == 0 {
		return
	}
	keys := make(map[string]struct{}, len(paths))
	prefixes := make([]string, 0, len(paths))
	for _, p := range paths {
		folded := searchFold(p)
		if folded == "" {
			continue
		}
		keys[folded] = struct{}{}
		if !strings.HasSuffix(folded, `\`) {
			prefixes = append(prefixes, folded+`\`)
		} else {
			prefixes = append(prefixes, folded)
		}
	}
	matchesRemoved := func(lp string) bool {
		if _, found := keys[lp]; found {
			return true
		}
		for _, pref := range prefixes {
			if strings.HasPrefix(lp, pref) {
				return true
			}
		}
		return false
	}

	app.mu.Lock()
	write := 0
	for i := range app.entries {
		if matchesRemoved(app.entries[i].LowerPath) {
			continue
		}
		if write != i {
			app.entries[write] = app.entries[i]
		}
		write++
	}
	clear(app.entries[write:])
	app.entries = app.entries[:write]
	n := len(app.entries)
	app.mu.Unlock()
	atomic.StoreInt64(&indexedCount, int64(n))
	watchMu.Lock()
	roots := append([]string(nil), watchRoots...)
	watchMu.Unlock()
	buildQuickEntryIndex(roots)
}

// updateMasterEntryByLowerPath, yeniden adlandırılan öğeyi ve alt klasör ise çocuk yollarını UTF-8 bayt uzunluğunu koruyarak yerinde günceller.
func updateMasterEntryByLowerPath(oldOrigPath string, newEntry fileEntry) {
	lowerPath := searchFold(oldOrigPath)
	oldPrefix := lowerPath + `\`
	newPrefix := newEntry.LowerPath + `\`
	newOrigPrefix := newEntry.Path + `\`
	app.mu.Lock()
	for i := range app.entries {
		e := &app.entries[i]
		if e.LowerPath == lowerPath {
			*e = newEntry
			if !newEntry.IsDir {
				break
			}
			continue
		}
		if newEntry.IsDir && strings.HasPrefix(e.LowerPath, oldPrefix) {
			relOrig := ""
			if len(e.Path) > len(oldOrigPath)+1 && (e.Path[len(oldOrigPath)] == '\\' || e.Path[len(oldOrigPath)] == '/') {
				relOrig = e.Path[len(oldOrigPath)+1:]
			} else {
				relOrig = e.Name
			}
			e.Path = newOrigPrefix + relOrig
			e.LowerPath = newPrefix + e.LowerPath[len(oldPrefix):]
			e.Name = baseNameSlice(e.Path)
			e.LowerName = lowerBaseName(e.LowerPath, e.Name)
			e.LowerExt = lowerExtension(e.LowerName)
			e.Priority = entryPriorityFromLower(e.LowerPath)
		}
	}
	app.mu.Unlock()
}

func isExcludedName(name string, excludes []string) bool {
	if len(excludes) == 0 {
		return false
	}
	folded := searchFold(name)
	for _, pattern := range excludes {
		if folded == pattern {
			return true
		}
		if strings.ContainsAny(pattern, "*?") {
			if ok, err := filepath.Match(pattern, folded); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func isExcludedRelPath(rel string, excludes []string) bool {
	if len(excludes) == 0 || rel == "" {
		return false
	}
	start := 0
	for i := 0; i <= len(rel); i++ {
		if i == len(rel) || rel[i] == '\\' || rel[i] == '/' {
			if i > start {
				if isExcludedName(rel[start:i], excludes) {
					return true
				}
			}
			start = i + 1
		}
	}
	return false
}

func hasNoisySegment(key string) bool {
	for _, segment := range defaultNoisySegments {
		if strings.Contains(key, segment) {
			return true
		}
	}
	return false
}

func isUnderAnyRootKey(key string, roots []rootKey) bool {
	for _, root := range roots {
		if key == root.exact || strings.HasPrefix(key, root.prefix) {
			return true
		}
	}
	return false
}

func pathKey(path string) string {
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(path))
}

func unsafePointer(p *uint16) unsafe.Pointer {
	return unsafe.Pointer(p)
}

type watchChangeOp struct {
	action uint32
	path   string
}

type watchChange struct {
	removeKey string
	add       *fileEntry
}

type dirWatcher struct {
	h      uintptr
	stopEv uintptr
	done   chan struct{}
	once   sync.Once
}

func (w *dirWatcher) close() {
	w.once.Do(func() {
		if w.h != 0 && w.h != INVALID_HANDLE_VALUE {
			procCloseHandle.Call(w.h)
			w.h = 0
		}
		if w.stopEv != 0 {
			procCloseHandle.Call(w.stopEv)
			w.stopEv = 0
		}
	})
}

var (
	watchGen        int64
	watchMu         sync.Mutex
	watchHandles    []*dirWatcher
	watchRoots      []string
	quickEntryIndex map[string]int
)

// startWatchers, öncelikli kullanıcı klasörleri için örtüşen (overlapped) ReadDirectoryChangesW izleyicilerini başlatır.
func startWatchers() {
	stopWatchers()
	gen := atomic.AddInt64(&watchGen, 1)
	watchMu.Lock()
	roots := append([]string(nil), watchRoots...)
	watchMu.Unlock()
	if len(roots) == 0 {
		return
	}
	buildQuickEntryIndex(roots)

	type activeWatcher struct {
		root string
		w    *dirWatcher
	}
	var active []activeWatcher
	for _, root := range roots {
		h, _, _ := procCreateFileW.Call(
			uintptr(unsafe.Pointer(utf16Ptr(root))),
			FILE_LIST_DIRECTORY,
			FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,
			0,
			OPEN_EXISTING,
			FILE_FLAG_BACKUP_SEMANTICS|FILE_FLAG_OVERLAPPED,
			0,
		)
		if h == INVALID_HANDLE_VALUE || h == 0 {
			continue
		}
		stopEv, _, _ := procCreateEventW.Call(0, 1, 0, 0)
		if stopEv == 0 {
			procCloseHandle.Call(h)
			continue
		}
		active = append(active, activeWatcher{
			root: root,
			w:    &dirWatcher{h: h, stopEv: stopEv, done: make(chan struct{})},
		})
	}
	handles := make([]*dirWatcher, 0, len(active))
	for _, item := range active {
		handles = append(handles, item.w)
	}
	watchMu.Lock()
	watchHandles = handles
	watchMu.Unlock()
	for _, item := range active {
		go watchLoop(gen, item.root, item.w)
	}
	if len(active) > 0 {
		logf("live index watching %d folders", len(active))
	}
}

// stopWatchers, tüm aktif klasör izleyicilerine durma olayı gönderir ve en fazla 500 ms içinde temiz kapanmalarını bekler.
func stopWatchers() {
	atomic.AddInt64(&watchGen, 1)
	watchMu.Lock()
	watchers := watchHandles
	watchHandles = nil
	watchMu.Unlock()
	for _, w := range watchers {
		if w.stopEv != 0 {
			procSetEvent.Call(w.stopEv)
		}
	}
	if len(watchers) == 0 {
		return
	}
	deadline := time.NewTimer(500 * time.Millisecond)
	defer deadline.Stop()
	for _, w := range watchers {
		select {
		case <-w.done:
		case <-deadline.C:
			return
		}
	}
}

// watchLoop, tek bir klasör için örtüşen G/Ç ile dosya sistemi değişikliklerini dinler ve durdurulduğunda güvenle temizler.
func watchLoop(gen int64, root string, w *dirWatcher) {
	defer close(w.done)
	defer w.close()
	defer func() {
		if r := recover(); r != nil {
			logPanic("watchLoop", r)
		}
	}()

	ioEv, _, _ := procCreateEventW.Call(0, 1, 0, 0)
	if ioEv == 0 {
		return
	}
	defer procCloseHandle.Call(ioEv)

	buffer := make([]byte, 64*1024)
	handles := [2]uintptr{w.stopEv, ioEv}
	var ov OVERLAPPED
	for {
		if atomic.LoadInt64(&watchGen) != gen {
			return
		}
		procResetEvent.Call(ioEv)
		ov = OVERLAPPED{HEvent: ioEv}
		ret, _, err := procReadDirectoryChangesW.Call(
			w.h,
			uintptr(unsafe.Pointer(&buffer[0])),
			uintptr(len(buffer)),
			1,
			FILE_NOTIFY_FILTER,
			0,
			uintptr(unsafe.Pointer(&ov)),
			0,
		)
		if ret == 0 {
			errno, ok := err.(syscall.Errno)
			if !ok || errno != ERROR_IO_PENDING {
				runtime.KeepAlive(buffer)
				runtime.KeepAlive(&ov)
				return
			}
		}
		waitRet, _, _ := procWaitForMultipleObjects.Call(2, uintptr(unsafe.Pointer(&handles[0])), 0, INFINITE)
		if waitRet != WAIT_OBJECT_0+1 {
			procCancelIoEx.Call(w.h, uintptr(unsafe.Pointer(&ov)))
			var dummy uint32
			procGetOverlappedResult.Call(w.h, uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&dummy)), 1)
			runtime.KeepAlive(buffer)
			runtime.KeepAlive(&ov)
			return
		}
		var returned uint32
		okRet, _, _ := procGetOverlappedResult.Call(w.h, uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&returned)), 0)
		runtime.KeepAlive(buffer)
		runtime.KeepAlive(&ov)
		if okRet == 0 {
			return
		}
		if returned == 0 {
			continue
		}
		if atomic.LoadInt64(&watchGen) != gen {
			return
		}
		changes := parseWatchChanges(root, buffer[:returned])
		if len(changes) > 0 {
			applyWatchChanges(changes, gen)
		}
	}
}

// parseWatchChanges, ReadDirectoryChangesW tamponunu sınır doğrulamaları ve hariç tutma denetimiyle ayrıştırır.
func parseWatchChanges(root string, buffer []byte) []watchChange {
	excludes := getExcludeSegments()
	var ops []watchChangeOp
	offset := 0
	for {
		if offset+12 > len(buffer) {
			break
		}
		next := *(*uint32)(unsafe.Pointer(&buffer[offset]))
		action := *(*uint32)(unsafe.Pointer(&buffer[offset+4]))
		nameLen := *(*uint32)(unsafe.Pointer(&buffer[offset+8]))
		if nameLen == 0 || nameLen%2 != 0 || int(nameLen) > len(buffer)-(offset+12) {
			break
		}
		relName := utf16BytesToString(buffer[offset+12 : offset+12+int(nameLen)])
		if !isExcludedRelPath(relName, excludes) {
			ops = append(ops, watchChangeOp{action: action, path: filepath.Join(root, relName)})
		}
		if next == 0 {
			break
		}
		if next < 12 || int(next) > len(buffer)-offset {
			break
		}
		offset += int(next)
	}
	var changes []watchChange
	for _, op := range ops {
		switch op.action {
		case FILE_ACTION_ADDED, FILE_ACTION_MODIFIED, FILE_ACTION_RENAMED_NEW_NAME:
			info, err := os.Lstat(op.path)
			if err != nil {
				continue
			}
			entry := makeEntry(op.path, info.Name(), info, info.IsDir())
			changes = append(changes, watchChange{add: &entry})
		case FILE_ACTION_REMOVED, FILE_ACTION_RENAMED_OLD_NAME:
			changes = append(changes, watchChange{removeKey: searchFold(op.path)})
		}
	}
	return changes
}

func utf16BytesToString(b []byte) string {
	u16 := make([]uint16, len(b)/2)
	for i := range u16 {
		u16[i] = uint16(b[i*2]) | uint16(b[i*2+1])<<8
	}
	return string(utf16.Decode(u16))
}

func buildQuickEntryIndex(roots []string) {
	rootKeys := buildRootKeys(roots)
	app.mu.Lock()
	defer app.mu.Unlock()
	index := make(map[string]int)
	for i, e := range app.entries {
		if isUnderAnyRootKey(e.LowerPath, rootKeys) {
			index[e.LowerPath] = i
		}
	}
	quickEntryIndex = index
}

// applyWatchChanges, canlı izleyici değişikliklerini yeni bir dilim kopyası oluşturmadan yerinde uygular.
func applyWatchChanges(changes []watchChange, gen int64) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if atomic.LoadInt64(&watchGen) != gen {
		return
	}
	if quickEntryIndex == nil {
		quickEntryIndex = make(map[string]int)
	}

	var delta int64
	removeKey := func(key string) {
		idx, ok := quickEntryIndex[key]
		if !ok {
			return
		}
		if idx < 0 || idx >= len(app.entries) {
			delete(quickEntryIndex, key)
			return
		}
		last := len(app.entries) - 1
		moved := app.entries[last]
		app.entries[idx] = moved
		app.entries[last] = fileEntry{}
		app.entries = app.entries[:last]
		delete(quickEntryIndex, key)
		if movedKey := moved.LowerPath; movedKey != key && idx < len(app.entries) {
			if _, exists := quickEntryIndex[movedKey]; exists {
				quickEntryIndex[movedKey] = idx
			}
		}
		delta--
	}

	var prefixKeys []string
	for _, change := range changes {
		if change.removeKey != "" {
			prefix := change.removeKey + `\`
			prefixKeys = prefixKeys[:0]
			for key := range quickEntryIndex {
				if strings.HasPrefix(key, prefix) {
					prefixKeys = append(prefixKeys, key)
				}
			}
			for _, key := range prefixKeys {
				removeKey(key)
			}
			removeKey(change.removeKey)
			continue
		}
		if change.add == nil {
			continue
		}
		entry := *change.add
		if idx, ok := quickEntryIndex[entry.LowerPath]; ok && idx >= 0 && idx < len(app.entries) {
			app.entries[idx] = entry
			continue
		}
		app.entries = append(app.entries, entry)
		quickEntryIndex[entry.LowerPath] = len(app.entries) - 1
		delta++
	}
	if delta != 0 {
		atomic.AddInt64(&indexedCount, delta)
	}
}

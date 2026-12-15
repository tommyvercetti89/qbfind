package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	releasesAPI  = "https://api.github.com/repos/tommyvercetti89/qbfind/releases/latest"
	releasesPage = "https://github.com/tommyvercetti89/qbfind/releases/latest"
)

const (
	langEnglish = "en"
	langTurkish = "tr"
)

// AppVersion is overridden at build time via -ldflags "-X main.AppVersion=..."
var AppVersion = "2.1.0"

var (
	app *App

	indexedCount int64
	scanning     int32
	scanID       int64

	priorityRootKeys []rootKey
	userRootKeys     []rootKey
	noisyRootKeys    []rootKey
	configMu         sync.RWMutex
	excludeSegments  []string
	selectedDrives   []string

	cfPreferredDropEffect uint16
	oleKeepAlive          sync.Map
	dragging              int32
)

type App struct {
	ctx      context.Context
	language string

	quit     chan struct{}
	quitOnce sync.Once

	mu      sync.RWMutex
	entries []fileEntry
}

type fileEntry struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	LowerPath string    `json:"lowerPath"`
	LowerName string    `json:"lowerName"`
	LowerExt  string    `json:"lowerExt"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"modTime"`
	IsDir     bool      `json:"isDir"`
	Priority  int       `json:"priority"`
}

type PreviewResult struct {
	Success bool   `json:"success"`
	Text    string `json:"text"`
	IsText  bool   `json:"isText"`
	Size    int64  `json:"size"`
	Name    string `json:"name"`
}

func NewApp() *App {
	a := &App{
		language: langEnglish,
		quit:     make(chan struct{}),
	}
	app = a
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.language = loadLanguage()
	procSetErrorMode.Call(SEM_FAILCRITICALERRORS)
	initPathPriority()
	initOleVTables()
	cfPreferredDropEffect = uint16(registerClipboardFormat("Preferred DropEffect"))
	excludeSegments = loadExclusions()
	selectedDrives = loadDrives()
	logf("QBFind Premium starting (version=%s, language=%s)", AppVersion, a.language)

	// Status emitter: only notifies the frontend when the index count, scanning state, or language changes
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logPanic("statusEmitter", r)
			}
		}()
		lastCount := int64(-1)
		lastScanning := false
		lastLang := ""
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-a.quit:
				return
			case <-ticker.C:
				count := atomic.LoadInt64(&indexedCount)
				isScanning := atomic.LoadInt32(&scanning) != 0
				lang := getLanguage()
				if count == lastCount && isScanning == lastScanning && lang == lastLang {
					continue
				}
				lastCount = count
				lastScanning = isScanning
				lastLang = lang
				wailsruntime.EventsEmit(a.ctx, "status_update", map[string]interface{}{
					"count":    count,
					"scanning": isScanning,
					"suffix":   scanSuffix(),
				})
			}
		}
	}()

	// Load the cached index asynchronously so the window renders immediately
	go initIndexing()
}

// GetStatus, açılışta olay yarışı oluştuğunda arayüzün anlık dizin ve tarama durumunu çekmesini sağlar.
func (a *App) GetStatus() map[string]interface{} {
	return map[string]interface{}{
		"count":    atomic.LoadInt64(&indexedCount),
		"scanning": atomic.LoadInt32(&scanning) != 0,
		"suffix":   scanSuffix(),
	}
}

func (a *App) shutdown(ctx context.Context) {
	logf("QBFind Premium shutting down")
	atomic.AddInt64(&scanID, 1)
	stopWatchers()
	a.quitOnce.Do(func() {
		close(a.quit)
	})
}

// validateLocalPath, Wails IPC sınırından gelen yerel dosya yollarının denetim karakteri içermediğini doğrular.
func validateLocalPath(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	for i := 0; i < len(path); i++ {
		if path[i] < 0x20 || path[i] == 0x7F {
			return "", false
		}
	}
	cleaned := filepath.Clean(path)
	if cleaned == "." || cleaned == "" {
		return "", false
	}
	return cleaned, true
}

// validateFileName, yeniden adlandırma adının Windows kurallarına ve ayrılmış aygıt adlarına uygun olup olmadığını doğrular.
func validateFileName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	last := name[len(name)-1]
	if last == '.' || last == ' ' {
		return false
	}
	if strings.ContainsAny(name, `\/:*?"<>|`) {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7F {
			return false
		}
	}
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func (a *App) Search(query string) (results []fileEntry) {
	defer func() {
		if r := recover(); r != nil {
			logPanic("Search", r)
			results = []fileEntry{}
		}
	}()
	gen := atomic.AddInt64(&searchGen, 1)
	res := searchIndexWithGen(query, maxResults, gen)
	if res == nil {
		return []fileEntry{}
	}
	return res
}

func (a *App) OpenFile(path string) {
	clean, ok := validateLocalPath(path)
	if !ok {
		return
	}
	shellExecute(0, "open", clean, "", "")
}

func (a *App) ShowInExplorer(path string) {
	clean, ok := validateLocalPath(path)
	if !ok {
		return
	}
	clean = strings.ReplaceAll(clean, `"`, "")
	args := `/select,"` + clean + `"`
	shellExecute(0, "open", "explorer.exe", args, "")
}

func (a *App) CopyPath(path string) string {
	clean, ok := validateLocalPath(path)
	if !ok {
		return ui().WarnSelect
	}
	if err := setClipboardText(clean); err != nil {
		return err.Error()
	}
	return ui().StatusCopiedPath
}

func (a *App) CopyToDesktop(path string) string {
	clean, ok := validateLocalPath(path)
	if !ok {
		return ui().WarnSelect
	}
	desktop := desktopPath()
	if desktop == "" {
		return ui().WarnDesktopMissing
	}
	if err := shellCopyTo(clean, desktop); err != nil {
		return err.Error()
	}
	return ui().StatusCopiedDesktop
}

func (a *App) GetPreview(path string, size int64, name string) (result PreviewResult) {
	defer func() {
		if r := recover(); r != nil {
			logPanic("GetPreview", r)
			result = PreviewResult{Success: false, Text: ui().PreviewOpenFailed, Size: size, Name: name}
		}
	}()
	clean, ok := validateLocalPath(path)
	if !ok {
		return PreviewResult{Success: false, Text: ui().PreviewOpenFailed, Size: size, Name: name}
	}
	if info, err := os.Lstat(clean); err == nil && info.IsDir() {
		return PreviewResult{
			Success: false,
			Text:    ui().PreviewOpenFailed,
			IsText:  false,
			Size:    size,
			Name:    name,
		}
	}
	text, ok := getTextPreview(clean, size, name)
	if ok {
		return PreviewResult{
			Success: true,
			Text:    text,
			IsText:  true,
			Size:    size,
			Name:    name,
		}
	}
	ret := shellExecute(0, "preview", clean, "", "")
	if ret <= 32 {
		return PreviewResult{
			Success: false,
			Text:    ui().PreviewOpenFailed,
			IsText:  false,
			Size:    size,
			Name:    name,
		}
	}
	return PreviewResult{
		Success: true,
		Text:    ui().PreviewBinary,
		IsText:  false,
		Size:    size,
		Name:    name,
	}
}

func (a *App) StartScan(reset bool) {
	startIndexing(reset)
}

func (a *App) GetLanguage() string {
	return getLanguage()
}

func (a *App) SetLanguage(lang string) {
	setLanguage(lang)
}

func (a *App) GetExclude() string {
	return loadSettings()["exclude"]
}

func (a *App) GetDrives() string {
	return loadSettings()["drives"]
}

func (a *App) SetDrives(raw string) string {
	defer func() {
		if r := recover(); r != nil {
			logPanic("SetDrives", r)
		}
	}()
	setDrives(raw)
	return ui().SettingsSaved
}

func (a *App) SetExclude(raw string) string {
	defer func() {
		if r := recover(); r != nil {
			logPanic("SetExclude", r)
		}
	}()
	setExclusions(raw)
	return ui().SettingsSaved
}

func validateLocalPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if clean, ok := validateLocalPath(p); ok {
			out = append(out, clean)
		}
	}
	return out
}

func (a *App) StartDrag(paths []string) {
	cleanPaths := validateLocalPaths(paths)
	if len(cleanPaths) == 0 {
		return
	}
	if !atomic.CompareAndSwapInt32(&dragging, 0, 1) {
		return
	}
	defer atomic.StoreInt32(&dragging, 0)
	defer func() {
		if r := recover(); r != nil {
			logPanic("StartDrag", r)
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procOleInitialize.Call(0)
	defer procOleUninitialize.Call()
	doDragFiles(cleanPaths)
}

func (a *App) CutFiles(paths []string) string {
	cleanPaths := validateLocalPaths(paths)
	if len(cleanPaths) == 0 {
		return ui().WarnSelect
	}
	if err := setClipboardFiles(cleanPaths, true); err != nil {
		return err.Error()
	}
	return ui().StatusCut
}

func (a *App) DeleteToRecycleBin(paths []string) string {
	cleanPaths := validateLocalPaths(paths)
	if len(cleanPaths) == 0 {
		return ui().WarnSelect
	}
	if a.ctx != nil {
		confirm, err := wailsruntime.MessageDialog(a.ctx, wailsruntime.MessageDialogOptions{
			Type:    wailsruntime.QuestionDialog,
			Title:   ui().DeleteTitle,
			Message: fmt.Sprintf(ui().ConfirmDeleteText, len(cleanPaths)),
		})
		if err != nil || confirm != "Yes" {
			return ui().CopyCanceled
		}
	}
	fromMulti := utf16Multi(cleanPaths)
	flags := uint16(FOF_ALLOWUNDO)
	if a.ctx != nil {
		flags |= FOF_NOCONFIRMATION
	}
	op := SHFILEOPSTRUCT{
		Hwnd:   0,
		WFunc:  FO_DELETE,
		PFrom:  &fromMulti[0],
		FFlags: flags,
	}
	ret, _, _ := procSHFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtimeKeepAlive(fromMulti)
	if ret != 0 {
		return strings.Replace(ui().DeleteFailed, "{code}", strconv.FormatUint(uint64(ret), 10), 1)
	}
	if op.FAnyOperationsAborted != 0 {
		return ui().CopyCanceled
	}
	removeEntriesByPath(cleanPaths)
	return ui().StatusDeleted
}

func (a *App) RenameFile(path string, newName string) string {
	cleanPath, ok := validateLocalPath(path)
	if !ok {
		return ui().RenameInvalid
	}
	newName = strings.TrimSpace(newName)
	if !validateFileName(newName) {
		return ui().RenameInvalid
	}
	newPath := filepath.Join(filepath.Dir(cleanPath), newName)
	if !strings.EqualFold(cleanPath, newPath) {
		if _, err := os.Lstat(newPath); err == nil {
			return ui().RenameInvalid
		}
	}
	if err := os.Rename(cleanPath, newPath); err != nil {
		return err.Error()
	}
	if info, err := os.Lstat(newPath); err == nil {
		updateMasterEntryByLowerPath(cleanPath, makeEntry(newPath, newName, info, info.IsDir()))
		watchMu.Lock()
		roots := append([]string(nil), watchRoots...)
		watchMu.Unlock()
		buildQuickEntryIndex(roots)
	}
	return ui().StatusRenamed
}

func (a *App) GetHistory() []string {
	return loadHistory()
}

func (a *App) AddHistory(query string) []string {
	return addHistory(query)
}

func (a *App) GetSavedSearches() []string {
	return loadSavedSearches()
}

func (a *App) ToggleSavedSearch(query string) []string {
	return toggleSavedSearch(query)
}

func (a *App) CheckForUpdate() string {
	current := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(AppVersion), "v"), "V")
	if current == "" || strings.EqualFold(current, "dev") {
		return ""
	}
	client := &http.Client{Timeout: 6 * time.Second}
	req, err := http.NewRequest(http.MethodGet, releasesAPI, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "QBFind")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return ""
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" || compareVersions(tag, current) <= 0 {
		return ""
	}
	return payload.TagName
}

func (a *App) OpenURL(rawURL string) {
	if a.ctx == nil {
		return
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return
	}
	wailsruntime.BrowserOpenURL(a.ctx, u.String())
}

func (a *App) GetReleasesURL() string {
	return releasesPage
}

// parseSemver, sürüm dizesini başındaki v/V, boşluk, derleme etiketi (+...) ve ön sürüm (-...) kısımlarından ayırarak çözümler.
func parseSemver(raw string) ([]int, string) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	nums := make([]int, len(parts))
	for i, p := range parts {
		nums[i], _ = strconv.Atoi(p)
	}
	return nums, pre
}

// compareVersions, iki SemVer dizesini (ön sürüm ve v öneki dahil) karşılaştırır; a > b ise 1, a < b ise -1, eşitse 0 döndürür.
func compareVersions(a string, b string) int {
	as, preA := parseSemver(a)
	bs, preB := parseSemver(b)
	for i := 0; i < len(as) || i < len(bs); i++ {
		av, bv := 0, 0
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av != bv {
			if av > bv {
				return 1
			}
			return -1
		}
	}
	if preA == preB {
		return 0
	}
	// Kararlı sürüm (pre == ""), aynı numaralı ön sürümden (pre != "") her zaman daha yenidir.
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	if preA > preB {
		return 1
	}
	return -1
}

func (a *App) GetAboutMessage() map[string]string {
	s := ui()
	return map[string]string{
		"title":   s.AboutTitle,
		"message": s.AboutMessage,
		"version": AppVersion,
	}
}

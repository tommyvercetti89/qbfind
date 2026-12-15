//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const maxOpenBatch = 15

var uiMsgSeq uint64

// openSelected, seçili öğelerden en fazla maxOpenBatch tanesini varsayılan uygulamayla açar.
func openSelected() {
	entries := selectedEntries()
	if len(entries) == 0 {
		warn(ui().WarnSelect)
		return
	}
	if len(entries) > maxOpenBatch {
		entries = entries[:maxOpenBatch]
	}
	for _, e := range entries {
		shellExecute(app.hwnd, "open", e.Path, "", "")
	}
}

// showSelectedInExplorer, seçili öğeyi Windows Gezgini içinde vurgulayarak gösterir.
func showSelectedInExplorer() {
	e, ok := selectedEntry()
	if !ok {
		warn(ui().WarnSelect)
		return
	}
	cleanPath := strings.ReplaceAll(e.Path, `"`, "")
	args := `/select,"` + cleanPath + `"`
	shellExecute(app.hwnd, "open", "explorer.exe", args, "")
}

func cutSelectedFiles() {
	entries := selectedEntries()
	if len(entries) == 0 {
		warn(ui().WarnSelect)
		return
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	if err := setClipboardFiles(paths, true); err != nil {
		warn(err.Error())
		return
	}
	setStatus(ui().StatusCut)
}

func deleteSelected() {
	entries := selectedEntries()
	if len(entries) == 0 {
		warn(ui().WarnSelect)
		return
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	fromMulti := utf16Multi(paths)
	op := SHFILEOPSTRUCT{
		Hwnd:   app.hwnd,
		WFunc:  FO_DELETE,
		PFrom:  &fromMulti[0],
		FFlags: FOF_ALLOWUNDO,
	}
	ret, _, _ := procSHFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtimeKeepAlive(fromMulti)
	if ret != 0 {
		warn(strings.Replace(ui().DeleteFailed, "{code}", strconv.FormatUint(uint64(ret), 10), 1))
		return
	}
	if op.FAnyOperationsAborted != 0 {
		warn(ui().CopyCanceled)
		return
	}
	removeEntriesByPath(paths)
	setStatus(ui().StatusDeleted)
}

func renameSelected() {
	ret, _, _ := procSendMessage.Call(app.hList, LVM_GETNEXTITEM, ^uintptr(0), LVNI_SELECTED)
	idx := int32(ret)
	if idx < 0 || int(idx) >= len(app.results) {
		warn(ui().WarnSelect)
		return
	}
	procSendMessage.Call(app.hList, LVM_EDITLABELW, uintptr(idx), 0)
}

// validateFileName, dosya adının Windows kurallarına ve ayrılmış aygıt adlarına uygun olup olmadığını doğrular.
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

// applyRename, ListView içi ad düzenlemesini doğrular, diske uygular ve bellek içi dizini günceller.
func applyRename(info *NMLVDISPINFO) {
	if info.Item.PszText == nil {
		return
	}
	idx := int(info.Item.IItem)
	if idx < 0 || idx >= len(app.results) {
		return
	}
	newName := strings.TrimSpace(utf16PtrString(info.Item.PszText))
	old := app.results[idx]
	if newName == "" || newName == old.Name {
		return
	}
	if !validateFileName(newName) {
		warn(ui().RenameInvalid)
		return
	}
	newPath := filepath.Join(filepath.Dir(old.Path), newName)
	if !strings.EqualFold(old.Path, newPath) {
		if _, err := os.Lstat(newPath); err == nil {
			warn(ui().RenameInvalid)
			return
		}
	}
	if err := os.Rename(old.Path, newPath); err != nil {
		warn(err.Error())
		return
	}
	info2, err := os.Lstat(newPath)
	if err != nil {
		warn(err.Error())
		return
	}
	newEntry := makeEntry(newPath, newName, info2, info2.IsDir())
	app.results[idx] = newEntry
	updateMasterEntryByLowerPath(old.Path, newEntry)
	watchMu.Lock()
	roots := append([]string(nil), watchRoots...)
	watchMu.Unlock()
	buildQuickEntryIndex(roots)
	procInvalidateRect.Call(app.hList, 0, 1)
}

// removeEntriesByPath, silinen dosya/klasör yollarını ve alt öğelerini yeni dilim tahsis etmeden yerinde çıkarır.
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

	results := make([]fileEntry, 0, len(app.results))
	for _, e := range app.results {
		if matchesRemoved(e.LowerPath) {
			continue
		}
		results = append(results, e)
	}
	app.results = results
	if app.hList != 0 {
		procSendMessage.Call(app.hList, LVM_SETITEMCOUNT, uintptr(len(app.results)), 0)
		procInvalidateRect.Call(app.hList, 0, 1)
	}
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

func copySelectedPath() {
	entries := selectedEntries()
	if len(entries) == 0 {
		warn(ui().WarnSelect)
		return
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	if err := setClipboardText(strings.Join(paths, "\r\n")); err != nil {
		warn(err.Error())
		return
	}
	setStatus(ui().StatusCopiedPath)
}

func previewSelected() {
	e, ok := selectedEntry()
	if !ok {
		warn(ui().WarnSelect)
		return
	}
	if showTextPreview(e) {
		return
	}
	ret := shellExecute(app.hwnd, "preview", e.Path, "", "")
	if ret <= 32 {
		warn(ui().PreviewOpenFailed)
		return
	}
	setStatus(ui().PreviewBinary)
}

func copySelectedToDesktop() {
	entries := selectedEntries()
	if len(entries) == 0 {
		warn(ui().WarnSelect)
		return
	}
	desktop := desktopPath()
	if desktop == "" {
		warn(ui().WarnDesktopMissing)
		return
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	if err := shellCopyTo(paths, desktop); err != nil {
		warn(err.Error())
		return
	}
	setStatus(ui().StatusCopiedDesktop)
}

func showSelectedInfo() {
	e, ok := selectedEntry()
	if !ok {
		warn(ui().WarnSelect)
		return
	}
	s := ui()
	kind := s.FileKind
	if e.IsDir {
		kind = s.FolderKind
	}
	msg := fmt.Sprintf("%s\n\n%s: %s\n%s: %s\n%s: %s\n%s: %s", kind, s.ColumnName, e.Name, s.ColumnPath, e.Path, s.ColumnSize, formatEntrySize(e), s.ColumnModified, e.ModTime.Format("2006-01-02 15:04:05"))
	info(s.InfoTitle, msg)
}

const (
	releasesAPI  = "https://api.github.com/repos/tommyvercetti89/qbfind/releases/latest"
	releasesPage = "https://github.com/tommyvercetti89/qbfind/releases/latest"
)

type uiNotice struct {
	title string
	text  string
	url   string
}

func postNotice(n *uiNotice) {
	key := uintptr(atomic.AddUint64(&uiMsgSeq, 1))
	pendingUI.Store(key, n)
	if ret, _, _ := procPostMessage.Call(app.hwnd, WM_UIMSG, 0, key); ret == 0 {
		pendingUI.Delete(key)
	}
}

func checkForUpdates() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logPanic("checkForUpdates", r)
			}
		}()
		s := ui()
		tag, err := fetchLatestTag()
		if err != nil {
			postNotice(&uiNotice{title: s.InfoTitle, text: s.UpdateFailed})
			return
		}
		if tag == "" || compareVersions(tag, appVersion) <= 0 {
			postNotice(&uiNotice{title: s.InfoTitle, text: s.UpdateNone})
			return
		}
		postNotice(&uiNotice{
			title: s.InfoTitle,
			text:  strings.Replace(s.UpdateAvailable, "{version}", tag, 1),
			url:   releasesPage,
		})
	}()
}

func fetchLatestTag() (string, error) {
	client := &http.Client{Timeout: 6 * time.Second}
	req, err := http.NewRequest(http.MethodGet, releasesAPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "QBFind")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", err
	}
	return payload.TagName, nil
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

func shellExecute(hwnd uintptr, verb, file, params, dir string) uintptr {
	ret, _, _ := procShellExecute.Call(
		hwnd,
		uintptr(unsafe.Pointer(utf16Ptr(verb))),
		uintptr(unsafe.Pointer(utf16Ptr(file))),
		uintptr(unsafe.Pointer(utf16Ptr(params))),
		uintptr(unsafe.Pointer(utf16Ptr(dir))),
		SW_SHOWNORMAL,
	)
	return ret
}

func shellCopyTo(from []string, to string) error {
	fromMulti := utf16Multi(from)
	toMulti := utf16Multi([]string{to})
	op := SHFILEOPSTRUCT{
		Hwnd:   app.hwnd,
		WFunc:  FO_COPY,
		PFrom:  &fromMulti[0],
		PTo:    &toMulti[0],
		FFlags: FOF_ALLOWUNDO | FOF_NOCONFIRMMKDIR | FOF_RENAMEONCOLLISION,
	}
	ret, _, _ := procSHFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtimeKeepAlive(fromMulti)
	runtimeKeepAlive(toMulti)
	if ret != 0 {
		return copyFailedError(ret)
	}
	if op.FAnyOperationsAborted != 0 {
		return errors.New(ui().CopyCanceled)
	}
	return nil
}

// readPreviewBytes, yalnızca normal dosyaları gerçek disk boyutunu doğrulayıp bellek sınırıyla okur.
func readPreviewBytes(path, ext string) ([]byte, bool) {
	limit := int64(64 * 1024)
	if isTextPreviewExtension(ext) {
		limit = 256 * 1024
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, false
	}
	return data, true
}

func showTextPreview(e fileEntry) bool {
	if e.IsDir || e.Size > 256*1024 {
		return false
	}
	ext := strings.TrimPrefix(e.LowerExt, ".")
	if !isTextPreviewExtension(ext) && e.Size > 64*1024 {
		return false
	}
	data, ok := readPreviewBytes(e.Path, ext)
	if !ok {
		return false
	}
	text, ok := decodePreviewText(data)
	if !ok {
		return false
	}
	if ext == "json" {
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(text), "", "  "); err == nil {
			text = buf.String()
		}
	}
	const maxRunes = 4000
	runes := []rune(text)
	if len(runes) > maxRunes {
		text = string(runes[:maxRunes]) + "\n..."
	}
	info(fmt.Sprintf("%s - %s", ui().PreviewTitle, e.Name), text)
	return true
}

func isTextPreviewExtension(ext string) bool {
	switch ext {
	case "txt", "md", "csv", "log", "json", "xml", "html", "htm", "css", "js", "ts", "go", "py", "ps1", "bat", "cmd", "ini", "yaml", "yml", "toml", "sql", "rtf":
		return true
	}
	return false
}

func decodePreviewText(data []byte) (string, bool) {
	if len(data) == 0 {
		return "(empty)", true
	}
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return string(data[3:]), true
	}
	if len(data) >= 2 {
		if data[0] == 0xFF && data[1] == 0xFE {
			return decodeUTF16Preview(data[2:], false), true
		}
		if data[0] == 0xFE && data[1] == 0xFF {
			return decodeUTF16Preview(data[2:], true), true
		}
	}
	checkLen := len(data)
	if checkLen > 4096 {
		checkLen = 4096
	}
	if bytes.IndexByte(data[:checkLen], 0) >= 0 {
		return "", false
	}
	if utf8.Valid(data) {
		return string(data), true
	}
	return strings.ToValidUTF8(string(data), ""), true
}

func decodeUTF16Preview(data []byte, bigEndian bool) string {
	if len(data)%2 == 1 {
		data = data[:len(data)-1]
	}
	u16 := make([]uint16, len(data)/2)
	for i := range u16 {
		if bigEndian {
			u16[i] = uint16(data[i*2])<<8 | uint16(data[i*2+1])
		} else {
			u16[i] = uint16(data[i*2+1])<<8 | uint16(data[i*2])
		}
	}
	return string(utf16.Decode(u16))
}

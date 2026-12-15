//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

// TestParseSizeEdgeCases, boyut ayrıştırıcısının NaN, Inf, negatif ve taşma durumlarını güvenle reddettiğini doğrular.
func TestParseSizeEdgeCases(t *testing.T) {
	invalid := []string{"", "mb", "NaN", "Inf", "+Inf", "-5mb", "99999999999999tb", "abc"}
	for _, in := range invalid {
		if v, ok := parseSize(in); ok {
			t.Errorf("parseSize(%q) = (%d, true), beklenmedik başarı", in, v)
		}
	}
	valid := map[string]int64{
		"100b":  100,
		"512kb": 512 << 10,
		"10mb":  10 << 20,
		"2gb":   2 << 30,
	}
	for in, want := range valid {
		got, ok := parseSize(in)
		if !ok || got != want {
			t.Errorf("parseSize(%q) = (%d, %v), beklenen (%d, true)", in, got, ok, want)
		}
	}
}

// TestParseSearchQueryBoundsAndOrFilters, sorgu uzunluğu sınırlarını ve önceden bölünmüş '|' filtre gruplarını sınar.
func TestParseSearchQueryBoundsAndOrFilters(t *testing.T) {
	if !parseSearchQuery("").empty() {
		t.Fatal("boş sorgu empty() döndürmeliydi")
	}

	huge := strings.Repeat("a", maxQueryBytes+200)
	qHuge := parseSearchQuery(huge)
	if len(qHuge.tokens) != 1 || len(qHuge.tokens[0]) > maxQueryBytes {
		t.Fatalf("dev sorgu kırpılmadı: token len=%d", len(qHuge.tokens[0]))
	}

	hugeRegex := "regex:" + strings.Repeat("a", maxRegexBytes+50)
	if q := parseSearchQuery(hugeRegex); len(q.nameRegexes) != 0 {
		t.Fatalf("aşırı uzun regex kabul edilmemeliydi: %d", len(q.nameRegexes))
	}
	if q := parseSearchQuery("regex:[bozuk"); len(q.nameRegexes) != 0 {
		t.Fatalf("geçersiz regex yok sayılmalıydı")
	}

	e := testEntry("Rapor.pdf", `C:\Users\demo\Documents\Rapor.pdf`, ".pdf", 1024, time.Now(), false)
	if !matchesQuery(e, parseSearchQuery("name:fatura|rapor")) {
		t.Error("name:fatura|rapor eşleşmeliydi")
	}
	if matchesQuery(e, parseSearchQuery("name:fatura|makbuz")) {
		t.Error("name:fatura|makbuz eşleşmemeliydi")
	}
	if !matchesQuery(e, parseSearchQuery("path:downloads|documents")) {
		t.Error("path:downloads|documents eşleşmeliydi")
	}
	if !matchesQuery(e, parseSearchQuery("folder:archive|documents")) {
		t.Error("folder:archive|documents eşleşmeliydi")
	}
}

// TestValidateFileNameSecurity, Windows ayrılmış aygıt adlarını ve geçersiz dosya adlarını reddettiğini doğrular.
func TestValidateFileNameSecurity(t *testing.T) {
	bad := []string{
		"", ".", "..", "CON", "nul.txt", "COM1", "LPT9.log",
		"a/b", `a\b`, "bad.", "bad ", "ctrl\x01name", strings.Repeat("a", 256),
	}
	for _, name := range bad {
		if validateFileName(name) {
			t.Errorf("validateFileName(%q) = true, reddedilmeliydi", name)
		}
	}
	good := []string{"rapor_2026.pdf", "Şükrü_Özet.txt", ".gitignore", "README"}
	for _, name := range good {
		if !validateFileName(name) {
			t.Errorf("validateFileName(%q) = false, kabul edilmeliydi", name)
		}
	}
}

// TestValidateLocalPathAndNonNilIPC, Wails IPC sınır doğrulamalarının boş veya bozuk veride çökmediğini doğrular.
func TestValidateLocalPathAndNonNilIPC(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	ensureTestApp()

	if _, ok := validateLocalPath(""); ok {
		t.Error("boş yol reddedilmeliydi")
	}
	if _, ok := validateLocalPath("bad\x00path"); ok {
		t.Error("NUL içeren yol reddedilmeliydi")
	}
	if _, ok := validateLocalPath("bad\npath"); ok {
		t.Error("yeni satır içeren yol reddedilmeliydi")
	}
	if clean, ok := validateLocalPath(`C:\Users\demo\file.txt`); !ok || clean != `C:\Users\demo\file.txt` {
		t.Errorf("geçerli yol reddedildi: (%q, %v)", clean, ok)
	}

	if res := app.Search("zzzz_eslesmeyen_sorgu"); res == nil {
		t.Fatal("Search boş sonuçta nil yerine boş dilim döndürmelidir")
	}
	if h := app.GetHistory(); h == nil {
		t.Fatal("GetHistory nil döndürmemelidir")
	}
	if s := app.GetSavedSearches(); s == nil {
		t.Fatal("GetSavedSearches nil döndürmemelidir")
	}
}

// TestSettingsRoundTripAndSanitization, tema kalıcılığını ve çok satırlı ayar girdilerinin temizlenmesini doğrular.
func TestSettingsRoundTripAndSanitization(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	saveSettings(map[string]string{
		"language": "tr",
		"theme":    "dark",
		"exclude":  "node_modules\r\n.git\ncache*",
		"drives":   "C;D\n",
	})
	loaded := loadSettings()
	if loaded["language"] != "tr" {
		t.Fatalf("language = %q, beklenen tr", loaded["language"])
	}
	if loaded["theme"] != "dark" {
		t.Fatalf("theme = %q, beklenen dark", loaded["theme"])
	}
	if loaded["exclude"] != "node_modules;.git;cache*" {
		t.Fatalf("exclude = %q, beklenen node_modules;.git;cache*", loaded["exclude"])
	}
	if loaded["drives"] != "C;D" {
		t.Fatalf("drives = %q, beklenen C;D", loaded["drives"])
	}
}

// TestMakeEntrySubSlicingAndCacheRoundTrip, alt dilim türetme ve v2 önbellek geçersizleştirme kurallarını sınar.
func TestMakeEntrySubSlicingAndCacheRoundTrip(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	ensureTestApp()

	oldExcl := getExcludeSegments()
	oldDrives := getSelectedDrives()
	defer func() {
		configMu.Lock()
		excludeSegments = oldExcl
		selectedDrives = oldDrives
		configMu.Unlock()
	}()

	setExclusions("node_modules")
	setDrives("C")

	mod := time.Unix(1700000000, 0)
	e := makeEntryFromCached(`C:\Users\Şükrü\Documents\Rapor_2026.PDF`, 4096, mod, false)
	if e.Name != "Rapor_2026.PDF" || e.LowerName != "rapor_2026.pdf" || e.LowerExt != ".pdf" {
		t.Fatalf("beklenmeyen alanlar: %+v", e)
	}

	saveIndexCache([]fileEntry{e})
	got, ok := loadIndexCache()
	if !ok || len(got) != 1 || got[0].Path != e.Path || got[0].Size != 4096 {
		t.Fatalf("önbellek yükleme başarısız: ok=%v got=%+v", ok, got)
	}

	setExclusions("node_modules;.git")
	if _, ok := loadIndexCache(); ok {
		t.Fatal("exclude değiştiğinde önbellek geçersiz sayılmalıydı")
	}
}

func buildWinNotifyRecord(next uint32, action uint32, relName string) []byte {
	u16 := utf16.Encode([]rune(relName))
	nameBytes := len(u16) * 2
	recLen := 12 + nameBytes
	buf := make([]byte, recLen)
	binary.LittleEndian.PutUint32(buf[0:4], next)
	binary.LittleEndian.PutUint32(buf[4:8], action)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(nameBytes))
	for i, ch := range u16 {
		binary.LittleEndian.PutUint16(buf[12+i*2:14+i*2], ch)
	}
	return buf
}

// TestParseWatchChangesHardening, bozuk tamponları ve hariç tutulan klasör olaylarını güvenle ele aldığını doğrular.
func TestParseWatchChangesHardening(t *testing.T) {
	oldExcl := getExcludeSegments()
	defer func() {
		configMu.Lock()
		excludeSegments = oldExcl
		configMu.Unlock()
	}()
	configMu.Lock()
	excludeSegments = []string{"node_modules"}
	configMu.Unlock()

	if ch := parseWatchChanges(`C:\Root`, []byte{1, 0, 0}); len(ch) != 0 {
		t.Fatalf("kısa tampon boş dönmeliydi, %d döndü", len(ch))
	}

	badOdd := make([]byte, 16)
	binary.LittleEndian.PutUint32(badOdd[4:8], FILE_ACTION_REMOVED)
	binary.LittleEndian.PutUint32(badOdd[8:12], 3)
	if ch := parseWatchChanges(`C:\Root`, badOdd); len(ch) != 0 {
		t.Fatalf("tek uzunluklu kayıt yok sayılmalıydı")
	}

	badNext := buildWinNotifyRecord(4, FILE_ACTION_REMOVED, "a.txt")
	if ch := parseWatchChanges(`C:\Root`, badNext); len(ch) != 1 {
		t.Fatalf("geçerli ilk kayıt işlenip döngü kırılmalıydı, len=%d", len(ch))
	}

	excludedBuf := buildWinNotifyRecord(0, FILE_ACTION_REMOVED, `node_modules\pkg.json`)
	if ch := parseWatchChanges(`C:\Root`, excludedBuf); len(ch) != 0 {
		t.Fatalf("hariç tutulan yol izleyici olayından elenmeliydi")
	}

	validBuf := buildWinNotifyRecord(0, FILE_ACTION_REMOVED, `docs\not.txt`)
	ch := parseWatchChanges(`C:\Root`, validBuf)
	if len(ch) != 1 || ch[0].removeKey != searchFold(`C:\Root\docs\not.txt`) {
		t.Fatalf("geçerli silme olayı bekleniyordu: %+v", ch)
	}
}

// TestPreviewSizeLimitEnforcement, önizleme okuyucusunun boyut sınırlarını disk üzerinden de zorunlu tuttuğunu doğrular.
func TestPreviewSizeLimitEnforcement(t *testing.T) {
	dir := t.TempDir()
	smallTxt := filepath.Join(dir, "small.txt")
	bigTxt := filepath.Join(dir, "big.txt")
	bigBin := filepath.Join(dir, "big.bin")

	if err := os.WriteFile(smallTxt, []byte("merhaba"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigTxt, make([]byte, 256*1024+1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigBin, make([]byte, 64*1024+1), 0600); err != nil {
		t.Fatal(err)
	}

	if data, ok := readPreviewBytes(smallTxt, "txt"); !ok || string(data) != "merhaba" {
		t.Fatalf("küçük txt okunmalıydı: ok=%v", ok)
	}
	if _, ok := readPreviewBytes(bigTxt, "txt"); ok {
		t.Fatal("256KB üzeri txt reddedilmeliydi")
	}
	if _, ok := readPreviewBytes(bigBin, "bin"); ok {
		t.Fatal("64KB üzeri bilinmeyen uzantı reddedilmeliydi")
	}
}

// TestConcurrentSearchAndWatchMutations, eşzamanlı arama ve dizin mutasyonlarının yarış durumu olmadan çalıştığını doğrular.
func TestConcurrentSearchAndWatchMutations(t *testing.T) {
	ensureTestApp()
	oldEntries := app.entries
	oldIndex := quickEntryIndex
	oldCount := atomic.LoadInt64(&indexedCount)
	defer func() {
		app.mu.Lock()
		app.entries = oldEntries
		app.mu.Unlock()
		quickEntryIndex = oldIndex
		atomic.StoreInt64(&indexedCount, oldCount)
	}()

	seed := buildBenchEntries(200)
	app.mu.Lock()
	app.entries = seed
	app.mu.Unlock()
	quickEntryIndex = make(map[string]int, len(seed))
	for i, e := range seed {
		quickEntryIndex[e.LowerPath] = i
	}
	atomic.StoreInt64(&indexedCount, int64(len(seed)))
	gen := atomic.LoadInt64(&watchGen)

	var wg sync.WaitGroup
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				_ = searchIndex("report ext:pdf", 50)
			}
		}()
	}
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				p := `C:\Users\demo\Documents\conc_` + string(rune('a'+id)) + `.txt`
				e := testEntry("conc.txt", p, ".txt", int64(i), time.Now(), false)
				applyWatchChanges([]watchChange{{add: &e}}, gen)
				updateMasterEntryByLowerPath(e.Path, e)
				applyWatchChanges([]watchChange{{removeKey: e.LowerPath}}, gen)
			}
		}(w)
	}
	wg.Wait()
}

// TestUnicodeDirRenameAndRecursiveDelete, Türkçe klasör adı değişikliğinde alt yolların bozulmadığını ve klasör silmede alt öğelerin temizlendiğini doğrular.
func TestUnicodeDirRenameAndRecursiveDelete(t *testing.T) {
	ensureTestApp()
	oldEntries := app.entries
	oldIndex := quickEntryIndex
	oldCount := atomic.LoadInt64(&indexedCount)
	defer func() {
		app.mu.Lock()
		app.entries = oldEntries
		app.mu.Unlock()
		quickEntryIndex = oldIndex
		atomic.StoreInt64(&indexedCount, oldCount)
	}()

	dirOld := testEntry("Özet", `C:\Users\Şükrü\Özet`, "", 0, time.Now(), true)
	child := testEntry("Rapor.pdf", `C:\Users\Şükrü\Özet\Alt\Rapor.pdf`, ".pdf", 100, time.Now(), false)
	other := testEntry("Keep.txt", `C:\Users\Şükrü\Keep.txt`, ".txt", 50, time.Now(), false)

	app.mu.Lock()
	app.entries = []fileEntry{dirOld, child, other}
	app.mu.Unlock()
	atomic.StoreInt64(&indexedCount, 3)

	dirNew := testEntry("Yeni", `C:\Users\Şükrü\Yeni`, "", 0, time.Now(), true)
	updateMasterEntryByLowerPath(dirOld.Path, dirNew)

	app.mu.RLock()
	gotChild := app.entries[1]
	app.mu.RUnlock()
	wantPath := `C:\Users\Şükrü\Yeni\Alt\Rapor.pdf`
	if gotChild.Path != wantPath {
		t.Fatalf("çocuk yol bozuldu: got %q, want %q", gotChild.Path, wantPath)
	}
	if gotChild.LowerPath != searchFold(wantPath) {
		t.Fatalf("çocuk LowerPath bozuldu: got %q", gotChild.LowerPath)
	}

	removeEntriesByPath([]string{dirNew.Path})
	app.mu.RLock()
	remaining := append([]fileEntry(nil), app.entries...)
	app.mu.RUnlock()
	if len(remaining) != 1 || remaining[0].Path != other.Path {
		t.Fatalf("klasör silme alt öğeleri temizlemedi: %+v", remaining)
	}
}

// TestParseDateRangeOpenSpanAndGetStatus, 'week'/'month' tarih aralıklarını ve GetStatus dönüşünü doğrular.
func TestParseDateRangeOpenSpanAndGetStatus(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	minTS, maxTS, ok := parseDateRange(">week", now)
	if !ok || minTS != now.Unix()+1 || maxTS != -1 {
		t.Fatalf("parseDateRange(>week) = (%d, %d, %v), beklenmeyen sonuç", minTS, maxTS, ok)
	}
	minTS2, maxTS2, ok2 := parseDateRange("<=month", now)
	if !ok2 || minTS2 != 0 || maxTS2 != now.Unix() {
		t.Fatalf("parseDateRange(<=month) = (%d, %d, %v), beklenmeyen sonuç", minTS2, maxTS2, ok2)
	}

	ensureTestApp()
	st := app.GetStatus()
	if _, ok := st["count"]; !ok {
		t.Fatal("GetStatus count alanı eksik")
	}
	if _, ok := st["scanning"]; !ok {
		t.Fatal("GetStatus scanning alanı eksik")
	}
	if _, ok := st["suffix"]; !ok {
		t.Fatal("GetStatus suffix alanı eksik")
	}
}

// TestCompareVersionsSemverEdgeCases, v öneki, ön sürüm ve derleme metadatası içeren SemVer dizelerini doğrular.
func TestCompareVersionsSemverEdgeCases(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v2.1.0", "2.1.0", 0},
		{" v2.1.0 ", "V2.0.0", 1},
		{"2.1.0", "2.1.0-rc.1", 1},
		{"2.1.0-rc.1", "2.1.0", -1},
		{"2.1.0+build.42", "2.1.0", 0},
		{"2.10.0", "2.2.0", 1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

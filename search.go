//go:build windows

package main

import (
	"container/heap"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxQueryBytes  = 1024
	maxRegexBytes  = 256
	maxRegexCount  = 8
)

type searchQuery struct {
	tokens       []string
	alternates   [][]string
	nameGroups   [][]string
	pathGroups   [][]string
	folderGroups [][]string
	exts         []string
	globs        []string
	fuzzy        []string
	nameRegexes  []*regexp.Regexp
	pathRegexes  []*regexp.Regexp
	phrase       string
	sizeMin      int64
	sizeMax      int64
	dateMin      int64
	dateMax      int64
}

func (q searchQuery) empty() bool {
	return len(q.tokens) == 0 && len(q.alternates) == 0 && len(q.nameGroups) == 0 && len(q.pathGroups) == 0 &&
		len(q.folderGroups) == 0 && len(q.exts) == 0 && len(q.globs) == 0 && len(q.fuzzy) == 0 &&
		len(q.nameRegexes) == 0 && len(q.pathRegexes) == 0 &&
		q.sizeMin < 0 && q.sizeMax < 0 && q.dateMin < 0 && q.dateMax < 0
}

// matchAnyGroup, önceden '|' ile ayrılmış arama alternatiflerinden en az birinin eşleşip eşleşmediğini kontrol eder.
func matchAnyGroup(s string, parts []string) bool {
	for _, part := range parts {
		if part != "" && strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// splitAlternates, '|' ayırıcısına göre boş olmayan parçaları dilime dönüştürür.
func splitAlternates(value string) []string {
	var out []string
	for _, part := range strings.Split(value, "|") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func isSubsequence(needle, hay string) bool {
	if needle == "" {
		return true
	}
	i := 0
	for j := 0; j < len(hay) && i < len(needle); j++ {
		if hay[j] == needle[i] {
			i++
		}
	}
	return i == len(needle)
}

type rankedEntry struct {
	entry fileEntry
	score int
}

type scoreHeap []rankedEntry

func worseEntry(a, b rankedEntry) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	return a.entry.LowerPath > b.entry.LowerPath
}

func (h scoreHeap) Len() int            { return len(h) }
func (h scoreHeap) Less(i, j int) bool  { return worseEntry(h[i], h[j]) }
func (h scoreHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *scoreHeap) Push(x interface{}) { *h = append(*h, x.(rankedEntry)) }
func (h *scoreHeap) Pop() interface{} {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func rankedResults(h scoreHeap) []fileEntry {
	sort.Slice(h, func(i, j int) bool {
		if h[i].score != h[j].score {
			return h[i].score < h[j].score
		}
		return h[i].entry.LowerPath < h[j].entry.LowerPath
	})
	results := make([]fileEntry, len(h))
	for i := range h {
		results[i] = h[i].entry
	}
	return results
}

type searchResult struct {
	gen     int64
	keep    string
	results []fileEntry
}

var (
	lastRecordedQuery string
	searchMsgSeq      uint64
)

// runSearch, arama kutusundaki sorguyu okur ve arka planda arama başlatır; geçmiş kaydını gecikmeli zamanlayıcıya bırakır.
func runSearch() {
	s := ui()
	query := strings.TrimSpace(getWindowText(app.hSearch))
	app.lastQuery = query
	if len([]rune(query)) < 2 {
		procKillTimer.Call(app.hwnd, timerHistory)
		atomic.AddInt64(&searchGen, 1)
		app.results = nil
		clearList()
		setStatus(fmt.Sprintf(s.StatusMinChars, formatInt(atomic.LoadInt64(&indexedCount)), scanSuffix()))
		return
	}
	if query != lastRecordedQuery {
		procSetTimer.Call(app.hwnd, timerHistory, 1500, 0)
	}
	requestSearch(query)
}

// recordSearchHistory, son aramayı geçmişe kaydedip menüyü yalnızca gerektiğinde yeniler.
func recordSearchHistory() {
	query := strings.TrimSpace(app.lastQuery)
	if len([]rune(query)) < 2 || query == lastRecordedQuery {
		return
	}
	lastRecordedQuery = query
	addHistory(query)
	createMenu(app.hwnd)
}

// setSearchQuery, arama kutusunu programatik olarak günceller ve aramayı hemen çalıştırır.
func setSearchQuery(query string) {
	setWindowText(app.hSearch, query)
	runSearch()
}

// requestSearch, önceki aramayı iptal edip yeni bir arka plan arama goroutine'i başlatır.
func requestSearch(query string) {
	gen := atomic.AddInt64(&searchGen, 1)
	keepPath := selectedPath()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logPanic("requestSearch", r)
			}
		}()
		results := searchIndex(query, maxResults, gen)
		if results == nil {
			return
		}
		res := &searchResult{gen: gen, keep: keepPath, results: results}
		key := uintptr(atomic.AddUint64(&searchMsgSeq, 1))
		pendingSearches.Store(key, res)
		if ret, _, _ := procPostMessage.Call(app.hwnd, WM_SEARCHDONE, 0, key); ret == 0 {
			pendingSearches.Delete(key)
		}
	}()
}

func applySearchResult(res *searchResult) {
	if atomic.LoadInt64(&searchGen) != res.gen {
		return
	}
	s := ui()
	if sortColumn != -1 {
		sortColumn = -1
		updateSortIndicator()
	}
	app.results = res.results
	fillList(res.results, res.keep)
	setStatus(fmt.Sprintf(s.StatusResults, formatInt(int64(len(res.results))), formatInt(atomic.LoadInt64(&indexedCount)), scanSuffix()))
}

func refreshFromIndex() {
	s := ui()
	count := atomic.LoadInt64(&indexedCount)
	scanningNow := int32(0)
	if atomic.LoadInt32(&scanning) != 0 {
		scanningNow = 1
	}
	lastShown := atomic.LoadInt64(&app.lastIndexedShown)
	if count == lastShown && scanningNow == app.lastScanShown {
		return
	}
	if scanningNow != app.lastScanShown && app.hwnd != 0 {
		interval := uintptr(2000)
		if scanningNow != 0 {
			interval = 600
		}
		procSetTimer.Call(app.hwnd, timerRefresh, interval, 0)
	}
	atomic.StoreInt64(&app.lastIndexedShown, count)
	app.lastScanShown = scanningNow
	if strings.TrimSpace(app.lastQuery) != "" {
		runSearch()
		return
	}
	setStatus(fmt.Sprintf(s.StatusIndex, formatInt(count), scanSuffix()))
}

// searchIndex, dizin üzerinde RLock tutarak en yüksek puanlı ilk 'limit' sonucu toplar ve iptal durumunu periyodik denetler.
func searchIndex(query string, limit int, gen int64) []fileEntry {
	parsed := parseSearchQuery(query)
	if parsed.empty() || limit <= 0 {
		return nil
	}

	app.mu.RLock()
	defer app.mu.RUnlock()
	entries := app.entries
	h := make(scoreHeap, 0, limit)

	for i, e := range entries {
		if i&1023 == 0 && atomic.LoadInt64(&searchGen) != gen {
			return nil
		}
		if !matchesQuery(e, parsed) {
			continue
		}
		item := rankedEntry{entry: e, score: scoreEntry(e, parsed)}
		if len(h) < limit {
			heap.Push(&h, item)
			continue
		}
		if worseEntry(item, h[0]) {
			continue
		}
		h[0] = item
		heap.Fix(&h, 0)
	}
	if atomic.LoadInt64(&searchGen) != gen {
		return nil
	}
	return rankedResults(h)
}

// parseSearchQuery, kullanıcı sorgusunu güvenli uzunluk sınırlarıyla ayrıştırır ve filtre gruplarını önceden böler.
func parseSearchQuery(query string) searchQuery {
	if len(query) > maxQueryBytes {
		for len(query) > maxQueryBytes {
			_, sz := utf8.DecodeLastRuneInString(query)
			if sz <= 0 {
				break
			}
			query = query[:len(query)-sz]
		}
	}
	rawTokens := strings.Fields(query)
	parsed := searchQuery{sizeMin: -1, sizeMax: -1, dateMin: -1, dateMax: -1}
	for _, raw := range rawTokens {
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "regex:") && len(raw) > 6 {
			pat := raw[6:]
			if len(pat) <= maxRegexBytes && len(parsed.nameRegexes) < maxRegexCount {
				if re, err := regexp.Compile("(?i)" + pat); err == nil {
					parsed.nameRegexes = append(parsed.nameRegexes, re)
				}
			}
			continue
		}
		if strings.HasPrefix(lower, "pathregex:") && len(raw) > 10 {
			pat := raw[10:]
			if len(pat) <= maxRegexBytes && len(parsed.pathRegexes) < maxRegexCount {
				if re, err := regexp.Compile("(?i)" + pat); err == nil {
					parsed.pathRegexes = append(parsed.pathRegexes, re)
				}
			}
			continue
		}
		token := searchFold(raw)
		if exts, ok := parseExtensionToken(token); ok {
			parsed.exts = append(parsed.exts, exts...)
			continue
		}
		if value, ok := strings.CutPrefix(token, "name:"); ok && value != "" {
			if parts := splitAlternates(value); len(parts) > 0 {
				parsed.nameGroups = append(parsed.nameGroups, parts)
			}
			continue
		}
		if value, ok := strings.CutPrefix(token, "path:"); ok && value != "" {
			if parts := splitAlternates(value); len(parts) > 0 {
				parsed.pathGroups = append(parsed.pathGroups, parts)
			}
			continue
		}
		if value, ok := strings.CutPrefix(token, "folder:"); ok && value != "" {
			if parts := splitAlternates(value); len(parts) > 0 {
				parsed.folderGroups = append(parsed.folderGroups, parts)
			}
			continue
		}
		if value, ok := strings.CutPrefix(token, "size:"); ok {
			if min, max, ok := parseSizeRange(value); ok {
				parsed.sizeMin, parsed.sizeMax = min, max
				continue
			}
		}
		if value, ok := strings.CutPrefix(token, "date:"); ok {
			if min, max, ok := parseDateRange(value, time.Now()); ok {
				parsed.dateMin, parsed.dateMax = min, max
				continue
			}
		}
		if strings.HasPrefix(token, "~") && len(token) > 1 {
			parsed.fuzzy = append(parsed.fuzzy, strings.TrimPrefix(token, "~"))
			continue
		}
		if strings.Contains(token, "|") {
			if group := splitAlternates(token); len(group) > 1 {
				parsed.alternates = append(parsed.alternates, group)
				continue
			}
		}
		if strings.ContainsAny(token, "*?") {
			parsed.globs = append(parsed.globs, token)
			continue
		}
		parsed.tokens = append(parsed.tokens, token)
	}
	parsed.phrase = strings.Join(parsed.tokens, " ")
	return parsed
}

func parseSizeRange(s string) (int64, int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, false
	}
	switch {
	case strings.HasPrefix(s, ">="):
		if v, ok := parseSize(strings.TrimPrefix(s, ">=")); ok {
			return v, -1, true
		}
	case strings.HasPrefix(s, "<="):
		if v, ok := parseSize(strings.TrimPrefix(s, "<=")); ok {
			return 0, v, true
		}
	case strings.HasPrefix(s, ">"):
		if v, ok := parseSize(strings.TrimPrefix(s, ">")); ok {
			return v + 1, -1, true
		}
	case strings.HasPrefix(s, "<"):
		if v, ok := parseSize(strings.TrimPrefix(s, "<")); ok && v > 0 {
			return 0, v - 1, true
		}
	}
	if i := strings.Index(s, "-"); i > 0 {
		min, ok1 := parseSize(s[:i])
		max, ok2 := parseSize(s[i+1:])
		if !ok1 || !ok2 || max < min {
			return 0, 0, false
		}
		return min, max, true
	}
	if v, ok := parseSize(s); ok {
		return v, v, true
	}
	return 0, 0, false
}

// parseSize, boyut ifadesini taşma ve NaN/Inf kontrolleriyle bayt cinsine çevirir.
func parseSize(s string) (int64, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "tb"):
		mult = 1 << 40
		s = strings.TrimSuffix(s, "tb")
	case strings.HasSuffix(s, "gb"):
		mult = 1 << 30
		s = strings.TrimSuffix(s, "gb")
	case strings.HasSuffix(s, "mb"):
		mult = 1 << 20
		s = strings.TrimSuffix(s, "mb")
	case strings.HasSuffix(s, "kb"):
		mult = 1 << 10
		s = strings.TrimSuffix(s, "kb")
	case strings.HasSuffix(s, "b"):
		s = strings.TrimSuffix(s, "b")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	val := f * float64(mult)
	if math.IsInf(val, 0) || val >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(val), true
}

func parseDateRange(s string, now time.Time) (int64, int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, false
	}
	if strings.HasPrefix(s, ">=") || strings.HasPrefix(s, "<=") || strings.HasPrefix(s, ">") || strings.HasPrefix(s, "<") {
		op := s[:1]
		rest := s[1:]
		if strings.HasPrefix(s, ">=") || strings.HasPrefix(s, "<=") {
			op = s[:2]
			rest = s[2:]
		}
		start, end, ok := parseDateSpan(rest, now)
		if !ok {
			return 0, 0, false
		}
		switch op {
		case ">=":
			return start, -1, true
		case ">":
			if end < 0 {
				end = now.Unix()
			}
			return end + 1, -1, true
		case "<=":
			if end < 0 {
				end = now.Unix()
			}
			return 0, end, true
		default: // "<"
			if start <= 0 {
				return 0, 0, false
			}
			return 0, start - 1, true
		}
	}
	start, end, ok := parseDateSpan(s, now)
	if !ok {
		return 0, 0, false
	}
	return start, end, true
}

func parseDateSpan(s string, now time.Time) (int64, int64, bool) {
	loc := now.Location()
	dayStart := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
	switch s {
	case "today":
		start := dayStart(now)
		return start.Unix(), start.AddDate(0, 0, 1).Unix() - 1, true
	case "yesterday":
		start := dayStart(now).AddDate(0, 0, -1)
		return start.Unix(), start.AddDate(0, 0, 1).Unix() - 1, true
	case "week":
		return dayStart(now).AddDate(0, 0, -7).Unix(), -1, true
	case "month":
		return dayStart(now).AddDate(0, -1, 0).Unix(), -1, true
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t.Unix(), t.AddDate(0, 0, 1).Unix() - 1, true
	}
	if t, err := time.ParseInLocation("2006-01", s, loc); err == nil {
		return t.Unix(), t.AddDate(0, 1, 0).Unix() - 1, true
	}
	if t, err := time.ParseInLocation("2006", s, loc); err == nil {
		return t.Unix(), t.AddDate(1, 0, 0).Unix() - 1, true
	}
	return 0, 0, false
}

func parseExtensionToken(token string) ([]string, bool) {
	switch {
	case strings.HasPrefix(token, "extension:"):
		token = strings.TrimPrefix(token, "extension:")
	case strings.HasPrefix(token, "ext:"):
		token = strings.TrimPrefix(token, "ext:")
	case strings.HasPrefix(token, "*."):
		token = strings.TrimPrefix(token, "*.")
	case strings.HasPrefix(token, ".") && len(token) > 1:
		token = strings.TrimPrefix(token, ".")
	default:
		return nil, false
	}
	var out []string
	for _, part := range strings.Split(token, "|") {
		part = strings.Trim(part, ". ")
		if part == "" || strings.ContainsAny(part, `\/:*?"<>|`) {
			continue
		}
		out = append(out, part)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// matchesQuery, önce ucuz skaler/alt-dize kontrollerini, ardından maliyetli glob/fuzzy/regex kontrollerini uygular.
func matchesQuery(e fileEntry, query searchQuery) bool {
	if query.sizeMin >= 0 && e.Size < query.sizeMin {
		return false
	}
	if query.sizeMax >= 0 && e.Size > query.sizeMax {
		return false
	}
	if query.dateMin >= 0 || query.dateMax >= 0 {
		ts := e.ModTime.Unix()
		if query.dateMin >= 0 && ts < query.dateMin {
			return false
		}
		if query.dateMax >= 0 && ts > query.dateMax {
			return false
		}
	}
	if len(query.exts) > 0 {
		ext := strings.TrimPrefix(e.LowerExt, ".")
		if ext == "" {
			return false
		}
		matchedExt := false
		for _, wanted := range query.exts {
			if ext == wanted {
				matchedExt = true
				break
			}
		}
		if !matchedExt {
			return false
		}
	}
	if !matchesAll(e.LowerPath, query.tokens) {
		return false
	}
	for _, group := range query.nameGroups {
		if !matchAnyGroup(e.LowerName, group) {
			return false
		}
	}
	for _, group := range query.pathGroups {
		if !matchAnyGroup(e.LowerPath, group) {
			return false
		}
	}
	for _, group := range query.folderGroups {
		if !matchAnyGroup(e.LowerPath, group) {
			return false
		}
	}
	for _, group := range query.alternates {
		if !matchAnyGroup(e.LowerPath, group) {
			return false
		}
	}
	for _, glob := range query.globs {
		if ok, err := filepath.Match(glob, e.LowerName); err != nil || !ok {
			return false
		}
	}
	for _, fuzzy := range query.fuzzy {
		if !isSubsequence(fuzzy, e.LowerName) && !isSubsequence(fuzzy, e.LowerPath) {
			return false
		}
	}
	for _, re := range query.nameRegexes {
		if !re.MatchString(e.LowerName) {
			return false
		}
	}
	for _, re := range query.pathRegexes {
		if !re.MatchString(e.LowerPath) {
			return false
		}
	}
	return true
}

func scoreEntry(e fileEntry, query searchQuery) int {
	score := e.Priority*1000 + pathDepth(e.Path)*2
	if e.IsDir {
		score -= 80
	}
	ext := strings.TrimPrefix(e.LowerExt, ".")
	switch ext {
	case "lnk", "url", "exe", "appref-ms":
		score -= 60
	case "dll", "sys", "tmp", "log", "cache", "dat", "pak", "manifest":
		score += 180
	}
	if query.phrase != "" {
		stem := strings.TrimSuffix(e.LowerName, e.LowerExt)
		switch {
		case e.LowerName == query.phrase || stem == query.phrase:
			score -= 320
		case strings.HasPrefix(stem, query.phrase) || strings.HasPrefix(e.LowerName, query.phrase):
			score -= 220
		case strings.Contains(stem, query.phrase) || strings.Contains(e.LowerName, query.phrase):
			score -= 130
		case matchesAll(e.LowerName, query.tokens):
			score -= 90
		}
	}
	for _, wanted := range query.exts {
		if ext == wanted {
			score -= 120
			break
		}
	}
	for _, group := range query.nameGroups {
		for _, want := range group {
			switch {
			case e.LowerName == want:
				score -= 320
			case strings.HasPrefix(e.LowerName, want):
				score -= 220
			case strings.Contains(e.LowerName, want):
				score -= 130
			}
		}
	}
	if strings.Contains(e.LowerPath, `\setup\`) || strings.Contains(e.LowerPath, `\installer\`) {
		score += 120
	}
	return score
}

// pathDepth, ek bellek tahsisatı yapmadan dosya yolundaki klasör derinliğini hesaplar.
func pathDepth(path string) int {
	if path == "" || path == "." || path == `\` {
		return 0
	}
	n := 0
	end := len(path)
	if end > 3 && path[end-1] == '\\' {
		end--
	}
	for i := 0; i < end; i++ {
		if path[i] == '\\' {
			n++
		}
	}
	return n
}

func matchesAll(s string, tokens []string) bool {
	for _, token := range tokens {
		if !strings.Contains(s, token) {
			return false
		}
	}
	return true
}

// searchFold, arama için metni küçük harfe dönüştürür ve Türkçe karakterleri ASCII'ye indirger; saf küçük ASCII dizelerde tahsisat yapmaz.
func searchFold(s string) string {
	hasUpper := false
	hasNonASCII := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			hasNonASCII = true
			break
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasNonASCII {
		if !hasUpper {
			return s
		}
		buf := make([]byte, len(s))
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			buf[i] = c
		}
		return string(buf)
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
		case r == 'ı' || r == 'İ':
			r = 'i'
		case r == '\u0307':
			continue
		case r == 'ç' || r == 'Ç':
			r = 'c'
		case r == 'ğ' || r == 'Ğ':
			r = 'g'
		case r == 'ö' || r == 'Ö':
			r = 'o'
		case r == 'ş' || r == 'Ş':
			r = 's'
		case r == 'ü' || r == 'Ü':
			r = 'u'
		case r >= 0x80:
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

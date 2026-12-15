//go:build windows

package main

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"
)

var (
	sortColumn    int32 = -1
	sortAscending bool  = true
)

func clearList() {
	procSendMessage.Call(app.hList, WM_SETREDRAW, 0, 0)
	procSendMessage.Call(app.hList, LVM_SETITEMCOUNT, 0, 0)
	procSendMessage.Call(app.hList, WM_SETREDRAW, 1, 0)
	procInvalidateRect.Call(app.hList, 0, 1)
}

func fillList(results []fileEntry, keepPath string) {
	procSendMessage.Call(app.hList, WM_SETREDRAW, 0, 0)
	procSendMessage.Call(app.hList, LVM_SETITEMCOUNT, uintptr(len(results)), 0)
	procSendMessage.Call(app.hList, WM_SETREDRAW, 1, 0)
	procInvalidateRect.Call(app.hList, 0, 1)
	if idx, ok := findResultIndex(keepPath); ok {
		selectListRow(idx)
	}
}

func findResultIndex(path string) (int, bool) {
	if path == "" {
		return 0, false
	}
	for i, e := range app.results {
		if strings.EqualFold(e.Path, path) {
			return i, true
		}
	}
	return 0, false
}

// copyUTF16ToBuf, Win32 SysListView32 tarafından sağlanan arabelleğe yığın üzerinde sıfır tahsisatla UTF-16 metin yazar.
func copyUTF16ToBuf(dst *uint16, maxLen int32, s string) {
	if dst == nil || maxLen <= 0 {
		return
	}
	buf := unsafe.Slice(dst, int(maxLen))
	limit := len(buf) - 1
	if limit <= 0 {
		buf[0] = 0
		return
	}

	asciiOnly := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			asciiOnly = false
			break
		}
	}
	if asciiOnly {
		n := len(s)
		if n > limit {
			n = limit
		}
		for i := 0; i < n; i++ {
			buf[i] = uint16(s[i])
		}
		buf[n] = 0
		return
	}

	i := 0
	for _, r := range s {
		if r <= 0xFFFF {
			if i+1 > limit {
				break
			}
			buf[i] = uint16(r)
			i++
		} else {
			if i+2 > limit {
				break
			}
			r1, r2 := utf16.EncodeRune(r)
			buf[i] = uint16(r1)
			buf[i+1] = uint16(r2)
			i += 2
		}
	}
	buf[i] = 0
}

// appendEntrySize, dosya boyutunu verilen bayt dilimine biçimlendirir (sıfır heap tahsisatı).
func appendEntrySize(dst []byte, e fileEntry) []byte {
	if e.IsDir {
		if getLanguage() == langTurkish {
			return append(dst, "<KLASÖR>"...)
		}
		return append(dst, "<DIR>"...)
	}
	if e.Size < 1024 {
		dst = strconv.AppendInt(dst, e.Size, 10)
		return append(dst, " B"...)
	}
	size := float64(e.Size)
	units := [5]string{" B", " KB", " MB", " GB", " TB"}
	i := 0
	for size >= 1024 && i < len(units)-1 {
		size /= 1024
		i++
	}
	dst = strconv.AppendFloat(dst, size, 'f', 1, 64)
	return append(dst, units[i]...)
}

// fillListDisplayInfo, sanal ListView boyama çağrılarına doğrudan Win32 arabelleğine yazarak yanıt verir.
func fillListDisplayInfo(info *NMLVDISPINFO) {
	idx := int(info.Item.IItem)
	if idx < 0 || idx >= len(app.results) {
		return
	}
	e := app.results[idx]
	if info.Item.Mask&LVIF_TEXT != 0 && info.Item.PszText != nil && info.Item.CchTextMax > 0 {
		switch info.Item.ISubItem {
		case 0:
			copyUTF16ToBuf(info.Item.PszText, info.Item.CchTextMax, e.Name)
		case 1:
			copyUTF16ToBuf(info.Item.PszText, info.Item.CchTextMax, e.Path)
		case 2:
			var buf [32]byte
			copyUTF16ToBuf(info.Item.PszText, info.Item.CchTextMax, string(appendEntrySize(buf[:0], e)))
		case 3:
			var buf [24]byte
			copyUTF16ToBuf(info.Item.PszText, info.Item.CchTextMax, string(e.ModTime.AppendFormat(buf[:0], "2006-01-02 15:04")))
		}
	}
	if info.Item.ISubItem == 0 && info.Item.Mask&LVIF_IMAGE != 0 {
		info.Item.IImage = iconIndexFor(e)
	}
}

func selectedEntry() (fileEntry, bool) {
	entries := selectedEntries()
	if len(entries) == 0 {
		return fileEntry{}, false
	}
	return entries[0], true
}

func selectedEntries() []fileEntry {
	var out []fileEntry
	start := ^uintptr(0)
	for {
		ret, _, _ := procSendMessage.Call(app.hList, LVM_GETNEXTITEM, start, LVNI_SELECTED)
		idx := int32(ret)
		if idx < 0 || int(idx) >= len(app.results) {
			return out
		}
		out = append(out, app.results[idx])
		start = uintptr(idx)
	}
}

func sortResults(col int) {
	if col < 0 || col > 3 || len(app.results) < 2 {
		return
	}
	if int(sortColumn) == col {
		sortAscending = !sortAscending
	} else {
		sortColumn = int32(col)
		sortAscending = true
	}
	sort.SliceStable(app.results, func(i, j int) bool {
		a, b := app.results[i], app.results[j]
		cmp := 0
		switch col {
		case 0:
			cmp = strings.Compare(a.LowerName, b.LowerName)
		case 1:
			cmp = strings.Compare(a.LowerPath, b.LowerPath)
		case 2:
			if a.Size < b.Size {
				cmp = -1
			} else if a.Size > b.Size {
				cmp = 1
			}
		default:
			if a.ModTime.Before(b.ModTime) {
				cmp = -1
			} else if a.ModTime.After(b.ModTime) {
				cmp = 1
			}
		}
		if !sortAscending {
			cmp = -cmp
		}
		return cmp < 0
	})
	updateSortIndicator()
	procInvalidateRect.Call(app.hList, 0, 1)
}

func selectedPath() string {
	e, ok := selectedEntry()
	if !ok {
		return ""
	}
	return e.Path
}

func selectListRow(row int) {
	if row < 0 {
		return
	}
	clear := LVITEM{
		Mask:      LVIF_STATE,
		StateMask: LVIS_SELECTED | LVIS_FOCUSED,
	}
	procSendMessage.Call(app.hList, LVM_SETITEMSTATE, ^uintptr(0), uintptr(unsafe.Pointer(&clear)))
	item := LVITEM{
		Mask:      LVIF_STATE,
		State:     LVIS_SELECTED | LVIS_FOCUSED,
		StateMask: LVIS_SELECTED | LVIS_FOCUSED,
	}
	procSendMessage.Call(app.hList, LVM_SETITEMSTATE, uintptr(row), uintptr(unsafe.Pointer(&item)))
	procSendMessage.Call(app.hList, LVM_ENSUREVISIBLE, uintptr(row), 0)
}

func selectListItemAtScreen(x, y int32) bool {
	if app.hList == 0 {
		return false
	}
	pt := POINT{X: x, Y: y}
	procScreenToClient.Call(app.hList, uintptr(unsafe.Pointer(&pt)))
	hit := LVHITTESTINFO{Pt: pt}
	ret, _, _ := procSendMessage.Call(app.hList, LVM_HITTEST, 0, uintptr(unsafe.Pointer(&hit)))
	if int32(ret) < 0 || hit.IItem < 0 || int(hit.IItem) >= len(app.results) {
		return false
	}
	selectListRow(int(hit.IItem))
	return true
}

func showContextMenu(x, y int32) {
	if _, ok := selectedEntry(); !ok {
		return
	}
	s := ui()
	menu, _, _ := procCreatePopupMenu.Call()
	appendMenu(menu, MF_STRING, idBtnOpen, s.Open)
	appendMenu(menu, MF_STRING, idBtnPreview, s.Preview)
	appendMenu(menu, MF_STRING, idBtnCopyPath, s.CopyPath)
	appendMenu(menu, MF_STRING, idBtnCut, s.Cut)
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, idBtnRename, s.Rename)
	appendMenu(menu, MF_STRING, idBtnDelete, s.Delete)
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, idBtnExplorer, s.MenuShowExplorer)
	appendMenu(menu, MF_STRING, idBtnDesktop, s.MenuCopyDesktop)
	appendMenu(menu, MF_SEPARATOR, 0, "")
	appendMenu(menu, MF_STRING, idBtnInfo, s.Info)
	procTrackPopupMenu.Call(menu, TPM_RIGHTBUTTON, uintptr(x), uintptr(y), 0, app.hwnd, 0)
	procDestroyMenu.Call(menu)
}

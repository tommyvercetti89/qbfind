# Changelog

All notable changes to QBFind are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.1.0] - 2026-12-16

### Added
*   Unified build-time version injection (`-X main.appVersion=...` in Classic Win32, `-X main.AppVersion=...` in Wails Premium) and updated Windows PE version metadata (`versioninfo.json`).
*   Semantic version parser (`parseSemver`) with `v`/`V` prefix, pre-release (`-rc.1`), and build metadata (`+...`) support in both editions' update checkers.
*   Non-blocking cache load (`GetStatus()` cold-start sync in Wails Premium) and compact v2 gzip index cache with automatic invalidation on exclusion or drive changes.
*   Overlapped asynchronous `ReadDirectoryChangesW` directory watchers with in-place index add/remove/rename updates.
*   Persistent Dark/Light theme support saved in `%APPDATA%/QBFind/settings.txt` across both editions.
*   Comprehensive security, performance, SemVer, Unicode path, and regression test suites (`security_perf_test.go` and `wailsapp/security_perf_test.go`).
*   Automated release notes publishing (`RELEASE_NOTES.md`) and `CHANGELOG.md` tracking.

### Changed
*   Tuned memory and GC behavior (`GOGC=50`, zero-duplicate index string sub-slicing, `shrinkMasterEntries()` + `debug.FreeOSMemory()`).
*   Throttled background indexer worker pool from `min(max(NumCPU*2, 2), 16)` to `min(max(NumCPU/2, 2), 4)` with `2048`-entry batches to reduce CPU contention.
*   Optimized search pipeline with ASCII fast-path `searchFold`, zero-allocation `pathDepth`, pre-split OR filter groups, scalar-before-regex filtering, and Wails `searchGen` query cancellation.
*   Optimized Classic Win32 ListView (`copyUTF16ToBuf`, stack-buffered size formatting, bounded `iconCache` at 2,048 entries, dynamic refresh timer, 1,500 ms debounced history persistence) and Wails frontend (`rAF`-throttled scroll/resize, event delegation, O(1) row selection, idle-paused animations).
*   Cleaned `README.md`, `CONTRIBUTING.md`, and `wailsapp/wails.json` (removed emojis, corrected documentation errors, replaced personal author email with GitHub noreply address).

### Fixed
*   Fixed Classic Win32 `LVN_GETDISPINFO` use-after-free hazard and GDI object/timer leaks on `WM_DESTROY`.
*   Fixed UTF-8 byte-slice corruption during Unicode/Turkish directory renames and incomplete recursive cleanup on folder deletion.
*   Fixed `ReadDirectoryChangesW` blocking shutdown, overlapped buffer `runtime.KeepAlive` safety, and odd-length/bounds handling.
*   Fixed open-span date filters (`>week`, `<=month`), `parseSize` overflow/NaN handling, OLE drag-and-drop lifetime/re-entrancy guards, and Wails preview race conditions (`previewSeq`) + Recycle Bin double confirmation.
*   Fixed double-encoded Turkish folder names in Wails prioritized indexing and HTML mojibake in `wailsapp/frontend/index.html`.
*   Fixed DOM XSS risks in Wails toast notifications, result row rendering, and modal details by switching untrusted text insertions to `textContent`.

### Security
*   Enforced strict filename/path validation (blocking Windows reserved device names, traversal, and control characters), bounded regular-file preview reads, `io.LimitReader` on GitHub update checks, HTTPS-only URL launches, query/regex length limits, and atomic settings file writes.

## [2.0.0] - 2026-10-09

### Added
*   Introduced **QBFind Premium (Wails Edition)** alongside **QBFind Classic (Win32 Edition)** with modern Pitch-Black and Light themes, glassmorphic context menus, self-hosted fonts, and Vite + WebView2 frontend.
*   Added CI workflow (`.github/workflows/ci.yml`), automated release packaging (`.github/workflows/release.yml`), and bilingual i18n parity check (`test:i18n`).

## [1.0.0] - 2026-05-17

### Added
*   Initial public release of **QBFind Classic (Win32 Edition)** featuring pure-Go Cgo-free Win32 UI, parallel multi-threaded file indexing, persistent gzip cache, Turkish character folding, rich query operators, and COM drag-and-drop.

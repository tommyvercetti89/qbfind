# QBFind v2.1.0 Release Notes

## Overview

QBFind v2.1.0 delivers major performance, stability, and security improvements across both **QBFind Classic (Win32 Edition)** and **QBFind Premium (Wails Edition)**, alongside unified semantic version control and automated release packaging.

---

## Performance & Resource Efficiency

*   **Lower Memory Footprint**: Enabled `GOGC=50`, eliminated duplicate path/name string allocations during index construction via shared string sub-slicing, compacted the persistent v2 gzip index cache (`BestSpeed`), and added heap shrinkage (`debug.FreeOSMemory()`) after index updates.
*   **Lower CPU Usage**: Tuned background indexing workers from up to 16 threads down to `min(max(NumCPU / 2, 2), 4)` with `2048`-entry batch commits, added an ASCII fast-path to Turkish character folding (`searchFold`), pre-split OR filter groups, and paused idle WebView2 CSS animations when minimized or inactive.
*   **Responsive UI Under Load**: Switched Classic ListView cell formatting to stack-buffered helpers, bounded the Win32 icon cache (2,048 entries), throttled Wails scroll/resize handlers with `requestAnimationFrame`, and added search generation cancellation (`searchGen`) to prevent stale queries from consuming CPU.

## Bug Fixes & Stability

*   **Eliminated Memory & Handle Hazards**: Fixed the `LVN_GETDISPINFO` temporary buffer use-after-free risk in Classic Win32, ensured full GDI handle/timer cleanup on window destruction, and added `runtime.KeepAlive` + timeout bounds (`CancelIoEx`) for asynchronous overlapped `ReadDirectoryChangesW` filesystem watchers.
*   **Unicode & Folder Sync Fixes**: Fixed UTF-8 byte-offset corruption when renaming directories containing multi-byte Turkish characters and ensured recursive descendant removal when directories are deleted or moved.
*   **Startup & UI Reliability**: Made startup cache loading non-blocking in both editions, synchronized Wails cold-start status via `GetStatus()`, resolved asynchronous preview race conditions (`previewSeq`), fixed open-span date filters (`>week`, `<=month`), and added OLE drag-and-drop lifetime and re-entrancy guards.
*   **Settings & Localization**: Added atomic writes and thread-safe locking for `settings.txt`, persisted dark/light theme preferences across restarts, and repaired Turkish folder name encoding (`wailsapp/indexer.go`) and HTML entity rendering.

## Security Hardening

*   **Input & File Safety**: Enforced strict filename and local path validation (rejecting Windows reserved device names, path traversal, and control characters), restricted text previews to regular files with strict byte/size limits, and prevented directory previews.
*   **Query & Network Guards**: Applied query length, regex pattern length, and compiled regex count caps, enforced HTTPS-only external URL launches, bounded GitHub update API responses with `io.LimitReader`, and sanitized DOM updates in Wails (`textContent`) to prevent XSS.

## Versioning & Release Automation

*   Unified SemVer (`vMAJOR.MINOR.PATCH`) version injection at build time across Classic (`main.appVersion` + Win32 PE `versioninfo.json`), Wails (`main.AppVersion`), and `RELEASE_NOTES.md`.
*   Hardened `compareVersions` in both editions to handle `v` prefixes, pre-release identifiers (`-rc.1`), and build metadata (`+...`) accurately.

## Downloads & Verification

*   **QBFind Classic (`QBFind_Classic.exe` / `QBFind_Classic_v2.1.0.zip`)**: Standalone Cgo-free native Win32 portable executable (stripped, `-trimpath`, `-buildvcs=false`, zero host/VCS metadata).
*   **QBFind Premium (`QBFind_Premium.exe` / `QBFind_Premium_v2.1.0.zip`)**: Standalone portable WebView2 desktop executable (stripped, `-trimpath`, `-buildvcs=false`, zero host/VCS metadata).
*   **Checksums (`SHA256SUMS.txt`)**: SHA-256 verification digests for all standalone executables and ZIP archives.
*   All changes are verified with `go vet -unsafeptr=false ./...`, `go test ./...` (including race detector runs locally), and frontend i18n parity checks (`npm --prefix frontend run test:i18n`).

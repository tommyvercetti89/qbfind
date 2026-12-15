# QBFind: High-Performance Windows Desktop File Finder

[![Latest Release](https://img.shields.io/github/v/release/tommyvercetti89/qbfind)](https://github.com/tommyvercetti89/qbfind/releases/latest)
[![CI](https://github.com/tommyvercetti89/qbfind/actions/workflows/ci.yml/badge.svg)](https://github.com/tommyvercetti89/qbfind/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/tommyvercetti89/qbfind?logo=go)](https://golang.org)
[![License](https://img.shields.io/github/license/tommyvercetti89/qbfind)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows-blue?logo=windows)](https://microsoft.com)

**QBFind** is a professional-grade, high-performance desktop file finder built specifically for Microsoft Windows. To support both ultra-minimal native Win32 workflows and modern desktop UI aesthetics, QBFind is distributed in **two specialized editions**:

---

## Dual-Edition Architecture

| Feature | QBFind Classic (Win32 Edition) | QBFind Premium (Wails Edition) |
| :--- | :--- | :--- |
| **User Interface** | Pure Native Win32 Controls (`SysListView32`, Edit, Static) with Dark/Light themes | Modern Pitch-Black (`#000000`) & Light Theme |
| **Tech Stack** | Pure Go, Raw Windows DLL APIs, Win32 Message Loop | Go Backend, Wails Runtime, Vite, HTML5, Vanilla CSS3, JS |
| **Executable Size** | Lightweight standalone native binary (~7.8 MB) | Compact Premium Desktop App (~12 MB) |
| **Memory / CPU** | Low-RAM footprint (`GOGC=50`, zero-duplicate sub-slicing, throttled workers) | Low-footprint GPU-accelerated WebView2 rendering (idle-paused animations) |
| **Key Highlights** | Manual COM/OLE drag-and-drop, raw Win32 owner-data listview | Glassmorphic context menus, responsive micro-interactions, localized tooltips, and virtualized result scrolling |

---

## Core Shared Features

*   **Parallel Multi-Threaded Scanning**: Implements a gentle concurrent worker pool dynamically sized based on CPU cores:
    $$\text{Workers} = \min(\max(\text{NumCPU} / 2, 2), 4)$$
    Crawls user-space paths (`Desktop`, `Downloads`, `Documents`, etc.) first in batches (`2048` entries/batch) to keep CPU usage gentle while ensuring immediate query availability at startup. Unavailable drives (empty removable media, disconnected network shares) are probed and skipped.
*   **Persistent Index Cache & Live Watchers**: A compact v2 gzip-compressed snapshot (`BestSpeed`) of the index is loaded non-blockingly under `%APPDATA%/QBFind` and saved after each scan, automatically invalidating when exclusions or drives change. Overlapped `ReadDirectoryChangesW` watchers update the in-memory index in place; use **Refresh** for a full system re-scan.
*   **Intelligent Scoring & Ranking Engine**: Ranks results with a bounded top-N heap using a penalty/reward scoring algorithm based on path depth, folder priority, executable extensions, and Turkish character folding (`ı, İ, ç, ğ, ö, ş, ü` mappings).
*   **Rich Query Language**: Supports `ext:pdf` / `.pdf` / `*.pdf`, `name:report`, `path:documents`, `folder:src`, `size:>10mb`, `size:1mb-10mb`, `date:today`, `date:>2024-01-01`, `regex:...`, `pathregex:...`, `~fuzzy`, OR groups (`a|b`), globs such as `report*.pdf`, and built-in query/regex safety caps.
*   **Folder Exclusions & Drive Filters**: Semicolon-separated folder names/globs (`node_modules;.git;cache*`) and drive filters (`C;D`) can be configured through the in-app settings dialog.
*   **In-App Text Preview**: Decodes UTF-8, UTF-16LE, and UTF-16BE files dynamically with Byte Order Mark (BOM) validation, displaying pretty-printed JSON and bounded regular-file text previews up to 4,000 characters.
*   **Security & Stability Hardening**: Strict filename/path validation (blocking Windows reserved device names, traversal, and control characters), bounded preview reads, HTTPS-only URL launches, XSS-safe DOM rendering in Wails, GDI/COM lifecycle cleanup, and panic-guarded callbacks/workers.
*   **Multilingual & Theme Support**: Real-time language switching between English and Turkish plus persistent dark/light theme (`theme`), exclusions, and settings saved atomically under `%APPDATA%/QBFind/settings.txt`. The Wails edition ships self-hosted Inter/Outfit fonts and an i18n parity test.

---

## Releases & Version Control

Prebuilt portable ZIP packages and the Windows NSIS installer are published on [GitHub Releases](https://github.com/tommyvercetti89/qbfind/releases/latest).

*   **Semantic Versioning (`vMAJOR.MINOR.PATCH`)**: Version numbers are embedded directly into both binaries at build time (`-ldflags "-X main.appVersion=..."` for Classic, `-ldflags "-X main.AppVersion=..."` for Premium, and `versioninfo.json` for Win32 PE metadata).
*   **Changelog & Release Notes**: Detailed change history and per-release summaries are maintained in [CHANGELOG.md](CHANGELOG.md) and [RELEASE_NOTES.md](RELEASE_NOTES.md).
*   **Built-In Update Checker**: Both editions verify the latest release over HTTPS via the GitHub Releases API (`compareVersions`) and display the running version in the About dialog.
*   **Automated Release Pipeline**: Pushing an annotated version tag (`v*`) triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which builds `QBFind_Classic.exe`, `QBFind_Premium.exe`, and the NSIS installer and publishes the release using `RELEASE_NOTES.md`.

---

## Architecture & Workflows

### 1. Win32 Classic Message Loop
```mermaid
graph TD
    A[quickfind.go - LockOSThread / DPI Awareness] --> B[DLL Procedures & COM Initializers]
    B --> C[RegisterClassExW & CreateWindowExW]
    C --> D[WndProc Event Router - GetMessageW]
    D -->|WM_CREATE| E[Owner-Data ListView & Controls]
    D -->|WM_CREATE| F[Non-blocking Cache Load + Background Indexer]
    D -->|WM_COMMAND / shortcuts| G[Actions Manager: Open, Preview, Copy Path, Info]
    D -->|WM_TIMER| H[Debounced Background Search]
    D -->|WM_NOTIFY| I[ListView Context Menu / Column Sort / Drag & Drop]
    D -->|WM_SEARCHDONE| J[Apply Ranked Results to ListView]
    F -->|Worker Pool + Exclusions| K[Drive Crawler -> In-Memory Index -> Compact Cache & Live Watchers]
```

### 2. Wails Modern IPC Architecture
```mermaid
graph LR
    subgraph Frontend [Vite WebView2 Layer]
        A[index.html / CSS Variables / Self-hosted Fonts] <--> B[main.js Virtualized List]
        B <--> C[Context Menu, Modals, Settings & Tooltips]
        B <--> D[i18n Dictionaries + parity test]
    end
    subgraph Backend [Go Native Layer]
        E[app.go - IPC Bindings & Status Events] <--> F[search.go - Query Parser & Ranked Top-N]
        F <--> G[indexer.go - Multi-Threaded Scanner + Cache & Watchers]
    end
    B <-->|Wails IPC Bindings / Events| E
```

---

## Modular File Walkthrough

### Classic Win32 Codebase (Root Directory)
*   **`quickfind.go`**: Entrypoint (`main`), runtime version variable (`appVersion`), DLL procedure bindings, Win32 structs, DPI awareness, keyboard shortcuts, and global state.
*   **`ui.go`**: Native `wndProc` routing, child controls creation, layout constraints (`layoutControls`), and menu/About handling.
*   **`listview.go`**: Owner-data (`LVS_OWNERDATA`) virtual listview, column-click sorting, multi-selection, icon cache, and context menu.
*   **`search.go`**: Async search generation pipeline (`WM_SEARCHDONE`), rich query parser (`name:`, `path:`, `folder:`, `size:`, `date:`, `regex:`, `pathregex:`, `~fuzzy`, OR groups, globs), ASCII fast-path Turkish text normalization (`searchFold`), and bounded top-N scoring (`scoreEntry`).
*   **`theme.go`**: Dark/light GDI color palette management, custom owner-drawn controls, and clean `DeleteObject` GDI resource lifecycle.
*   **`indexer.go`**: Concurrent drive scanning worker pool, drive-readiness probing, exclusions, junction/reparse point validation, folder prioritizer, overlapped `ReadDirectoryChangesW` live watching, and the compact v2 gzip index cache.
*   **`ole.go`**: Low-level COM interface simulation (VTables) for native Windows Drag-and-Drop (`DoDragDrop`), with lifetime tracking and panic-guarded callbacks.
*   **`settings.go`**: Thread-safe, atomic key/value settings persistence (language, theme, exclusions, drives, history, saved searches) and English/Turkish translation registers.
*   **`settingswindow.go`**: Native excluded-folders and drive-selection dialog.
*   **`actions.go`**: Validated execution triggers (`ShellExecuteW`), desktop copy operations (`SHFileOperationW`), SemVer update checker, HTTPS-only URL launch, and bounded regular-file metadata/text previews.
*   **`log.go`**: Rotating log file writer plus panic guards for callbacks.
*   **`utils.go`**: String transformations, numeric formatting, clipboard writers, and bitwise macros.
*   **`security_perf_test.go`**: Security, edge-case, SemVer, Unicode path, and query/performance regression test suite.

### Premium Wails Codebase (`/wailsapp`)
*   **`wailsapp/main.go`**: Go entrypoint setting up the Wails application instance, `GOGC=50` memory tuning, options, and window size constraints.
*   **`wailsapp/app.go`**: Cross-compiled Go handlers bound to the frontend (`AppVersion`, SemVer update checker, search pipelines with generation cancellation, `GetStatus()` cold-start sync, clipboard, file actions, scanning, exclusions, theme).
*   **`wailsapp/indexer.go`**: Thread-safe parallel index crawler with drive probing, exclusions, compact v2 gzip cache, overlapped live filesystem watching, and `status_update` events back to JS.
*   **`wailsapp/search.go`**: Query parser (`name:`, `path:`, `folder:`, `size:`, `date:`, `regex:`, `pathregex:`, `~fuzzy`, OR groups), ASCII fast-path Turkish folding, and bounded top-N ranking engine.
*   **`wailsapp/actions.go`**, **`wailsapp/settings.go`**, **`wailsapp/ole.go`**, **`wailsapp/win32.go`**, **`wailsapp/log.go`**, **`wailsapp/utils.go`**: Validated shell/recycle-bin actions, bounded file previews, atomic settings/theme persistence, COM drag-and-drop, Win32 helpers, rotating logger, and formatting utilities.
*   **`wailsapp/security_perf_test.go`**: Security, edge-case, SemVer, query parsing, and regression test suite.
*   **`wailsapp/frontend/`**: Event-delegated, `rAF`-throttled virtualized WebView2 UI stack powered by Vite, HTML5, Vanilla CSS3 (variables custom theme support, idle-paused animations), and Vanilla JavaScript modules.
*   **`wailsapp/frontend/src/i18n.js`**: Shared English/Turkish dictionaries, validated by `frontend/tests/i18n-check.mjs`.

---

## Compilation & Development Guides

The Classic Edition requires the Go version declared in the root `go.mod` (Go 1.26+). To compile the Premium Edition you will also need **Go 1.23+**, **Node.js 18+**, and the **Wails CLI** installed (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.11.0`).

> [!NOTE]
> `frontend/dist` is build output and is not committed. Always build the Premium Edition with the Wails CLI, or run `npm run build` inside `wailsapp/frontend` before running a direct `go build`.

### 1. Developing & Building Classic Win32 Edition
```powershell
# Run in development mode
go run .

# Compile optimized production standalone .exe (without console shell window)
go build -trimpath -ldflags "-s -w -H windowsgui -X main.appVersion=2.1.0" -o QBFind_Classic.exe .
```

### 2. Developing & Building Premium Wails Edition
```powershell
# Navigate to Wails app
cd wailsapp

# Run in live-development mode (with hot-reloads)
wails dev

# Compile optimized production standalone .exe
wails build -o QBFind_Premium.exe -clean -trimpath -ldflags "-s -w -X main.AppVersion=2.1.0"
```

### 3. Quality Checks
Both editions are checked in CI (`.github/workflows/ci.yml`). Locally:

```powershell
# Classic Win32 Edition (repository root)
go vet -unsafeptr=false ./...
go test ./...

# Premium Wails Edition
cd wailsapp
go vet -unsafeptr=false ./...
go test ./...
npm --prefix frontend run test:i18n
```

`-unsafeptr=false` disables only the `unsafeptr` analyzer: the Win32/COM interop intentionally converts callback `uintptr` arguments back to `unsafe.Pointer` (see `CONTRIBUTING.md` for the rationale). All other vet analyzers remain enabled.

---

## Contribution Guidelines

Contributions to both the Win32 Classic and Wails Premium editions are welcome. To maintain consistency:

1.  **Strict Modularization**: Keep Win32 API logic in the root directory and Wails-specific wrappers under the `/wailsapp` directory. Do not mix dependencies.
2.  **No Unnecessary Dependencies**: Classic edition must remain 100% Cgo-free and rely solely on raw system DLLs. Premium edition must use standard Vanilla CSS variables to ensure zero Tailwind or unnecessary node-module overhead.
3.  **Bilingual Support**: Always implement localization for both English (`en`) and Turkish (`tr`) for any new strings, context menus, tooltips, or alerts.

---

## Collaboration Acknowledgement

Both editions of this high-performance suite were designed, modularized, and refined through a pair-programming partnership with **Antigravity**, an agentic AI coding assistant by the **Google DeepMind** team.

---

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

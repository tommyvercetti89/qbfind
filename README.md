# QBFind: High-Performance Windows Desktop File Finder

[![Go Version](https://img.shields.io/github/go-mod/go-version/tommyvercetti89/qbfind?logo=go)](https://golang.org)
[![License](https://img.shields.io/github/license/tommyvercetti89/qbfind)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows-blue?logo=windows)](https://microsoft.com)

**QBFind** is a professional-grade, high-performance desktop file finder built specifically for Microsoft Windows. To cater to both retro-performance enthusiasts and lovers of modern, sleek UI aesthetics, QBFind is distributed in **two distinct, specialized editions**:

---

## 💎 Dual-Edition Architecture

| Feature | 🚀 QBFind Classic (Win32 Edition) | ✨ QBFind Premium (Wails Edition) |
| :--- | :--- | :--- |
| **User Interface** | Pure Native Win32 Controls (SysListView32, Edit, Static) | Modern Pitch-Black (#000000) & Apple-style Light Theme |
| **Tech Stack** | Pure Go, Raw Windows DLL APIs, Win32 Message Loop | Go Backend, Wails Runtime, Vite, HTML5, Vanilla CSS3, JS |
| **Executable Size**| Lightweight standalone native binary (~7.8 MB) | Compact Premium Desktop App (~12 MB) |
| **Memory / CPU** | Low-RAM footprint (`GOGC=50`, zero-duplicate sub-slicing, throttled workers) | Low-footprint GPU-accelerated WebView2 rendering (idle-paused animations) |
| **Key Highlights** | Manual COM/OLE drag-and-drop, raw Win32 windows | Cam-efektli (glassmorphic) sağ tık menüleri, akışkan mikro-animasyonlar, yerelleştirilmiş araç ipuçları (tooltips) |

---

## ⚡ Core Shared Features

*   **⚡ Parallel Multi-Threaded Scanning**: Implements a high-performance, gentle concurrent worker pool dynamically sized based on CPU cores:
    $$\text{Workers} = \min(\max(\text{NumCPU} / 2, 2), 4)$$
    Crawls userspace paths (`Desktop`, `Downloads`, `Documents`, etc.) first in batches (`2048` entries/batch) to keep CPU usage gentle and instantaneous query availability upon startup. Unavailable drives (empty removable media, disconnected network shares) are probed and skipped.
*   **💾 Persistent Index Cache & Live Watchers**: A compact v2 gzip-compressed snapshot (`BestSpeed`) of the index is loaded non-blockingly under `%APPDATA%/QBFind` and saved after each scan, automatically invalidating when exclusions or drives change. Overlapped `ReadDirectoryChangesW` watchers update the in-memory index in place; use **Refresh** for a full system re-scan.
*   **🎯 Intelligent Scoring & Ranking Engine**: Ranks results with a bounded top-N heap using a penalty/reward scoring algorithm based on path depth, folder priority, executable extensions, and Turkish character folding (`ı, İ, ç, ğ, ö, ş, ü` mappings).
*   **🔎 Rich Query Language**: Supports `ext:pdf` / `.pdf` / `*.pdf`, `name:report`, `path:documents`, `folder:src`, `size:>10mb`, `size:1mb-10mb`, `date:today`, `date:>2024-01-01`, `regex:...`, `pathregex:...`, `~fuzzy`, OR groups (`a|b`), globs such as `report*.pdf`, and built-in query/regex safety caps.
*   **🚫 Folder Exclusions**: Semicolon-separated folder names/globs (`node_modules;.git;cache*`) can be excluded from scanning through the in-app settings dialog.
*   **🔍 In-App Text Preview**: Decodes UTF-8, UTF-16LE, and UTF-16BE files dynamically with Byte Order Mark (BOM) validation, displaying pretty-printed JSON and bounded regular-file text previews up to 4,000 characters.
*   **🛡️ Security & Stability Hardening**: Strict filename/path validation (blocking Windows reserved device names, traversal, and control characters), bounded preview reads, HTTPS-only URL launches, XSS-safe DOM rendering in Wails, GDI/COM lifecycle cleanup, and panic-guarded callbacks/workers.
*   **🌍 Multilingual & Theme Support**: Real-time language switching between English and Turkish plus persistent dark/light theme (`theme`), exclusions, and settings saved atomically under `%APPDATA%/QBFind/settings.txt`. The Wails edition ships self-hosted Inter/Outfit fonts and an i18n parity test.

---

## 🏗️ Architecture & Workflows

### 1. Win32 Classic Message Loop
```mermaid
graph TD
    A[main.go - LockOSThread / DPI Awareness] --> B[DLL Procedures & COM Initializers]
    B --> C[RegisterClassExW & CreateWindowExW]
    C --> D[WndProc Event Router - GetMessageW]
    D -->|WM_CREATE| E[Owner-Data ListView & Controls]
    D -->|WM_CREATE| F[Cache Load or Background Indexer]
    D -->|WM_COMMAND / shortcuts| G[Actions Manager: Open, Preview, Copy Path, Info]
    D -->|WM_TIMER| H[Debounced Background Search]
    D -->|WM_NOTIFY| I[ListView Context Menu / Column Sort / Drag & Drop]
    D -->|WM_SEARCHDONE| J[Apply Ranked Results to ListView]
    F -->|Worker Pool + Exclusions| K[Drive Crawler -> In-Memory Index -> Cache]
```

### 2. Wails Modern IPC Architecture
```mermaid
graph LR
    subgraph Frontend [Vite Webview2 Layer]
        A[index.html / CSS Variables / Self-hosted Fonts] <--> B[main.js Virtualized List]
        B <--> C[Context Menu, Modals, Settings & Tooltips]
        B <--> D[i18n Dictionaries + parity test]
    end
    subgraph Backend [Go Native Layer]
        E[app.go - IPC Bindings & Status Events] <--> F[search.go - Query Parser & Ranked Top-N]
        F <--> G[indexer.go - Multi-Threaded Scanner + Cache]
    end
    B <-->|Wails IPC Bindings / Events| E
```

---

## 📂 Modular File Walkthrough

### 🚀 Classic Win32 Codebase (Root Directory)
*   **`quickfind.go`**: Entrypoint (`main`), DLL procedure bindings, Win32 structs, DPI awareness, keyboard shortcuts, and global variables.
*   **`ui.go`**: Native `wndProc` routing, child controls creation, layout constraints (`layoutControls`), and menu handling.
*   **`listview.go`**: Owner-data (`LVS_OWNERDATA`) virtual listview, column-click sorting, multi-selection, and context menu.
*   **`search.go`**: Async search generation pipeline (`WM_SEARCHDONE`), rich query parser (`name:`, `path:`, `size:`, `date:`, globs), Turkish text normalization (`searchFold`), and bounded top-N scoring (`scoreEntry`).
*   **`theme.go`**: Dark/light GDI color palette management, custom owner-drawn controls, and clean `DeleteObject` GDI resource lifecycle.
*   **`indexer.go`**: Concurrent drive scanning worker pool, drive-readiness probing, exclusions, junction/reparse point validation, folder prioritizer, overlapped `ReadDirectoryChangesW` live watching, and the compact v2 gzip index cache.
*   **`ole.go`**: Low-level COM interface simulation (VTables) for native Windows Drag-and-Drop (`DoDragDrop`), with lifetime tracking and panic-guarded callbacks.
*   **`settings.go`**: Thread-safe, atomic key/value settings persistence (language, theme, exclusions) and English/Turkish translation registers.
*   **`settingswindow.go`**: Native excluded-folders dialog.
*   **`actions.go`**: Validated execution triggers (`ShellExecuteW`), desktop copy operations (`SHFileOperationW`), HTTPS-only URL open, and bounded regular-file metadata/text previews.
*   **`log.go`**: Rotating log file writer plus panic guards for callbacks.
*   **`utils.go`**: String transformations, numeric formatting, clipboard writers, and bitwise macros.
*   **`security_perf_test.go`**: Security, edge-case, Unicode path, and query/performance regression test suite.

### ✨ Premium Wails Codebase (`/wailsapp`)
*   **`wailsapp/main.go`**: Go entrypoint setting up the Wails application instance, `GOGC=50` memory tuning, options, and window size constraints.
*   **`wailsapp/app.go`**: Cross-compiled Go handlers bound to the frontend (search pipelines with generation cancellation, `GetStatus()` cold-start sync, clipboard, file actions, scanning, exclusions, theme, version).
*   **`wailsapp/indexer.go`**: Thread-safe parallel index crawler with drive probing, exclusions, compact v2 gzip cache, overlapped live filesystem watching, and `status_update` events back to JS.
*   **`wailsapp/search.go`**: Query parser (`name:`, `path:`, `folder:`, `size:`, `date:`, `regex:`, `pathregex:`, `~fuzzy`, OR groups), ASCII fast-path Turkish folding, and bounded top-N ranking engine.
*   **`wailsapp/actions.go`**, **`wailsapp/settings.go`**, **`wailsapp/ole.go`**, **`wailsapp/win32.go`**, **`wailsapp/log.go`**, **`wailsapp/utils.go`**: Validated shell/recycle-bin actions, bounded file previews, atomic settings/theme persistence, COM drag-and-drop, Win32 helpers, rotating logger, and formatting utilities.
*   **`wailsapp/security_perf_test.go`**: Security, edge-case, query parsing, and regression test suite.
*   **`wailsapp/frontend/`**: Event-delegated, `rAF`-throttled virtualized WebView2 UI stack powered by Vite, HTML5, Vanilla CSS3 (variables custom theme support, idle-paused animations), and Vanilla JavaScript modules.
*   **`wailsapp/frontend/src/i18n.js`**: Shared English/Turkish dictionaries, validated by `frontend/tests/i18n-check.mjs`.

---

## 🛠️ Compilation & Development Guides

The Classic Edition requires the Go version declared in the root `go.mod` (Go 1.26+). To compile the Premium Edition you will also need **Go 1.23+**, **Node.js 18+** and the **Wails CLI** installed (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.11.0`).

> ℹ️ `frontend/dist` is build output and is not committed. Always build the Premium Edition with the Wails CLI, or run `npm run build` inside `wailsapp/frontend` before a plain `go build`.

### 1. Developing & Building Classic Win32 Edition
```powershell
# Run in development mode
go run .

# Compile optimized production standalone .exe (without console shell window)
go build -ldflags "-s -w -H windowsgui" -o QBFind_Classic.exe
```

### 2. Developing & Building Premium Wails Edition
```powershell
# Navigate to Wails app
cd wailsapp

# Run in live-development mode (with hot-reloads)
wails dev

# Compile optimized production standalone .exe
wails build -o QBFind_Premium.exe -clean -trimpath -ldflags "-s -w -X main.AppVersion=2.0.0"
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

## 🤝 Contribution Guidelines

We welcome contributions to both the Win32 Classic and Wails Premium editions! To maintain consistency:

1.  **Strict Modularization**: Keep Win32 API logic in the root directory and Wails-specific wrappers under the `/wailsapp` directory. Do not mix dependencies.
2.  **No Unnecessary Dependencies**: Classic edition must remain 100% Cgo-free and rely solely on raw system DLLs. Premium edition must use standard Vanilla CSS variables to ensure zero tailwind/unnecessary node-module overhead.
3.  **Bilingual Support**: Always implement localization for both English (`en`) and Turkish (`tr`) for any new strings, context menus, tooltips, or alerts.

---

## 🤝 Collaboration Acknowledgement

Both editions of this high-performance suite were designed, modularized, and refined through a pair-programming partnership with **Antigravity**, an advanced agentic AI coding assistant designed by the **Google DeepMind** team.

---

## 📄 License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

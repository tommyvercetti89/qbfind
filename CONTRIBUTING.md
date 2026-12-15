# Contributing to QBFind

First off, thank you for taking the time to contribute.

QBFind is built to be a fast, lightweight, and modern desktop search application for Windows. We distribute it in two editions: the **Win32 Classic Edition** (pure Go, Cgo-free) and the **Wails Premium Edition** (GPU-accelerated modern GUI).

Contributions to both editions are welcome to help keep QBFind fast, reliable, secure, and well-maintained.

---

## How Can I Contribute?

### 1. Reporting Bugs & Issues
*   Check if the bug has already been reported in the **Issues** tab.
*   If not, open a new issue. Provide a clear description, steps to reproduce, your Windows version, and logs/errors if applicable.

### 2. Suggesting Features
*   Open an issue with the tag `enhancement`.
*   Explain the utility of the feature and how it benefits users (for example, archive search support, new query operators, or accessibility improvements).

### 3. Submitting Code Changes (Pull Requests)
*   **Step 1**: Fork the repository.
*   **Step 2**: Clone your fork locally:
    ```bash
    git clone https://github.com/YOUR-USERNAME/qbfind.git
    ```
*   **Step 3**: Create a separate branch for your work:
    ```bash
    git checkout -b feature/amazing-new-feature
    # or
    git checkout -b fix/resolve-scrolling-bug
    ```
*   **Step 4**: Implement your changes adhering to our **Technical Coding Rules** below.
*   **Step 5**: Test both editions to ensure no regressions occur.
*   **Step 6**: Commit your changes using descriptive, conventional commit messages:
    ```bash
    git commit -m "feat(wails): add zip file preview support"
    ```
*   **Step 7**: Push to your branch and open a **Pull Request (PR)** against our `main` branch.

---

## Technical Coding Rules

To maintain high code quality, performance, and cross-compatibility, please follow these guidelines:

### A. Rules for Win32 Classic Edition (Root Folder)
*   **100% Cgo-Free**: Do not use Cgo or external third-party C/C++ DLLs. All procedures must be loaded dynamically from Windows system DLLs (`user32`, `kernel32`, `gdi32`, `shell32`, `comctl32`, `ole32`) via Go's `syscall.NewLazyDLL` or `lazyProc.Call`.
*   **Memory Management**: When allocating virtual memory, GDI objects, or COM interfaces, always release allocations (`CoTaskMemFree`, `GlobalFree`, `DeleteObject`) to prevent leaks in the background indexer and UI loop.
*   **Native UI Bounds**: Keep custom sizing and layouts responsive within the `wndProc` `WM_SIZE` event routing.

### B. Rules for Wails Premium Edition (`/wailsapp`)
*   **Vanilla Core Design**: To avoid unnecessary bundler overhead, do not install Tailwind CSS or large JS UI libraries. Leverage Vanilla CSS Custom Properties (Variables) inside `style.css` to build responsive, custom-themeable UI layouts.
*   **Fluid UX**: Ensure interactive elements preserve clean hover states, smooth CSS transitions (`cubic-bezier`), `prefers-reduced-motion` compliance, and localized tooltips (`data-tooltip`).
*   **Draggable Windows**: Ensure custom draggable zones maintain `--wails-draggable: drag` and interactive buttons use `--wails-draggable: none` so the window remains easy to reposition.

### C. Bilingual Translations Constraint
*   QBFind is a bilingual application.
*   If you add any text label, button, tooltip, right-click menu item, or alert popup, you **MUST** add localizations for both:
    *   **English (`en`)**
    *   **Turkish (`tr`)**
*   Update these in the translation dictionaries in both `settings.go` (for Win32 Classic) and `wailsapp/frontend/src/i18n.js` (for Wails Premium).

### D. Local Quality Checks
Run these before opening a PR:

```powershell
# Classic edition (repository root)
go vet -unsafeptr=false ./...
go test ./...
go build .

# Premium edition
cd wailsapp
go vet -unsafeptr=false ./...
go test ./...
npm --prefix frontend run test:i18n
wails build
```

**Why `-unsafeptr=false`?** QBFind talks to Win32/COM directly. Callback signatures deliver pointer arguments as `uintptr` (for example the `wndProc` `lParam` and the OLE vtable callbacks in `ole.go`), and the codebase converts them back with `unsafe.Pointer` at the point of use. Go's `unsafeptr` analyzer flags that pattern by design; the conversions are intentional and the pointed-to memory is owned by Windows for the duration of the callback. Only this analyzer is disabled — every other `go vet` check stays enabled.

### E. Windows Resources (Classic Edition)
*   The Classic executable metadata (icon, version info) is generated into `resource_windows_amd64.syso` from `versioninfo.json`.
*   If you change `versioninfo.json`, regenerate the resource file with:
    ```powershell
    go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@latest
    goversioninfo -o resource_windows_amd64.syso versioninfo.json
    ```

### F. i18n Parity (Premium Edition)
*   Keep `en` and `tr` dictionaries in `wailsapp/frontend/src/i18n.js` in sync. Every `data-i18n` key used in `index.html` must exist in both languages.
*   Verify with `npm --prefix wailsapp/frontend run test:i18n` (also enforced in CI).

### G. Release & Versioning Checklist
When preparing a new `vX.Y.Z` release:
1.  Bump the default version in `quickfind.go` (`appVersion`), `versioninfo.json` (and regenerate `resource_windows_amd64.syso`), `wailsapp/app.go` (`AppVersion`), and `wailsapp/frontend/index.html` fallback text.
2.  Update `CHANGELOG.md` and `RELEASE_NOTES.md` with clear, verified English release notes.
3.  Run all quality checks (`go vet`, `go test`, `npm --prefix wailsapp/frontend run test:i18n`) on clean builds.
4.  Commit on `main`, push `main`, and push an annotated SemVer tag (`git tag -a vX.Y.Z -m "QBFind vX.Y.Z" && git push origin vX.Y.Z`) to trigger `.github/workflows/release.yml`.

---

## Need Help?

If you have any questions, feel free to open a discussion or issue in the repository.

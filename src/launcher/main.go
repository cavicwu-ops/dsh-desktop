// Command launcher is the DeepSeek Harness desktop launcher.
//
// It starts the bundled `dsh web` server (headless), waits until the web UI
// answers on 127.0.0.1, opens the default browser, and then parks a tray icon
// so a non-technical user can reopen the UI or stop the server from the tray.
package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	appName = "DeepSeek Harness"
	port    = 3080
)

var baseURL = "http://127.0.0.1:" + strconv.Itoa(port)

// ---------------------------------------------------------------------------
// Win32 surface (tray icon + message loop) that x/sys/windows does not expose.
// ---------------------------------------------------------------------------

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW    = kernel32.NewProc("GetModuleHandleW")
	procCreateMutexW        = kernel32.NewProc("CreateMutexW")
	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procLoadImageW          = user32.NewProc("LoadImageW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procGetCursorPos        = user32.NewProc("GetCursorPos")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
)

const (
	hwndMessage   = ^uintptr(2) // HWND_MESSAGE == -3
	imageIcon     = 1
	lrLoadFromFile = 0x00000010
	lrDefaultSize  = 0x00000040

	wmCommand     = 0x0111
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmContextMenu = 0x007B
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmRButtonDown = 0x0204
	wmRButtonUp   = 0x0205
	wmTrayIcon    = 0x8000 + 1 // WM_APP + 1

	nimAdd     = 0x0
	nimDelete  = 0x2
	nimSetVers = 0x4
	nifMessage = 0x1
	nifIcon    = 0x2
	nifTip     = 0x4
	nifShowtip = 0x80

	mfString    = 0x0
	mfSeparator = 0x800

	tpmRightButton = 0x2
	tpmReturnCmd   = 0x100
	tpmNonNotify   = 0x80

	menuOpen  = 1
	menuCheck = 2
	menuQuit  = 3
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.HWND
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// findDshBin locates @deepseek-ai/dsh/lib/bin.js under the given node_modules
// root, handling the npm edge case where the package lives in a nested
// node_modules subtree because dedupe could not flatten it. Returns "" on miss.
//
// Strategy: prefer the shallowest match (top-level @deepseek-ai) since that is
// where it lands when npm install --dedupe works. Walk the tree top-down
// otherwise, bounded by a small depth cap to avoid pathological scans.
func findDshBin(nodeModulesRoot string) string {
	targetSuffix := filepath.Join("@deepseek-ai", "dsh", "lib", "bin.js")
	// Pass 1: shallow BFS for the top-level location.
	type queueItem struct {
		dir   string
		depth int
	}
	queue := []queueItem{{filepath.Clean(nodeModulesRoot), 0}}
	const maxDepth = 6 // npm nesting rarely goes past a handful of levels.
	for len(queue) > 0 {
		head := queue[0]
		queue = queue[1:]
		if head.depth > maxDepth {
			continue
		}
		candidate := filepath.Join(head.dir, targetSuffix)
		if fileExists(candidate) {
			return candidate
		}
		entries, err := os.ReadDir(head.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				queue = append(queue, queueItem{filepath.Join(head.dir, e.Name()), head.depth + 1})
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// App logic
// ---------------------------------------------------------------------------

func main() {
	runtime.LockOSThread()

	// Single instance: if another launcher is already running (double-click on
	// the shortcut), don't spawn a second server + tray icon — just raise the
	// UI and exit. The mutex handle is kept open for the process lifetime.
	hMutex, _, mutexErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16(`Local\DeepSeekHarnessLauncher`))))
	if mutexErr == windows.ERROR_ALREADY_EXISTS {
		_ = openBrowser(baseURL)
		return
	}
	_ = hMutex // keep the mutex owned until process exit

	exe, err := os.Executable()
	if err != nil {
		fatal("无法定位程序路径", err)
	}
	appDir := filepath.Dir(exe)

	nodePath := filepath.Join(appDir, "runtime", "node.exe")
	// bin.js may live at either of these paths (npm sometimes nests @deepseek-ai
	// under node_modules/node_modules/... when dedupe can't fully flatten it):
	//   app/node_modules/@deepseek-ai/dsh/lib/bin.js            (deduped, preferred)
	//   app/node_modules/node_modules/.../@deepseek-ai/dsh/lib/bin.js  (nested)
	// Locate whichever exists so the launcher never false-positives as
	// "installation incomplete" on a working install.
	dshBin := findDshBin(filepath.Join(appDir, "app", "node_modules"))

	if !fileExists(nodePath) {
		fatalBox("安装不完整", "找不到运行时 node.exe，请重新安装 DeepSeek Harness。\n路径："+nodePath)
	}
	if dshBin == "" {
		fatalBox("安装不完整", "找不到 DeepSeek Harness 程序文件，请重新安装。\n已搜索："+filepath.Join(appDir, "app", "node_modules"))
	}

	// If the server is already up (e.g. launched twice), just reopen the UI.
	if portUp(baseURL) {
		_ = openBrowser(baseURL)
		infoBox(appName, "DeepSeek Harness 已经在运行，已在浏览器中打开。")
		return
	}

	// Relocate data left behind by the pre-fix path bug before touching the
	// (now-correct) data/log directories.
	migrateOldDataDir()

	logDir := filepath.Join(localAppData(), "DeepSeekHarness", "logs")
	_ = os.MkdirAll(logDir, 0o755)
	logPath := filepath.Join(logDir, "server.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fatal("无法写入日志文件", err)
	}
	defer logFile.Close()
	logger := log.New(logFile, "", log.LstdFlags)

	// Keep all harness data (profiles, sessions, settings) inside the app's
	// own data directory so the app is self-contained and cleanly uninstallable.
	dataDir := filepath.Join(localAppData(), "DeepSeekHarness", "data")
	_ = os.MkdirAll(dataDir, 0o755)

	cmd := exec.Command(nodePath, dshBin, "web", "--port", strconv.Itoa(port))
	cmd.Dir = filepath.Join(appDir, "app")
	cmd.Env = append(os.Environ(), "DSH_HOME="+dataDir)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 /* CREATE_NO_WINDOW */}

	if err := cmd.Start(); err != nil {
		logger.Printf("failed to start server: %v", err)
		fatalBox("启动失败", "无法启动 DeepSeek Harness 服务。\n\n"+err.Error())
	}
	logger.Printf("server started (pid %d)", cmd.Process.Pid)

	// Safety net: if this launcher exits by any path other than the tray "退出"
	// action (which already calls killTree), make sure the node server we spawned
	// does not leak and keep holding port 3080. Covers external kills / crashes.
	defer func() { _ = killTree(cmd.Process.Pid) }()

	exited := make(chan struct{})
	go func() {
		if err := cmd.Wait(); err != nil {
			logger.Printf("server exited: %v", err)
		} else {
			logger.Printf("server exited normally")
		}
		close(exited)
	}()

	// Wait for the web UI to answer.
	ready := waitUntilReady(exited, 45*time.Second)
	if !ready {
		_ = killTree(cmd.Process.Pid)
		fatalBox("启动失败", "DeepSeek Harness 服务在 45 秒内未能就绪。\n请查看日志："+logPath)
	}

	_ = openBrowser(baseURL)
	logger.Printf("opened browser at %s", baseURL)

	// Park a tray icon for the lifetime of the session.
	runTray(appDir, cmd.Process.Pid, exited, logger)
}

func waitUntilReady(exited <-chan struct{}, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return false
		default:
		}
		if portUp(baseURL) {
			// Confirm it actually serves HTTP, not just an open port.
			resp, err := client.Get(baseURL)
			if err == nil {
				resp.Body.Close()
				return true
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

func portUp(addr string) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 700*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func openBrowser(url string) error {
	// Open the UI in a dedicated app window (no tabs / address bar), like a
	// Chrome installed-app. Prefer Chrome, then Edge, then the default browser.
	candidates := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		filepath.Join(os.Getenv("LOCALAPPDATA"), `Google\Chrome\Application\chrome.exe`),
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}
	for _, exe := range candidates {
		if exe == "" || !fileExists(exe) {
			continue
		}
		if err := windows.ShellExecute(0, utf16("open"), utf16(exe), utf16("--app="+url), nil, windows.SW_SHOWNORMAL); err == nil {
			return nil
		}
	}
	return windows.ShellExecute(0, utf16("open"), utf16(url), nil, nil, windows.SW_SHOWNORMAL)
}

func killTree(pid int) error {
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func localAppData() string {
	// Return %LOCALAPPDATA% verbatim. A pre-fix version called filepath.Dir on
	// the result, which wrongly stripped the "Local" segment and sent all
	// data/logs to %USERPROFILE%\AppData instead.
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return local
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "AppData", "Local")
}

// migrateOldDataDir relocates data written by pre-fix launchers, which resolved
// the app-data root one level too high (…\AppData instead of …\AppData\Local).
// One-time and best-effort; it is only called after the install/upgrade path has
// already stopped any running instance, so the files are not locked.
func migrateOldDataDir() {
	appRoot := filepath.Join(localAppData(), "DeepSeekHarness")
	oldRoot := filepath.Join(filepath.Dir(localAppData()), "DeepSeekHarness")
	if oldRoot == appRoot || !dirExists(oldRoot) || dirExists(appRoot) {
		return
	}
	_ = os.Rename(oldRoot, appRoot)
}

// ---------------------------------------------------------------------------
// Tray icon + message loop
// ---------------------------------------------------------------------------

var (
	activePID    int
	activeLog    *log.Logger
	activeIcon   windows.Handle
	trayHWND     windows.HWND
	activeAppDir string
)

func runTray(appDir string, pid int, exited <-chan struct{}, logger *log.Logger) {
	activeAppDir = appDir
	activePID = pid
	activeLog = logger

	iconPath := filepath.Join(appDir, "DeepSeekHarness.ico")
	if fileExists(iconPath) {
		h, _, _ := procLoadImageW.Call(
			0,
			uintptr(unsafe.Pointer(utf16(iconPath))),
			imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize,
		)
		activeIcon = windows.Handle(h)
	}

	className := "DeepSeekHarnessTrayWindow"
	instance, _, _ := procGetModuleHandleW.Call(0)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   windows.NewCallback(wndProc),
		hInstance:     windows.Handle(instance),
		lpszClassName: utf16(className),
	}
	if ret, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		fatalBox("界面初始化失败", "无法注册窗口类，托盘图标不可用。")
		return
	}

	// Use a regular hidden top-level window (0-size, never shown) rather than a
	// message-only window: Shell_NotifyIcon callbacks are not reliably delivered
	// to HWND_MESSAGE windows on some Windows versions.
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16(className))),
		uintptr(unsafe.Pointer(utf16(appName))),
		0, 0, 0, 0, 0,
		0,
		0,
		uintptr(instance),
		0,
	)
	trayHWND = windows.HWND(hwnd)
	if trayHWND == 0 {
		fatalBox("界面初始化失败", "无法创建托盘窗口。")
		return
	}

	addTrayIcon()

	// If the server dies on its own, close the tray instead of leaving a
	// stale icon behind.
	go func() {
		<-exited
		if trayHWND != 0 {
			procPostMessageW.Call(uintptr(trayHWND), wmClose, 0, 0)
		}
	}()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procDestroyWindow.Call(uintptr(trayHWND))
}

func addTrayIcon() {
	tip, _ := windows.UTF16FromString(appName)
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             trayHWND,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip | nifShowtip,
		uCallbackMessage: wmTrayIcon,
		hIcon:            activeIcon,
	}
	copy(nid.szTip[:], tip)
	addRet, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if activeLog != nil {
		activeLog.Printf("tray: Shell_NotifyIcon NIM_ADD ret=%d hWnd=0x%x icon=0x%x", addRet, uintptr(trayHWND), uintptr(activeIcon))
	}
	// Mark as Vista+ so larger icons and richer tooltips render correctly.
	nid.uVersion = 4
	procShellNotifyIconW.Call(nimSetVers, uintptr(unsafe.Pointer(&nid)))
}

func delTrayIcon() {
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   trayHWND,
		uID:    1,
	}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func wndProc(hwnd uintptr, m uint32, wp, lp uintptr) uintptr {
	switch m {
	case wmTrayIcon:
		if activeLog != nil {
			activeLog.Printf("tray: callback msg=0x%x lParam=0x%x", m, lp)
		}
		// NOTIFYICON_VERSION_4 packs the mouse message into the LOWORD of
		// lParam and the modifier keys into the HIWORD (e.g. MK_LBUTTON =
		// 0x0001 -> 0x00010000). Mask to the low 16 bits before comparing.
		switch uint32(lp) & 0xFFFF {
		case wmContextMenu, wmRButtonUp, wmRButtonDown:
			showTrayMenu()
		case wmLButtonUp:
			_ = openBrowser(baseURL)
		}
	case wmCommand:
		switch uint32(wp) {
		case menuOpen:
			_ = openBrowser(baseURL)
		case menuCheck:
			// Run the network update flow off the message loop so the tray
			// stays responsive during the download.
			go checkForUpdates(activeAppDir)
		case menuQuit:
			quitTray()
		}
	case wmClose:
		// The server-exit watcher posts WM_CLOSE; tear the tray icon down so a
		// stale icon is not left behind.
		delTrayIcon()
		procDestroyWindow.Call(uintptr(trayHWND))
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(m), wp, lp)
	return ret
}

func showTrayMenu() {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(uintptr(trayHWND))

	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	procAppendMenuW.Call(menu, mfString, menuOpen, uintptr(unsafe.Pointer(utf16("打开 DeepSeek Harness"))))
	procAppendMenuW.Call(menu, mfString, menuCheck, uintptr(unsafe.Pointer(utf16("检查更新"))))
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, menuQuit, uintptr(unsafe.Pointer(utf16("退出"))))

	cmdID, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmReturnCmd|tpmNonNotify,
		uintptr(uint32(pt.x)),
		uintptr(uint32(pt.y)),
		0,
		uintptr(trayHWND),
		0,
	)
	procDestroyMenu.Call(menu)

	if cmdID != 0 {
		procPostMessageW.Call(uintptr(trayHWND), wmCommand, cmdID, 0)
	}
}

func quitTray() {
	delTrayIcon()
	_ = killTree(activePID)
	if activeLog != nil {
		activeLog.Printf("server stopped via tray")
	}
	procPostQuitMessage.Call(0)
}

// ---------------------------------------------------------------------------
// Helpers shared with the dialogs
// ---------------------------------------------------------------------------

func fatalBox(title, text string) {
	windows.MessageBox(0, utf16(text), utf16(title), 0x10 /* MB_ICONERROR */)
	os.Exit(1)
}

func infoBox(title, text string) {
	windows.MessageBox(0, utf16(text), utf16(title), 0x40 /* MB_ICONINFORMATION */)
}

func fatal(title string, err error) {
	_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", title, err)
	fatalBox(title, title+"："+err.Error())
}

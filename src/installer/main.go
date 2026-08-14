// Command installer builds the DeepSeek Harness per-user Windows installer.
//
// The installer embeds a single payload.zip (runtime + app + launcher) and:
//   1. extracts it under %LOCALAPPDATA%\Programs\DeepSeekHarness (no admin),
//   2. creates Desktop and Start Menu shortcuts,
//   3. registers an entry under HKCU ...\Uninstall,
//   4. optionally launches the app.
//
// Build with:  go build -ldflags "-s -w -H=windowsgui" ./installer
package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appName    = "DeepSeek Harness"
	exeName    = "DeepSeekHarness.exe"
	appVersion = "0.1.0-rc.6"
	publisher  = "DeepSeek AI"
)

//go:embed payload.zip
var payloadZip []byte

// ---------------------------------------------------------------------------
// Win32 progress window
// ---------------------------------------------------------------------------

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW  = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procSetTimer         = user32.NewProc("SetTimer")
	procKillTimer        = user32.NewProc("KillTimer")
	procSetWindowTextW   = user32.NewProc("SetWindowTextW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procUpdateWindow     = user32.NewProc("UpdateWindow")
)

const (
	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	cwUseDefault  = 0x80000000
	swShow        = 5
	wmTimer       = 0x0113
	wmClose       = 0x0010
	wmDestroy     = 0x0002
	hwndMessage   = ^uintptr(2)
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

type msg struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      [2]int32
}

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func wndProc(hwnd uintptr, m uint32, wp, lp uintptr) uintptr {
	if m == wmDestroy {
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(m), wp, lp)
	return ret
}

func createProgressWindow() (windows.HWND, windows.HWND) {
	className := "DeepSeekHarnessSetupWindow"
	instance, _, _ := procGetModuleHandleW.Call(0)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   windows.NewCallback(wndProc),
		hInstance:     windows.Handle(instance),
		hbrBackground: windows.Handle(5 + 1), // COLOR_WINDOW + 1
		lpszClassName: utf16(className),
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16(className))),
		uintptr(unsafe.Pointer(utf16(appName+" 安装程序"))),
		wsOverlapped|wsCaption|wsSysMenu,
		cwUseDefault, cwUseDefault, 460, 130,
		0, 0, uintptr(instance), 0,
	)
	mainWnd := windows.HWND(hwnd)

	// Static progress label.
	staticHwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(utf16("STATIC"))),
		uintptr(unsafe.Pointer(utf16("正在准备安装…"))),
		wsChild|wsVisible,
		20, 20, 400, 25,
		hwnd, 0, uintptr(instance), 0,
	)
	return mainWnd, windows.HWND(staticHwnd)
}

// ---------------------------------------------------------------------------
// Installer logic
// ---------------------------------------------------------------------------

func main() {
	target := installDir()
	silent := hasArg("/S")

	if dirExists(target) {
		killApp()
	}

	// Welcome.
	if !silent && !confirmBox("安装 "+appName, "即将把 "+appName+" 安装到：\n\n"+target+"\n\n并创建桌面与开始菜单快捷方式。\n\n是否继续？") {
		return
	}

	// Stop a running instance before overwriting files.
	killApp()

	// Extract into a FRESH staging directory (never over a previous install)
	// and then atomically swap it into place. This eliminates the classic
	// failure where the old install's node.exe is still held open by a
	// lingering process when RemoveAll runs: the delete-pending file blocks
	// the in-place O_TRUNC overwrite and hangs the installer at a fixed
	// percentage. Writing to a brand-new dir can never hit that lock.
	staging := target + ".pending"
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		errorBox("安装失败", "无法创建临时目录：\n\n"+err.Error())
		return
	}

	if silent {
		if err := extractPayload(staging, &atomic.Int64{}); err != nil {
			_ = os.RemoveAll(staging)
			os.Exit(1)
		}
		if err := swapIntoPlace(target, staging); err != nil {
			_ = os.RemoveAll(staging)
			os.Exit(1)
		}
		if err := createShortcuts(target); err != nil {
			os.Exit(2)
		}
		if err := registerUninstall(target); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}

	progress := &atomic.Int64{}
	doneCh := make(chan error, 1)
	go func() { doneCh <- extractPayload(staging, progress) }()

	hwnd, static := createProgressWindow()
	procSetTimer.Call(uintptr(hwnd), 1, 100, 0)
	procShowWindow.Call(uintptr(hwnd), swShow)
	procUpdateWindow.Call(uintptr(hwnd))

	var extractErr error
	cancelled := false
	var m msg
loop:
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			cancelled = true
			break
		}
		switch m.message {
		case wmTimer:
			p := progress.Load()
			procSetWindowTextW.Call(uintptr(static), uintptr(unsafe.Pointer(utf16(fmt.Sprintf("正在安装，请稍候… %d%%", p)))))
			select {
			case extractErr = <-doneCh:
				break loop
			default:
			}
		case wmClose:
			cancelled = true
			break loop
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procKillTimer.Call(uintptr(hwnd), 1)
	procDestroyWindow.Call(uintptr(hwnd))

	if cancelled {
		_ = os.RemoveAll(staging)
		errorBox("安装已取消", "安装已被取消。")
		return
	}
	if extractErr != nil {
		_ = os.RemoveAll(staging)
		errorBox("安装失败", "解压文件失败：\n\n"+extractErr.Error())
		return
	}
	if err := swapIntoPlace(target, staging); err != nil {
		_ = os.RemoveAll(staging)
		errorBox("安装失败", "写入安装目录失败：\n\n"+err.Error())
		return
	}

	if err := createShortcuts(target); err != nil {
		errorBox("安装不完整", "文件已安装，但创建快捷方式失败：\n\n"+err.Error())
	} else if err := registerUninstall(target); err != nil {
		errorBox("安装不完整", "文件已安装，但写入卸载信息失败：\n\n"+err.Error())
	}

	if confirmBox("安装完成", appName+" 已安装完成！\n\n桌面已创建「"+appName+"」快捷方式。\n\n是否立即启动？") {
		launchApp(target)
	}
}

func extractPayload(target string, progress *atomic.Int64) error {
	zr, err := zip.NewReader(bytes.NewReader(payloadZip), int64(len(payloadZip)))
	if err != nil {
		return err
	}
	var total int64
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
	}
	if total == 0 {
		return fmt.Errorf("payload is empty")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	root := target + string(os.PathSeparator)
	var done int64
	for _, f := range zr.File {
		name := filepath.Clean(f.Name)
		if strings.HasPrefix(name, "..") {
			return fmt.Errorf("invalid path in payload: %s", f.Name)
		}
		dest := filepath.Join(target, name)
		if dest != target && !strings.HasPrefix(dest, root) {
			return fmt.Errorf("invalid path escapes target: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
		done += int64(f.UncompressedSize64)
		progress.Store(done * 100 / total)
	}
	return nil
}

func createShortcuts(target string) error {
	script := `$ErrorActionPreference = 'Stop'
$installdir = $args[0]
$exe  = Join-Path $installdir 'DeepSeekHarness.exe'
$icon = Join-Path $installdir 'DeepSeekHarness.ico'
$ws = New-Object -ComObject WScript.Shell

$desktop = [Environment]::GetFolderPath('Desktop')
$startmenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'DeepSeek Harness'
New-Item -ItemType Directory -Force -Path $startmenu | Out-Null

$lnk = $ws.CreateShortcut((Join-Path $desktop 'DeepSeek Harness.lnk'))
$lnk.TargetPath = $exe
$lnk.WorkingDirectory = $installdir
$lnk.Description = 'DeepSeek Harness'
$lnk.IconLocation = "$icon,0"
$lnk.Save()

$lnk2 = $ws.CreateShortcut((Join-Path $startmenu 'DeepSeek Harness.lnk'))
$lnk2.TargetPath = $exe
$lnk2.WorkingDirectory = $installdir
$lnk2.Description = 'DeepSeek Harness'
$lnk2.IconLocation = "$icon,0"
$lnk2.Save()

$guide = Join-Path $installdir 'README.txt'
if (Test-Path $guide) {
  $lnk3 = $ws.CreateShortcut((Join-Path $startmenu '使用说明.lnk'))
  $lnk3.TargetPath = $guide
  $lnk3.Save()
}
`
	return runPowerShellScript(script, target)
}

func registerUninstall(target string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Uninstall\DeepSeekHarness`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	_ = k.SetStringValue("DisplayName", appName)
	_ = k.SetStringValue("DisplayVersion", appVersion)
	_ = k.SetStringValue("Publisher", publisher)
	_ = k.SetStringValue("UninstallString", `"`+filepath.Join(target, "uninstall.exe")+`"`)
	_ = k.SetStringValue("InstallLocation", target)
	_ = k.SetStringValue("DisplayIcon", `"`+filepath.Join(target, exeName)+`"`)
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	return nil
}

func launchApp(target string) {
	cmd := exec.Command(filepath.Join(target, exeName))
	cmd.Dir = target
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

func killApp() {
	// Stop any running instance AND its entire process tree. The /T flag is
	// essential: the launcher spawns a `node …/dsh/lib/bin.js web` child that
	// holds runtime/node.exe (and the node_modules tree) open. A plain
	// `taskkill /IM DeepSeekHarness.exe` leaves that node process orphaned,
	// which then blocks re-installation — the locked node.exe cannot be
	// overwritten during payload extraction, so the install aborts mid-node.
	cmd := exec.Command("taskkill", "/IM", exeName, "/T", "/F")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	_ = cmd.Run()

	// Also clean up any node server orphaned by a previous run (e.g. the
	// launcher was hard-killed before it could tear the server down, or it
	// already exited leaving the node child running). Match by command line
	// so unrelated node.exe processes are left alone.
	killOrphanedServer()
}

// killOrphanedServer terminates node.exe processes hosting the dsh web server,
// identified by their command line. This catches the case where the launcher
// already exited but its node child is still running and locking the install
// directory's node.exe / node_modules.
func killOrphanedServer() {
	script := `Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" | ` +
		`Where-Object { $_.CommandLine -like '*dsh\lib\bin.js web*' } | ` +
		`ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	c := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
	c.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	_ = c.Run()
}

// swapIntoPlace promotes a freshly-extracted staging directory to the real
// install location. Extraction always happens in a brand-new staging dir, so it
// can never block on a file locked by a previous install. The only
// lock-sensitive step is clearing the old install, which we make robust:
// retry killApp + RemoveAll (taskkill is async, handles need a moment to
// release), and if a stubborn file remains, move the old dir aside so the fresh
// install can still take its place.
func swapIntoPlace(target, staging string) error {
	if dirExists(target) {
		for i := 0; i < 15; i++ {
			killApp()
			time.Sleep(400 * time.Millisecond)
			_ = os.RemoveAll(target)
			if !dirExists(target) {
				break
			}
		}
		// Last resort: a non-installer process may still hold a file. Move the
		// old dir aside so the fresh install can land; cleanup happens async.
		if dirExists(target) {
			old := target + ".old"
			_ = os.RemoveAll(old)
			_ = os.Rename(target, old)
		}
	}
	if err := os.Rename(staging, target); err != nil {
		// Clear any leftover and try once more.
		_ = os.RemoveAll(target)
		if err2 := os.Rename(staging, target); err2 != nil {
			return err2
		}
	}
	// Reclaim disk space from a moved-aside old install without blocking.
	go func() {
		time.Sleep(3 * time.Second)
		_ = os.RemoveAll(target + ".old")
	}()
	return nil
}

func runPowerShellScript(script string, args ...string) error {
	f, err := os.CreateTemp("", "dshsetup-*.ps1")
	if err != nil {
		return err
	}
	name := f.Name()
	// UTF-8 BOM so Windows PowerShell 5.1 decodes non-ASCII literals correctly.
	if _, werr := f.Write([]byte{0xEF, 0xBB, 0xBF}); werr != nil {
		f.Close()
		return werr
	}
	_, werr := f.WriteString(script)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	defer os.Remove(name)

	cmdArgs := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", name}, args...)
	out, err := exec.Command("powershell.exe", cmdArgs...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func hasArg(flag string) bool {
	for _, a := range os.Args[1:] {
		if strings.EqualFold(a, flag) {
			return true
		}
	}
	return false
}

func installDir() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			local = filepath.Dir(dir)
		}
	}
	if local == "" {
		home, _ := os.UserHomeDir()
		local = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(local, "Programs", "DeepSeekHarness")
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func confirmBox(title, text string) bool {
	ret, _ := windows.MessageBox(0, utf16(text), utf16(title), 0x4|0x20 /* MB_YESNO|MB_ICONQUESTION */)
	return ret == 6 // IDYES
}

func errorBox(title, text string) {
	_, _ = windows.MessageBox(0, utf16(text), utf16(title), 0x10 /* MB_ICONERROR */)
}

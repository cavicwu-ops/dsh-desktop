// Command uninstall removes the DeepSeek Harness per-user installation.
//
// Build with:  go build -ldflags "-s -w -H=windowsgui" ./uninstall
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appName = "DeepSeek Harness"
	exeName = "DeepSeekHarness.exe"
)

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func main() {
	target := installDir()
	silent := hasArg("/S")

	if !silent && !confirmBox("卸载 "+appName, "确定要卸载 "+appName+" 吗？\n\n这将删除程序文件、桌面快捷方式与相关配置。") {
		return
	}

	// Stop a running instance.
	killApp()

	// Remove Desktop + Start Menu shortcuts.
	removeShortcuts()

	// Remove the uninstall registry entry.
	_ = registry.DeleteKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Uninstall\DeepSeekHarness`)

	// Schedule deletion of the install directory after this process exits
	// (a running exe cannot delete itself synchronously).
	_ = scheduleDirRemoval(target)
	// Also remove the app's data/logs directory.
	_ = scheduleDirRemoval(filepath.Join(localAppData(), "DeepSeekHarness"))

	if !silent {
		infoBox("卸载完成", appName+" 已卸载。")
	}
}

func hasArg(flag string) bool {
	for _, a := range os.Args[1:] {
		if strings.EqualFold(a, flag) {
			return true
		}
	}
	return false
}

func removeShortcuts() {
	script := `$ErrorActionPreference = 'SilentlyContinue'
$ws = New-Object -ComObject WScript.Shell
$desktop = [Environment]::GetFolderPath('Desktop')
$startmenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'DeepSeek Harness'
Remove-Item (Join-Path $desktop 'DeepSeek Harness.lnk') -Force
Remove-Item (Join-Path $startmenu 'DeepSeek Harness.lnk') -Force
Remove-Item (Join-Path $startmenu '使用说明.lnk') -Force
Remove-Item $startmenu -Force -Recurse
`
	_ = runPowerShellScript(script)
}

func scheduleDirRemoval(target string) error {
	// Write a small batch file and run it detached. Running the deletion via a
	// batch file avoids cmd.exe /c quoting pitfalls with `&` and embedded quotes
	// in a single command-line string.
	bat := "@echo off\r\n" +
		"ping -n 3 127.0.0.1 >nul\r\n" +
		"rd /s /q \"" + target + "\"\r\n" +
		"rd /s /q \"" + target + "\"\r\n"
	f, err := os.CreateTemp("", "dsh-del-*.bat")
	if err != nil {
		return err
	}
	name := f.Name()
	_, werr := f.WriteString(bat)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	cmd := exec.Command("cmd", "/c", name)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000008}
	return cmd.Start()
}

func killApp() {
	// Stop any running instance AND its entire process tree. The /T flag is
	// essential: the launcher spawns a `node …/dsh/lib/bin.js web` child that
	// holds port 3080. A plain `taskkill /IM DeepSeekHarness.exe` leaves that
	// node process orphaned, so the next launch fails with EADDRINUSE.
	cmd := exec.Command("taskkill", "/IM", exeName, "/T", "/F")
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	_ = cmd.Run()

	// Also clean up any node server orphaned by a previous run (e.g. the launcher
	// was terminated before it could tear the server down). Match by command line
	// so unrelated node.exe processes are left alone.
	killOrphanedServer()
}

// killOrphanedServer terminates node.exe processes hosting the dsh web server,
// identified by their command line. This catches the case where the launcher
// already exited but its node child is still bound to port 3080.
func killOrphanedServer() {
	script := `Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" | ` +
		`Where-Object { $_.CommandLine -like '*dsh\lib\bin.js web*' } | ` +
		`ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	c := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
	c.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	_ = c.Run()
}

func runPowerShellScript(script string, args ...string) error {
	f, err := os.CreateTemp("", "dshuninstall-*.ps1")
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

func installDir() string {
	return filepath.Join(localAppData(), "Programs", "DeepSeekHarness")
}

func localAppData() string {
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
	return local
}

func confirmBox(title, text string) bool {
	ret, _ := windows.MessageBox(0, utf16(text), utf16(title), 0x4|0x20)
	return ret == 6
}

func infoBox(title, text string) {
	_, _ = windows.MessageBox(0, utf16(text), utf16(title), 0x40)
}

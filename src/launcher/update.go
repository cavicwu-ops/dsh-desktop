// Update checking / self-update for the DeepSeek Harness desktop wrapper.
//
// P0: a machine-readable version.json is written into the install dir by
//     build.ps1 and read here (currentVersion), with a simple semver compare.
// P1: "检查更新" fetches a remote manifest.json, compares versions, downloads
//     the full Setup.exe, verifies its SHA-256 and runs it silently (/S).
// P2: if the manifest also offers a runtime (node_modules-only) update, the
//     launcher downloads that zip, then schedules a detached batch script that
//     swaps node_modules and relaunches the app after the launcher exits.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	// updateManifestURL is the remote manifest.json advertising the latest
	// version. It points at the "latest" release asset, so it always resolves
	// to the newest published version without changing this constant.
	updateManifestURL = "https://github.com/cavicwu-ops/dsh-desktop/releases/latest/download/manifest.json"

	versionFileName = "version.json"
)

// updateManifest describes the remote update manifest produced by build.ps1.
type updateManifest struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Full    struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"full"`
	Runtime struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"runtime"`
}

// --- version handling -------------------------------------------------------

// currentVersion reads the installed version.json (best-effort; "" on failure).
func currentVersion(appDir string) string {
	b, err := os.ReadFile(filepath.Join(appDir, versionFileName))
	if err != nil {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return ""
	}
	return v.Version
}

// compareVersions returns -1/0/1 for a<b / a==b / a>b, comparing
// major.minor.patch and then the -prerelease suffix (release > prerelease).
func compareVersions(a, b string) int {
	a = strings.TrimPrefix(a, "v")
	b = strings.TrimPrefix(b, "v")
	aCore, aPre := splitVersion(a)
	bCore, bPre := splitVersion(b)
	an, bn := versionParts(aCore), versionParts(bCore)
	for i := 0; i < 3; i++ {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1
			}
			return 1
		}
	}
	if aPre == bPre {
		return 0
	}
	if aPre == "" {
		return 1
	}
	if bPre == "" {
		return -1
	}
	return strings.Compare(aPre, bPre)
}

func splitVersion(v string) (core, pre string) {
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		return v[:i], v[i+1:]
	}
	return v, ""
}

func versionParts(core string) [3]int {
	var out [3]int
	parts := strings.Split(core, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

// --- network + files --------------------------------------------------------

func fetchManifest(url string) (*updateManifest, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("无法连接更新服务器：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新服务器返回 HTTP %d", resp.StatusCode)
	}
	var m updateManifest
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("更新清单格式错误：%v", err)
	}
	if m.Version == "" {
		return nil, fmt.Errorf("更新清单缺少版本号")
	}
	return &m, nil
}

func download(url, dest string) error {
	client := &http.Client{Timeout: 15 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func verifySHA256(path, expected string) error {
	if expected == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("校验失败：SHA256 不匹配\n期望 %s\n实际 %s", expected, got)
	}
	return nil
}

// --- update flow ------------------------------------------------------------

// checkForUpdates runs the whole check → prompt → download → apply flow.
func checkForUpdates(appDir string) {
	cur := currentVersion(appDir)
	if activeLog != nil {
		activeLog.Printf("update: checking (current=%q)", cur)
	}
	m, err := fetchManifest(updateManifestURL)
	if err != nil {
		if activeLog != nil {
			activeLog.Printf("update: fetch error: %v", err)
		}
		infoBox("检查更新", "检查更新失败：\n\n"+err.Error())
		return
	}
	if compareVersions(m.Version, cur) <= 0 {
		infoBox("检查更新", "当前已是最新版本（"+cur+"）。")
		return
	}
	msg := "发现新版本 " + m.Version + "（当前 " + cur + "）。"
	if m.Notes != "" {
		msg += "\n\n更新说明：\n" + m.Notes
	}
	msg += "\n\n是否立即更新？"
	if !confirmBox("检查更新", msg) {
		return
	}
	if err := applyUpdate(appDir, m); err != nil {
		if activeLog != nil {
			activeLog.Printf("update: apply error: %v", err)
		}
		infoBox("更新失败", err.Error())
	}
}

// applyUpdate prefers the lighter runtime update and falls back to the full one.
func applyUpdate(appDir string, m *updateManifest) error {
	if m.Runtime.URL != "" {
		if err := applyRuntimeUpdate(appDir, m); err == nil {
			return nil
		} else if activeLog != nil {
			activeLog.Printf("update: runtime update failed (%v); falling back to full", err)
		}
	}
	if m.Full.URL != "" {
		return applyFullUpdate(m)
	}
	return fmt.Errorf("更新清单中没有可用的下载地址")
}

func applyFullUpdate(m *updateManifest) error {
	dest := filepath.Join(os.TempDir(), "DeepSeekHarness-Setup-update.exe")
	if err := download(m.Full.URL, dest); err != nil {
		return fmt.Errorf("下载失败：%v", err)
	}
	defer os.Remove(dest)
	if err := verifySHA256(dest, m.Full.SHA256); err != nil {
		return err
	}
	// Launch the installer detached via the shell so the installer's own
	// killApp() (taskkill /IM DeepSeekHarness.exe /T) does not take the
	// installer down with it. The installer kills the app + node, reinstalls,
	// and the user relaunches from the shortcut.
	if err := windows.ShellExecute(0, utf16("open"), utf16(dest), utf16("/S"), nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("无法启动安装程序：%v", err)
	}
	return nil
}

func applyRuntimeUpdate(appDir string, m *updateManifest) error {
	zipPath := filepath.Join(os.TempDir(), "dsh-runtime-update.zip")
	if err := download(m.Runtime.URL, zipPath); err != nil {
		return fmt.Errorf("下载失败：%v", err)
	}
	if err := verifySHA256(zipPath, m.Runtime.SHA256); err != nil {
		os.Remove(zipPath)
		return err
	}
	bat, err := writeApplyUpdateBatch(appDir, zipPath)
	if err != nil {
		os.Remove(zipPath)
		return fmt.Errorf("无法生成更新脚本：%v", err)
	}
	cmd := exec.Command("cmd", "/c", bat)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000008 /* CREATE_NO_WINDOW | DETACHED_PROCESS */}
	if err := cmd.Start(); err != nil {
		os.Remove(zipPath)
		return fmt.Errorf("无法启动更新脚本：%v", err)
	}
	// Quit the tray + kill the server + exit the launcher; the detached batch
	// script then swaps node_modules and relaunches the app. Posting menuQuit
	// routes the quit through the main-thread message loop (PostQuitMessage
	// must run on the thread that owns the loop, not on this goroutine).
	procPostMessageW.Call(uintptr(trayHWND), wmCommand, menuQuit, 0)
	return nil
}

// writeApplyUpdateBatch writes a batch script that, after the launcher exits,
// swaps node_modules for the new one and relaunches the app. It rolls back on
// a failed extraction.
func writeApplyUpdateBatch(appDir, zipPath string) (string, error) {
	f, err := os.CreateTemp("", "dsh-update-*.bat")
	if err != nil {
		return "", err
	}
	app := filepath.Join(appDir, "app")
	exe := filepath.Join(appDir, "DeepSeekHarness.exe")
	script := "@echo off\r\n" +
		"ping -n 3 127.0.0.1 >nul\r\n" +
		"taskkill /IM node.exe /F >nul 2>&1\r\n" +
		"cd /d \"" + app + "\"\r\n" +
		"if exist node_modules.old rd /s /q node_modules.old\r\n" +
		"ren node_modules node_modules.old\r\n" +
		"tar -xf \"" + zipPath + "\"\r\n" +
		"if errorlevel 1 (\r\n" +
		"  rd /s /q node_modules\r\n" +
		"  ren node_modules.old node_modules\r\n" +
		") else (\r\n" +
		"  rd /s /q node_modules.old\r\n" +
		")\r\n" +
		"start \"\" \"" + exe + "\"\r\n" +
		"del \"" + zipPath + "\"\r\n"
	if _, err := f.WriteString(script); err != nil {
		f.Close()
		return "", err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		return "", err
	}
	return name, nil
}

func confirmBox(title, text string) bool {
	ret, _ := windows.MessageBox(0, utf16(text), utf16(title), 0x4|0x20 /* MB_YESNO|MB_ICONQUESTION */)
	return ret == 6 // IDYES
}

//go:build windows

package syswin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	user32                 = syscall.NewLazyDLL("user32.dll")
	shell32                = syscall.NewLazyDLL("shell32.dll")
	psapi                  = syscall.NewLazyDLL("psapi.dll")
	procGetDiskFreeSpaceEx = kernel32.NewProc("GetDiskFreeSpaceExW")
	procGlobalAlloc        = kernel32.NewProc("GlobalAlloc")
	procGlobalFree         = kernel32.NewProc("GlobalFree")
	procGlobalLock         = kernel32.NewProc("GlobalLock")
	procGlobalUnlock       = kernel32.NewProc("GlobalUnlock")
	procGetCurrentProcess  = kernel32.NewProc("GetCurrentProcess")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
	procGetExitCodeProcess = kernel32.NewProc("GetExitCodeProcess")
	procTerminateProcess   = kernel32.NewProc("TerminateProcess")
	procOpenClipboard      = user32.NewProc("OpenClipboard")
	procCloseClipboard     = user32.NewProc("CloseClipboard")
	procEmptyClipboard     = user32.NewProc("EmptyClipboard")
	procGetClipboardData   = user32.NewProc("GetClipboardData")
	procSetClipboardData   = user32.NewProc("SetClipboardData")
	procMessageBoxW        = user32.NewProc("MessageBoxW")
	procShellExecuteW      = shell32.NewProc("ShellExecuteW")
	procGetProcMemInfo     = psapi.NewProc("GetProcessMemoryInfo")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	stillActive   = 259
)

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

func DiskUsage(path string) (freeBytes, totalBytes uint64, err error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var avail, total, free uint64
	r1, _, e1 := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r1 == 0 {
		return 0, 0, e1
	}
	return avail, total, nil
}

func OpenPath(target string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r1, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		1, // SW_SHOWNORMAL
	)
	if r1 <= 32 {
		return fmt.Errorf("ShellExecuteW вернул код %d", r1)
	}
	return nil
}

func GetClipboardText() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	r1, _, err := procOpenClipboard.Call(0)
	if r1 == 0 {
		return "", err
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", nil
	}
	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", err
	}
	defer procGlobalUnlock.Call(h)

	// Читаем UTF-16 строку до нулевого символа (с лимитом 2 МБ)
	const maxChars = 1024 * 1024
	slice := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), maxChars)
	n := 0
	for n < maxChars && slice[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(slice[:n]), nil
}

func SetClipboardText(text string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	utf16, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	sizeBytes := uintptr(len(utf16) * 2)

	r1, _, err := procOpenClipboard.Call(0)
	if r1 == 0 {
		return err
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()

	hMem, _, err := procGlobalAlloc.Call(gmemMoveable, sizeBytes)
	if hMem == 0 {
		return err
	}
	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return err
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(utf16))
	copy(dst, utf16)
	procGlobalUnlock.Call(hMem)

	r2, _, err := procSetClipboardData.Call(cfUnicodeText, hMem)
	if r2 == 0 {
		procGlobalFree.Call(hMem)
		return err
	}
	return nil
}

func WorkingSetMB(pid int) float64 {
	var h uintptr
	closeAfter := false
	if pid <= 0 || pid == os.Getpid() {
		h, _, _ = procGetCurrentProcess.Call()
	} else {
		h, _, _ = procOpenProcess.Call(0x0400|0x0010, 0, uintptr(pid))
		closeAfter = true
	}
	if h == 0 {
		return 0
	}
	if closeAfter {
		defer procCloseHandle.Call(h)
	}
	var pmc processMemoryCounters
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procGetProcMemInfo.Call(h, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb))
	if r1 == 0 {
		return 0
	}
	return float64(pmc.workingSetSize) / (1024 * 1024)
}

func IsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	var code uint32
	r1, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	return r1 != 0 && code == stillActive
}

func StopPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(0x0001, 0, uintptr(pid)) // PROCESS_TERMINATE
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	r1, _, _ := procTerminateProcess.Call(h, 0)
	return r1 != 0
}

func StartupLinkPath() string {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		home, _ := os.UserHomeDir()
		appdata = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appdata, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "KirillDesk.lnk")
}

func IsAutostartEnabled() bool {
	st, err := os.Stat(StartupLinkPath())
	return err == nil && !st.IsDir()
}

func CreateShortcut(linkPath, targetPath, args, workDir, desc, iconPath string) error {
	_ = os.MkdirAll(filepath.Dir(linkPath), 0o755)
	esc := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	iconLine := ""
	if iconPath != "" {
		if _, err := os.Stat(iconPath); err == nil {
			iconLine = fmt.Sprintf("$sc.IconLocation = '%s,0'; ", esc(iconPath))
		}
	}
	ps := fmt.Sprintf(
		"$ws = New-Object -ComObject WScript.Shell; $sc = $ws.CreateShortcut('%s'); $sc.TargetPath = '%s'; $sc.Arguments = '%s'; $sc.WorkingDirectory = '%s'; $sc.Description = '%s'; %s$sc.Save()",
		esc(linkPath), esc(targetPath), esc(args), esc(workDir), esc(desc), iconLine,
	)
	cmd := exec.Command("powershell", "-NoProfile", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func InstallAutostart(exePath, baseDir, iconPath string) (string, error) {
	link := StartupLinkPath()
	err := CreateShortcut(link, exePath, "--no-browser", baseDir, "KirillDesk — локальный Wi-Fi хаб (Телефон <-> ПК)", iconPath)
	return link, err
}

func UninstallAutostart() bool {
	link := StartupLinkPath()
	if _, err := os.Stat(link); err != nil {
		return false
	}
	_ = os.Remove(link)
	return true
}

func MessageBoxInfo(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x40) // MB_ICONINFORMATION
}

func MessageBoxYesNo(title, text string) bool {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r1, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x24) // MB_YESNO | MB_ICONQUESTION
	return r1 == 6                                                                                    // IDYES
}

func DesktopDir() string {
	cmd := exec.Command("powershell", "-NoProfile", "-Command", "[Environment]::GetFolderPath('Desktop')")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Desktop")
}

func StartMenuDir() string {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		home, _ := os.UserHomeDir()
		appdata = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appdata, "Microsoft", "Windows", "Start Menu", "Programs", "KirillDesk")
}

func DefaultInstallDir() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		home, _ := os.UserHomeDir()
		local = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(local, "KirillDesk")
}

func SpawnDetached(exePath string, args []string, workDir string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	return cmd.Start()
}


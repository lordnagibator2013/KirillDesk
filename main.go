package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"kirilldesk/assets"
	"kirilldesk/internal/config"
	"kirilldesk/internal/server"
	"kirilldesk/internal/syswin"
)

func pidFilePath(cfg *config.Config) string {
	return filepath.Join(cfg.ResolvedData(), "kirilldesk.pid")
}

func readRunningPID(cfg *config.Config) int {
	p := pidFilePath(cfg)
	raw, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	if syswin.IsPIDAlive(pid) {
		return pid
	}
	_ = os.Remove(p)
	return 0
}

func main() {
	// Экономичный профиль для локального Wi-Fi хаба: 2 потока вместо всех ядер CPU и мягкий лимит кучи
	runtime.GOMAXPROCS(2)
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(8 << 20)

	exePath, _ := os.Executable()
	baseDir := filepath.Dir(exePath)
	// Если запущено через `go run .` из временной папки — используем текущую рабочую директорию
	if strings.Contains(strings.ToLower(baseDir), `\temp\`) || strings.Contains(strings.ToLower(baseDir), `go-build`) {
		if wd, err := os.Getwd(); err == nil {
			baseDir = wd
		}
	}

	portFlag := flag.Int("port", 0, "Порт сервера (по умолчанию 8787)")
	dirFlag := flag.String("dir", "", "Папка для приёма файлов")
	noBrowser := flag.Bool("no-browser", false, "Не открывать браузер автоматически")
	noAuth := flag.Bool("no-auth", false, "Отключить код доступа")
	quiet := flag.Bool("quiet", false, "Тихий режим (совместимость флагов)")
	stopFlag := flag.Bool("stop", false, "Остановить работающий KirillDesk")
	statusFlag := flag.Bool("status", false, "Показать статус и потребление памяти")
	installFlag := flag.Bool("install", false, "Установить KirillDesk в %LOCALAPPDATA%\\KirillDesk с ярлыками")
	uninstallFlag := flag.Bool("uninstall", false, "Удалить KirillDesk и его ярлыки")
	installDirFlag := flag.String("install-dir", "", "Папка установки для --install")
	installAuto := flag.Bool("install-autostart", false, "Добавить KirillDesk в автозапуск Windows")
	uninstallAuto := flag.Bool("uninstall-autostart", false, "Убрать KirillDesk из автозапуска Windows")
	flag.Parse()
	_ = quiet

	if *installFlag {
		targetDir := *installDirFlag
		if targetDir == "" {
			targetDir = syswin.DefaultInstallDir()
		}
		if err := runNativeInstall(exePath, targetDir); err != nil {
			syswin.MessageBoxInfo("Ошибка установки KirillDesk", err.Error())
			os.Exit(1)
		}
		return
	}

	if *uninstallFlag {
		runNativeUninstall(baseDir)
		return
	}

	cfg, cfgPath := config.Load(baseDir)
	changed := false
	if *portFlag > 0 {
		cfg.Port = *portFlag
		changed = true
	}
	if *dirFlag != "" {
		if abs, err := filepath.Abs(*dirFlag); err == nil {
			cfg.InboxDir = abs
			changed = true
		}
	}
	if *noAuth {
		cfg.AuthEnabled = false
		changed = true
	}
	if changed {
		_ = config.Save(cfg, cfgPath)
	}

	localURL := fmt.Sprintf("http://127.0.0.1:%d/", cfg.Port)
	iconPath := filepath.Join(baseDir, "assets", "icon.ico")

	if *uninstallAuto {
		if syswin.UninstallAutostart() {
			fmt.Println("Автозапуск удалён.")
		} else {
			fmt.Println("Автозапуск не был включён.")
		}
		return
	}

	if *installAuto {
		link, err := syswin.InstallAutostart(exePath, baseDir, iconPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка настройки автозапуска: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Автозапуск включён: %s\n", link)
		return
	}

	if *stopFlag {
		pid := readRunningPID(cfg)
		if pid > 0 && syswin.StopPID(pid) {
			_ = os.Remove(pidFilePath(cfg))
			fmt.Println("KirillDesk остановлен.")
		} else {
			fmt.Println("KirillDesk не запущен.")
		}
		return
	}

	if *statusFlag {
		pid := readRunningPID(cfg)
		ip := config.GetLANIPs()[0]
		fmt.Printf("KirillDesk v%s (Go native)\n", config.Version)
		if pid > 0 {
			fmt.Printf("  Статус:     работает (PID %d)\n", pid)
			fmt.Printf("  ОЗУ (RAM):  %.2f МБ\n", syswin.WorkingSetMB(pid))
		} else {
			fmt.Println("  Статус:     не запущен")
		}
		auto := "выключен"
		if syswin.IsAutostartEnabled() {
			auto = "включён"
		}
		fmt.Printf("  Автозапуск: %s\n", auto)
		fmt.Printf("  ПК:         %s\n", localURL)
		fmt.Printf("  Телефон:    http://%s:%d/\n", ip, cfg.Port)
		return
	}

	// Защита от двойного запуска: если сервер уже работает, просто открываем браузер
	if existing := readRunningPID(cfg); existing > 0 {
		if !*noBrowser {
			_ = syswin.OpenPath(localURL)
		}
		return
	}

	srv := server.New(cfg, cfgPath, exePath)
	pidPath := pidFilePath(cfg)
	_ = os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o644)
	defer func() {
		if raw, err := os.ReadFile(pidPath); err == nil && strings.TrimSpace(string(raw)) == strconv.Itoa(os.Getpid()) {
			_ = os.Remove(pidPath)
		}
	}()

	// Корректный выход по Ctrl+C / SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		srv.RequestShutdown()
	}()

	if !*noBrowser {
		go func() {
			time.Sleep(180 * time.Millisecond)
			_ = syswin.OpenPath(localURL)
		}()
	}

	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка запуска KirillDesk: %v\n", err)
		os.Exit(1)
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func runNativeInstall(srcExe, targetDir string) error {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Join(targetDir, "inbox"), 0o755)
	_ = os.MkdirAll(filepath.Join(targetDir, "data"), 0o755)
	_ = os.MkdirAll(filepath.Join(targetDir, "assets"), 0o755)

	// Останавливаем старый экземпляр в целевой папке, если запущен
	dstCfg, _ := config.Load(targetDir)
	if pid := readRunningPID(dstCfg); pid > 0 {
		syswin.StopPID(pid)
		time.Sleep(250 * time.Millisecond)
		_ = os.Remove(pidFilePath(dstCfg))
	}

	dstExe := filepath.Join(targetDir, "KirillDesk.exe")
	absSrc, _ := filepath.Abs(srcExe)
	absDst, _ := filepath.Abs(dstExe)
	if !strings.EqualFold(absSrc, absDst) {
		if err := copyFile(absSrc, absDst); err != nil {
			return fmt.Errorf("не удалось скопировать KirillDesk.exe: %w", err)
		}
	}

	iconPath := filepath.Join(targetDir, "assets", "icon.ico")
	_ = os.WriteFile(iconPath, assets.IconICO, 0o644)

	// Ярлык автозагрузки
	if _, err := syswin.InstallAutostart(dstExe, targetDir, iconPath); err != nil {
		return err
	}
	// Ярлык на рабочем столе
	_ = syswin.CreateShortcut(
		filepath.Join(syswin.DesktopDir(), "KirillDesk.lnk"),
		dstExe, "", targetDir,
		"Запустить локальный хост KirillDesk и открыть панель",
		iconPath,
	)
	// Ярлыки в меню «Пуск»
	smDir := syswin.StartMenuDir()
	_ = syswin.CreateShortcut(
		filepath.Join(smDir, "KirillDesk.lnk"),
		dstExe, "", targetDir,
		"Открыть панель KirillDesk",
		iconPath,
	)
	_ = syswin.CreateShortcut(
		filepath.Join(smDir, "Удалить KirillDesk.lnk"),
		dstExe, "--uninstall", targetDir,
		"Удалить KirillDesk",
		iconPath,
	)

	_ = syswin.SpawnDetached(dstExe, []string{"--no-browser"}, targetDir)
	time.Sleep(250 * time.Millisecond)
	_ = syswin.OpenPath(fmt.Sprintf("http://127.0.0.1:%d/", dstCfg.Port))
	syswin.MessageBoxInfo("KirillDesk установлен", "Готово!\n\nПапка: "+targetDir+"\nЯрлык добавлен на рабочий стол, в меню «Пуск» и автозагрузку.")
	return nil
}

func runNativeUninstall(appDir string) {
	if !syswin.MessageBoxYesNo("Удаление KirillDesk", "Удалить KirillDesk и его ярлыки?\n\nПапка: "+appDir) {
		return
	}
	keepInbox := syswin.MessageBoxYesNo("Сохранить файлы?", "Сохранить папку inbox с переданными файлами?\n\nДа — оставить inbox, Нет — удалить всё.")

	cfg, _ := config.Load(appDir)
	if pid := readRunningPID(cfg); pid > 0 && pid != os.Getpid() {
		syswin.StopPID(pid)
		time.Sleep(200 * time.Millisecond)
	}

	syswin.UninstallAutostart()
	_ = os.Remove(filepath.Join(syswin.DesktopDir(), "KirillDesk.lnk"))
	_ = os.RemoveAll(syswin.StartMenuDir())

	_ = os.RemoveAll(filepath.Join(appDir, "data"))
	_ = os.RemoveAll(filepath.Join(appDir, "assets"))
	_ = os.Remove(filepath.Join(appDir, "config.json"))
	if !keepInbox {
		_ = os.RemoveAll(filepath.Join(appDir, "inbox"))
	}
	syswin.MessageBoxInfo("Удалено", "Ярлыки и данные KirillDesk удалены.\nПри необходимости можешь удалить саму папку: "+appDir)
}

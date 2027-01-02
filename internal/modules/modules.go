package modules

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"kirilldesk/internal/syswin"
)

type Action struct {
	ID            string
	Label         string
	Description   string
	LocalhostOnly bool
	Handler       func(payload map[string]any) (map[string]any, error)
}

type DeskModule struct {
	ID          string
	Name        string
	Description string
	Actions     []Action
}

type Registry struct {
	order   []string
	modules map[string]*DeskModule
}

func NewRegistry() *Registry {
	return &Registry{modules: map[string]*DeskModule{}}
}

func (r *Registry) Register(m *DeskModule) {
	if _, exists := r.modules[m.ID]; !exists {
		r.order = append(r.order, m.ID)
	}
	r.modules[m.ID] = m
}

func (r *Registry) Describe(isLocalhost bool) []map[string]any {
	out := make([]map[string]any, 0, len(r.order))
	for _, id := range r.order {
		m := r.modules[id]
		var acts []map[string]any
		for _, a := range m.Actions {
			if !isLocalhost && a.LocalhostOnly {
				continue
			}
			acts = append(acts, map[string]any{
				"id":             a.ID,
				"label":          a.Label,
				"description":    a.Description,
				"localhost_only": a.LocalhostOnly,
			})
		}
		if len(acts) > 0 {
			out = append(out, map[string]any{
				"id":          m.ID,
				"name":        m.Name,
				"description": m.Description,
				"actions":     acts,
			})
		}
	}
	return out
}

func (r *Registry) RunAction(moduleID, actionID string, payload map[string]any, isLocalhost bool) (int, map[string]any) {
	m, ok := r.modules[moduleID]
	if !ok {
		return 404, map[string]any{"error": fmt.Sprintf("Модуль '%s' не найден", moduleID)}
	}
	for _, a := range m.Actions {
		if a.ID == actionID {
			if a.LocalhostOnly && !isLocalhost {
				return 403, map[string]any{"error": "Это действие доступно только с самого ПК"}
			}
			res, err := a.Handler(payload)
			if err != nil {
				return 500, map[string]any{"error": err.Error()}
			}
			return 200, res
		}
	}
	return 404, map[string]any{"error": fmt.Sprintf("Действие '%s' не найдено", actionID)}
}

func RegisterBuiltins(reg *Registry, inboxDir, exePath, baseDir string, onShutdown func()) {
	iconPath := filepath.Join(baseDir, "assets", "icon.ico")

	actions := []Action{
		{
			ID:          "disk_info",
			Label:       "Место на диске",
			Description: "Проверить свободное место в папке приёма",
			Handler: func(_ map[string]any) (map[string]any, error) {
				freeB, totalB, err := syswin.DiskUsage(inboxDir)
				if err != nil {
					return nil, err
				}
				const gb = 1024 * 1024 * 1024
				return map[string]any{
					"message":     fmt.Sprintf("Свободно %.1f ГБ из %.1f ГБ", float64(freeB)/gb, float64(totalB)/gb),
					"free_bytes":  freeB,
					"total_bytes": totalB,
					"inbox_path":  inboxDir,
				}, nil
			},
		},
		{
			ID:            "open_inbox",
			Label:         "Открыть папку inbox",
			Description:   "Открыть папку с файлами в Проводнике Windows",
			LocalhostOnly: true,
			Handler: func(_ map[string]any) (map[string]any, error) {
				if err := syswin.OpenPath(inboxDir); err != nil {
					return nil, err
				}
				return map[string]any{"message": "Папка открыта: " + inboxDir}, nil
			},
		},
		{
			ID:          "pc_clipboard_set",
			Label:       "Скопировать на ПК",
			Description: "Скопировать текст сразу в буфер обмена Windows (Ctrl+V)",
			Handler: func(payload map[string]any) (map[string]any, error) {
				text := strings.TrimSpace(fmt.Sprint(payload["text"]))
				if text == "" || text == "<nil>" {
					return map[string]any{"message": "Пустой текст — нечего копировать"}, nil
				}
				if err := syswin.SetClipboardText(text); err != nil {
					return nil, err
				}
				return map[string]any{"message": "Скопировано на ПК"}, nil
			},
		},
		{
			ID:          "pc_clipboard_get",
			Label:       "Вставить с ПК",
			Description: "Вставить текущий текст из буфера обмена Windows",
			Handler: func(_ map[string]any) (map[string]any, error) {
				text, err := syswin.GetClipboardText()
				if err != nil {
					return nil, err
				}
				text = strings.TrimSpace(text)
				msg := "Буфер ПК прочитан"
				if text == "" {
					msg = "Буфер ПК пуст"
				}
				return map[string]any{"text": text, "message": msg}, nil
			},
		},
		{
			ID:            "ram_info",
			Label:         "Потребление ОЗУ (RAM)",
			Description:   "Показать реальный расход памяти нативного KirillDesk",
			LocalhostOnly: true,
			Handler: func(_ map[string]any) (map[string]any, error) {
				mb := syswin.WorkingSetMB(0)
				return map[string]any{
					"message": fmt.Sprintf("KirillDesk (Go native): %.2f МБ ОЗУ", mb),
					"ram_mb":  mb,
				}, nil
			},
		},
		{
			ID:            "toggle_autostart",
			Label:         "Автозапуск с Windows (вкл/выкл)",
			Description:   "Переключить тихий автозапуск KirillDesk.exe при старте Windows",
			LocalhostOnly: true,
			Handler: func(_ map[string]any) (map[string]any, error) {
				if syswin.IsAutostartEnabled() {
					syswin.UninstallAutostart()
					return map[string]any{"enabled": false, "message": "Автозапуск с Windows отключён"}, nil
				}
				link, err := syswin.InstallAutostart(exePath, baseDir, iconPath)
				if err != nil {
					return nil, err
				}
				return map[string]any{"enabled": true, "message": "Автозапуск включён (" + filepath.Base(link) + ")"}, nil
			},
		},
	}

	if onShutdown != nil {
		actions = append(actions, Action{
			ID:            "stop_server",
			Label:         "Остановить сервер",
			Description:   "Выключить локальный хост KirillDesk",
			LocalhostOnly: true,
			Handler: func(_ map[string]any) (map[string]any, error) {
				go func() {
					time.Sleep(200 * time.Millisecond)
					onShutdown()
				}()
				return map[string]any{"message": "KirillDesk останавливается…"}, nil
			},
		})
	}

	reg.Register(&DeskModule{
		ID:          "pc_tools",
		Name:        "Инструменты ПК",
		Description: "Папка, диск, буфер Windows, память и автозапуск",
		Actions:     actions,
	})
}

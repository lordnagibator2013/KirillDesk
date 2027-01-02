package config

import (
	"crypto/rand"
	"encoding/json"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const Version = "2.0.0"

type Config struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	InboxDir    string `json:"inbox_dir"`
	DataDir     string `json:"data_dir"`
	AuthEnabled bool   `json:"auth_enabled"`
	Token       string `json:"token"`
	DeviceName  string `json:"device_name"`
	MaxNotes    int    `json:"max_notes"`

	BaseDir string `json:"-"`
}

func Default(baseDir string) *Config {
	hostName, err := os.Hostname()
	if err != nil || hostName == "" {
		hostName = "ПК"
	}
	return &Config{
		Host:        "0.0.0.0",
		Port:        8787,
		InboxDir:    "inbox",
		DataDir:     "data",
		AuthEnabled: true,
		Token:       GenerateToken(6),
		DeviceName:  hostName,
		MaxNotes:    200,
		BaseDir:     baseDir,
	}
}

func GenerateToken(length int) string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	out := make([]byte, length)
	max := big.NewInt(int64(len(alphabet)))
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = alphabet[i%len(alphabet)]
			continue
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out)
}

func (c *Config) ResolvedInbox() string {
	if filepath.IsAbs(c.InboxDir) {
		return c.InboxDir
	}
	return filepath.Join(c.BaseDir, c.InboxDir)
}

func (c *Config) ResolvedData() string {
	if filepath.IsAbs(c.DataDir) {
		return c.DataDir
	}
	return filepath.Join(c.BaseDir, c.DataDir)
}

func Load(baseDir string) (*Config, string) {
	cfgPath := filepath.Join(baseDir, "config.json")
	cfg := Default(baseDir)
	changed := false

	if raw, err := os.ReadFile(cfgPath); err == nil {
		var disk Config
		if err := json.Unmarshal(raw, &disk); err == nil {
			if disk.Host != "" {
				cfg.Host = disk.Host
			}
			if disk.Port > 0 {
				cfg.Port = disk.Port
			}
			if disk.InboxDir != "" {
				cfg.InboxDir = disk.InboxDir
			}
			if disk.DataDir != "" {
				cfg.DataDir = disk.DataDir
			}
			cfg.AuthEnabled = disk.AuthEnabled
			if disk.Token != "" {
				cfg.Token = disk.Token
			} else {
				changed = true
			}
			if disk.DeviceName != "" {
				cfg.DeviceName = disk.DeviceName
			} else {
				changed = true
			}
			if disk.MaxNotes > 0 {
				cfg.MaxNotes = disk.MaxNotes
			}
		}
	} else {
		changed = true
	}

	_ = os.MkdirAll(cfg.ResolvedInbox(), 0o755)
	_ = os.MkdirAll(cfg.ResolvedData(), 0o755)

	if changed {
		_ = Save(cfg, cfgPath)
	}
	return cfg, cfgPath
}

func Save(cfg *Config, path string) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// GetLANIPs возвращает список локальных IPv4-адресов с приоритетом активного Wi-Fi/LAN.
func GetLANIPs() []string {
	var ips []string
	seen := map[string]bool{}
	add := func(ip string) {
		if ip == "" || strings.HasPrefix(ip, "127.") || strings.HasPrefix(ip, "169.254.") || seen[ip] {
			return
		}
		seen[ip] = true
		ips = append(ips, ip)
	}

	// 1. Основной исходящий интерфейс
	if conn, err := net.Dial("udp4", "8.8.8.8:80"); err == nil {
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil {
			add(addr.IP.String())
		}
		_ = conn.Close()
	}

	// 2. Остальные активные сетевые интерфейсы
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip4 := ip.To4(); ip4 != nil {
					add(ip4.String())
				}
			}
		}
	}

	if len(ips) == 0 {
		return []string{"127.0.0.1"}
	}

	order := make(map[string]int, len(ips))
	for i, ip := range ips {
		order[ip] = i
	}
	rank := func(ip string) int {
		if order[ip] == 0 {
			return 0
		}
		if strings.HasPrefix(ip, "192.168.") {
			return 1
		}
		if strings.HasPrefix(ip, "10.") {
			return 2
		}
		if strings.HasPrefix(ip, "172.") {
			return 3
		}
		return 4
	}
	sort.SliceStable(ips, func(i, j int) bool {
		ri, rj := rank(ips[i]), rank(ips[j])
		if ri != rj {
			return ri < rj
		}
		return order[ips[i]] < order[ips[j]]
	})
	return ips
}

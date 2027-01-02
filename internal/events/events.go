package events

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

type ClientInfo struct {
	ID          string  `json:"id"`
	IP          string  `json:"ip"`
	Device      string  `json:"device"`
	Browser     string  `json:"browser"`
	IsLocalhost bool    `json:"is_localhost"`
	ConnectedAt float64 `json:"connected_at"`
}

type ClientConn struct {
	Info ClientInfo
	Ch   chan string
	Done chan struct{}
	once sync.Once
}

func (c *ClientConn) Close() {
	c.once.Do(func() { close(c.Done) })
}

type Bus struct {
	mu      sync.Mutex
	clients map[string]*ClientConn
}

func NewBus() *Bus {
	return &Bus{clients: map[string]*ClientConn{}}
}

func (b *Bus) Subscribe(clientID, ip, device, browser string, isLocalhost bool) *ClientConn {
	conn := &ClientConn{
		Info: ClientInfo{
			ID:          clientID,
			IP:          ip,
			Device:      device,
			Browser:     browser,
			IsLocalhost: isLocalhost,
			ConnectedAt: float64(time.Now().UnixNano()) / 1e9,
		},
		Ch:   make(chan string, 32),
		Done: make(chan struct{}),
	}

	b.mu.Lock()
	old := b.clients[clientID]
	b.clients[clientID] = conn
	b.mu.Unlock()

	if old != nil {
		old.Close()
	}
	return conn
}

func (b *Bus) Unsubscribe(conn *ClientConn) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.clients[conn.Info.ID] == conn {
		delete(b.clients, conn.Info.ID)
		return true
	}
	return false
}

func (b *Bus) Count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

func (b *Bus) ListClients() []ClientInfo {
	b.mu.Lock()
	out := make([]ClientInfo, 0, len(b.clients))
	for _, c := range b.clients {
		out = append(out, c.Info)
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsLocalhost != out[j].IsLocalhost {
			return out[i].IsLocalhost
		}
		return out[i].ConnectedAt < out[j].ConnectedAt
	})
	return out
}

func (b *Bus) Publish(eventType string, payload any) {
	raw, _ := json.Marshal(payload)
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, string(raw))

	b.mu.Lock()
	for id, c := range b.clients {
		select {
		case c.Ch <- msg:
		default:
			c.Close()
			delete(b.clients, id)
		}
	}
	b.mu.Unlock()
}

func (b *Bus) BroadcastClients() {
	list := b.ListClients()
	b.Publish("clients", map[string]any{
		"count":   len(list),
		"clients": list,
	})
}

func (b *Bus) KickRemoteClients() int {
	kickedMsg := "event: kicked\ndata: {\"reason\":\"Доступ сброшен с ПК\"}\n\n"
	var kicked []*ClientConn

	b.mu.Lock()
	for id, c := range b.clients {
		if !c.Info.IsLocalhost {
			kicked = append(kicked, c)
			delete(b.clients, id)
		}
	}
	b.mu.Unlock()

	for _, c := range kicked {
		select {
		case c.Ch <- kickedMsg:
		default:
		}
		c.Close()
	}
	b.BroadcastClients()
	return len(kicked)
}

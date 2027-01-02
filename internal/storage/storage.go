package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	reservedWin    = map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
	extMime = map[string]string{
		".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
		".webp": "image/webp", ".bmp": "image/bmp", ".svg": "image/svg+xml", ".ico": "image/x-icon", ".heic": "image/heic", ".avif": "image/avif",
		".mp4": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm", ".mkv": "video/x-matroska", ".avi": "video/x-msvideo",
		".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4", ".flac": "audio/flac",
		".pdf": "application/pdf",
		".txt": "text/plain; charset=utf-8", ".md": "text/markdown; charset=utf-8", ".json": "application/json; charset=utf-8",
		".csv": "text/csv; charset=utf-8", ".log": "text/plain; charset=utf-8", ".html": "text/html; charset=utf-8",
		".css": "text/css; charset=utf-8", ".js": "application/javascript; charset=utf-8", ".py": "text/plain; charset=utf-8", ".go": "text/plain; charset=utf-8",
		".zip": "application/zip", ".rar": "application/vnd.rar", ".7z": "application/x-7z-compressed", ".tar": "application/x-tar", ".gz": "application/gzip",
	}
)

type FileEntry struct {
	Name   string  `json:"name"`
	Size   int64   `json:"size"`
	MTime  float64 `json:"mtime"`
	Kind   string  `json:"kind"`
	Mime   string  `json:"mime"`
	Sender string  `json:"sender"`
}

type FileMeta struct {
	Sender     string  `json:"sender"`
	UploadedAt float64 `json:"uploaded_at"`
}

type Note struct {
	ID        string  `json:"id"`
	Text      string  `json:"text"`
	Sender    string  `json:"sender"`
	CreatedAt float64 `json:"created_at"`
	Pinned    bool    `json:"pinned"`
}

func SanitizeFilename(name string) string {
	norm := strings.ReplaceAll(name, "\\", "/")
	parts := strings.Split(norm, "/")
	base := strings.TrimSpace(parts[len(parts)-1])

	var b strings.Builder
	b.Grow(len(base))
	prevIllegal := false
	for _, r := range base {
		illegal := r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r)
		if illegal {
			if !prevIllegal {
				b.WriteByte('_')
				prevIllegal = true
			}
		} else {
			b.WriteRune(r)
			prevIllegal = false
		}
	}
	clean := strings.Trim(b.String(), " .")
	if clean == "" {
		clean = fmt.Sprintf("file_%d", time.Now().Unix())
	}
	ext := filepath.Ext(clean)
	stem := strings.TrimSuffix(clean, ext)
	if reservedWin[strings.ToUpper(stem)] {
		stem = "_" + stem
	}
	runes := []rune(stem)
	if len(runes) > 140 {
		stem = string(runes[:140])
	}
	return stem + ext
}

func GuessKind(filename string) (kind string, mime string) {
	ext := strings.ToLower(filepath.Ext(filename))
	mime = extMime[ext]
	if mime == "" {
		mime = "application/octet-stream"
	}
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "image", mime
	case strings.HasPrefix(mime, "video/"):
		return "video", mime
	case strings.HasPrefix(mime, "audio/"):
		return "audio", mime
	case mime == "application/pdf":
		return "pdf", mime
	case ext == ".zip" || ext == ".rar" || ext == ".7z" || ext == ".tar" || ext == ".gz":
		return "archive", mime
	case strings.HasPrefix(mime, "text/") || ext == ".json" || ext == ".ts":
		return "text", mime
	default:
		return "file", mime
	}
}

type Store struct {
	InboxDir  string
	DataDir   string
	MaxNotes  int
	mu        sync.Mutex
	metaPath  string
	notesPath string
	meta      map[string]FileMeta
	notes     []Note
}

func New(inboxDir, dataDir string, maxNotes int) *Store {
	_ = os.MkdirAll(inboxDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	if maxNotes <= 0 {
		maxNotes = 200
	}
	s := &Store{
		InboxDir:  inboxDir,
		DataDir:   dataDir,
		MaxNotes:  maxNotes,
		metaPath:  filepath.Join(dataDir, "files_meta.json"),
		notesPath: filepath.Join(dataDir, "notes.json"),
		meta:      map[string]FileMeta{},
		notes:     []Note{},
	}
	if raw, err := os.ReadFile(s.metaPath); err == nil {
		_ = json.Unmarshal(raw, &s.meta)
	}
	if raw, err := os.ReadFile(s.notesPath); err == nil {
		_ = json.Unmarshal(raw, &s.notes)
	}
	return s
}

func (s *Store) saveMetaLocked() {
	if raw, err := json.MarshalIndent(s.meta, "", "  "); err == nil {
		_ = os.WriteFile(s.metaPath, raw, 0o644)
	}
}

func (s *Store) saveNotesLocked() {
	if raw, err := json.MarshalIndent(s.notes, "", "  "); err == nil {
		_ = os.WriteFile(s.notesPath, raw, 0o644)
	}
}

func (s *Store) ReserveUploadPath(rawFilename string) (filename, partPath, finalPath string, err error) {
	safe := SanitizeFilename(rawFilename)
	ext := filepath.Ext(safe)
	stem := strings.TrimSuffix(safe, ext)

	s.mu.Lock()
	defer s.mu.Unlock()

	cand := safe
	for counter := 2; ; counter++ {
		fp := filepath.Join(s.InboxDir, cand)
		pp := filepath.Join(s.InboxDir, "."+cand+".part")
		_, err1 := os.Stat(fp)
		_, err2 := os.Stat(pp)
		if os.IsNotExist(err1) && os.IsNotExist(err2) {
			f, err := os.Create(pp)
			if err != nil {
				return "", "", "", err
			}
			_ = f.Close()
			return cand, pp, fp, nil
		}
		cand = fmt.Sprintf("%s (%d)%s", stem, counter, ext)
	}
}

func (s *Store) FinalizeUpload(filename, partPath, finalPath, sender string) (FileEntry, error) {
	if err := os.Rename(partPath, finalPath); err != nil {
		return FileEntry{}, err
	}
	st, err := os.Stat(finalPath)
	if err != nil {
		return FileEntry{}, err
	}
	if sender == "" {
		sender = "Устройство"
	}
	kind, mime := GuessKind(filename)
	entry := FileEntry{
		Name:   filename,
		Size:   st.Size(),
		MTime:  float64(st.ModTime().UnixNano()) / 1e9,
		Kind:   kind,
		Mime:   mime,
		Sender: sender,
	}
	s.mu.Lock()
	s.meta[filename] = FileMeta{Sender: sender, UploadedAt: float64(time.Now().UnixNano()) / 1e9}
	s.saveMetaLocked()
	s.mu.Unlock()
	return entry, nil
}

func (s *Store) ResolveExistingFile(filename string) (string, bool) {
	if filename == "" || strings.ContainsAny(filename, `/\`) || strings.HasPrefix(filename, ".") {
		return "", false
	}
	absInbox, err := filepath.Abs(s.InboxDir)
	if err != nil {
		return "", false
	}
	target, err := filepath.Abs(filepath.Join(absInbox, filename))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(absInbox, target)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", false
	}
	st, err := os.Stat(target)
	if err != nil || st.IsDir() {
		return "", false
	}
	return target, true
}

func (s *Store) ListFiles() []FileEntry {
	entries, err := os.ReadDir(s.InboxDir)
	if err != nil {
		return []FileEntry{}
	}
	s.mu.Lock()
	metaCopy := make(map[string]FileMeta, len(s.meta))
	for k, v := range s.meta {
		metaCopy[k] = v
	}
	s.mu.Unlock()

	items := make([]FileEntry, 0, len(entries))
	for _, de := range entries {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		kind, mime := GuessKind(de.Name())
		sender := "Папка ПК"
		if m, ok := metaCopy[de.Name()]; ok && m.Sender != "" {
			sender = m.Sender
		}
		items = append(items, FileEntry{
			Name:   de.Name(),
			Size:   info.Size(),
			MTime:  float64(info.ModTime().UnixNano()) / 1e9,
			Kind:   kind,
			Mime:   mime,
			Sender: sender,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].MTime > items[j].MTime })
	return items
}

func (s *Store) DeleteFile(filename string) bool {
	target, ok := s.ResolveExistingFile(filename)
	if !ok {
		return false
	}
	_ = os.Remove(target)
	s.mu.Lock()
	if _, exists := s.meta[filename]; exists {
		delete(s.meta, filename)
		s.saveMetaLocked()
	}
	s.mu.Unlock()
	return true
}

// --- Notes ---
func (s *Store) ListNotes() []Note {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Note, len(s.notes))
	copy(out, s.notes)
	return out
}

func (s *Store) AddNote(text, sender string) Note {
	var idBytes [6]byte
	_, _ = rand.Read(idBytes[:])
	if sender == "" {
		sender = "Устройство"
	}
	note := Note{
		ID:        hex.EncodeToString(idBytes[:]),
		Text:      strings.TrimSpace(text),
		Sender:    sender,
		CreatedAt: float64(time.Now().UnixNano()) / 1e9,
		Pinned:    false,
	}
	s.mu.Lock()
	s.notes = append([]Note{note}, s.notes...)
	s.sortNotesLocked()
	if len(s.notes) > s.MaxNotes {
		s.notes = s.notes[:s.MaxNotes]
	}
	s.saveNotesLocked()
	s.mu.Unlock()
	return note
}

func (s *Store) sortNotesLocked() {
	sort.SliceStable(s.notes, func(i, j int) bool {
		if s.notes[i].Pinned != s.notes[j].Pinned {
			return s.notes[i].Pinned
		}
		return s.notes[i].CreatedAt > s.notes[j].CreatedAt
	})
}

func (s *Store) TogglePinNote(id string) (Note, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.notes {
		if s.notes[i].ID == id {
			s.notes[i].Pinned = !s.notes[i].Pinned
			updated := s.notes[i]
			s.sortNotesLocked()
			s.saveNotesLocked()
			return updated, true
		}
	}
	return Note{}, false
}

func (s *Store) DeleteNote(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.notes {
		if s.notes[i].ID == id {
			s.notes = append(s.notes[:i], s.notes[i+1:]...)
			s.saveNotesLocked()
			return true
		}
	}
	return false
}

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// ---------- 持久化记录 ----------

type SessionRecord struct {
	CID          string         `json:"cid"`
	FirstSeen    float64        `json:"first_seen"`
	LastSeen     float64        `json:"last_seen"`
	LastSeq      string         `json:"last_seq,omitempty"`
	Beacons      int            `json:"beacons"`
	Host         map[string]any `json:"host,omitempty"`
	RegisteredAt float64        `json:"registered_at,omitempty"`
}

type TaskRecord struct {
	ID           string  `json:"id"`
	Cmd          string  `json:"cmd"`
	Status       string  `json:"status"` // queued / delivered / done
	CreatedAt    float64 `json:"created_at,omitempty"`
	DeliveredAt  float64 `json:"delivered_at,omitempty"`
	DeliveredSeq string  `json:"delivered_seq,omitempty"`
	DoneAt       float64 `json:"done_at,omitempty"`
	Rid          string  `json:"rid,omitempty"`
	RequeuedAt   float64 `json:"requeued_at,omitempty"`
	Requeues     int     `json:"requeues,omitempty"`
}

type UploadRecord struct {
	CID          string            `json:"cid"`
	Tid          string            `json:"tid,omitempty"`
	Total        int               `json:"total"`
	Chunks       map[string]string `json:"chunks"`
	Done         bool              `json:"done"`
	Enc          string            `json:"enc,omitempty"`
	AssembledLen int               `json:"assembled_len,omitempty"`
}

type ResultRecord struct {
	Ts      float64 `json:"ts"`
	CID     string  `json:"cid"`
	Rid     string  `json:"rid"`
	TaskID  string  `json:"task_id"`
	Seq     string  `json:"seq"`
	Len     int     `json:"len"`
	WireLen int     `json:"wire_len,omitempty"`
	Text    string  `json:"text"`
}

type BeaconRecord struct {
	Ts       float64 `json:"ts"`
	CID      string  `json:"cid"`
	Seq      string  `json:"seq"`
	Rid      string  `json:"rid"`
	Chunk    int     `json:"chunk"`
	Total    int     `json:"total"`
	DLen     int     `json:"d_len"`
	Tid      string  `json:"tid,omitempty"`
	Register bool    `json:"register"`
}

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func (s *Server) file(names ...string) string {
	return filepath.Join(append([]string{s.StateDir}, names...)...)
}

func (s *Server) ensureState() error {
	if err := os.MkdirAll(s.StateDir, 0o755); err != nil {
		return err
	}
	for name, def := range map[string]any{
		"tasks.json":    map[string][]TaskRecord{},
		"sessions.json": map[string]*SessionRecord{},
		"uploads.json":  map[string]*UploadRecord{},
	} {
		path := s.file(name)
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		b, _ := json.Marshal(def)
		if err := atomicWrite(path, b); err != nil {
			return err
		}
	}
	return nil
}

func atomicWrite(path string, data []byte) error {
	tmp := path + ".tmp" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Server) saveJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return atomicWrite(s.file(name), b)
}

func loadJSON[T any](path string, zero T) T {
	b, err := os.ReadFile(path)
	if err != nil {
		return zero
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return zero
	}
	return v
}

func (s *Server) loadSessions() map[string]*SessionRecord {
	return loadJSON(s.file("sessions.json"), map[string]*SessionRecord{})
}
func (s *Server) loadTasks() map[string][]TaskRecord {
	return loadJSON(s.file("tasks.json"), map[string][]TaskRecord{})
}
func (s *Server) loadUploads() map[string]*UploadRecord {
	return loadJSON(s.file("uploads.json"), map[string]*UploadRecord{})
}

func (s *Server) appendJSONL(name string, v any) {
	b, _ := json.Marshal(v)
	f, err := os.OpenFile(s.file(name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func readJSONL[T any](path string) []T {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err == nil {
			out = append(out, v)
		}
	}
	return out
}

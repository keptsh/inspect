// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

var (
	errNotFound = errors.New("not found")
	errExists   = errors.New("already exists")
	validName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
)

// Project groups reference images for one inspection task.
type Project struct {
	Name      string    `json:"name"`
	Threshold float64   `json:"threshold"`
	CreatedAt time.Time `json:"created_at"`
}

// ImageRecord is a stored, labelled reference image.
type ImageRecord struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"` // "normal" or "anomaly"
	Format    string    `json:"format"`
	Size      int       `json:"size"`
	CreatedAt time.Time `json:"created_at"`
	Features  Features  `json:"features"`
}

type state struct {
	Projects map[string]Project       `json:"projects"`
	Images   map[string][]ImageRecord `json:"images"`
}

// Store keeps metadata in inspect.json and image bytes under images/.
type Store struct {
	mu  sync.Mutex
	dir string
	s   state
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "images"), 0o755); err != nil {
		return nil, err
	}
	st := &Store{dir: dir, s: state{Projects: map[string]Project{}, Images: map[string][]ImageRecord{}}}
	b, err := os.ReadFile(st.file())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &st.s); err != nil {
		return nil, err
	}
	if st.s.Projects == nil {
		st.s.Projects = map[string]Project{}
	}
	if st.s.Images == nil {
		st.s.Images = map[string][]ImageRecord{}
	}
	return st, nil
}

func (st *Store) file() string { return filepath.Join(st.dir, "inspect.json") }

func (st *Store) imagePath(project, id string) string {
	return filepath.Join(st.dir, "images", project, id)
}

func (st *Store) save() error {
	b, err := json.Marshal(st.s)
	if err != nil {
		return err
	}
	tmp := st.file() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.file())
}

func (st *Store) CreateProject(p Project) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.s.Projects[p.Name]; ok {
		return errExists
	}
	st.s.Projects[p.Name] = p
	return st.save()
}

func (st *Store) Project(name string) (Project, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.s.Projects[name]
	return p, ok
}

func (st *Store) Projects() []Project {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Project, 0, len(st.s.Projects))
	for _, p := range st.s.Projects {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (st *Store) SetThreshold(name string, t float64) (Project, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.s.Projects[name]
	if !ok {
		return Project{}, errNotFound
	}
	p.Threshold = t
	st.s.Projects[name] = p
	return p, st.save()
}

func (st *Store) DeleteProject(name string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.s.Projects[name]; !ok {
		return errNotFound
	}
	delete(st.s.Projects, name)
	delete(st.s.Images, name)
	if err := st.save(); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(st.dir, "images", name))
}

func (st *Store) AddImage(project string, rec ImageRecord, data []byte) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.s.Projects[project]; !ok {
		return errNotFound
	}
	if err := os.MkdirAll(filepath.Join(st.dir, "images", project), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(st.imagePath(project, rec.ID), data, 0o600); err != nil {
		return err
	}
	st.s.Images[project] = append(st.s.Images[project], rec)
	return st.save()
}

func (st *Store) Images(project string) []ImageRecord {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]ImageRecord(nil), st.s.Images[project]...)
}

func (st *Store) ImageData(project, id string) ([]byte, error) {
	return os.ReadFile(st.imagePath(project, id))
}

func (st *Store) DeleteImage(project, id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	list := st.s.Images[project]
	for i, r := range list {
		if r.ID == id {
			st.s.Images[project] = append(list[:i:i], list[i+1:]...)
			if err := st.save(); err != nil {
				return err
			}
			_ = os.Remove(st.imagePath(project, id))
			return nil
		}
	}
	return errNotFound
}

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

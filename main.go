// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

// Command inspect is a self-hostable replacement for Amazon Lookout for
// Vision: upload known-good images per project, then check new images
// against them.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	serviceName      = "inspect"
	version          = "0.1.0"
	defaultThreshold = 0.10
	maxImageBytes    = 20 << 20
)

func main() {
	dataDir := envOr("KEPT_DATA", "./data")
	st, err := OpenStore(dataDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	srv := &Server{Store: st, APIKey: os.Getenv("KEPT_API_KEY")}
	if u := os.Getenv("KEPT_VISION_URL"); u != "" {
		srv.Vision = &Vision{
			URL:    u,
			Key:    os.Getenv("KEPT_VISION_KEY"),
			Model:  envOr("KEPT_VISION_MODEL", "gpt-4o-mini"),
			Client: &http.Client{Timeout: 60 * time.Second},
		}
	}
	addr := ":" + envOr("PORT", "8086")
	log.Printf("%s %s listening on %s (data %s, vision %v)", serviceName, version, addr, dataDir, srv.Vision != nil)
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(hs.ListenAndServe())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Server holds the HTTP handlers.
type Server struct {
	Store  *Store
	APIKey string
	Vision *Vision // nil when KEPT_VISION_URL is unset
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": serviceName, "version": version})
	})
	mux.HandleFunc("POST /projects", s.createProject)
	mux.HandleFunc("GET /projects", s.listProjects)
	mux.HandleFunc("GET /projects/{name}", s.getProject)
	mux.HandleFunc("PUT /projects/{name}", s.updateProject)
	mux.HandleFunc("DELETE /projects/{name}", s.deleteProject)
	mux.HandleFunc("POST /projects/{name}/images", s.uploadImage)
	mux.HandleFunc("GET /projects/{name}/images", s.listImages)
	mux.HandleFunc("GET /projects/{name}/images/{id}", s.getImage)
	mux.HandleFunc("DELETE /projects/{name}/images/{id}", s.deleteImage)
	mux.HandleFunc("POST /projects/{name}/detect", s.detect)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})
	return s.auth(mux)
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.APIKey == "" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.APIKey)) != 1 {
			writeErr(w, http.StatusUnauthorized, "missing or invalid API key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type projectView struct {
	Project
	NormalImages  int `json:"normal_images"`
	AnomalyImages int `json:"anomaly_images"`
}

func (s *Server) view(p Project) projectView {
	v := projectView{Project: p}
	for _, im := range s.Store.Images(p.Name) {
		if im.Label == "anomaly" {
			v.AnomalyImages++
		} else {
			v.NormalImages++
		}
	}
	return v
}

func validThreshold(t float64) bool { return t > 0 && t < 1 }

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string   `json:"name"`
		Threshold *float64 `json:"threshold"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validName.MatchString(in.Name) {
		writeErr(w, http.StatusBadRequest, "name must be 1-64 letters, digits, - or _")
		return
	}
	p := Project{Name: in.Name, Threshold: defaultThreshold, CreatedAt: time.Now().UTC()}
	if in.Threshold != nil {
		if !validThreshold(*in.Threshold) {
			writeErr(w, http.StatusBadRequest, "threshold must be between 0 and 1")
			return
		}
		p.Threshold = *in.Threshold
	}
	if err := s.Store.CreateProject(p); errors.Is(err, errExists) {
		writeErr(w, http.StatusConflict, "project already exists")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.view(p))
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	out := []projectView{}
	for _, p := range s.Store.Projects() {
		out = append(out, s.view(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
}

func (s *Server) project(w http.ResponseWriter, r *http.Request) (Project, bool) {
	p, ok := s.Store.Project(r.PathValue("name"))
	if !ok {
		writeErr(w, http.StatusNotFound, "project not found")
	}
	return p, ok
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	if p, ok := s.project(w, r); ok {
		writeJSON(w, http.StatusOK, s.view(p))
	}
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Threshold float64 `json:"threshold"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validThreshold(in.Threshold) {
		writeErr(w, http.StatusBadRequest, "threshold must be between 0 and 1")
		return
	}
	p, err := s.Store.SetThreshold(p.Name, in.Threshold)
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.view(p))
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteProject(r.PathValue("name")); errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// readImage accepts either a raw image body or multipart/form-data with
// an "image" file field (and optional "label" field).
func readImage(r *http.Request) (data []byte, label string, err error) {
	label = r.URL.Query().Get("label")
	r.Body = http.MaxBytesReader(nil, r.Body, maxImageBytes)
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt == "multipart/form-data" {
		if err := r.ParseMultipartForm(maxImageBytes); err != nil {
			return nil, "", errors.New("invalid multipart body: " + err.Error())
		}
		f, _, err := r.FormFile("image")
		if err != nil {
			return nil, "", errors.New(`multipart body needs an "image" file field`)
		}
		defer f.Close()
		if l := r.FormValue("label"); l != "" {
			label = l
		}
		data, err = io.ReadAll(f)
		return data, label, err
	}
	data, err = io.ReadAll(r.Body)
	if err != nil {
		return nil, "", errors.New("image too large or unreadable")
	}
	if len(data) == 0 {
		return nil, "", errors.New("empty body: send PNG, JPEG or GIF bytes")
	}
	return data, label, nil
}

func (s *Server) uploadImage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(w, r)
	if !ok {
		return
	}
	data, label, err := readImage(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if label == "" {
		label = "normal"
	}
	if label != "normal" && label != "anomaly" {
		writeErr(w, http.StatusBadRequest, `label must be "normal" or "anomaly"`)
		return
	}
	f, format, err := Extract(data)
	if err != nil {
		writeErr(w, http.StatusUnsupportedMediaType, err.Error())
		return
	}
	rec := ImageRecord{ID: newID(), Label: label, Format: format, Size: len(data), CreatedAt: time.Now().UTC(), Features: f}
	if err := s.Store.AddImage(p.Name, rec, data); errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) listImages(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(w, r)
	if !ok {
		return
	}
	imgs := s.Store.Images(p.Name)
	if l := r.URL.Query().Get("label"); l != "" {
		filtered := imgs[:0]
		for _, im := range imgs {
			if im.Label == l {
				filtered = append(filtered, im)
			}
		}
		imgs = filtered
	}
	if imgs == nil {
		imgs = []ImageRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": imgs})
}

func (s *Server) getImage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(w, r)
	if !ok {
		return
	}
	for _, im := range s.Store.Images(p.Name) {
		if im.ID == r.PathValue("id") {
			data, err := s.Store.ImageData(p.Name, im.ID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "image/"+im.Format)
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data)
			return
		}
	}
	writeErr(w, http.StatusNotFound, "image not found")
}

func (s *Server) deleteImage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.project(w, r); !ok {
		return
	}
	if err := s.Store.DeleteImage(r.PathValue("name"), r.PathValue("id")); errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Match describes the closest stored image of one label.
type Match struct {
	ImageID       string  `json:"image_id"`
	Score         float64 `json:"score"`
	HashDistance  float64 `json:"hash_distance"`
	PixelDistance float64 `json:"pixel_distance"`
}

// Detection is the response of /detect.
type Detection struct {
	Project        string   `json:"project"`
	IsAnomalous    bool     `json:"is_anomalous"`
	AnomalyScore   float64  `json:"anomaly_score"`
	Threshold      float64  `json:"threshold"`
	Reason         string   `json:"reason"`
	NearestNormal  Match    `json:"nearest_normal"`
	NearestAnomaly *Match   `json:"nearest_anomaly,omitempty"`
	Model          *Verdict `json:"model,omitempty"`
}

func (s *Server) detect(w http.ResponseWriter, r *http.Request) {
	p, ok := s.project(w, r)
	if !ok {
		return
	}
	data, _, err := readImage(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	f, format, err := Extract(data)
	if err != nil {
		writeErr(w, http.StatusUnsupportedMediaType, err.Error())
		return
	}
	var normal, anomaly *Match
	var normalScore, anomalyScore float64 // unrounded, so close calls pick the right image
	var normalRec ImageRecord
	for _, im := range s.Store.Images(p.Name) {
		score, hd, pd := Distance(f, im.Features)
		m := &Match{ImageID: im.ID, Score: round(score), HashDistance: round(hd), PixelDistance: round(pd)}
		if im.Label == "anomaly" {
			if anomaly == nil || score < anomalyScore {
				anomaly, anomalyScore = m, score
			}
		} else if normal == nil || score < normalScore {
			normal, normalRec, normalScore = m, im, score
		}
	}
	if normal == nil {
		writeErr(w, http.StatusConflict, "project has no normal images yet")
		return
	}
	d := Detection{Project: p.Name, AnomalyScore: normal.Score, Threshold: p.Threshold, NearestNormal: *normal, NearestAnomaly: anomaly}
	switch {
	case normal.Score > p.Threshold:
		d.IsAnomalous, d.Reason = true, "distance to the nearest normal image is above the threshold"
	case anomaly != nil && anomalyScore < normalScore:
		d.IsAnomalous, d.Reason = true, "closer to a labelled anomaly than to any normal image"
	default:
		d.Reason = "within threshold of a normal image"
	}
	if s.Vision != nil && r.URL.Query().Get("model") != "false" {
		ref, err := s.Store.ImageData(p.Name, normalRec.ID)
		if err != nil {
			d.Model = &Verdict{Model: s.Vision.Model, Error: "reading reference image: " + err.Error()}
		} else {
			v := s.Vision.Judge(r.Context(), normalRec.Format, ref, format, data)
			d.Model = &v
		}
	}
	writeJSON(w, http.StatusOK, d)
}

func round(f float64) float64 { return float64(int64(f*10000+0.5)) / 10000 }

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

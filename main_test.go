// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// widget draws a synthetic "product": a gradient background with a
// bright square. shift moves the square; blot paints a dark defect.
func widget(t *testing.T, shift int, blot bool, asJPEG bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 120, 255})
		}
	}
	for y := 40; y < 88; y++ {
		for x := 40 + shift; x < 88+shift; x++ {
			img.Set(x, y, color.RGBA{230, 230, 230, 255})
		}
	}
	if blot {
		for y := 10; y < 70; y++ {
			for x := 60; x < 125; x++ {
				img.Set(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}
	var buf bytes.Buffer
	var err error
	if asJPEG {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newTestServer(t *testing.T, key string, v *Vision) *httptest.Server {
	t.Helper()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Store: st, APIKey: key, Vision: v}).Handler())
	t.Cleanup(ts.Close)
	return ts
}

func req(t *testing.T, method, url, key, ctype string, body []byte) (int, []byte) {
	t.Helper()
	r, _ := http.NewRequest(method, url, bytes.NewReader(body))
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func detect(t *testing.T, ts *httptest.Server, project string, img []byte) Detection {
	t.Helper()
	code, b := req(t, "POST", ts.URL+"/projects/"+project+"/detect", "", "image/png", img)
	if code != 200 {
		t.Fatalf("detect: %d %s", code, b)
	}
	var d Detection
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestHealthzAndAuth(t *testing.T) {
	ts := newTestServer(t, "k", nil)
	code, b := req(t, "GET", ts.URL+"/healthz", "", "", nil)
	if code != 200 || !strings.Contains(string(b), `"service":"inspect"`) || !strings.Contains(string(b), `"version":"0.1.0"`) {
		t.Fatalf("healthz %d %s", code, b)
	}
	if code, b := req(t, "GET", ts.URL+"/projects", "", "", nil); code != 401 || !strings.Contains(string(b), `"error"`) {
		t.Fatalf("unauth %d %s", code, b)
	}
	if code, _ := req(t, "GET", ts.URL+"/projects", "k", "", nil); code != 200 {
		t.Fatalf("auth %d", code)
	}
}

func TestDetectAgainstNormals(t *testing.T) {
	ts := newTestServer(t, "", nil)
	if code, b := req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"bolts"}`)); code != 201 {
		t.Fatalf("create %d %s", code, b)
	}
	if code, _ := req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"bolts"}`)); code != 409 {
		t.Fatalf("dup %d", code)
	}
	// No normals yet.
	if code, _ := req(t, "POST", ts.URL+"/projects/bolts/detect", "", "image/png", widget(t, 0, false, false)); code != 409 {
		t.Fatalf("detect without normals %d", code)
	}
	for _, s := range []int{0, 2, -2} {
		if code, b := req(t, "POST", ts.URL+"/projects/bolts/images", "", "image/png", widget(t, s, false, false)); code != 201 {
			t.Fatalf("upload %d %s", code, b)
		}
	}
	if code, _ := req(t, "POST", ts.URL+"/projects/bolts/images", "", "image/png", []byte("not an image")); code != 415 {
		t.Fatalf("bad image %d", code)
	}

	good := detect(t, ts, "bolts", widget(t, 1, false, true)) // re-encoded as JPEG, slightly shifted
	if good.IsAnomalous {
		t.Fatalf("good part flagged: %+v", good)
	}
	bad := detect(t, ts, "bolts", widget(t, 0, true, false))
	if !bad.IsAnomalous || bad.AnomalyScore <= good.AnomalyScore {
		t.Fatalf("defect not flagged: good=%+v bad=%+v", good, bad)
	}
	t.Logf("good score %.4f, defect score %.4f", good.AnomalyScore, bad.AnomalyScore)

	code, b := req(t, "GET", ts.URL+"/projects/bolts", "", "", nil)
	if code != 200 || !strings.Contains(string(b), `"normal_images":3`) {
		t.Fatalf("project view %d %s", code, b)
	}
}

func TestLabelledAnomalyAndMultipart(t *testing.T) {
	ts := newTestServer(t, "", nil)
	req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"p","threshold":0.9}`))
	req(t, "POST", ts.URL+"/projects/p/images", "", "image/png", widget(t, 0, false, false))

	// Upload a labelled anomaly using multipart.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("image", "bad.png")
	fw.Write(widget(t, 0, true, false))
	mw.WriteField("label", "anomaly")
	mw.Close()
	code, b := req(t, "POST", ts.URL+"/projects/p/images", "", mw.FormDataContentType(), buf.Bytes())
	if code != 201 || !strings.Contains(string(b), `"label":"anomaly"`) {
		t.Fatalf("multipart upload %d %s", code, b)
	}
	// Threshold 0.9 is lax, but the image matches the labelled anomaly.
	d := detect(t, ts, "p", widget(t, 0, true, false))
	if !d.IsAnomalous || d.NearestAnomaly == nil {
		t.Fatalf("expected anomaly via labelled example: %+v", d)
	}
	if code, _ := req(t, "POST", ts.URL+"/projects/p/images?label=weird", "", "image/png", widget(t, 0, false, false)); code != 400 {
		t.Fatalf("bad label %d", code)
	}
	code, b = req(t, "GET", ts.URL+"/projects/p/images?label=anomaly", "", "", nil)
	var list struct{ Images []ImageRecord }
	json.Unmarshal(b, &list)
	if code != 200 || len(list.Images) != 1 {
		t.Fatalf("list %d %s", code, b)
	}
	id := list.Images[0].ID
	if code, b := req(t, "GET", ts.URL+"/projects/p/images/"+id, "", "", nil); code != 200 || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatalf("get image %d", code)
	}
	if code, _ := req(t, "DELETE", ts.URL+"/projects/p/images/"+id, "", "", nil); code != 204 {
		t.Fatalf("delete image %d", code)
	}
	if code, _ := req(t, "PUT", ts.URL+"/projects/p", "", "application/json", []byte(`{"threshold":2}`)); code != 400 {
		t.Fatalf("bad threshold %d", code)
	}
	if code, _ := req(t, "DELETE", ts.URL+"/projects/p", "", "", nil); code != 204 {
		t.Fatalf("delete project %d", code)
	}
	if code, _ := req(t, "GET", ts.URL+"/projects/p", "", "", nil); code != 404 {
		t.Fatalf("deleted project %d", code)
	}
}

func TestVisionModelVerdict(t *testing.T) {
	var gotAuth, gotModel string
	var images int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Content []map[string]any `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		for _, c := range body.Messages[0].Content {
			if c["type"] == "image_url" {
				images++
			}
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"`+"```json\\n"+`{\"anomalous\": true, \"reason\": \"scratch on top\"}`+"\\n```"+`"}}]}`)
	}))
	defer fake.Close()

	v := &Vision{URL: fake.URL + "/v1", Key: "sk-test", Model: "test-model", Client: fake.Client()}
	ts := newTestServer(t, "", v)
	req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"p"}`))
	req(t, "POST", ts.URL+"/projects/p/images", "", "image/png", widget(t, 0, false, false))

	d := detect(t, ts, "p", widget(t, 0, false, false))
	if d.Model == nil || d.Model.Anomalous == nil || !*d.Model.Anomalous || d.Model.Reason != "scratch on top" || d.Model.Error != "" {
		t.Fatalf("model verdict %+v", d.Model)
	}
	if gotAuth != "Bearer sk-test" || gotModel != "test-model" || images != 2 {
		t.Fatalf("request auth=%q model=%q images=%d", gotAuth, gotModel, images)
	}
	if d.IsAnomalous {
		t.Fatalf("pixel verdict should stay independent: %+v", d)
	}
	// model=false skips the call.
	code, b := req(t, "POST", ts.URL+"/projects/p/detect?model=false", "", "image/png", widget(t, 0, false, false))
	if code != 200 || strings.Contains(string(b), `"model"`) {
		t.Fatalf("model=false %d %s", code, b)
	}
}

func TestVisionErrorIsReported(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusTooManyRequests)
	}))
	defer fake.Close()
	ts := newTestServer(t, "", &Vision{URL: fake.URL, Model: "m", Client: fake.Client()})
	req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"p"}`))
	req(t, "POST", ts.URL+"/projects/p/images", "", "image/png", widget(t, 0, false, false))
	d := detect(t, ts, "p", widget(t, 0, false, false))
	if d.Model == nil || d.Model.Error == "" || d.Model.Anomalous != nil {
		t.Fatalf("expected model error, got %+v", d.Model)
	}
}

func TestParseVerdict(t *testing.T) {
	if a, r, err := parseVerdict(`Sure! {"anomalous": false, "reason": "fine"}`); err != nil || a || r != "fine" {
		t.Fatalf("got %v %q %v", a, r, err)
	}
	if _, _, err := parseVerdict(`no json here`); err == nil {
		t.Fatal("expected error")
	}
	if _, _, err := parseVerdict(`{"reason":"missing"}`); err == nil {
		t.Fatal("expected error for missing field")
	}
}

// A tiny file can claim enormous dimensions; decoding it would use gigabytes.
func TestHugeDimensionsAreRejected(t *testing.T) {
	ts := newTestServer(t, "", nil)
	req(t, "POST", ts.URL+"/projects", "", "application/json", []byte(`{"name":"p"}`))
	gif := []byte("GIF89a\xff\xff\xff\xff\x00\x00\x00;")
	code, body := req(t, "POST", ts.URL+"/projects/p/images", "", "image/gif", gif)
	if code != 415 || !strings.Contains(string(body), "too large") {
		t.Fatalf("huge image: %d %s", code, body)
	}
}

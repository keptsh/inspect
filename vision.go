// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Vision calls an OpenAI-compatible chat completions endpoint with a
// reference image and a test image and asks for a JSON verdict.
type Vision struct {
	URL    string // base URL, e.g. https://api.openai.com/v1 (or the full /chat/completions URL)
	Key    string
	Model  string
	Client *http.Client
}

// Verdict is the model's answer.
type Verdict struct {
	Model     string `json:"model"`
	Anomalous *bool  `json:"anomalous,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
}

const visionPrompt = `You are a visual quality inspector. The first image is a known-good (normal) example. ` +
	`The second image is the item under inspection. Decide whether the second image shows a defect or anomaly ` +
	`compared to the normal example. Reply with only JSON: {"anomalous": true|false, "reason": "<one sentence>"}`

func (v *Vision) endpoint() string {
	u := strings.TrimRight(v.URL, "/")
	if strings.HasSuffix(u, "/chat/completions") {
		return u
	}
	return u + "/chat/completions"
}

func dataURL(format string, b []byte) string {
	return "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// Judge asks the model for a verdict. Failures are returned inside the
// Verdict so the pixel-based result is still usable.
func (v *Vision) Judge(ctx context.Context, refFormat string, ref []byte, testFormat string, test []byte) Verdict {
	out := Verdict{Model: v.Model}
	reqBody := map[string]any{
		"model":       v.Model,
		"temperature": 0,
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": visionPrompt},
				map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL(refFormat, ref)}},
				map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL(testFormat, test)}},
			},
		}},
	}
	body, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint(), bytes.NewReader(body))
	if err != nil {
		out.Error = err.Error()
		return out
	}
	req.Header.Set("Content-Type", "application/json")
	if v.Key != "" {
		req.Header.Set("Authorization", "Bearer "+v.Key)
	}
	resp, err := v.Client.Do(req)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		out.Error = fmt.Sprintf("vision endpoint returned %s", resp.Status)
		return out
	}
	var cc struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &cc); err != nil || len(cc.Choices) == 0 {
		out.Error = "unexpected response from vision endpoint"
		return out
	}
	anomalous, reason, err := parseVerdict(cc.Choices[0].Message.Content)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Anomalous, out.Reason = &anomalous, reason
	return out
}

// parseVerdict pulls the JSON object out of the model's reply, tolerating
// code fences or surrounding prose.
func parseVerdict(s string) (bool, string, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return false, "", errors.New("model reply had no JSON verdict")
	}
	var v struct {
		Anomalous *bool  `json:"anomalous"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &v); err != nil || v.Anomalous == nil {
		return false, "", errors.New("model reply had no valid \"anomalous\" field")
	}
	return *v.Anomalous, v.Reason, nil
}

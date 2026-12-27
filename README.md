# kept/inspect

Visual anomaly detection you can host: upload known-good images, then check new ones against them.

**Replaces: Amazon Lookout for Vision (retired Oct 31, 2025)**

Part of [kept](https://github.com/keptsh) — open source that doesn't get shut down.

## How it works

Each uploaded image is reduced to a 64-bit difference hash and a 16×16
grayscale thumbnail (pure Go `image` package; PNG, JPEG and GIF). A new image
is compared to every stored image: `score = (hash Hamming distance / 64 +
mean thumbnail pixel difference / 255) / 2`, so 0 is identical and 1 is
opposite. The image is anomalous when its score to the nearest **normal**
image is above the project threshold (default `0.10`), or when it is closer
to an image labelled **anomaly** than to any normal one.

This is a fast, explainable baseline for fixed-camera inspection (same
framing, same lighting). Tune the threshold per project from the scores you
see. For a second opinion, set `KEPT_VISION_URL` and each detection also asks
an OpenAI-compatible vision model to compare the image with its nearest normal
image; its verdict is returned separately under `model`.

## Quick start

Docker:

```sh
docker build -t kept-inspect .
docker run -p 8086:8086 -v kept-inspect:/data -e KEPT_API_KEY=change-me kept-inspect
```

Go (1.22+):

```sh
KEPT_API_KEY=change-me go run .
```

Use it:

```sh
H='Authorization: Bearer change-me'
curl -s -H "$H" -X POST localhost:8086/projects -d '{"name":"bolts"}'
curl -s -H "$H" -X POST localhost:8086/projects/bolts/images --data-binary @good1.png -H 'Content-Type: image/png'
curl -s -H "$H" -X POST localhost:8086/projects/bolts/images -F image=@good2.jpg
curl -s -H "$H" -X POST localhost:8086/projects/bolts/detect --data-binary @new.jpg
# => {"is_anomalous":false,"anomaly_score":0.031,"threshold":0.1,"nearest_normal":{…},…}
```

## API

| Method | Path | Description |
|---|---|---|
| GET | `/healthz` | `{"ok":true,"service":"inspect","version":"0.1.0"}` (no auth) |
| POST | `/projects` | Create `{"name":"bolts","threshold":0.1}` (threshold optional, 0–1) |
| GET | `/projects` | List projects with image counts |
| GET | `/projects/{name}` | Get one project |
| PUT | `/projects/{name}` | Change `{"threshold":0.12}` |
| DELETE | `/projects/{name}` | Delete project and its images → 204 |
| POST | `/projects/{name}/images` | Upload an image: raw body, or multipart field `image`. Label via `?label=normal\|anomaly` or multipart field `label` (default `normal`) |
| GET | `/projects/{name}/images` | List image records (`?label=` to filter) |
| GET | `/projects/{name}/images/{id}` | Download the original image |
| DELETE | `/projects/{name}/images/{id}` | Delete an image → 204 |
| POST | `/projects/{name}/detect` | Check an image (raw body or multipart `image`). Returns `is_anomalous`, `anomaly_score`, `threshold`, `reason`, `nearest_normal`, `nearest_anomaly`, and `model` when a vision endpoint is configured (`?model=false` skips it) |

Images up to 20 MB and 64 megapixels. Errors are `{"error":"message"}` with a matching status
(400 bad input, 401 auth, 404 missing, 409 conflict or no normal images yet,
415 undecodable image).

## Configuration

| Env | Default | Description |
|---|---|---|
| `PORT` | `8086` | Listen port |
| `KEPT_DATA` | `./data` | Data directory (`inspect.json` plus `images/`) |
| `KEPT_API_KEY` | — | If set, every route except `/healthz` requires `Authorization: Bearer <key>` |
| `KEPT_VISION_URL` | — | OpenAI-compatible base URL, e.g. `https://api.openai.com/v1` or `http://localhost:11434/v1` (Ollama). Enables model verdicts |
| `KEPT_VISION_KEY` | — | Bearer key for the vision endpoint |
| `KEPT_VISION_MODEL` | `gpt-4o-mini` | Vision-capable model name |

## Licence

AGPL-3.0-or-later. See [LICENSE](LICENSE).

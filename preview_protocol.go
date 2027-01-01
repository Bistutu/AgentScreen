package main

import (
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Bistutu/AgentScreen/internal/app"
	"github.com/egoist/mygo"
)

const previewScheme = "preview"

// registerPreviewProtocol mounts `preview://localhost/frame/{sessionId}` so the Vue
// frontend renders raw ASPF v1 binary dirty-tile packets or JPEG frames directly from
// Go memory without base64 JSON overhead.
func registerPreviewProtocol(svc *app.StudioService) {
	if err := mygo.Protocol.HandleFunc(previewScheme, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sessionID, ok := parsePreviewFrameSessionID(r.URL.EscapedPath())
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		format, baseSeq := app.ParsePreviewQuery(r.URL.Query())
		data, meta, encoding, unchanged, release, found := app.LatestPreviewPacketPinned(svc, sessionID, baseSeq, format)
		if release != nil {
			defer release()
		}
		if !found {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Seq", strconv.FormatUint(meta.Seq, 10))
		if unchanged {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if len(data) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		contentType := meta.ContentType
		if encoding == "keyframe" || encoding == "delta" {
			contentType = "application/octet-stream"
		} else if contentType == "" {
			contentType = "image/jpeg"
		}
		if encoding != "" {
			w.Header().Set("X-Frame-Encoding", encoding)
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	}); err != nil {
		log.Printf("register preview protocol warning: %v", err)
	}
}

func parsePreviewFrameSessionID(urlPath string) (string, bool) {
	const prefix = "/frame/"
	if !strings.HasPrefix(urlPath, prefix) {
		return "", false
	}
	raw := strings.TrimPrefix(urlPath, prefix)
	raw = strings.Trim(raw, "/")
	if raw == "" || strings.Contains(raw, "/") {
		return "", false
	}
	id, err := url.PathUnescape(raw)
	if err != nil || strings.TrimSpace(id) == "" {
		return "", false
	}
	return id, true
}

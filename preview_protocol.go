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
// frontend renders raw JPEG preview bytes directly from Go memory without base64 JSON overhead.
func registerPreviewProtocol(svc *app.StudioService) {
	if err := mygo.Protocol.HandleFunc(previewScheme, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		sessionID, ok := parsePreviewFrameSessionID(r.URL.Path)
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, meta, found := app.LatestPreviewFrame(svc, sessionID)
		if !found || len(data) == 0 {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		contentType := meta.ContentType
		if contentType == "" {
			contentType = "image/jpeg"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Seq", strconv.FormatUint(meta.Seq, 10))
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

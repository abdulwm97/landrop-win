package server

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"landrop/internal/sanitize"
)

const (
	maxTextUploadBytes = 1 << 20 // 1 MiB
	copyBufSize        = 64 * 1024
)

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil && strings.TrimSpace(ct) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid Content-Type"})
		return
	}

	switch mediaType {
	case "multipart/form-data":
		s.handleMultipartUpload(w, r)
	case "text/plain", "":
		s.handlePlainTextUpload(w, r)
	case "application/x-www-form-urlencoded":
		s.handleFormTextUpload(w, r)
	case "application/octet-stream":
		s.handleRawBinaryUpload(w, r)
	default:
		// Treat unknown non-multipart text/* bodies as clipboard text; everything else as binary file.
		if strings.HasPrefix(mediaType, "text/") {
			s.handlePlainTextUpload(w, r)
			return
		}
		s.handleRawBinaryUpload(w, r)
	}
}

func (s *Server) handleMultipartUpload(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid multipart body"})
		return
	}

	saved := make([]string, 0)
	var firstSavedPath string
	var textCandidate string
	buf := make([]byte, copyBufSize)

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "error reading multipart stream"})
			return
		}

		filename := part.FileName()
		if filename != "" {
			dst, safeName, createErr := sanitize.CreateUniqueFile(s.cfg.ReceiveDir, filename)
			if createErr != nil {
				_ = part.Close()
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create destination file"})
				return
			}
			fullPath := dst.Name()
			if _, copyErr := io.CopyBuffer(dst, part, buf); copyErr != nil {
				_ = dst.Close()
				_ = os.Remove(fullPath)
				_ = part.Close()
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save uploaded file"})
				return
			}
			if closeErr := dst.Close(); closeErr != nil {
				_ = os.Remove(fullPath)
				_ = part.Close()
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to finalize uploaded file"})
				return
			}
			_ = part.Close()
			saved = append(saved, safeName)
			if firstSavedPath == "" {
				firstSavedPath = fullPath
			}
			continue
		}

		// Non-file form field: capture first non-empty text candidate (capped at 1 MiB).
		if textCandidate == "" {
			b, readErr := io.ReadAll(io.LimitReader(part, maxTextUploadBytes))
			if readErr == nil {
				if trimmed := strings.TrimSpace(string(b)); trimmed != "" {
					textCandidate = trimmed
				}
			}
		}
		_ = part.Close()
	}

	if len(saved) > 0 {
		openTarget := s.cfg.ReceiveDir
		if len(saved) == 1 && firstSavedPath != "" {
			openTarget = firstSavedPath
		}
		if s.notifier != nil {
			s.notifier.NotifyFileReceived(saved, openTarget)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":            "ok",
			"saved":             saved,
			"clipboard_updated": false,
		})
		return
	}

	if textCandidate != "" {
		s.saveClipboardAndRespond(w, textCandidate)
		return
	}

	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no file or text found in upload"})
}

func (s *Server) handlePlainTextUpload(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxTextUploadBytes))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read text body"})
		return
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty text body"})
		return
	}
	s.saveClipboardAndRespond(w, text)
}

func (s *Server) handleFormTextUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid form body"})
		return
	}
	var text string
	for _, key := range []string{"text", "url", "content"} {
		if v := strings.TrimSpace(r.FormValue(key)); v != "" {
			text = v
			break
		}
	}
	if text == "" {
		for _, vals := range r.PostForm {
			if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
				text = strings.TrimSpace(vals[0])
				break
			}
		}
	}
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no text field found"})
		return
	}
	s.saveClipboardAndRespond(w, text)
}

func (s *Server) handleRawBinaryUpload(w http.ResponseWriter, r *http.Request) {
	rawName := strings.TrimSpace(r.Header.Get("X-Filename"))
	if rawName == "" {
		rawName = "upload.bin"
	}

	dst, safeName, err := sanitize.CreateUniqueFile(s.cfg.ReceiveDir, rawName)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create destination file"})
		return
	}
	fullPath := dst.Name()
	buf := make([]byte, copyBufSize)
	if _, err := io.CopyBuffer(dst, r.Body, buf); err != nil {
		_ = dst.Close()
		_ = os.Remove(fullPath)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save uploaded file"})
		return
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(fullPath)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to finalize uploaded file"})
		return
	}

	if s.notifier != nil {
		s.notifier.NotifyFileReceived([]string{safeName}, filepath.Clean(fullPath))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"saved":             []string{safeName},
		"clipboard_updated": false,
	})
}

func (s *Server) saveClipboardAndRespond(w http.ResponseWriter, text string) {
	if s.clipboard != nil {
		if err := s.clipboard.SetText(text); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update clipboard"})
			return
		}
	}
	if s.notifier != nil {
		s.notifier.NotifyClipboardUpdated(text, urlIfHTTP(text))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"saved":             []string{},
		"clipboard_updated": true,
	})
}

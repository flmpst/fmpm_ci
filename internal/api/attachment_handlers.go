package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"forgeci/internal/db"
	"forgeci/internal/rbac"
)

const maxAttachmentBytes = 512 << 20 // 512 MiB

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Server) attachmentPath(sum string) string {
	return filepath.Join(s.attachDir, sum[:2], sum)
}

// storeAttachmentStream writes r to the content-addressed attachment store
// and returns the sha256 and size.
func (s *Server) storeAttachmentStream(r io.Reader) (sum string, size int64, err error) {
	tmp, err := os.CreateTemp(s.attachDir, ".upload-*")
	if err != nil {
		return "", 0, err
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return "", 0, err
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	sum = hex.EncodeToString(h.Sum(nil))
	final := s.attachmentPath(sum)
	if err := os.MkdirAll(filepath.Dir(final), 0o750); err != nil {
		return "", 0, err
	}
	if _, statErr := os.Stat(final); statErr == nil {
		return sum, n, nil // deduplicated
	}
	if err := os.Rename(tmpName, final); err != nil {
		return "", 0, err
	}
	if err := os.Chmod(final, 0o640); err != nil {
		return "", 0, err
	}
	return sum, n, nil
}

func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return "attachment.bin"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	return name
}

func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "multipart upload required (field name: file): %v", err)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing file field")
		return
	}
	defer file.Close()
	filename := sanitizeFilename(hdr.Filename)
	sum, size, err := s.storeAttachmentStream(file)
	if err != nil {
		s.log.Error("attachment upload failed", "err", err)
		writeError(w, http.StatusInternalServerError, "store attachment failed")
		return
	}
	if existing, err := s.store.GetAttachmentBySHA256(sum); err == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"attachment": existing, "deduplicated": true})
		return
	}
	a, err := s.store.CreateAttachment(sum, filename, size)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "record attachment: %v", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"attachment": a})
}

func (s *Server) handleListAttachments(w http.ResponseWriter, r *http.Request) {
	atts, err := s.store.ListAttachments()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list attachments: %v", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"attachments": atts})
}

func (s *Server) handleGetAttachmentMeta(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetAttachment(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"attachment": a})
}

func (s *Server) serveAttachmentFile(w http.ResponseWriter, r *http.Request, a *db.Attachment, inline bool) {
	f, err := os.Open(s.attachmentPath(a.SHA256))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment content missing")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stat attachment")
		return
	}
	ctype := mime.TypeByExtension(filepath.Ext(a.Filename))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	mediaType, _, _ := mime.ParseMediaType(ctype)
	safeInline := false
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "text/plain":
		safeInline = true
	}
	disposition := "attachment"
	if inline && safeInline {
		disposition = "inline"
	} else if !safeInline {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	safeName := strings.ReplaceAll(a.Filename, `"`, "")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, safeName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, a.Filename, st.ModTime(), f)
}

func (s *Server) handleDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetAttachment(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	s.serveAttachmentFile(w, r, a, r.URL.Query().Get("inline") == "1")
}

func (s *Server) handleDeleteAttachment(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if !writeGated(w, u, rbac.PermRecipeWrite) {
		return
	}
	a, err := s.store.GetAttachment(chiURLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	pipelines, _ := s.store.ListPipelines()
	for _, p := range pipelines {
		for _, ref := range p.Attachments {
			if ref == a.ID {
				writeError(w, http.StatusConflict, "attachment is used by pipeline %q", p.Name)
				return
			}
		}
	}
	if err := s.store.DeleteAttachment(a.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "delete attachment: %v", err)
		return
	}
	_ = os.Remove(s.attachmentPath(a.SHA256))
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleRunnerDownloadAttachment lets an authenticated runner fetch content
// by sha256 (job attachments are content-addressed and immutable).
func (s *Server) handleRunnerDownloadAttachment(w http.ResponseWriter, r *http.Request) {
	sum := chiURLParam(r, "sha256")
	if !sha256Hex.MatchString(sum) {
		writeError(w, http.StatusBadRequest, "invalid sha256")
		return
	}
	f, err := os.Open(s.attachmentPath(sum))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stat attachment")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, sum, st.ModTime(), f)
}

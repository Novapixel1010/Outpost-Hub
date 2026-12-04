package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/novapixel1010/outpost-hub/internal/store"
)

// MaxRestoreBytes caps an uploaded backup. A dashboard database is tiny
// (kilobytes), so this is generous.
const MaxRestoreBytes = 32 << 20

// handleBackup sends a consistent copy of the dashboard database, made
// with VACUUM INTO while the server keeps running.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	b, err := s.db.Backup(r.Context())
	if err != nil {
		s.log.Error("backup", "err", err)
		writeError(w, http.StatusInternalServerError, "Couldn't create a backup: "+err.Error())
		return
	}
	defer b.Close() // deletes the temporary file, whatever happens below

	name := "outpost-hub-backup-" + time.Now().Format("2006-01-02-150405") + ".db"
	h := w.Header()
	h.Set("Content-Type", "application/vnd.sqlite3")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.FormatInt(b.Size, 10))
	h.Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, b); err != nil {
		s.log.Warn("backup download interrupted", "err", err)
		return
	}
	s.log.Info("backup downloaded", "bytes", b.Size, "client", r.RemoteAddr)
}

// uploadReader remembers whether reading the request failed, to tell a
// broken upload apart from a bad file.
type uploadReader struct {
	r   io.Reader
	err error
}

func (u *uploadReader) Read(p []byte) (int, error) {
	n, err := u.r.Read(p)
	if err != nil && err != io.EOF {
		u.err = err
	}
	return n, err
}

// handleRestore replaces the dashboard with an uploaded backup (multipart
// field "file"). A file that isn't a valid backup gets 400 and changes
// nothing.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if err := checkSameOrigin(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// The cap covers the whole request, before anything is read.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRestoreBytes+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, `expected a multipart/form-data upload with a "file" field`)
		return
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeError(w, http.StatusBadRequest, "No backup file was uploaded.")
			return
		}
		if err != nil {
			s.restoreReadError(w, err)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		up := &uploadReader{r: part}
		err = s.db.Restore(r.Context(), up)
		part.Close()
		switch {
		case up.err != nil:
			s.restoreReadError(w, up.err)
		case errors.Is(err, store.ErrInvalidBackup):
			s.log.Warn("restore refused", "err", err)
			msg := strings.TrimPrefix(err.Error(), store.ErrInvalidBackup.Error()+": ")
			writeError(w, http.StatusBadRequest,
				"That file can't be restored: "+msg+". Nothing was changed.")
		case err != nil:
			s.log.Error("restore", "err", err)
			writeError(w, http.StatusInternalServerError, "Couldn't restore the backup: "+err.Error())
		default:
			// The backup may name another Caddy address.
			s.applyCaddyTarget(r.Context())
			cfg := s.db.Get()
			s.log.Info("backup restored", "title", cfg.Title, "services", len(cfg.Services), "previous", s.db.Path()+".pre-restore")
			writeJSON(w, http.StatusOK, map[string]any{
				"status":   "restored",
				"title":    cfg.Title,
				"services": len(cfg.Services),
				"version":  s.db.Version(),
			})
		}
		return
	}
}

func (s *Server) restoreReadError(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("That file is too big to be a backup (at most %d MB). Nothing was changed.", MaxRestoreBytes>>20))
		return
	}
	writeError(w, http.StatusBadRequest, "Couldn't read the upload: "+err.Error()+". Nothing was changed.")
}

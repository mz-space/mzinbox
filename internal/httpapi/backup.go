package httpapi

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/backup"
)

const backupUploadMaxBytes = 512 << 20 // 512 MiB

func extendDeadlines(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(d))
	_ = rc.SetWriteDeadline(time.Now().Add(d))
}

func (s *Server) backupRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /admin/api/backup", guard(func(w http.ResponseWriter, r *http.Request) {
		st, err := s.a.Backup.Status(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't read backup settings")
			return
		}
		writeJSON(w, 200, st)
	}))

	mux.HandleFunc("PUT /admin/api/backup", guard(func(w http.ResponseWriter, r *http.Request) {
		var in backup.Config
		if !readJSON(w, r, &in) {
			return
		}
		if _, err := s.a.Backup.SaveConfig(r.Context(), in); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		st, err := s.a.Backup.Status(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't read backup settings")
			return
		}
		writeJSON(w, 200, st)
	}))

	mux.HandleFunc("POST /admin/api/backup/test", guard(func(w http.ResponseWriter, r *http.Request) {
		var override *backup.Config
		if r.ContentLength != 0 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var in backup.Config
			if !readJSON(w, r, &in) {
				return
			}
			override = &in
		}
		if err := s.a.Backup.TestConnection(r.Context(), override); err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("POST /admin/api/backup/run", guard(func(w http.ResponseWriter, r *http.Request) {
		extendDeadlines(w, 10*time.Minute)
		item, err := s.a.Backup.RunBackup(r.Context())
		if err != nil {
			switch {
			case errors.Is(err, backup.ErrBusy):
				writeErr(w, 409, err.Error())
			case errors.Is(err, backup.ErrNotConfigured):
				writeErr(w, 400, err.Error())
			default:
				writeErr(w, 502, err.Error())
			}
			return
		}
		st, _ := s.a.Backup.Status(r.Context())
		writeJSON(w, 200, map[string]any{"ok": true, "backup": item, "status": st})
	}))

	mux.HandleFunc("GET /admin/api/backup/list", guard(func(w http.ResponseWriter, r *http.Request) {
		res, err := s.a.Backup.ListBackups(r.Context())
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, res)
	}))

	mux.HandleFunc("GET /admin/api/backup/download", guard(func(w http.ResponseWriter, r *http.Request) {
		extendDeadlines(w, 10*time.Minute)
		key := strings.TrimSpace(r.URL.Query().Get("key"))
		rc, size, name, err := s.a.Backup.DownloadBackup(r.Context(), key)
		if err != nil {
			if errors.Is(err, backup.ErrNotConfigured) {
				writeErr(w, 400, err.Error())
			} else if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "outside") {
				writeErr(w, 400, err.Error())
			} else {
				writeErr(w, 502, err.Error())
			}
			return
		}
		defer rc.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		if size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		w.WriteHeader(200)
		_, _ = io.Copy(w, rc)
	}))

	mux.HandleFunc("POST /admin/api/backup/restore", guard(func(w http.ResponseWriter, r *http.Request) {
		extendDeadlines(w, 10*time.Minute)
		var in struct {
			Key        string `json:"key"`
			Passphrase string `json:"passphrase"`
			Confirm    string `json:"confirm"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		adminEmail := ""
		if cur := s.sessionUser(r); cur != nil {
			adminEmail = cur.Email
		}
		if err := s.a.Backup.RestoreFromKey(r.Context(), strings.TrimSpace(in.Key), in.Passphrase, strings.TrimSpace(in.Confirm)); err != nil {
			s.writeRestoreErr(w, err)
			return
		}
		relogin := s.reissueAdminSessionAfterRestore(w, r, adminEmail)
		writeJSON(w, 200, map[string]any{"ok": true, "relogin_needed": relogin})
	}))

	mux.HandleFunc("POST /admin/api/backup/restore-upload", guard(func(w http.ResponseWriter, r *http.Request) {
		extendDeadlines(w, 10*time.Minute)
		r.Body = http.MaxBytesReader(w, r.Body, backupUploadMaxBytes)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeErr(w, 400, "Invalid upload (must be multipart/form-data under 512 MB)")
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		confirm := strings.TrimSpace(r.FormValue("confirm"))
		passphrase := r.FormValue("passphrase")
		expectedSHA := strings.TrimSpace(r.FormValue("sha256"))
		f, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, 400, "Choose a backup file to restore")
			return
		}
		defer f.Close()

		adminEmail := ""
		if cur := s.sessionUser(r); cur != nil {
			adminEmail = cur.Email
		}
		if err := s.a.Backup.RestoreFromReader(r.Context(), f, passphrase, confirm, expectedSHA); err != nil {
			s.writeRestoreErr(w, err)
			return
		}
		relogin := s.reissueAdminSessionAfterRestore(w, r, adminEmail)
		writeJSON(w, 200, map[string]any{"ok": true, "relogin_needed": relogin})
	}))
}

func (s *Server) writeRestoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, backup.ErrBusy):
		writeErr(w, 409, err.Error())
	case errors.Is(err, backup.ErrConfirmRequired), errors.Is(err, backup.ErrWrongPassphrase), errors.Is(err, backup.ErrNotConfigured):
		writeErr(w, 400, err.Error())
	case errors.Is(err, backup.ErrChecksumMismatch):
		writeErr(w, 422, err.Error())
	default:
		msg := err.Error()
		if strings.Contains(msg, "invalid") || strings.Contains(msg, "outside") || strings.Contains(msg, "validation") || strings.Contains(msg, "empty") {
			writeErr(w, 400, msg)
			return
		}
		writeErr(w, 500, msg)
	}
}

// reissueAdminSessionAfterRestore refreshes the browser's session cookie using
// the restored database's session_secret if the same admin account still exists
// and is active. Returns true if the admin must sign in again.
func (s *Server) reissueAdminSessionAfterRestore(w http.ResponseWriter, r *http.Request, email string) bool {
	if email != "" {
		if u, err := s.a.Store.UserByEmail(r.Context(), email); err == nil && u.IsAdmin() {
			s.issueSession(w, r, u)
			return false
		}
	}
	clearSession(w)
	return true
}

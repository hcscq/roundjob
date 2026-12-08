package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/roundjob/roundjob/internal/store"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func readJSONOptional(r *http.Request, dst any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(bytesTrim(b)) == 0 {
		return nil
	}
	return json.Unmarshal(b, dst)
}

func bytesTrim(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
		i++
	}
	for j > i && (b[j-1] == ' ' || b[j-1] == '\n' || b[j-1] == '\r' || b[j-1] == '\t') {
		j--
	}
	return b[i:j]
}

func queryInt(r *http.Request, key string, fallback int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

// queryIntStrict rejects a present value that is not an integer.
// An empty value returns fallback.
func queryIntStrict(r *http.Request, key string, fallback int) (int, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback, nil
	}
	return strconv.Atoi(v)
}

// queryIntOptional reports whether key was present. A non-integer value is an error.
func queryIntOptional(r *http.Request, key string) (int, bool, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, false, err
	}
	return n, true, nil
}

func listPage(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	page, err := queryIntStrict(r, "page", 1)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid page")
		return 0, 0, false
	}
	size, err := queryIntStrict(r, "pageSize", 20)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid pageSize")
		return 0, 0, false
	}
	page, size = store.NormalizePage(page, size)
	return page, size, true
}

func (s *Server) mapStore(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict")
	case errors.Is(err, store.ErrInUse):
		writeErr(w, http.StatusConflict, "still referenced by jobs")
	case errors.Is(err, store.ErrInvalidReference):
		writeErr(w, http.StatusBadRequest, "referenced app does not exist")
	case errors.Is(err, store.ErrLastAdmin):
		writeErr(w, http.StatusConflict, "cannot remove the last admin")
	default:
		s.log.Error("store", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

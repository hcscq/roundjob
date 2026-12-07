package xxl

import (
	"encoding/json"
	"net/http"
)

// WriteReturn writes HTTP 200 with the XXL-JOB envelope. Executors treat a
// non-200 transport status as a remoting failure, so business failures stay
// in the code field.
func WriteReturn(w http.ResponseWriter, code int, msg string, content any) {
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(http.StatusOK)
	var m *string
	if msg != "" {
		m = &msg
	}
	raw := json.RawMessage("null")
	if content != nil {
		if b, err := json.Marshal(content); err == nil {
			raw = b
		}
	}
	_ = json.NewEncoder(w).Encode(ReturnT{Code: code, Msg: m, Content: raw})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

package tuner

import "net/http"

func (s *Server) thumbnail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("id")
	if s.Streams == nil || len(id) > 100 || len(r.URL.RawQuery) > 250 {
		http.NotFound(w, r)
		return
	}
	jpeg, active := s.Streams.Thumbnail(id, r.Method == http.MethodGet && r.URL.Query().Get("capture") == "1")
	if !active {
		http.NotFound(w, r)
		return
	}
	if len(jpeg) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(jpeg)
}

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"playme/internal/config"
	"playme/internal/mpv"
	"playme/internal/redisx"
	"playme/internal/workers"
)

type Server struct {
	cfg       config.Config
	rdb       *redis.Client
	player    *mpv.Player
	wm        *workers.Manager
	mux       *http.ServeMux
	closing   chan struct{}
	closeOnce sync.Once
}

func NewServer(cfg config.Config, rdb *redis.Client, player *mpv.Player, wm *workers.Manager) *Server {
	s := &Server{cfg: cfg, rdb: rdb, player: player, wm: wm, mux: http.NewServeMux(), closing: make(chan struct{})}
	s.routes()
	return s
}

// Close avisa a los handlers de larga duracion (SSE) de que terminen ya.
// Sin esto http.Server.Shutdown esperaba agotando el timeout entero (10 s)
// por la conexion /events del navegador, y el daemon parecia ignorar SIGTERM.
func (s *Server) Close() {
	s.closeOnce.Do(func() { close(s.closing) })
}

func (s *Server) Handler() http.Handler {
	return s.cors(s.mux)
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			for _, o := range s.cfg.AllowOrigins {
				if o == origin || o == "*" {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
					w.Header().Set("Access-Control-Allow-Credentials", "true")
					break
				}
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("/api/v1/health", s.handleHealth)
	s.mux.HandleFunc("/api/v1/search", s.handleSearch)
	s.mux.HandleFunc("/api/v1/downloads", s.handleDownloads)
	s.mux.HandleFunc("/api/v1/downloads/", s.handleDownloadByID)
	s.mux.HandleFunc("/api/v1/library", s.handleLibrary)
	s.mux.HandleFunc("/api/v1/favorites", s.handleFavorites)
	s.mux.HandleFunc("/api/v1/favorites/", s.handleFavoriteByID)
	s.mux.HandleFunc("/api/v1/history", s.handleHistory)
	s.mux.HandleFunc("/api/v1/queue", s.handleQueue)
	s.mux.HandleFunc("/api/v1/queue/enqueue", s.handleQueueEnqueue)
	s.mux.HandleFunc("/api/v1/queue/", s.handleQueueByIndex)
	s.mux.HandleFunc("/api/v1/playlists", s.handlePlaylists)
	s.mux.HandleFunc("/api/v1/playlists/", s.handlePlaylistByID)
	s.mux.HandleFunc("/api/v1/settings", s.handleSettings)
	s.mux.HandleFunc("/api/v1/player/control", s.handlePlayerControl)
	s.mux.HandleFunc("/api/v1/player/state", s.handlePlayerState)
	s.mux.HandleFunc("/api/v1/events", s.handleEvents)
	s.mux.HandleFunc("/", s.handleStatic)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]interface{}{"error": msg})
}

func decode(r *http.Request, v interface{}) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 10
	}
	if !s.wm.HasYtDlp() {
		writeErr(w, http.StatusServiceUnavailable, "yt-dlp not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	results, err := s.wm.Search(ctx, q, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "results": results})
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.wm.List(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "downloads": list})
	case http.MethodPost:
		if !s.wm.HasYtDlp() {
			writeErr(w, http.StatusServiceUnavailable, "yt-dlp not found")
			return
		}
		var body map[string]interface{}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if body == nil {
			writeErr(w, http.StatusBadRequest, "empty body")
			return
		}
		id, err := s.wm.Enqueue(r.Context(), body)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "status": "queued"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleDownloadByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/downloads/")
	id = strings.Trim(id, "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		m, err := s.wm.Get(r.Context(), id)
		if err == redis.Nil {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"id": id, "status": m["status"], "progress": m["progress"], "error": m["error"],
		})
	case http.MethodDelete:
		if err := s.wm.Delete(r.Context(), id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	typ := r.URL.Query().Get("type")
	if typ == "" {
		typ = "downloads"
	}
	var items []map[string]interface{}
	switch typ {
	case "downloads":
		vals, err := s.rdb.HGetAll(r.Context(), redisx.KeyCatalog).Result()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		items = make([]map[string]interface{}, 0, len(vals))
		for _, v := range vals {
			var m map[string]interface{}
			if json.Unmarshal([]byte(v), &m) == nil {
				items = append(items, m)
			}
		}
	case "favorites":
		items = s.readList(r.Context(), redisx.KeyFavorites)
	case "history":
		items = s.readList(r.Context(), redisx.KeyHistory)
	default:
		writeErr(w, http.StatusBadRequest, "invalid type")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "items": items})
}

func (s *Server) readList(ctx context.Context, key string) []map[string]interface{} {
	vals, err := s.rdb.LRange(ctx, key, 0, -1).Result()
	if err != nil {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0, len(vals))
	for _, v := range vals {
		var m map[string]interface{}
		if json.Unmarshal([]byte(v), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "favorites": s.readList(r.Context(), redisx.KeyFavorites)})
	case http.MethodPost:
		var body map[string]interface{}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if body == nil {
			body = map[string]interface{}{}
		}
		body["added_at"] = time.Now().UTC().Format(time.RFC3339)
		b, _ := json.Marshal(body)
		_ = s.rdb.LPush(r.Context(), redisx.KeyFavorites, string(b)).Err()
		s.wm.PublishEvent(r.Context(), "favorite", body)
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleFavoriteByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	vid := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/favorites/"), "/")
	vals, _ := s.rdb.LRange(r.Context(), redisx.KeyFavorites, 0, -1).Result()
	for _, v := range vals {
		var m map[string]interface{}
		if json.Unmarshal([]byte(v), &m) == nil {
			if id, _ := m["video_id"].(string); id == vid {
				_ = s.rdb.LRem(r.Context(), redisx.KeyFavorites, 1, v).Err()
			}
		}
	}
	s.wm.PublishEvent(r.Context(), "favorite", map[string]interface{}{"video_id": vid, "removed": true})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "history": s.readList(r.Context(), redisx.KeyHistory)})
	case http.MethodPost:
		var body map[string]interface{}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if body == nil {
			body = map[string]interface{}{}
		}
		if _, ok := body["played_at"]; !ok {
			body["played_at"] = time.Now().UTC().Format(time.RFC3339)
		}
		b, _ := json.Marshal(body)
		_ = s.rdb.LPush(r.Context(), redisx.KeyHistory, string(b)).Err()
		s.wm.PublishEvent(r.Context(), "history", body)
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleQueue(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw, _ := s.rdb.Get(r.Context(), redisx.KeyQueue).Result()
		var q []map[string]interface{}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &q)
		}
		if q == nil {
			q = []map[string]interface{}{}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "queue": q})
	case http.MethodPut:
		var body struct {
			Items        []map[string]interface{} `json:"items"`
			Queue        []map[string]interface{} `json:"queue"`
			CurrentIndex int                      `json:"current_index"`
		}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		items := body.Items
		if items == nil {
			items = body.Queue
		}
		if items == nil {
			items = []map[string]interface{}{}
		}
		b, _ := json.Marshal(items)
		_ = s.rdb.Set(r.Context(), redisx.KeyQueue, string(b), 0).Err()
		_ = s.rdb.Set(r.Context(), redisx.KeyQueueIndex, strconv.Itoa(body.CurrentIndex), 0).Err()
		s.wm.SetIndex(body.CurrentIndex)
		s.wm.PublishEvent(r.Context(), "queue", map[string]interface{}{"items": items, "current_index": body.CurrentIndex})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleQueueEnqueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var payload map[string]interface{}
	if err := decode(r, &payload); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// se acepta {"track": {...}} o la pista directamente como cuerpo; la
	// version anterior re-decodificaba un body ya consumido y el fallback
	// nunca funcionaba.
	track, _ := payload["track"].(map[string]interface{})
	if track == nil {
		if _, ok := payload["video_id"]; ok {
			track = payload
		}
	}
	if track == nil {
		writeErr(w, http.StatusBadRequest, "track required")
		return
	}
	raw, _ := s.rdb.Get(r.Context(), redisx.KeyQueue).Result()
	var q []map[string]interface{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &q)
	}
	vacia := len(q) == 0
	q = append(q, track)
	b, _ := json.Marshal(q)
	_ = s.rdb.Set(r.Context(), redisx.KeyQueue, string(b), 0).Err()
	if vacia {
		// la primera pista de una cola nueva se reproduce desde el indice 0
		s.wm.ResetIndex()
	}
	s.wm.PublishEvent(r.Context(), "queue", map[string]interface{}{"items": q})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleQueueByIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idxStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/queue/"), "/")
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid index")
		return
	}
	raw, _ := s.rdb.Get(r.Context(), redisx.KeyQueue).Result()
	var q []map[string]interface{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &q)
	}
	if idx >= 0 && idx < len(q) {
		q = append(q[:idx], q[idx+1:]...)
	}
	b, _ := json.Marshal(q)
	_ = s.rdb.Set(r.Context(), redisx.KeyQueue, string(b), 0).Err()
	if curRaw, err := s.rdb.Get(r.Context(), redisx.KeyQueueIndex).Result(); err == nil && curRaw != "" {
		if cur, err := strconv.Atoi(curRaw); err == nil {
			if idx < cur {
				cur--
			} else if idx == cur && cur >= len(q) {
				cur = len(q) - 1
			}
			if cur < 0 {
				cur = 0
			}
			_ = s.rdb.Set(r.Context(), redisx.KeyQueueIndex, strconv.Itoa(cur), 0).Err()
		}
	}
	s.wm.PublishEvent(r.Context(), "queue", map[string]interface{}{"items": q})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handlePlaylists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		vals, _ := s.rdb.HGetAll(r.Context(), redisx.KeyPlaylists).Result()
		out := make([]map[string]interface{}, 0, len(vals))
		for _, v := range vals {
			var m map[string]interface{}
			if json.Unmarshal([]byte(v), &m) == nil {
				tracks, _ := m["tracks"].([]interface{})
				m["track_count"] = len(tracks)
				delete(m, "tracks")
				out = append(out, m)
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"version": 1, "playlists": out})
	case http.MethodPost:
		var body struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(body.Name) == "" {
			writeErr(w, http.StatusBadRequest, "name required")
			return
		}
		id := fmt.Sprintf("pl-%d", time.Now().UnixNano())
		pl := map[string]interface{}{
			"id": id, "name": body.Name, "description": body.Description,
			"tracks": []interface{}{}, "created_at": time.Now().UTC().Format(time.RFC3339),
		}
		b, _ := json.Marshal(pl)
		_ = s.rdb.HSet(r.Context(), redisx.KeyPlaylists, id, string(b)).Err()
		s.wm.PublishEvent(r.Context(), "playlist", map[string]interface{}{"id": id, "name": body.Name})
		writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "name": body.Name})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handlePlaylistByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/playlists/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	id := parts[0]
	raw, err := s.rdb.HGet(r.Context(), redisx.KeyPlaylists, id).Result()
	if err == redis.Nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var pl map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &pl); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tracks, _ := pl["tracks"].([]interface{})
	if tracks == nil {
		tracks = []interface{}{}
	}

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"id": id, "name": pl["name"], "tracks": tracks})
		return
	}

	if parts[1] == "tracks" {
		switch r.Method {
		case http.MethodPost:
			var track map[string]interface{}
			if err := decode(r, &track); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			tracks = append(tracks, track)
			pl["tracks"] = tracks
			b, _ := json.Marshal(pl)
			_ = s.rdb.HSet(r.Context(), redisx.KeyPlaylists, id, string(b)).Err()
			s.wm.PublishEvent(r.Context(), "playlist", map[string]interface{}{"id": id, "updated": true})
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		case http.MethodDelete:
			if len(parts) < 3 {
				writeErr(w, http.StatusBadRequest, "video_id required")
				return
			}
			vid := parts[2]
			filtered := make([]interface{}, 0, len(tracks))
			for _, t := range tracks {
				if m, ok := t.(map[string]interface{}); ok {
					if v, _ := m["video_id"].(string); v == vid {
						continue
					}
				}
				filtered = append(filtered, t)
			}
			pl["tracks"] = filtered
			b, _ := json.Marshal(pl)
			_ = s.rdb.HSet(r.Context(), redisx.KeyPlaylists, id, string(b)).Err()
			s.wm.PublishEvent(r.Context(), "playlist", map[string]interface{}{"id": id, "updated": true})
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}
	writeErr(w, http.StatusNotFound, "not found")
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw, _ := s.rdb.Get(r.Context(), redisx.KeySettings).Result()
		out := map[string]interface{}{
			"quality": "0", "format": "mp3", "download_dir": s.cfg.DownloadDir, "theme": "dark",
		}
		if raw != "" {
			var m map[string]interface{}
			if json.Unmarshal([]byte(raw), &m) == nil {
				for k, v := range m {
					out[k] = v
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPut:
		var body map[string]interface{}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if body == nil {
			body = map[string]interface{}{}
		}
		// PUT parcial: mergear con lo existente en vez de reemplazar — un cliente
		// que envia solo {"theme":"light"} no debe borrar quality/format/etc.
		merged := map[string]interface{}{}
		if raw, err := s.rdb.Get(r.Context(), redisx.KeySettings).Result(); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &merged)
			if merged == nil {
				merged = map[string]interface{}{}
			}
		}
		for k, v := range body {
			merged[k] = v
		}
		b, _ := json.Marshal(merged)
		_ = s.rdb.Set(r.Context(), redisx.KeySettings, string(b), 0).Err()
		s.wm.PublishEvent(r.Context(), "settings", merged)
		// el frontend espera los settings completos actualizados (como el GET);
		// con {"status":"ok"} la pantalla de ajustes quedaba rota al guardar
		out := map[string]interface{}{
			"quality": "0", "format": "mp3", "download_dir": s.cfg.DownloadDir, "theme": "dark",
		}
		for k, v := range merged {
			out[k] = v
		}
		writeJSON(w, http.StatusOK, out)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handlePlayerControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.player.Available() {
		// mpv perezoso: se levanta aquí si hace falta
		if err := s.player.Start(r.Context()); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "mpv not available: "+err.Error())
			return
		}
	}
	var body struct {
		Action string   `json:"action"`
		Value  *float64 `json:"value"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	valor := 0.0
	if body.Value != nil {
		valor = *body.Value
	}
	if body.Action == "play" && body.Value != nil && valor >= 0 {
		// play con índice explícito significa "reproduce esta pista de la cola",
		// no solo reanudar mpv: sin esta distinción no se podía cambiar de
		// contexto mientras ya sonaba otra pista.
		idx := int(valor)
		s.wm.SetIndex(idx)
		if err := s.wm.PlayIndex(r.Context(), idx); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.wm.PublishPlayer(r.Context(), map[string]interface{}{"action": body.Action, "value": valor})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if body.Action == "play" {
		if raw, err := s.rdb.Get(r.Context(), redisx.KeyQueueIndex).Result(); err == nil && raw != "" {
			if idx, err := strconv.Atoi(raw); err == nil {
				valor = float64(idx)
				s.wm.SetIndex(idx)
			}
		}
	}
	if err := s.wm.Control(r.Context(), body.Action, valor); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.wm.PublishPlayer(r.Context(), map[string]interface{}{"action": body.Action, "value": valor})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handlePlayerState(w http.ResponseWriter, r *http.Request) {
	s.player.Sync()
	st := s.player.Snapshot()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":        st.Status,
		"playing":       st.Playing,
		"current_track": st.Current,
		"position":      st.Position,
		"duration":      st.Duration,
		"volume":        st.Volume,
		"queue_index":   s.wm.Index(),
		"shuffle":       s.wm.Shuffle(),
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()

	pubsub := s.rdb.Subscribe(r.Context(), redisx.ChannelEvents, redisx.ChannelPlayer)
	defer pubsub.Close()
	ch := pubsub.Channel()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.closing:
			return
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case msg, ok := <-ch:
			if !ok {
				return
			}
			var env struct {
				Event string                 `json:"event"`
				Data  map[string]interface{} `json:"data"`
			}
			eventName := "message"
			data := msg.Payload
			if json.Unmarshal([]byte(msg.Payload), &env) == nil && env.Event != "" {
				eventName = env.Event
				if b, err := json.Marshal(env.Data); err == nil {
					data = string(b)
				}
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data)
			flusher.Flush()
		}
	}
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	root := s.cfg.FrontendDir
	if root == "" {
		root = "./dist/frontend"
	}
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if clean == "." || clean == "" {
		clean = "index.html"
	}
	full := filepath.Join(root, clean)
	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		http.ServeFile(w, r, full)
		return
	}
	index := filepath.Join(root, "index.html")
	if _, err := os.Stat(index); err == nil {
		http.ServeFile(w, r, index)
		return
	}
	writeErr(w, http.StatusNotFound, "frontend not found")
}

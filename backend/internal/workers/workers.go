package workers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"playme/internal/config"
	"playme/internal/mpv"
	"playme/internal/redisx"
)

type Manager struct {
	rdb     *redis.Client
	cfg     config.Config
	player  *mpv.Player
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	mu        sync.Mutex
	stopped   bool
	index     int
	shuffle   bool
	advanceMu sync.Mutex
}

func NewManager(rdb *redis.Client, cfg config.Config, player *mpv.Player) *Manager {
	m := &Manager{rdb: rdb, cfg: cfg, player: player}
	// reproduccion continua: mpv avisa cuando una pista llega a su fin
	player.SetEndHandler(m.autoAdvance)
	return m
}

// downloadDir resuelve el directorio configurado en /api/v1/settings en cada
// descarga; cfg.DownloadDir queda como valor inicial si aun no hay ajustes.
func (m *Manager) downloadDir(ctx context.Context) string {
	dir := m.cfg.DownloadDir
	raw, err := m.rdb.Get(ctx, redisx.KeySettings).Result()
	if err != nil || raw == "" {
		return dir
	}
	var settings map[string]interface{}
	if json.Unmarshal([]byte(raw), &settings) != nil {
		return dir
	}
	if v, ok := settings["download_dir"].(string); ok && strings.TrimSpace(v) != "" {
		dir = v
	}
	return dir
}

func (m *Manager) Start(ctx context.Context) {
	cctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	_ = m.rdb.XGroupCreateMkStream(cctx, redisx.StreamDownloads, redisx.ConsumerGroup, "0").Err()
	if raw, err := m.rdb.Get(cctx, redisx.KeyShuffle).Result(); err == nil {
		m.mu.Lock()
		m.shuffle = raw == "1" || raw == "true"
		m.mu.Unlock()
	}
	m.wg.Add(1)
	go m.loop(cctx)
}

func (m *Manager) Stop() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *Manager) loop(ctx context.Context) {
	defer m.wg.Done()
	consumer := fmt.Sprintf("worker-%d", os.Getpid())
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		streams, err := m.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    redisx.ConsumerGroup,
			Consumer: consumer,
			Streams:  []string{redisx.StreamDownloads, ">"},
			Count:    1,
			Block:    2 * time.Second,
		}).Result()
		if err != nil {
			if err == redis.Nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}
		for _, s := range streams {
			for _, msg := range s.Messages {
				m.process(ctx, msg)
				_ = m.rdb.XAck(ctx, redisx.StreamDownloads, redisx.ConsumerGroup, msg.ID).Err()
			}
		}
	}
}

func (m *Manager) process(ctx context.Context, msg redis.XMessage) {
	id, _ := msg.Values["id"].(string)
	url, _ := msg.Values["url"].(string)
	format, _ := msg.Values["format"].(string)
	quality, _ := msg.Values["quality"].(string)
	videoID, _ := msg.Values["video_id"].(string)
	title, _ := msg.Values["title"].(string)
	channel, _ := msg.Values["channel"].(string)
	thumbnail, _ := msg.Values["thumbnail"].(string)
	if format == "" {
		format = "mp3"
	}
	if quality == "" {
		quality = "0"
	}
	if url == "" && videoID != "" {
		url = "https://www.youtube.com/watch?v=" + videoID
	}
	if id == "" {
		id = videoID
	}
	// hardening: url/format/quality vienen del cliente y se pasan a yt-dlp
	// como argv; una url que empiece por '-' o campos con caracteres raros
	// podrian interpretarse como flags de yt-dlp.
	if strings.HasPrefix(url, "-") {
		m.fail(ctx, id, "invalid url")
		return
	}
	if !campoSeguro(format) || !campoSeguro(quality) {
		m.fail(ctx, id, "invalid format/quality")
		return
	}

	if _, err := exec.LookPath("yt-dlp"); err != nil {
		m.fail(ctx, id, "yt-dlp not found")
		return
	}

	downloadDir := m.downloadDir(ctx)
	_ = os.MkdirAll(downloadDir, 0o755)
	m.updateDownload(ctx, id, map[string]interface{}{
		"id": id, "video_id": videoID, "title": title, "channel": channel,
		"thumbnail": thumbnail, "status": "downloading", "progress": 0,
	})
	m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "downloading", "progress": 0})

	outTpl := filepath.Join(downloadDir, "%(title)s.%(ext)s")
	cmd := exec.CommandContext(ctx, "yt-dlp", "-x", "--audio-format", format, "--audio-quality", quality, "-o", outTpl, "--newline", url)
	var tailMu sync.Mutex
	tail := ""
	cmd.Stderr = writerFunc(func(b []byte) (int, error) {
		tailMu.Lock()
		tail = (tail + string(b))[max(0, len(tail)+len(b)-600):]
		tailMu.Unlock()
		return len(b), nil
	})
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.fail(ctx, id, err.Error())
		return
	}
	if err := cmd.Start(); err != nil {
		m.fail(ctx, id, err.Error())
		return
	}

	re := regexp.MustCompile(`(\d+(?:\.\d+)?)%`)
	sc := bufio.NewScanner(stdout)
	lastPct := -1
	for sc.Scan() {
		line := sc.Text()
		if mm := re.FindStringSubmatch(line); len(mm) == 2 {
			var pct float64
			fmt.Sscanf(mm[1], "%f", &pct)
			if int(pct) != lastPct {
				lastPct = int(pct)
				m.updateDownload(ctx, id, map[string]interface{}{"progress": pct, "status": "downloading"})
				m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "downloading", "progress": pct})
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		tailMu.Lock()
		detalle := tail
		tailMu.Unlock()
		if detalle == "" {
			m.fail(ctx, id, err.Error())
		} else {
			m.fail(ctx, id, err.Error()+": "+detalle)
		}
		return
	}

	m.updateDownload(ctx, id, map[string]interface{}{"status": "completed", "progress": 100})
	m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "completed", "progress": 100})

	catalogEntry := map[string]interface{}{
		"video_id": videoID, "title": title, "channel": channel,
		"thumbnail": thumbnail, "path": downloadDir, "format": format,
		"completed_at": time.Now().UTC().Format(time.RFC3339),
	}
	b, _ := json.Marshal(catalogEntry)
	_ = m.rdb.HSet(ctx, redisx.KeyCatalog, id, string(b)).Err()

	_, _ = m.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: redisx.StreamHistory,
		Values: map[string]interface{}{
			"video_id": videoID, "title": title, "channel": channel,
			"played_at": time.Now().UTC().Format(time.RFC3339),
		},
	}).Result()
}

func (m *Manager) fail(ctx context.Context, id, msg string) {
	m.updateDownload(ctx, id, map[string]interface{}{"status": "error", "error": msg})
	m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "error", "error": msg})
}

func (m *Manager) updateDownload(ctx context.Context, id string, fields map[string]interface{}) {
	if id == "" {
		return
	}
	raw, err := m.rdb.HGet(ctx, redisx.KeyDownloads, id).Result()
	cur := map[string]interface{}{}
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &cur)
	}
	for k, v := range fields {
		cur[k] = v
	}
	b, _ := json.Marshal(cur)
	_ = m.rdb.HSet(ctx, redisx.KeyDownloads, id, string(b)).Err()
}

func (m *Manager) publish(ctx context.Context, event string, payload map[string]interface{}) {
	b, _ := json.Marshal(map[string]interface{}{"event": event, "data": payload})
	_ = m.rdb.Publish(ctx, redisx.ChannelEvents, string(b)).Err()
}

func (m *Manager) Enqueue(ctx context.Context, payload map[string]interface{}) (string, error) {
	id, _ := payload["id"].(string)
	if id == "" {
		id = fmt.Sprintf("dl-%d", time.Now().UnixNano())
		payload["id"] = id
	}
	payload["status"] = "queued"
	payload["progress"] = 0
	b, _ := json.Marshal(payload)
	if err := m.rdb.HSet(ctx, redisx.KeyDownloads, id, string(b)).Err(); err != nil {
		return "", err
	}
	values := map[string]interface{}{"id": id}
	for _, k := range []string{"url", "video_id", "title", "channel", "thumbnail", "quality", "format"} {
		if v, ok := payload[k]; ok {
			values[k] = fmt.Sprint(v)
		}
	}
	if _, err := m.rdb.XAdd(ctx, &redis.XAddArgs{Stream: redisx.StreamDownloads, Values: values}).Result(); err != nil {
		return "", err
	}
	m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "queued", "progress": 0})
	return id, nil
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	if err := m.rdb.HDel(ctx, redisx.KeyDownloads, id).Err(); err != nil {
		return err
	}
	m.publish(ctx, "download", map[string]interface{}{"id": id, "status": "deleted"})
	return nil
}

func (m *Manager) List(ctx context.Context) ([]map[string]interface{}, error) {
	vals, err := m.rdb.HGetAll(ctx, redisx.KeyDownloads).Result()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(vals))
	for _, v := range vals {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(v), &m); err == nil {
			out = append(out, m)
		}
	}
	return out, nil
}

func (m *Manager) Get(ctx context.Context, id string) (map[string]interface{}, error) {
	raw, err := m.rdb.HGet(ctx, redisx.KeyDownloads, id).Result()
	if err != nil {
		return nil, err
	}
	var item map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return nil, err
	}
	return item, nil
}

func (m *Manager) PublishEvent(ctx context.Context, event string, payload map[string]interface{}) {
	m.publish(ctx, event, payload)
}

func (m *Manager) PublishPlayer(ctx context.Context, payload map[string]interface{}) {
	b, _ := json.Marshal(payload)
	_ = m.rdb.Publish(ctx, redisx.ChannelPlayer, string(b)).Err()
	m.publish(ctx, "player", payload)
}

func (m *Manager) Player() *mpv.Player { return m.player }

func (m *Manager) Redis() *redis.Client { return m.rdb }

func (m *Manager) Config() config.Config { return m.cfg }

var reCampoSeguro = regexp.MustCompile(`^[a-zA-Z0-9]{1,12}$`)

func campoSeguro(s string) bool { return reCampoSeguro.MatchString(s) }

func (m *Manager) HasYtDlp() bool {
	_, err := exec.LookPath("yt-dlp")
	return err == nil
}

func (m *Manager) Search(ctx context.Context, q string, limit int) ([]map[string]interface{}, error) {
	if !m.HasYtDlp() {
		return nil, fmt.Errorf("yt-dlp not found")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	query := fmt.Sprintf("ytsearch%d:%s", limit, q)
	cmd := exec.CommandContext(ctx, "yt-dlp", query, "--dump-single-json", "--flat-playlist")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Entries []struct {
			ID        string  `json:"id"`
			Title     string  `json:"title"`
			Channel   string  `json:"channel"`
			Uploader  string  `json:"uploader"`
			Duration  float64 `json:"duration"`
			Thumbnail string  `json:"thumbnail"`
			URL       string  `json:"url"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}
	results := make([]map[string]interface{}, 0, len(parsed.Entries))
	for _, e := range parsed.Entries {
		ch := e.Channel
		if ch == "" {
			ch = e.Uploader
		}
		url := e.URL
		if url == "" && e.ID != "" {
			url = "https://www.youtube.com/watch?v=" + e.ID
		}
		results = append(results, map[string]interface{}{
			"video_id": e.ID, "title": e.Title, "channel": ch,
			"duration": e.Duration, "thumbnail": e.Thumbnail, "url": url,
		})
	}
	return results, nil
}

func (m *Manager) PlayTrack(ctx context.Context, track map[string]interface{}) error {
	if !m.player.Available() {
		if err := m.player.Start(ctx); err != nil {
			return fmt.Errorf("mpv not available: %w", err)
		}
	}
	url, _ := track["url"].(string)
	if url == "" {
		if vid, _ := track["video_id"].(string); vid != "" {
			url = "https://www.youtube.com/watch?v=" + vid
		}
	}
	if url == "" {
		return fmt.Errorf("track has no url")
	}
	// Si la pista ya se descargo, se reproduce el archivo local (no depende del
	// stream de YouTube, que en mpv se queda esperando el formato).
	titulo, _ := track["title"].(string)
	formato, _ := track["format"].(string)
	if formato == "" {
		formato = "mp3"
	}
	// un titulo con separadores o ".." podria salir del directorio de
	// descargas (path traversal): en ese caso se reproduce el stream remoto.
	if titulo != "" && !strings.ContainsAny(titulo, "/\\") && !strings.Contains(titulo, "..") {
		local := filepath.Join(m.cfg.DownloadDir, titulo+"."+formato)
		if _, err := os.Stat(local); err == nil {
			url = local
		} else if mallas, err := filepath.Glob(filepath.Join(m.cfg.DownloadDir, "*.mp3")); err == nil {
			for _, f := range mallas {
				if strings.HasPrefix(filepath.Base(f), titulo) {
					url = f
					break
				}
			}
		}
	}
	m.player.SetCurrent(track)
	if err := m.player.Load(url); err != nil {
		return err
	}
	m.PublishPlayer(ctx, map[string]interface{}{"status": "playing", "current_track": track})
	return nil
}

// colaItems lee la cola persistida en iavi:playme:queue.
func (m *Manager) colaItems(ctx context.Context) []map[string]interface{} {
	raw, err := m.rdb.Get(ctx, redisx.KeyQueue).Result()
	if err != nil || raw == "" {
		return nil
	}
	var items []map[string]interface{}
	if json.Unmarshal([]byte(raw), &items) != nil {
		return nil
	}
	return items
}

// PlayIndex reproduce el elemento i de la cola (0 si esta fuera de rango).
// OnQueueRemoved ajusta el indice cuando se borra una pista de la cola: si se
// borro una anterior o la actual, el indice baja (al borrar la actual, play
// retoma la que ocupa su lugar); si queda fuera de rango vuelve a 0.
func (m *Manager) OnQueueRemoved(removed, restantes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if restantes <= 0 {
		m.index = 0
		return
	}
	if removed <= m.index {
		m.index--
	}
	if m.index < 0 {
		m.index = 0
	}
	if m.index >= restantes {
		m.index = restantes - 1
	}
}

// ResetIndex vuelve a la primera pista (la cola se reemplazo o vacio).
func (m *Manager) ResetIndex() {
	m.mu.Lock()
	m.index = 0
	m.mu.Unlock()
}

func (m *Manager) PlayIndex(ctx context.Context, i int) error {
	items := m.colaItems(ctx)
	if len(items) == 0 {
		return fmt.Errorf("la cola esta vacia")
	}
	if i < 0 || i >= len(items) {
		i = 0
	}
	m.mu.Lock()
	m.index = i
	m.mu.Unlock()
	return m.PlayTrack(ctx, items[i])
}

func (m *Manager) SetIndex(i int) {
	m.mu.Lock()
	m.index = i
	m.mu.Unlock()
}

// Index expone el indice actual de cola para que la API pueda devolverlo y
// los clientes conserven la pista activa al reordenar o barajar.
func (m *Manager) Index() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.index
}

// Shuffle indica si el modo aleatorio esta activo.
func (m *Manager) Shuffle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shuffle
}

// autoAdvance engancha el fin natural de una pista con la cola: en modo
// aleatorio salta a otra pista cualquiera (nunca para por fin de lista) y en
// secuencial avanza a la siguiente, parando al final de la lista.
func (m *Manager) autoAdvance() {
	if !m.advanceMu.TryLock() {
		return
	}
	defer m.advanceMu.Unlock()
	// si ya suena o se esta cargando otra pista, el eof quedo superado por una
	// accion del usuario (next/play/...) y no hay que avanzar dos veces
	if st := m.player.Snapshot(); st.Status == "playing" || st.Status == "loading" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	items := m.colaItems(ctx)
	if len(items) == 0 {
		return
	}
	m.mu.Lock()
	idx := m.index
	shuffle := m.shuffle
	m.mu.Unlock()
	next := -1
	if shuffle {
		if len(items) == 1 {
			next = 0
		} else if idx >= 0 && idx < len(items) {
			// cualquier pista menos la que acaba de sonar
			next = rand.Intn(len(items) - 1)
			if next >= idx {
				next++
			}
		} else {
			next = rand.Intn(len(items))
		}
	} else if idx+1 < len(items) {
		next = idx + 1
	}
	if next < 0 {
		// ultima de la lista en modo secuencial: parar (mpv ya quedo idle)
		return
	}
	if err := m.PlayIndex(ctx, next); err != nil {
		return
	}
	// persistir el indice para que el frontend y un reinicio vean la realidad
	_ = m.rdb.Set(ctx, redisx.KeyQueueIndex, strconv.Itoa(next), 0).Err()
	m.PublishEvent(ctx, "queue", map[string]interface{}{"current_index": next})
}

func (m *Manager) Control(ctx context.Context, action string, value float64) error {
	// shuffle es un modo del gestor, no una orden a mpv: no debe arrancarlo
	if strings.EqualFold(action, "shuffle") {
		on := value >= 0.5
		m.mu.Lock()
		m.shuffle = on
		m.mu.Unlock()
		val := "0"
		if on {
			val = "1"
		}
		_ = m.rdb.Set(ctx, redisx.KeyShuffle, val, 0).Err()
		return nil
	}
	// mpv perezoso: si no esta vivo (arranque fallido, stop previo, crash) se
	// levanta otra vez antes de atender la orden
	if !m.player.Available() {
		if err := m.player.Start(ctx); err != nil {
			return fmt.Errorf("mpv not available: %w", err)
		}
	}
	switch strings.ToLower(action) {
	case "play":
		// si mpv esta idle (nada cargado) se carga el track actual de la cola
		if m.player.IsIdle() {
			if err := m.PlayIndex(ctx, m.index); err != nil {
				return err
			}
		}
		return m.player.Play()
	case "pause":
		return m.player.Pause()
	case "stop":
		return m.player.Stop()
	case "seek":
		return m.player.Seek(value)
	case "volume":
		// 0-100 con clamp; el estado lo refleja el observe_property de mpv
		if value < 0 {
			value = 0
		}
		if value > 100 {
			value = 100
		}
		return m.player.SetVolume(value)
	case "next":
		return m.PlayIndex(ctx, m.index+1)
	case "prev":
		return m.PlayIndex(ctx, m.index-1)
	default:
		return fmt.Errorf("unknown action: %s", action)
	}
}

// writerFunc adapta una funcion a io.Writer (para capturar stderr sin buffer fijo).
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

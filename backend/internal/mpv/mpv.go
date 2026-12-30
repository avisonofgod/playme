package mpv

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type State struct {
	Status   string                 `json:"status"`
	Current  map[string]interface{} `json:"current_track"`
	Position float64                `json:"position"`
	Duration float64                `json:"duration"`
	Volume   float64                `json:"volume"`
	Playing  bool                   `json:"playing"`
}

type Player struct {
	stateDir  string
	sock      string
	mu        sync.Mutex
	cmd       *exec.Cmd
	conn      net.Conn
	state     State
	available bool
	onEndFile func()
}

// CleanStaleSockets elimina los sockets mpv-*.sock del directorio de estado
// cuyo pid (codificado en el nombre) ya no existe: restos de daemons que
// murieron sin pasar por Shutdown. EPERM significa que el proceso existe pero
// es de otro usuario, asi que ese socket se conserva.
func CleanStaleSockets(stateDir string) {
	matches, err := filepath.Glob(filepath.Join(stateDir, "mpv-*.sock"))
	if err != nil {
		return
	}
	self := os.Getpid()
	for _, f := range matches {
		base := filepath.Base(f)
		var pid int
		if _, err := fmt.Sscanf(base, "mpv-%d.sock", &pid); err != nil || pid <= 0 {
			continue
		}
		if pid == self {
			continue
		}
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			_ = os.Remove(f)
		}
	}
}

func New(stateDir string) *Player {
	if stateDir == "" {
		stateDir = "/tmp"
	}
	CleanStaleSockets(stateDir)
	return &Player{
		stateDir: stateDir,
		// socket por proceso: un mpv huerfano de un daemon anterior no choca
		sock:  filepath.Join(stateDir, fmt.Sprintf("mpv-%d.sock", os.Getpid())),
		state: State{Status: "stopped", Volume: 100},
	}
}

func (p *Player) Available() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.available
}

// SetEndHandler registra el callback que se invoca cuando una pista termina
// de forma natural (end-file eof): es el gancho de la reproduccion continua.
func (p *Player) SetEndHandler(fn func()) {
	p.mu.Lock()
	p.onEndFile = fn
	p.mu.Unlock()
}

func (p *Player) Start(ctx context.Context) error {
	if _, err := exec.LookPath("mpv"); err != nil {
		return fmt.Errorf("mpv not found: %w", err)
	}
	_ = os.MkdirAll(p.stateDir, 0o755)
	_ = os.Remove(p.sock)
	// --ytdl-format=bestaudio: sin esto yt-dlp resuelve video 1080p y la pista
	// tarda 10-20 s en arrancar (el usuario lo ve como "no reproduce").
	cmd := exec.Command("mpv", "--no-video", "--idle=yes", "--audio-display=no",
		"--ytdl-format=bestaudio/best", "--cache=yes",
		"--input-ipc-server="+p.sock)
	// log de mpv (sin esto sus errores se pierden en /dev/null y no se puede diagnosticar)
	if lf, err := os.OpenFile(filepath.Join(p.stateDir, "mpv.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		cmd.Stdout = lf
		cmd.Stderr = lf
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p.mu.Lock()
	p.cmd = cmd
	p.mu.Unlock()

	// reaper: sin Wait() un mpv muerto quedaba zombie y available quedaba
	// en true aunque el proceso ya no existiera.
	go func(c *exec.Cmd) {
		_ = c.Wait()
		p.mu.Lock()
		if p.cmd == c {
			p.available = false
			p.conn = nil
			p.state.Playing = false
			p.state.Status = "stopped"
		}
		p.mu.Unlock()
	}(cmd)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(p.sock); err == nil {
			conn, err := net.Dial("unix", p.sock)
			if err == nil {
				p.mu.Lock()
				p.conn = conn
				p.available = true
				p.mu.Unlock()
				go p.readLoop(conn)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("mpv ipc socket timeout")
}

func (p *Player) readLoop(conn net.Conn) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var msg map[string]interface{}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		p.handleEvent(msg)
	}
	// la conexion persistente murio (mpv cayo o se reinicio): marcar no
	// disponible para que el arranque perezoso de Control/PlayTrack lo
	// levante de nuevo; antes available quedaba true para siempre y el
	// reproductor moria hasta reiniciar el daemon.
	p.mu.Lock()
	if p.conn == conn {
		p.conn = nil
	}
	p.available = false
	p.state.Playing = false
	p.state.Status = "stopped"
	p.mu.Unlock()
}

func (p *Player) handleEvent(msg map[string]interface{}) {
	event, _ := msg["event"].(string)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch event {
	case "start-file":
		p.state.Status = "playing"
		p.state.Playing = true
	case "pause":
		p.state.Playing = false
		p.state.Status = "paused"
	case "unpause":
		p.state.Playing = true
		p.state.Status = "playing"
	case "end-file":
		// al reemplazar/un redirect tambien llega end-file: solo "eof"/"error"
		// significan que la reproduccion termino de verdad
		razon, _ := msg["reason"].(string)
		if razon == "" || razon == "eof" || razon == "error" || razon == "quit" {
			p.state.Playing = false
			p.state.Status = "stopped"
			p.state.Position = 0
			if (razon == "" || razon == "eof") && p.onEndFile != nil {
				cb := p.onEndFile
				// en goroutine propia: el callback acaba cargando otra pista y
				// necesita el mutex que handleEvent tiene tomado aqui
				go cb()
			}
		}
	case "property-change":
		name, _ := msg["name"].(string)
		data, _ := msg["data"].(float64)
		switch name {
		case "time-pos":
			p.state.Position = data
		case "duration":
			p.state.Duration = data
		case "volume":
			p.state.Volume = data
		}
	}
}

func (p *Player) send(cmd []interface{}) error {
	// Conexion nueva por comando: si mpv se reinicio o el socket se reemplazo,
	// la conexion vieja queda muerta y el comando se perdia en silencio.
	b, err := json.Marshal(map[string]interface{}{"command": cmd})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	conn, err := net.DialTimeout("unix", p.sock, 2*time.Second)
	if err != nil {
		return fmt.Errorf("mpv ipc: %w", err)
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(b); err != nil {
		return fmt.Errorf("mpv ipc: %w", err)
	}
	return nil
}

// sendMain escribe por la conexion persistente (la que lee readLoop).
func (p *Player) sendMain(cmd []interface{}) error {
	p.mu.Lock()
	conn := p.conn
	p.mu.Unlock()
	if conn == nil {
		return errors.New("mpv not connected")
	}
	b, err := json.Marshal(map[string]interface{}{"command": cmd})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = conn.Write(b)
	return err
}

func (p *Player) Load(url string) error {
	// observe_property: sin esto mpv no emite property-change y position/duration
	// se quedaban en 0 en /api/v1/player/state
	// observe_property debe ir por la conexion persistente (p.conn): si se envia
	// por una conexion efimera, al cerrarla mpv cancela la observacion y no
	// llegan los property-change (position/duration quedaban en 0).
	for _, prop := range []interface{}{"time-pos", "duration", "pause", "volume"} {
		_ = p.sendMain([]interface{}{"observe_property", propInterfaceID(prop), prop})
	}
	if err := p.send([]interface{}{"loadfile", url, "replace"}); err != nil {
		return err
	}
	// loadfile no limpia el pause: si mpv venia pausado (pause/next tras una
	// pausa), la pista nueva quedaba cargada pero (Paused) y sin sonido.
	if err := p.send([]interface{}{"set_property", "pause", false}); err != nil {
		return err
	}
	p.mu.Lock()
	// "loading": la pista aun se resuelve con yt-dlp (10-13 s); la UI lo
	// muestra en vez de un 0:00 que parece colgado.
	p.state.Status = "loading"
	p.state.Playing = true
	p.state.Duration = 0
	p.state.Position = 0
	p.mu.Unlock()
	return nil
}

// IsIdle pregunta a mpv si no tiene nada cargado (para recargar la cola al play).
// mpv mezcla eventos y respuestas en el socket: se busca la respuesta con
// request_id propio; leer solo la primera linea daba falsos "no idle".
func (p *Player) IsIdle() bool {
	b, _ := json.Marshal(map[string]interface{}{
		"command":    []interface{}{"get_property", "idle-active"},
		"request_id": 9001,
	})
	b = append(b, '\n')
	conn, err := net.DialTimeout("unix", p.sock, 2*time.Second)
	if err != nil {
		return true
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(b); err != nil {
		return true
	}
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		var msg map[string]interface{}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		if _, esEvento := msg["event"]; esEvento {
			continue
		}
		rid, _ := msg["request_id"].(float64)
		if int(rid) != 9001 {
			continue
		}
		idle, _ := msg["data"].(bool)
		return idle
	}
	return true
}

// propInterfaceID asigna un id numerico fijo por propiedad observada.
func propInterfaceID(prop interface{}) int {
	switch prop {
	case "time-pos":
		return 1
	case "duration":
		return 2
	case "pause":
		return 3
	case "volume":
		return 4
	default:
		return 9
	}
}

func (p *Player) Play() error {
	if err := p.send([]interface{}{"set_property", "pause", false}); err != nil {
		return err
	}
	p.mu.Lock()
	p.state.Playing = true
	p.state.Status = "playing"
	p.mu.Unlock()
	return nil
}

func (p *Player) Pause() error {
	if err := p.send([]interface{}{"set_property", "pause", true}); err != nil {
		return err
	}
	p.mu.Lock()
	p.state.Playing = false
	p.state.Status = "paused"
	p.mu.Unlock()
	return nil
}

func (p *Player) Stop() error {
	// Solo detiene la reproduccion: mpv sigue vivo en --idle para el siguiente play.
	if err := p.send([]interface{}{"stop"}); err != nil {
		return err
	}
	p.mu.Lock()
	p.state.Playing = false
	p.state.Status = "stopped"
	p.mu.Unlock()
	return nil
}

func (p *Player) Seek(seconds float64) error {
	return p.send([]interface{}{"seek", seconds, "absolute"})
}

func (p *Player) SetVolume(v float64) error {
	return p.send([]interface{}{"set_property", "volume", v})
}

// Shutdown termina el proceso mpv (Stop solo detiene la reproduccion): sin
// esto cada reinicio del daemon dejaba un mpv huerfano corriendo.
func (p *Player) Shutdown() {
	// el socket es nuestro: se borra siempre al apagar limpiamente, aunque mpv
	// ya hubiera muerto o ignorara el quit
	defer func() { _ = os.Remove(p.sock) }()
	_ = p.send([]interface{}{"quit"})
	p.mu.Lock()
	cmd := p.cmd
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	// el reaper de Start reapa el proceso; aqui solo esperamos un poco y
	// forzamos Kill si mpv ignora el quit
	for i := 0; i < 20; i++ {
		if cmd.ProcessState != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
}

// Sync refresca el estado preguntando a mpv por IPC. Los property-change del
// readLoop pueden perderse (conexion persistente caida tras un reload de mpv):
// sin esto /player/state se queda en 0:00 aunque mpv este sonando.
func (p *Player) Sync() {
	if !p.Available() {
		return
	}
	props := []struct {
		id   int
		name string
	}{
		{9101, "time-pos"}, {9102, "duration"}, {9103, "volume"},
		{9104, "pause"}, {9105, "idle-active"},
	}
	conn, err := net.DialTimeout("unix", p.sock, 400*time.Millisecond)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(700 * time.Millisecond))
	for _, pr := range props {
		b, _ := json.Marshal(map[string]interface{}{
			"command": []interface{}{"get_property", pr.name}, "request_id": pr.id,
		})
		if _, err := conn.Write(append(b, '\n')); err != nil {
			return
		}
	}
	vals := map[int]float64{}
	pausa, idle := false, false
	recibidas := 0
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var msg map[string]interface{}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		if _, esEvento := msg["event"]; esEvento {
			continue
		}
		rid, _ := msg["request_id"].(float64)
		if rid == 9104 {
			pausa, _ = msg["data"].(bool)
			continue
		}
		if rid == 9105 {
			idle, _ = msg["data"].(bool)
			continue
		}
		if d, ok := msg["data"].(float64); ok {
			vals[int(rid)] = d
		}
		recibidas++
		if recibidas >= len(props) {
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if pos, ok := vals[9101]; ok {
		p.state.Position = pos
	}
	if dur, ok := vals[9102]; ok {
		p.state.Duration = dur
	}
	if vol, ok := vals[9103]; ok {
		p.state.Volume = vol
	}
	switch {
	case idle:
		p.state.Status = "stopped"
		p.state.Playing = false
	case pausa:
		p.state.Status = "paused"
		p.state.Playing = false
	default:
		p.state.Playing = true
		if p.state.Duration > 0 {
			p.state.Status = "playing"
		}
	}
}

func (p *Player) Snapshot() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *Player) SetCurrent(track map[string]interface{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state.Current = track
}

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
}

func New(stateDir string) *Player {
	if stateDir == "" {
		stateDir = "/tmp"
	}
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

func (p *Player) Start(ctx context.Context) error {
	if _, err := exec.LookPath("mpv"); err != nil {
		return fmt.Errorf("mpv not found: %w", err)
	}
	_ = os.MkdirAll(p.stateDir, 0o755)
	_ = os.Remove(p.sock)
	cmd := exec.Command("mpv", "--no-video", "--idle=yes", "--input-ipc-server="+p.sock)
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
	p.mu.Lock()
	p.state.Status = "playing"
	p.state.Playing = true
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
	default:
		return 3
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

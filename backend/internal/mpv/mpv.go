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
		sock:     filepath.Join(stateDir, "mpv.sock"),
		state:    State{Status: "stopped", Volume: 100},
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
		p.state.Playing = false
		p.state.Status = "stopped"
		p.state.Position = 0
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
	if err := p.send([]interface{}{"loadfile", url, "replace"}); err != nil {
		return err
	}
	p.mu.Lock()
	p.state.Status = "playing"
	p.state.Playing = true
	p.mu.Unlock()
	return nil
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
	p.mu.Lock()
	conn := p.conn
	cmd := p.cmd
	p.conn = nil
	p.cmd = nil
	p.available = false
	p.state.Playing = false
	p.state.Status = "stopped"
	p.mu.Unlock()
	if conn != nil {
		_, _ = conn.Write([]byte("{\"command\":[\"quit\"]}\n"))
		_ = conn.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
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

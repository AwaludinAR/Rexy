// Package sysproxy points the computer's proxy settings at rexy and puts the
// old ones back.
package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

var (
	ErrInUse    = errors.New("the system proxy already points at a running rexy")
	ErrNotInUse = errors.New("the system proxy was not changed by rexy")
)

// System is the proxy configuration of one operating system.
type System interface {
	// Read returns settings that only Restore understands.
	Read() (json.RawMessage, error)
	// Use sends HTTP and HTTPS to addr, except for bypass and local networks.
	Use(addr string, bypass []string) error
	Restore(settings json.RawMessage) error
	// Matches reports whether there is nothing left to restore.
	Matches(settings json.RawMessage) (bool, error)
}

// Manager keeps the old settings in a file, so that they survive a crash.
type Manager struct {
	Path   string
	System System
}

type saved struct {
	Addr     string          `json:"addr"`
	Settings json.RawMessage `json:"settings"`
}

// Use fails with ErrInUse while another rexy is in charge. It restores what a
// crashed one left behind first, or its address would be saved as the old one.
func (m *Manager) Use(addr string, bypass []string) error {
	os.Remove(m.stopPath())
	if old, err := m.load(); err == nil {
		if answers(old.Addr) {
			return ErrInUse
		}
		if err := m.Restore(); err != nil {
			return err
		}
	} else if !errors.Is(err, ErrNotInUse) {
		return err
	}
	settings, err := m.System.Read()
	if err != nil {
		return err
	}
	if err := m.save(saved{Addr: addr, Settings: settings}); err != nil {
		return err
	}
	if err := m.System.Use(addr, bypass); err != nil {
		return errors.Join(err, m.Restore())
	}
	return nil
}

// Restore keeps the file if it fails, so it can be tried again.
func (m *Manager) Restore() error {
	old, err := m.load()
	if err != nil {
		return err
	}
	// Changing nothing may still need an administrator password.
	if done, err := m.System.Matches(old.Settings); err != nil || !done {
		if err := m.System.Restore(old.Settings); err != nil {
			return fmt.Errorf("restore the system proxy: %w", err)
		}
	}
	os.Remove(m.stopPath())
	// Another rexy may have restored the same settings in the meantime.
	if err := os.Remove(m.Path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Disconnect lets a running rexy restore the settings, because it may already
// have the rights. If none answers in time, it restores them itself.
func (m *Manager) Disconnect() error {
	old, err := m.load()
	if err != nil {
		return err
	}
	if answers(old.Addr) {
		if err := os.WriteFile(m.stopPath(), nil, 0o600); err != nil {
			return err
		}
		for range 100 {
			time.Sleep(100 * time.Millisecond)
			if _, err := m.load(); errors.Is(err, ErrNotInUse) {
				return nil
			}
		}
	}
	return m.Restore()
}

// StopRequested reports whether Disconnect waits for this rexy.
func (m *Manager) StopRequested() bool {
	_, err := os.Stat(m.stopPath())
	return err == nil
}

func (m *Manager) stopPath() string { return m.Path + ".stop" }

// Uses reports whether the system proxy still belongs to addr. A file that
// can't be read counts as yes, or the caller would leave without restoring.
func (m *Manager) Uses(addr string) bool {
	old, err := m.load()
	if err != nil {
		return !errors.Is(err, ErrNotInUse)
	}
	return old.Addr == addr
}

func (m *Manager) load() (saved, error) {
	var s saved
	data, err := os.ReadFile(m.Path)
	if errors.Is(err, os.ErrNotExist) {
		return s, ErrNotInUse
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", m.Path, err)
	}
	return s, nil
}

// save writes a temporary file first, so a crash can't leave half of one. Link
// fails if another rexy got there in the meantime.
func (m *Manager) save(s saved) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(m.Path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), m.Path); errors.Is(err, os.ErrExist) {
		return ErrInUse
	} else if err != nil {
		return err
	}
	return nil
}

func answers(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

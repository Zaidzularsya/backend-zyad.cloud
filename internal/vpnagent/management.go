package vpnagent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// management is one connection to the OpenVPN management socket. OpenVPN
// serves a single client at a time, so connections are kept short.
type management struct {
	conn        net.Conn
	in          *bufio.Scanner
	readTimeout time.Duration
	stop        func() bool
}

func dialManagement(ctx context.Context, socket string, readTimeout time.Duration) (*management, error) {
	conn, err := (&net.Dialer{Timeout: readTimeout}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	m := &management{conn: conn, in: bufio.NewScanner(conn), readTimeout: readTimeout}
	// Closing unblocks a pending read when the cycle is cancelled.
	m.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	greeting, err := m.rawLine()
	if err == nil && !strings.HasPrefix(greeting, ">INFO:") {
		err = errors.New("unexpected greeting")
	}
	if err != nil {
		m.close()
		return nil, err
	}
	return m, nil
}

func (m *management) close() {
	m.stop()
	_ = m.conn.Close()
}

func (m *management) rawLine() (string, error) {
	if err := m.conn.SetReadDeadline(time.Now().Add(m.readTimeout)); err != nil {
		return "", err
	}
	if !m.in.Scan() {
		if err := m.in.Err(); err != nil {
			return "", err
		}
		return "", errors.New("connection closed by OpenVPN")
	}
	return m.in.Text(), nil // Scan strips the line ending, "\r\n" included
}

// line returns the next reply line, passing over asynchronous ">" messages.
func (m *management) line() (string, error) {
	for {
		s, err := m.rawLine()
		if err != nil || !strings.HasPrefix(s, ">") {
			return s, err
		}
	}
}

func (m *management) send(command string) error {
	if err := m.conn.SetWriteDeadline(time.Now().Add(m.readTimeout)); err != nil {
		return err
	}
	_, err := m.conn.Write([]byte(command + "\n"))
	return err
}

// session is one CLIENT_LIST row. Address is empty until OpenVPN assigned one.
type session struct {
	Name, Address string
	Since         int64 // unix seconds
}

func (m *management) sessions() ([]session, error) {
	if err := m.send("status 2"); err != nil {
		return nil, err
	}
	var out []session
	name, address, since := -1, -1, -1 // columns, named by the HEADER row
	for {
		s, err := m.line()
		if err != nil {
			return nil, err
		}
		if s == "END" {
			break
		}
		if strings.HasPrefix(s, "ERROR:") {
			return nil, errors.New("status was refused: " + s)
		}
		if columns, ok := strings.CutPrefix(s, "HEADER,CLIENT_LIST,"); ok {
			for i, c := range strings.Split(columns, ",") {
				switch c {
				case "Common Name":
					name = i
				case "Virtual Address":
					address = i
				case "Connected Since (time_t)":
					since = i
				}
			}
			continue
		}
		row, ok := strings.CutPrefix(s, "CLIENT_LIST,")
		if !ok {
			continue
		}
		fields := strings.Split(row, ",")
		if name < 0 || address < 0 || since < 0 || len(fields) <= max(name, address, since) {
			return nil, errors.New("status has an unexpected format")
		}
		at, err := strconv.ParseInt(fields[since], 10, 64)
		if err != nil {
			return nil, errors.New("status has an unexpected format")
		}
		out = append(out, session{Name: fields[name], Address: fields[address], Since: at})
	}
	if name < 0 || address < 0 || since < 0 {
		return nil, errors.New("status has no client list")
	}
	return out, nil
}

// errRefused marks an ERROR reply: the connection itself is still usable.
var errRefused = errors.New("refused")

// kill ends every session of a peer. A session that is already gone is a
// success. The name pattern also keeps a second command out of the line.
func (m *management) kill(name string) error {
	if !peerNamePattern.MatchString(name) {
		return fmt.Errorf("%w: invalid peer name", errRefused)
	}
	if err := m.send("kill " + name); err != nil {
		return err
	}
	s, err := m.line()
	switch {
	case err != nil:
		return err
	case strings.HasPrefix(s, "SUCCESS:"), strings.HasPrefix(s, "ERROR:") && strings.Contains(s, "not found"):
		return nil
	case strings.HasPrefix(s, "ERROR:"):
		return fmt.Errorf("%w: %s", errRefused, s)
	}
	return errors.New("unexpected reply to kill")
}

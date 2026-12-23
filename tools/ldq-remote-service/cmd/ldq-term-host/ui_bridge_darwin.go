//go:build darwin

package main

import (
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"com.ldq/ldq-tunnel/termhostproto"
)

func dialLocalSession(sessionID string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return dialSessionSocket(sessionID, timeout)
}

func listLocalDaemonSessions() []termhostproto.SessionMeta {
	socks := termhostproto.DiscoverSessionSockets(lookupDarwinConsoleUID())
	out := make([]termhostproto.SessionMeta, 0, len(socks))
	for _, s := range socks {
		conn, err := dialSessionSocketPath(s.Path, 400*time.Millisecond)
		if err != nil {
			// Only remove clearly stale sockets; preserve root-owned sockets that return EACCES/EPERM.
			if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
				_ = os.Remove(s.Path)
			}
			continue
		}
		_ = termhostproto.WriteJSONFrame(conn, termhostproto.MsgHello, termhostproto.HelloRequest{Action: "info"})
		var resp termhostproto.HelloResponse
		err = termhostproto.ReadJSONFrame(conn, termhostproto.MsgHelloResp, &resp)
		_ = conn.Close()
		if err == nil && resp.OK && resp.Info != nil {
			out = append(out, *resp.Info)
		}
	}
	return out
}

func listLocalShellOptions() []uiShellOption {
	userName := ""
	if u, err := user.LookupId(strconv.Itoa(os.Geteuid())); err == nil && u != nil {
		userName = u.Username
	}
	if userName == "" {
		if cid := lookupDarwinConsoleUID(); cid > 0 {
			if u, err := user.LookupId(strconv.Itoa(cid)); err == nil && u != nil {
				userName = u.Username
			}
		}
	}
	defShell := termhostproto.LookupDarwinUserShell(userName)
	raw := termhostproto.DiscoverDarwinShells(defShell)
	out := make([]uiShellOption, 0, len(raw))
	for _, s := range raw {
		out = append(out, uiShellOption{
			ID:    s.ID,
			Label: s.Label,
			Path:  s.Path,
		})
	}
	return out
}

func runServeUI(args []string) error {
	fs := flag.NewFlagSet("serve-ui", flag.ContinueOnError)
	sockPath := fs.String("socket", "", "unix domain socket path to serve")
	theme := fs.String("theme", "dark", "initial theme (dark|light)")
	focusSID := fs.String("focus-session", "", "optional session id to focus")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sp := strings.TrimSpace(*sockPath)
	if sp == "" {
		return errors.New("用法: ldq-term-host serve-ui --socket <sockPath> [--theme dark|light] [--focus-session sid]")
	}
	_ = os.Remove(sp)
	ln, err := net.Listen("unix", sp)
	if err != nil {
		return err
	}
	_ = os.Chmod(sp, 0o600)
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sp)
	}()
	if ul, ok := ln.(*net.UnixListener); ok {
		_ = ul.SetDeadline(time.Now().Add(15 * time.Second))
	}
	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	serveLocalTermUIConn(conn, "darwin", uiBridgeOpts{
		theme:          *theme,
		focusSessionID: *focusSID,
	})
	return nil
}

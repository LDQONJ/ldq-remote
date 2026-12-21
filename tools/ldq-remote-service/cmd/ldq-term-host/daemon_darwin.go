//go:build darwin

package main

import (
	"flag"
	"net"
	"os"
	"strings"

	"com.ldq/ldq-tunnel/termhostproto"
)

type darwinSessionDaemon struct {
	*sessionDaemon
	ln       net.Listener
	sockPath string
}

func (d *darwinSessionDaemon) serve() {
	go func() {
		<-d.stopCh
		_ = d.ln.Close()
	}()
	go d.readLoop()
	defer func() {
		_ = d.ln.Close()
		_ = os.Remove(d.sockPath)
	}()
	for {
		conn, err := d.ln.Accept()
		if err != nil {
			select {
			case <-d.stopCh:
				return
			default:
				continue
			}
		}
		go d.handleClient(conn)
	}
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	sessionID := fs.String("session", "", "session id")
	shellReq := fs.String("shell", "", "zsh|bash|fish|pwsh|sh")
	titleFlag := fs.String("title", "", "initial custom title")
	colsFlag := fs.Int("cols", termhostproto.DefaultCols, "cols")
	rowsFlag := fs.Int("rows", termhostproto.DefaultRows, "rows")
	cwdFlag := fs.String("cwd", "", "initial working dir")
	ownerFP := fs.String("owner-fp", "", "owner fingerprint")
	ownerName := fs.String("owner-name", "", "owner display name")
	sockDir := fs.String("sock-dir", "", "unix socket directory")
	targetUID := fs.Int("uid", -1, "target user uid (root daemon only)")
	targetGID := fs.Int("gid", -1, "target user gid (root daemon only)")
	targetUser := fs.String("user", "", "target username (root daemon only)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	sid := strings.TrimSpace(*sessionID)
	if sid == "" {
		sid = newSessionID()
	}
	cols, rows := termhostproto.ClampSize(uint16(*colsFlag), uint16(*rowsFlag))
	proc, uid, gid, err := startDarwinPTY(darwinSpawnOpts{
		SessionID: sid,
		ShellReq:  *shellReq,
		Cwd:       *cwdFlag,
		Cols:      cols,
		Rows:      rows,
		TargetUID: *targetUID,
		TargetGID: *targetGID,
		UserName:  *targetUser,
	})
	if err != nil {
		return err
	}

	ln, sockPath, err := listenSessionSocket(strings.TrimSpace(*sockDir), sid, uid, gid)
	if err != nil {
		proc.Kill()
		proc.Close()
		return err
	}

	core := newSessionDaemon(sid, "darwin", proc, *titleFlag, *ownerFP, *ownerName, cols, rows)
	d := &darwinSessionDaemon{
		sessionDaemon: core,
		ln:            ln,
		sockPath:      sockPath,
	}
	d.serve()
	return nil
}

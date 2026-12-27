package ade

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	ptyHostArg          = "pty-host"
	ptyHostDir          = "ptys"
	ptyHostRingCapacity = 4 << 20
	ptyHostWorkspaceFD  = 3
	ptyHostStatusFD     = 4
	ptyHostExitHold     = 60 * time.Second
)

const (
	ptyFrameOutput   byte = 'O'
	ptyFrameExit     byte = 'E'
	ptyFrameInput    byte = 'I'
	ptyFrameInputAck byte = 'A'
	ptyFrameResize   byte = 'R'
	ptyFrameKill     byte = 'K'
)

const (
	ptyAckOK      byte = 0
	ptyAckTimeout byte = 1
	ptyAckClosed  byte = 2
)

type ptyHostExitPayload struct {
	Code      int                `json:"code"`
	Failure   string             `json:"failure,omitempty"`
	Survivors []terminalSurvivor `json:"survivors,omitempty"`
	Scanned   bool               `json:"scanned,omitempty"`
}

type ptyInputAck struct {
	written int
	status  byte
}

var errTerminalDetached = errors.New("terminal detached for daemon restart")

type ptyHostMeta struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Session   string `json:"session,omitempty"`
	Cwd       string `json:"cwd"`
	Started   int64  `json:"started"`
	PID       int    `json:"pid"`
	Start     string `json:"start"`
	BootID    string `json:"bootId"`
	UID       int    `json:"uid"`
	Socket    string `json:"socket"`
}

type ptyHostReady struct {
	Ready   bool   `json:"ready,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Start   string `json:"start,omitempty"`
	BootID  string `json:"bootId,omitempty"`
	Failure string `json:"failure,omitempty"`
}

type ptyHostHandshakeReq struct {
	Op    string `json:"op"`
	Since int64  `json:"since,omitempty"`
}

type ptyHostHandshakeResp struct {
	OK        bool               `json:"ok"`
	Base      int64              `json:"base"`
	End       int64              `json:"end"`
	Exited    bool               `json:"exited,omitempty"`
	ExitCode  int                `json:"exitCode,omitempty"`
	Failure   string             `json:"failure,omitempty"`
	Survivors []terminalSurvivor `json:"survivors,omitempty"`
	Scanned   bool               `json:"scanned,omitempty"`
}

func linuxBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func processStartTicks(pid int) string {
	child, err := terminalChild(pid)
	if err != nil {
		return ""
	}
	return child.start
}

func processMatchesIdentity(pid int, start string) bool {
	if pid <= 1 || start == "" {
		return false
	}
	child, err := terminalChild(pid)
	return err == nil && child.start == start && child.state != 'Z'
}

// ptyRing stores the last cap bytes emitted by a PTY with a monotonic byte offset.
type ptyRing struct {
	mu      sync.Mutex
	buf     []byte
	cap     int
	base    int64
	end     int64
	exited  bool
	code    int
	failure string
	surv    []terminalSurvivor
	scanned bool
	wake    chan struct{}
}

func newPTYRing(capacity int) *ptyRing {
	return &ptyRing{
		cap:  capacity,
		wake: make(chan struct{}),
	}
}

func (r *ptyRing) append(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.cap {
		r.buf = append(r.buf[:0], p[len(p)-r.cap:]...)
		r.end += int64(len(p))
		r.base = r.end - int64(len(r.buf))
	} else {
		r.buf = append(r.buf, p...)
		r.end += int64(len(p))
		if overflow := len(r.buf) - r.cap; overflow > 0 {
			r.buf = append(r.buf[:0], r.buf[overflow:]...)
			r.base += int64(overflow)
		}
	}
	close(r.wake)
	r.wake = make(chan struct{})
}

func (r *ptyRing) finish(code int, failure string, survivors []terminalSurvivor, scanned bool) {
	r.mu.Lock()
	r.exited = true
	r.code = code
	r.failure = failure
	r.surv = survivors
	r.scanned = scanned
	close(r.wake)
	r.wake = make(chan struct{})
	r.mu.Unlock()
}

func (r *ptyRing) readFrom(offset int64) (chunk []byte, next int64, exited bool, code int, failure string, wake <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if offset < r.base {
		offset = r.base
	}
	if offset < r.end {
		start := int(offset - r.base)
		chunk = append([]byte(nil), r.buf[start:]...)
		return chunk, r.end, false, 0, "", nil
	}
	return nil, r.end, r.exited, r.code, r.failure, r.wake
}

func (r *ptyRing) snapshot() (base, end int64, exited bool, code int, failure string, surv []terminalSurvivor, scanned bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.base, r.end, r.exited, r.code, r.failure, append([]terminalSurvivor(nil), r.surv...), r.scanned
}

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

// RunPTYHost is the detached process entry point (`ez-code pty-host <sock> <cols> <rows>`)
// that owns one PTY shell and its 4 MiB ring buffer independently of the Daemon lifetime.
func RunPTYHost(args []string) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for _, fd := range []int{ptyHostWorkspaceFD, ptyHostStatusFD} {
		unix.CloseOnExec(fd)
	}
	workspace := os.NewFile(ptyHostWorkspaceFD, "pty-host workspace")
	status := os.NewFile(ptyHostStatusFD, "pty-host status")
	defer workspace.Close()
	defer status.Close()

	report := json.NewEncoder(status)
	failStart := func(reason string) int {
		_ = report.Encode(ptyHostReady{Failure: reason})
		return 125
	}
	if len(args) != 3 {
		return failStart("args")
	}
	sockPath := args[0]
	colsN, err1 := strconv.Atoi(args[1])
	rowsN, err2 := strconv.Atoi(args[2])
	if err1 != nil || err2 != nil || colsN < 2 || colsN > 512 || rowsN < 1 || rowsN > 256 {
		return failStart("size")
	}
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return failStart("subreaper")
	}
	// Ignore SIGHUP/SIGINT so Daemon terminal teardown never kills the detached host.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)

	_ = os.Remove(sockPath)
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		return failStart("listen")
	}
	defer func() {
		_ = listener.Close()
		_ = os.Remove(sockPath)
	}()
	if err := os.Chmod(sockPath, 0600); err != nil {
		return failStart("chmod")
	}

	master, slave, err := openTerminalPTY(uint16(colsN), uint16(rowsN))
	if err != nil {
		return failStart("pty")
	}
	defer master.Close()

	shellBin, shellArgs := resolveTerminalShell()
	shell := exec.Command(shellBin, shellArgs...)
	shell.Env = terminalProcessEnv()
	shell.Dir = "/proc/self/fd/" + strconv.Itoa(ptyHostWorkspaceFD)
	shell.Stdin, shell.Stdout, shell.Stderr = slave, slave, slave
	pidfd := -1
	shell.SysProcAttr = &syscall.SysProcAttr{
		Setsid:    true,
		Setctty:   true,
		Ctty:      0,
		Pdeathsig: syscall.SIGKILL,
		PidFD:     &pidfd,
	}
	if err := shell.Start(); err != nil {
		slave.Close()
		return failStart("shell")
	}
	slave.Close()
	workspace.Close()

	shellDone := make(chan struct{})
	go func() {
		_ = shell.Wait()
		close(shellDone)
	}()
	if pidfd < 0 {
		_ = shell.Process.Kill()
		<-shellDone
		_ = terminateTerminalChildren(os.Getpid())
		return failStart("pidfd")
	}
	defer unix.Close(pidfd)

	ring := newPTYRing(ptyHostRingCapacity)
	killReq := make(chan struct{}, 1)
	var killOnce sync.Once
	requestKill := func() {
		killOnce.Do(func() {
			killReq <- struct{}{}
		})
	}

	// Drain PTY output continuously into the 4 MiB ring buffer even when no Daemon is attached.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, terminalReadChunk)
		for {
			n, rerr := master.Read(buf)
			if n > 0 {
				ring.append(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Signal readiness to the spawning Daemon and close the startup pipe.
	_ = report.Encode(ptyHostReady{
		Ready:  true,
		PID:    os.Getpid(),
		Start:  processStartTicks(os.Getpid()),
		BootID: linuxBootID(),
	})
	status.Close()

	// Supervise shell lifetime & cleanup.
	exitReported := make(chan struct{})
	var exitReportedOnce sync.Once
	markExitDelivered := func() {
		exitReportedOnce.Do(func() { close(exitReported) })
	}

	hostDone := make(chan struct{})
	go func() {
		defer close(hostDone)
		var shutdownErr error
		select {
		case <-shellDone:
			// Give readDone a brief moment to hit EIO naturally after draining
			// the kernel PTY output buffer before any teardown touches master.
			select {
			case <-readDone:
			case <-time.After(300 * time.Millisecond):
			}
		case <-killReq:
			shutdownErr = stopTerminalShell(shellDone, pidfd)
			select {
			case <-readDone:
			case <-time.After(150 * time.Millisecond):
			}
		}
		code := -1
		failure := ""
		var survivors []terminalSurvivor
		scanned := false
		if shutdownErr != nil || shell.ProcessState == nil {
			failure = "cleanup"
			survivors, scanned = terminalDescendants(os.Getpid())
		} else {
			code = terminalShellExit(shell.ProcessState)
			if err := terminateTerminalChildren(os.Getpid()); err != nil {
				failure = "cleanup"
				survivors, scanned = terminalDescendants(os.Getpid())
			}
		}
		// If a child kept the slave open until terminateTerminalChildren reaped it,
		// allow readDone to finish draining the remaining buffered bytes.
		select {
		case <-readDone:
		case <-time.After(200 * time.Millisecond):
			_ = master.Close()
			<-readDone
		}
		_ = master.Close()
		ring.finish(code, failure, survivors, scanned)

		// Give an attached or shortly re-attaching Daemon time to observe exit + final bytes.
		timer := time.NewTimer(ptyHostExitHold)
		defer timer.Stop()
		select {
		case <-exitReported:
		case <-timer.C:
		}
		_ = listener.Close()
	}()

	var connMu sync.Mutex
	var activeConn net.Conn
	var writeMasterMu sync.Mutex

	serveConn := func(conn net.Conn) {
		defer conn.Close()
		connMu.Lock()
		if activeConn != nil {
			_ = activeConn.Close()
		}
		activeConn = conn
		connMu.Unlock()
		defer func() {
			connMu.Lock()
			if activeConn == conn {
				activeConn = nil
			}
			connMu.Unlock()
		}()

		br := bufio.NewReaderSize(conn, 32<<10)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req ptyHostHandshakeReq
		if err := json.Unmarshal(line, &req); err != nil {
			return
		}
		if req.Op == "kill" {
			requestKill()
			<-hostDone
			_, _, exited, code, failure, surv, scanned := ring.snapshot()
			_ = json.NewEncoder(conn).Encode(ptyHostHandshakeResp{
				OK: true, Exited: exited, ExitCode: code, Failure: failure, Survivors: surv, Scanned: scanned,
			})
			markExitDelivered()
			return
		}
		if req.Op != "attach" {
			return
		}

		base, end, exited, code, failure, surv, scanned := ring.snapshot()
		if err := json.NewEncoder(conn).Encode(ptyHostHandshakeResp{
			OK: true, Base: base, End: end, Exited: exited, ExitCode: code, Failure: failure, Survivors: surv, Scanned: scanned,
		}); err != nil {
			return
		}

		var connWriteMu sync.Mutex
		sendFrame := func(kind byte, payload []byte) error {
			connWriteMu.Lock()
			defer connWriteMu.Unlock()
			return writeFrame(conn, kind, payload)
		}

		connClosed := make(chan struct{})
		// Reader goroutine: input / resize / kill frames from Daemon.
		go func() {
			defer close(connClosed)
			for {
				kind, err := br.ReadByte()
				if err != nil {
					return
				}
				switch kind {
				case ptyFrameInput:
					var hdr [4]byte
					if _, err := io.ReadFull(br, hdr[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(hdr[:])
					if n > 1<<20 {
						return
					}
					payload := make([]byte, n)
					if _, err := io.ReadFull(br, payload); err != nil {
						return
					}
					writeMasterMu.Lock()
					_ = master.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
					nw, werr := master.Write(payload)
					_ = master.SetWriteDeadline(time.Time{})
					writeMasterMu.Unlock()
					var ack [5]byte
					binary.BigEndian.PutUint32(ack[0:4], uint32(nw))
					switch {
					case werr == nil:
						ack[4] = ptyAckOK
					case errors.Is(werr, os.ErrDeadlineExceeded):
						ack[4] = ptyAckTimeout
					default:
						ack[4] = ptyAckClosed
					}
					if err := sendFrame(ptyFrameInputAck, ack[:]); err != nil {
						return
					}
				case ptyFrameResize:
					var hdr [4]byte
					if _, err := io.ReadFull(br, hdr[:]); err != nil {
						return
					}
					if binary.BigEndian.Uint32(hdr[:]) != 4 {
						return
					}
					var sz [4]byte
					if _, err := io.ReadFull(br, sz[:]); err != nil {
						return
					}
					cols := binary.BigEndian.Uint16(sz[0:2])
					rows := binary.BigEndian.Uint16(sz[2:4])
					if cols >= 2 && cols <= 512 && rows >= 1 && rows <= 256 {
						if sc, err := master.SyscallConn(); err == nil {
							_ = sc.Control(func(fd uintptr) {
								_ = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
							})
						}
					}
				case ptyFrameKill:
					var hdr [4]byte
					_, _ = io.ReadFull(br, hdr[:])
					requestKill()
				default:
					return
				}
			}
		}()

		// Writer loop: replay from req.Since and stream live output until EOF or exit.
		cursor := req.Since
		for {
			chunk, next, isExited, exitCode, _, wake := ring.readFrom(cursor)
			if len(chunk) > 0 {
				// Split large replay chunks cleanly.
				for len(chunk) > 0 {
					step := min(len(chunk), terminalReadChunk)
					if err := sendFrame(ptyFrameOutput, chunk[:step]); err != nil {
						return
					}
					chunk = chunk[step:]
				}
				cursor = next
				continue
			}
			if isExited {
				_, _, _, finalCode, finalFailure, finalSurv, finalScanned := ring.snapshot()
				if finalCode == 0 && exitCode != 0 {
					finalCode = exitCode
				}
				payload, _ := json.Marshal(ptyHostExitPayload{
					Code:      finalCode,
					Failure:   finalFailure,
					Survivors: finalSurv,
					Scanned:   finalScanned,
				})
				_ = sendFrame(ptyFrameExit, payload)
				markExitDelivered()
				return
			}
			select {
			case <-connClosed:
				return
			case <-wake:
			}
		}
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			break
		}
		go serveConn(conn)
	}
	<-hostDone
	return 0
}

// ---------------------------------------------------------------------------
// Daemon-side client for a detached pty-host process.

type detachedPTY struct {
	id         string
	metaPath   string
	sockPath   string
	conn       net.Conn
	br         *bufio.Reader
	writeMu    sync.Mutex
	ackCh      chan ptyInputAck
	mu         sync.Mutex
	pending    []byte
	detached   bool
	killed     bool
	waitDone   chan struct{}
	waitCode   int
	waitErr    error
	survivors  []terminalSurvivor
	unknown    bool
	closeOnce  sync.Once
	finishOnce sync.Once
}

func (d *detachedPTY) setWait(code int, err error) {
	d.finishOnce.Do(func() {
		d.waitCode = code
		d.waitErr = err
		close(d.waitDone)
	})
}

func (d *detachedPTY) Read(p []byte) (int, error) {
	d.mu.Lock()
	if len(d.pending) > 0 {
		n := copy(p, d.pending)
		d.pending = d.pending[n:]
		d.mu.Unlock()
		return n, nil
	}
	d.mu.Unlock()

	for {
		kind, err := d.br.ReadByte()
		if err != nil {
			d.mu.Lock()
			det := d.detached
			d.mu.Unlock()
			if det {
				d.setWait(0, errTerminalDetached)
				return 0, errTerminalDetached
			}
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				d.setWait(-1, errTerminalClosed)
				return 0, io.EOF
			}
			d.setWait(-1, err)
			return 0, err
		}
		var hdr [4]byte
		if _, err := io.ReadFull(d.br, hdr[:]); err != nil {
			d.mu.Lock()
			det := d.detached
			d.mu.Unlock()
			if det {
				d.setWait(0, errTerminalDetached)
				return 0, errTerminalDetached
			}
			d.setWait(-1, err)
			return 0, io.EOF
		}
		val := binary.BigEndian.Uint32(hdr[:])
		switch kind {
		case ptyFrameOutput:
			if val == 0 {
				continue
			}
			if val > 2<<20 {
				d.setWait(-1, errors.New("oversized pty frame"))
				return 0, io.EOF
			}
			buf := make([]byte, val)
			if _, err := io.ReadFull(d.br, buf); err != nil {
				d.setWait(-1, err)
				return 0, io.EOF
			}
			n := copy(p, buf)
			if n < len(buf) {
				d.mu.Lock()
				d.pending = append(d.pending[:0], buf[n:]...)
				d.mu.Unlock()
			}
			return n, nil
		case ptyFrameInputAck:
			if val != 5 {
				d.setWait(-1, errors.New("invalid pty input ack frame"))
				return 0, io.EOF
			}
			var ack [5]byte
			if _, err := io.ReadFull(d.br, ack[:]); err != nil {
				d.setWait(-1, err)
				return 0, io.EOF
			}
			select {
			case d.ackCh <- ptyInputAck{written: int(binary.BigEndian.Uint32(ack[0:4])), status: ack[4]}:
			default:
			}
			continue
		case ptyFrameExit:
			if val > 1<<20 {
				d.setWait(-1, errors.New("oversized pty exit frame"))
				return 0, io.EOF
			}
			var ep ptyHostExitPayload
			if val > 0 {
				buf := make([]byte, val)
				if _, err := io.ReadFull(d.br, buf); err != nil {
					d.setWait(-1, err)
					return 0, io.EOF
				}
				if err := json.Unmarshal(buf, &ep); err != nil {
					d.setWait(-1, err)
					return 0, io.EOF
				}
			}
			_ = os.Remove(d.metaPath)
			_ = os.Remove(d.sockPath)
			if ep.Failure != "" {
				d.mu.Lock()
				d.survivors = dedupeTerminalSurvivors(ep.Survivors)
				d.unknown = !ep.Scanned
				d.mu.Unlock()
				d.setWait(ep.Code, errors.New("terminal descendant cleanup is unconfirmed"))
			} else {
				d.setWait(ep.Code, nil)
			}
			return 0, io.EOF
		default:
			d.setWait(-1, errors.New("invalid pty frame"))
			return 0, io.EOF
		}
	}
}

func (d *detachedPTY) Write(data []byte) (int, error) {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	select {
	case <-d.waitDone:
		return 0, errTerminalClosed
	default:
	}
	_ = d.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	err := writeFrame(d.conn, ptyFrameInput, data)
	_ = d.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		return 0, err
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case ack := <-d.ackCh:
		if ack.written > len(data) {
			ack.written = len(data)
		}
		switch ack.status {
		case ptyAckOK:
			return ack.written, nil
		case ptyAckTimeout:
			return ack.written, os.ErrDeadlineExceeded
		default:
			return ack.written, errTerminalClosed
		}
	case <-d.waitDone:
		return 0, errTerminalClosed
	case <-timer.C:
		return 0, os.ErrDeadlineExceeded
	}
}

func (d *detachedPTY) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("invalid terminal size")
	}
	var payload [4]byte
	binary.BigEndian.PutUint16(payload[0:2], cols)
	binary.BigEndian.PutUint16(payload[2:4], rows)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_ = d.conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	defer d.conn.SetWriteDeadline(time.Time{})
	return writeFrame(d.conn, ptyFrameResize, payload[:])
}

// Close explicitly terminates the remote shell and removes its metadata.
func (d *detachedPTY) Close() error {
	var err error
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.killed = true
		d.mu.Unlock()
		d.writeMu.Lock()
		_ = d.conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		err = writeFrame(d.conn, ptyFrameKill, nil)
		_ = d.conn.SetWriteDeadline(time.Time{})
		d.writeMu.Unlock()
		// Remove metadata eagerly once kill is requested; socket disappears when host exits.
		_ = os.Remove(d.metaPath)
	})
	return err
}

// Detach closes the Daemon's client connection without killing the shell.
func (d *detachedPTY) Detach() error {
	d.mu.Lock()
	d.detached = true
	d.mu.Unlock()
	d.setWait(0, errTerminalDetached)
	return d.conn.Close()
}

func (d *detachedPTY) Wait() (int, error) {
	<-d.waitDone
	return d.waitCode, d.waitErr
}

func (d *detachedPTY) Cleanup() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unknown {
		return errTerminalUnconfirmable
	}
	d.survivors = terminateTerminalSurvivors(d.survivors)
	if len(d.survivors) == 0 {
		return nil
	}
	names := make([]string, len(d.survivors))
	for i, survivor := range d.survivors {
		names[i] = strconv.Itoa(survivor.PID)
		if survivor.Name != "" {
			names[i] += " " + survivor.Name
		}
	}
	return fmt.Errorf("%w: 프로세스 %d개(PID %s)가 종료되지 않았습니다", errTerminalCleanup, len(d.survivors), strings.Join(names, ", "))
}

func dialDetachedPTY(meta ptyHostMeta, metaPath string, since int64) (*detachedPTY, error) {
	conn, err := net.DialTimeout("unix", meta.Socket, 3*time.Second)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	if err := json.NewEncoder(conn).Encode(ptyHostHandshakeReq{Op: "attach", Since: since}); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 64<<10)
	line, err := br.ReadBytes('\n')
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	var resp ptyHostHandshakeResp
	if err := json.Unmarshal(line, &resp); err != nil || !resp.OK {
		conn.Close()
		return nil, errors.New("pty-host attach rejected")
	}
	return &detachedPTY{
		id:        meta.ID,
		metaPath:  metaPath,
		sockPath:  meta.Socket,
		conn:      conn,
		br:        br,
		ackCh:     make(chan ptyInputAck, 1),
		waitDone:  make(chan struct{}),
		survivors: resp.Survivors,
	}, nil
}

func startDetachedWorkspacePTY(rootDir, id, project string, workspace Workspace, session, cwd string, cols, rows uint16) (terminalProcess, error) {
	if cols == 0 || rows == 0 {
		return nil, errors.New("invalid terminal size")
	}
	if !validTerminalCwd(cwd) {
		return nil, errTerminalCwd
	}
	dir := filepath.Join(rootDir, ptyHostDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	sockPath := filepath.Join(dir, id+".sock")
	metaPath := filepath.Join(dir, id+".json")
	if len(sockPath) >= 104 {
		return nil, errors.New("pty socket path too long")
	}

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	directory := root
	if cwd != "" {
		if directory, err = openTerminalDirectory(root, cwd); err != nil {
			return nil, err
		}
		defer directory.Close()
	}

	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	statusRead, statusWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer statusRead.Close()
	defer statusWrite.Close()

	cmd := exec.Command(executable, ptyHostArg, sockPath, strconv.Itoa(int(cols)), strconv.Itoa(int(rows)))
	cmd.Env = terminalProcessEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{directory, statusWrite}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	statusWrite.Close()
	// Reap child in background if it ever exits while this Daemon is still alive.
	go func() { _ = cmd.Wait() }()

	var ready ptyHostReady
	_ = statusRead.SetReadDeadline(time.Now().Add(5 * time.Second))
	decErr := json.NewDecoder(io.LimitReader(statusRead, 4096)).Decode(&ready)
	if decErr != nil || !ready.Ready {
		_ = cmd.Process.Kill()
		_ = os.Remove(sockPath)
		return nil, errors.New("detached terminal shell could not start")
	}

	meta := ptyHostMeta{
		ID:        id,
		Project:   project,
		Workspace: workspace.ID,
		Session:   session,
		Cwd:       cwd,
		Started:   time.Now().UnixMilli(),
		PID:       ready.PID,
		Start:     ready.Start,
		BootID:    ready.BootID,
		UID:       os.Getuid(),
		Socket:    sockPath,
	}
	if raw, err := json.Marshal(meta); err == nil {
		_ = writePrivateFile(metaPath, raw)
	}
	proc, err := dialDetachedPTY(meta, metaPath, 0)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = os.Remove(metaPath)
		_ = os.Remove(sockPath)
		return nil, err
	}
	return proc, nil
}

func writePrivateFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// adoptDetached scans <rootDir>/ptys/*.json on Daemon startup, validates boot ID,
// UID, PID start time, and workspace membership, and re-attaches live detached
// shells without interrupting them.
func (r *terminalRegistry) adoptDetached(rootDir string, projects []Project) int {
	dir := filepath.Join(rootDir, ptyHostDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	wsProject := map[string]string{}
	for _, p := range projects {
		for _, ws := range p.Workspaces {
			wsProject[ws.ID] = p.ID
		}
	}
	bootID := linuxBootID()
	uid := os.Getuid()
	adopted := 0

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		metaPath := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var meta ptyHostMeta
		if err := json.Unmarshal(raw, &meta); err != nil || meta.ID == "" || meta.Socket == "" {
			_ = os.Remove(metaPath)
			continue
		}
		// Stale metadata from an earlier boot, different UID, or dead host process.
		if (bootID != "" && meta.BootID != bootID) || meta.UID != uid || !processMatchesIdentity(meta.PID, meta.Start) {
			_ = os.Remove(metaPath)
			_ = os.Remove(meta.Socket)
			continue
		}
		projID, ok := wsProject[meta.Workspace]
		if !ok {
			continue
		}
		proc, err := dialDetachedPTY(meta, metaPath, 0)
		if err != nil {
			continue
		}
		r.mu.Lock()
		if r.shutdown || r.entries[meta.ID] != nil {
			r.mu.Unlock()
			_ = proc.Detach()
			continue
		}
		view := terminalView{
			ID:        meta.ID,
			Epoch:     r.epoch,
			Project:   projID,
			Workspace: meta.Workspace,
			Session:   meta.Session,
			Cwd:       meta.Cwd,
			Status:    "running",
			Started:   meta.Started,
			Detached:  true,
		}
		terminal := &terminalSession{
			view:    view,
			process: proc,
			history: r.segments.history(r.ring),
			wake:    make(chan struct{}),
			done:    make(chan struct{}),
		}
		r.entries[meta.ID] = terminal
		go terminal.run(r.finish)
		r.mu.Unlock()
		adopted++
	}
	return adopted
}

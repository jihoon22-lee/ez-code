package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A Daemon that is killed cannot end its Providers. The leader is told to
// end (Pdeathsig), but it may not, and the tools, MCP servers and language
// servers in its process group are not told at all. So every Native process
// is written down when it starts and crossed out when it has been reaped, and
// the next Daemon ends what is still written down before it starts anything.
//
// Nothing is ever chosen by name. A process is ended only if it is in a
// recorded process group, this boot, and carries the profile directory this
// Daemon gave it in its environment. The user's own OpenCode never has that.

// nativeRecordName is kept in the instance root and not in the registry: a
// registry restored by a rollback must not bring back processes of the past.
const nativeRecordName = "native-processes.json"

var (
	// How long recorded processes get to end after SIGTERM before SIGKILL,
	// and how long the kill itself may take to show.
	orphanTermWait = 3 * time.Second
	orphanKillWait = 2 * time.Second
	// procRoot and bootIDPath are variables so tests can stand in for /proc.
	procRoot   = "/proc"
	bootIDPath = "/proc/sys/kernel/random/boot_id"
)

// nativeProcess is one started Native process group.
type nativeProcess struct {
	Provider string `json:"provider"`
	Profile  string `json:"profile"`
	// The leader's PID is the process group's ID. Start is the leader's
	// start time in clock ticks since boot (field 22 of /proc/PID/stat),
	// which tells this process from a later one given the same PID.
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

type nativeRecordFile struct {
	// PIDs and start times mean nothing after a reboot.
	Boot      string          `json:"boot"`
	Processes []nativeProcess `json:"processes"`
	// Unread is nativeRecords.unread for the Daemons that follow.
	Unread bool `json:"unread,omitempty"`
}

// nativeRecords is the record of the Native processes this Daemon started.
// The Daemon opens it once it owns the instance. A context without one (unit
// tests that start a process directly) records nothing.
type nativeRecords struct {
	mu   sync.Mutex
	path string
	boot string
	list []nativeProcess
	// unread: what an earlier Daemon wrote down could not be used, so a process
	// of it may run that no one ended. Set before anything is started.
	unread bool
}

// nativeRecordsKey carries the record in the Daemon's context to wherever a
// Native process is started.
type nativeRecordsKey struct{}

func withNativeRecords(ctx context.Context, r *nativeRecords) context.Context {
	return context.WithValue(ctx, nativeRecordsKey{}, r)
}

func nativeRecordsOf(ctx context.Context) *nativeRecords {
	r, _ := ctx.Value(nativeRecordsKey{}).(*nativeRecords)
	return r
}

func bootID() string {
	raw, err := os.ReadFile(bootIDPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// procStat reads the process group and start time of a process. A process
// that has ended and only waits to be reaped counts as gone.
func procStat(pid int) (pgrp int, start string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, "", false
	}
	// The command name is in parentheses and may itself hold spaces and
	// parentheses; the fields after the last one are plain.
	at := bytes.LastIndexByte(raw, ')')
	if at < 0 {
		return 0, "", false
	}
	fields := strings.Fields(string(raw[at+1:]))
	// After the name: state, ppid, pgrp, … and starttime as the 20th.
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return 0, "", false
	}
	pgrp, err = strconv.Atoi(fields[2])
	if err != nil {
		return 0, "", false
	}
	return pgrp, fields[19], true
}

// profileMark is the environment entry every process of a Provider inherits
// from the Daemon that started it.
func profileMark(profile string) []byte {
	return []byte("XDG_RUNTIME_DIR=" + filepath.Join(profile, "runtime"))
}

func externalProfileMark(profile string) []byte {
	return []byte("EZ_CODE_PROVIDER_PROFILE=" + profile)
}

func carriesProfile(pid int, profile string) bool {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return false
	}
	mark := profileMark(profile)
	extMark := externalProfileMark(profile)
	return slices.ContainsFunc(bytes.Split(raw, []byte{0}), func(entry []byte) bool {
		return bytes.Equal(entry, mark) || bytes.Equal(entry, extMark)
	})
}

func processIDs() ([]int, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, entry := range entries {
		if pid, err := strconv.Atoi(entry.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	slices.Sort(pids)
	return pids, nil
}

// groupMembers lists the processes whose process group is pgid.
func groupMembers(pgid int) []int {
	pids, _ := processIDs()
	return slices.DeleteFunc(pids, func(pid int) bool {
		pgrp, _, ok := procStat(pid)
		return !ok || pgrp != pgid
	})
}

// profileCarriers lists the processes that carry a Provider's profile: its own,
// and all that its agents started, whatever group those are in by now.
func profileCarriers(profile string) ([]int, error) {
	pids, err := processIDs()
	return slices.DeleteFunc(pids, func(pid int) bool { return !carriesProfile(pid, profile) }), err
}

// leftCommand is a process group that works in a folder, by its leader or else
// its first process there.
type leftCommand struct {
	pid  int
	line string
}

func commandsAmong(pids []int, workspaces []Workspace) (found []leftCommand) {
	first := map[int]int{} // by process group
	for _, pid := range pids {
		directory, err := os.Readlink(filepath.Join(procRoot, strconv.Itoa(pid), "cwd"))
		// The kernel adds this to the name of a folder that was deleted since.
		before := strings.TrimSuffix(directory, " (deleted)")
		group, _, runs := procStat(pid)
		if err != nil || !runs || !insideWorkspaces(directory, workspaces) && !insideWorkspaces(before, workspaces) {
			continue
		}
		// PIDs start over when they run out: a leader can have a higher one than
		// what it started.
		if _, known := first[group]; !known || pid == group {
			first[group] = pid
		}
	}
	for _, pid := range slices.Sorted(maps.Values(first)) {
		raw, _ := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline"))
		line := strings.Join(strings.Fields(strings.ReplaceAll(string(raw), "\x00", " ")), " ")
		found = append(found, leftCommand{pid, visibleText(line)})
	}
	return found
}

func (r *nativeRecords) save() error {
	data, err := json.Marshal(nativeRecordFile{Boot: r.boot, Processes: r.list, Unread: r.unread})
	if err != nil {
		return err
	}
	return writeDurable(r.path, data)
}

// writeDurable replaces a file so that either the old or the new content is
// there after a power loss, never an empty one.
func writeDurable(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// started writes down a Native process that has just been started and
// returns its start time, which reaped needs to cross out this entry and no
// other. "" when nothing was written down. A process that could not be
// written down must not be let through its gate.
func (r *nativeRecords) started(provider, profile string, pid int) (string, error) {
	if r == nil {
		return "", nil
	}
	_, start, ok := procStat(pid)
	if !ok {
		// Gone already; there is nothing to find later.
		return "", nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, nativeProcess{Provider: provider, Profile: profile, PID: pid, Start: start})
	if err := r.save(); err != nil {
		r.list = r.list[:len(r.list)-1]
		return "", fmt.Errorf("could not record the Native process: %w", err)
	}
	return start, nil
}

// A Native process starts as a gate: the Daemon's own executable, with the
// server's environment, directory and process group, that becomes the
// server only once the Daemon has written the process down. A server
// started directly would run unrecorded until then, and a Daemon killed in
// between would leave it to nobody: Pdeathsig only asks it to end, and
// whatever it started is not told at all. A Daemon killed before it lets
// the gate through closes the go-ahead pipe, and the gate ends without
// starting anything; one killed after has written the process down, and the
// next Daemon ends it.
const nativeGateArg = "native-gate"

// nativeGateExecutable is the Daemon's own executable, whatever has become
// of the path it was started from.
const nativeGateExecutable = "/proc/self/exe"

// The gate's descriptors: the go-ahead it waits for, and where it reports a
// server it could not execute. A successful exec closes the second.
const (
	nativeGateAheadFD  = 3
	nativeGateStatusFD = 4
)

// nativeGateExecWait bounds the wait for the gate to execute the server; a
// gate that takes longer is left to the readiness wait.
const nativeGateExecWait = 10 * time.Second

// RunNativeGate is the gate of a Native process (see nativeGateArg). Its
// arguments are the server's path and its command line. It returns only
// when it does not become the server.
func RunNativeGate(command []string) int {
	if len(command) < 2 {
		return 125
	}
	unix.CloseOnExec(nativeGateStatusFD)
	ahead := os.NewFile(nativeGateAheadFD, "native gate")
	var mark [1]byte
	n, _ := io.ReadFull(ahead, mark[:])
	ahead.Close()
	if n != 1 {
		// The Daemon ended, or did not let it through.
		return 125
	}
	err := syscall.Exec(command[0], command[1:], os.Environ())
	errno, ok := err.(syscall.Errno)
	if !ok || errno == 0 {
		errno = syscall.EINVAL
	}
	status := os.NewFile(nativeGateStatusFD, "native gate status")
	_, _ = status.WriteString(strconv.Itoa(int(errno)))
	return 127
}

// nativeGate is the Daemon's side of a gate's two pipes.
type nativeGate struct {
	ahead, status *os.File
	// The gate's ends, closed here once it has them.
	theirs []*os.File
}

func newNativeGate(cmd *exec.Cmd) (*nativeGate, error) {
	aheadRead, ahead, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	status, statusWrite, err := os.Pipe()
	if err != nil {
		aheadRead.Close()
		ahead.Close()
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{aheadRead, statusWrite}
	return &nativeGate{ahead: ahead, status: status, theirs: []*os.File{aheadRead, statusWrite}}, nil
}

// started leaves the gate's ends to the gate, so that the status pipe closes
// when the gate executes the server or ends.
func (g *nativeGate) started() {
	for _, f := range g.theirs {
		f.Close()
	}
}

// open lets the gate through and returns why the server could not be
// executed, as starting it directly would have.
func (g *nativeGate) open(server string) error {
	if _, err := g.ahead.Write([]byte{1}); err != nil {
		// The gate is gone; the wait for the process tells.
		return nil
	}
	g.ahead.Close()
	_ = g.status.SetReadDeadline(time.Now().Add(nativeGateExecWait))
	raw, _ := io.ReadAll(io.LimitReader(g.status, 16))
	if len(raw) == 0 {
		return nil
	}
	errno, err := strconv.Atoi(string(raw))
	if err != nil || errno <= 0 {
		return errors.New("the Native server could not be executed")
	}
	return &os.PathError{Op: "fork/exec", Path: server, Err: syscall.Errno(errno)}
}

// close drops what is left of the Daemon's side. A gate not let through by
// then finds its go-ahead pipe closed and ends.
func (g *nativeGate) close() {
	for _, f := range append(g.theirs, g.ahead, g.status) {
		f.Close()
	}
}

// nativeStartStep, when set, is called at each step of a Native start that
// a Daemon can be killed between, with the process's PID (a variable for
// tests).
var nativeStartStep func(step string, pid int)

func nativeStep(step string, pid int) {
	if nativeStartStep != nil {
		nativeStartStep(step, pid)
	}
}

// reaped crosses out a process group whose leader was reaped after the whole
// group was killed. By then the PID is free, and another Provider started in
// the meantime may have been given it: the start time tells the two apart.
func (r *nativeRecords) reaped(pid int, start string) {
	if r == nil || start == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	before := len(r.list)
	r.list = slices.DeleteFunc(r.list, func(p nativeProcess) bool { return p.PID == pid && p.Start == start })
	if len(r.list) == before {
		return
	}
	if err := r.save(); err != nil {
		log.Printf("could not update the Native process record: %v", err)
	}
}

// lost reports whether a process of an earlier Daemon may still run because this
// one could not tell which to end.
func (r *nativeRecords) lost() bool {
	return r != nil && r.unread
}

// openNativeRecords ends what an earlier Daemon of this instance left
// running and starts this Daemon's record. The caller holds daemon.lock, so
// no other Daemon is using the record or the processes in it.
func openNativeRecords(root string) *nativeRecords {
	r := &nativeRecords{path: filepath.Join(root, nativeRecordName), boot: bootID()}
	// A Daemon killed in the middle of a write leaves its temporary file.
	if left, err := filepath.Glob(r.path + ".*"); err == nil {
		for _, name := range left {
			_ = os.Remove(name)
		}
	}
	raw, err := os.ReadFile(r.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return r
	case err != nil:
		log.Printf("could not read the Native process record, nothing is ended: %v", err)
		r.unread = true
		return r
	}
	var earlier nativeRecordFile
	if err := json.Unmarshal(raw, &earlier); err != nil {
		log.Printf("the Native process record is not readable, nothing is ended: %v", err)
		r.unread = true
	} else if r.boot == "" || earlier.Boot == "" {
		// The PIDs may be those of another boot.
		r.unread = earlier.Unread || len(earlier.Processes) > 0
	} else if earlier.Boot == r.boot {
		r.unread = earlier.Unread
		// Together: each group may take a few seconds, and the launcher is
		// waiting for this Daemon to answer.
		var ending sync.WaitGroup
		for _, p := range earlier.Processes {
			ending.Go(func() { endRecordedGroup(p) })
		}
		ending.Wait()
	}
	if err := r.save(); err != nil {
		log.Printf("could not reset the Native process record: %v", err)
	}
	return r
}

// recordedMembers returns the processes of a recorded group that are proven
// to be the ones the earlier Daemon started, each with an open pidfd.
func recordedMembers(p nativeProcess, skipped map[int]bool) map[int]int {
	found := map[int]int{}
	// A group's ID stays reserved while any member lives, so a live process
	// that holds the recorded PID with another start time means the recorded
	// group is gone and its number names somebody else's processes now.
	if _, start, ok := procStat(p.PID); ok && start != p.Start {
		if !skipped[p.PID] {
			skipped[p.PID] = true
			log.Printf("process %d is not the one recorded for %s (another start time); its group is left running", p.PID, p.Provider)
		}
		return found
	}
	for _, pid := range groupMembers(p.PID) {
		if skipped[pid] {
			continue
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			continue
		}
		// Checked with the pidfd open: whatever the checks saw is the
		// process the descriptor refers to, or the process is gone.
		pgrp, start, ok := procStat(pid)
		proven := ok && pgrp == p.PID && carriesProfile(pid, p.Profile) && (pid != p.PID || start == p.Start)
		if !proven {
			unix.Close(fd)
			if ok && pgrp == p.PID {
				skipped[pid] = true
				log.Printf("process %d is in the recorded group of %s but does not carry its profile; left running", pid, p.Provider)
			}
			continue
		}
		found[pid] = fd
	}
	return found
}

func pidfdGone(fd int, wait time.Duration) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(wait)
	for {
		left := time.Until(deadline)
		if left < 0 {
			left = 0
		}
		n, err := unix.Poll(fds, int(left.Milliseconds()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err == nil && n > 0
	}
}

// endRecordedGroup ends the processes of one recorded group: SIGTERM, then
// SIGKILL for whatever is left, each through a pidfd so a PID reused in the
// meantime is never signalled.
func endRecordedGroup(p nativeProcess) {
	skipped := map[int]bool{}
	ended := 0
	// A process may start another while it is being ended: look again until
	// a pass finds none, a few times at most.
	for pass := 0; pass < 4; pass++ {
		members := recordedMembers(p, skipped)
		if len(members) == 0 {
			break
		}
		signal := unix.SIGTERM
		wait := orphanTermWait
		if pass > 0 {
			signal, wait = unix.SIGKILL, orphanKillWait
		}
		for _, fd := range members {
			_ = unix.PidfdSendSignal(fd, signal, nil, 0)
		}
		deadline := time.Now().Add(wait)
		for pid, fd := range members {
			if pidfdGone(fd, time.Until(deadline)) {
				ended++
			} else if pass > 0 {
				log.Printf("process %d of %s did not end after SIGKILL", pid, p.Provider)
			}
			unix.Close(fd)
		}
	}
	if ended > 0 {
		log.Printf("ended %d process(es) an earlier Daemon left running for %s (group %d)", ended, p.Provider, p.PID)
	}
}

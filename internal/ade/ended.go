package ade

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// endedRecord is what a Daemon or Gateway leaves behind when it ends because
// it was told to (SIGTERM or Ctrl-C). The supervisor reads it: a role that
// was asked to end is not started again, whichever command or person asked,
// including the stop commands of releases that record no intent. A role that
// crashed, was killed or ended itself leaves nothing.
type endedRecord struct {
	PID int `json:"pid"`
	// Start and Boot tell this process from a later one with the same PID.
	Start string `json:"start"`
	Boot  string `json:"boot"`
}

// NoteEndedOnRequest writes <role>.ended.json in the instance root. Main
// calls it only after the role returned without an error once a signal had
// asked it to end, so a role that never owned the instance writes nothing.
func NoteEndedOnRequest(role string) {
	_, start, ok := procStat(os.Getpid())
	if !ok {
		return
	}
	data, err := json.Marshal(endedRecord{PID: os.Getpid(), Start: start, Boot: bootID()})
	if err == nil {
		err = writeDurable(filepath.Join(Root(), role+".ended.json"), data)
	}
	if err != nil {
		log.Printf("could not record that the %s ended on request: %v", role, err)
	}
}

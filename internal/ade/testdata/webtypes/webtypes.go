// Package webtypes is what TestWebTypesGenerator reads from a package other
// than the one that generates.
package webtypes

// Phase is how far a job got.
type Phase string

const (
	PhaseQueued Phase = "queued"
	PhaseDone   Phase = "done"
)

type Job struct {
	// Where the job is.
	Phase Phase `json:"phase"`
}

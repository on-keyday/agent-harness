package workspace

import (
	"io"

	"github.com/on-keyday/agent-harness/wsconfig"
)

// The file grammar lives in package wsconfig, which the server builds too
// (it checks a pushed workspace with Parse). These names keep this package
// the one a client imports: the grammar from there, and the value grammars
// that need package cli — Validate, ForwardIdentity, Merge — from here.
type (
	File      = wsconfig.File
	Workspace = wsconfig.Workspace
	Task      = wsconfig.Task
	Resume    = wsconfig.Resume
	Runner    = wsconfig.Runner
)

const (
	ResumeNo       = wsconfig.ResumeNo
	ResumeContinue = wsconfig.ResumeContinue
	ResumeFresh    = wsconfig.ResumeFresh
	RunnerAssigned = wsconfig.RunnerAssigned
	RunnerAny      = wsconfig.RunnerAny
)

// Parse reads a config; see wsconfig.Parse.
func Parse(r io.Reader) (*File, error) { return wsconfig.Parse(r) }

// New returns an empty file, for a first `workspace save`.
func New() *File { return wsconfig.New() }

// Block renders one workspace exactly as File.Set would write it.
func Block(ws *Workspace) []byte { return wsconfig.Block(ws) }

// ValidateResumePrompt is the grammar of a `resume-prompt` value.
func ValidateResumePrompt(v string) error { return wsconfig.ValidateResumePrompt(v) }

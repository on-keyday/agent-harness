package runner

import (
	"errors"
	"fmt"
	"strings"
)

const (
	agentTemplateArgs   = "{args}"
	agentTemplatePrompt = "{prompt}"
)

var defaultOneshotArgvTemplate = []string{agentTemplateArgs, "-p", agentTemplatePrompt}
var defaultResumeOneshotArgvTemplate = []string{agentTemplateArgs, "--continue", "-p", agentTemplatePrompt}

func buildOneshotArgs(template, resumeTemplate, extra []string, prompt string, resumeConversation bool) ([]string, error) {
	if resumeConversation {
		if len(resumeTemplate) == 0 {
			resumeTemplate = defaultResumeOneshotArgvTemplate
		}
		if err := ValidateOneshotArgvTemplate(resumeTemplate); err != nil {
			return nil, err
		}
		return expandAgentArgvTemplate(resumeTemplate, extra, prompt, false), nil
	}
	if len(template) == 0 {
		template = defaultOneshotArgvTemplate
	}
	if err := ValidateOneshotArgvTemplate(template); err != nil {
		return nil, err
	}
	return expandAgentArgvTemplate(template, extra, prompt, false), nil
}

// errPromptUnsupported: a prompt was given for a profile whose chosen
// interactive template has no {prompt} to carry it (pillar A spec, A-D3).
// Refused, never dropped. Typed into the PTY only by a profile that says so
// (InteractivePromptTyped), never as a fallback for this case.
var errPromptUnsupported = errors.New("no {prompt} in the interactive template")

// InteractivePrompt is how an interactive open hands the session's initial
// prompt to the agent.
type InteractivePrompt int

const (
	// InteractivePromptArgv fills the interactive template's {prompt} token
	// (A-D3). The zero value: every profile written before the typed form
	// existed means this.
	InteractivePromptArgv InteractivePrompt = iota
	// InteractivePromptTyped types the prompt into the agent's terminal as a
	// bracketed paste and an Enter, once the agent has turned bracketed paste
	// on (pillar A spec, A-D3 amendment 2026-12-02). For an agent whose TUI
	// has no argv form for a first turn: kiro-cli 3.8.0 takes `chat [INPUT]`
	// and its TUI drops INPUT, under --v3 and --v2 alike (measured
	// 2026-12-02). Its interactive templates then carry no {prompt}.
	InteractivePromptTyped
)

// String is the spelling --agent-interactive-prompt and the profile JSON take.
func (m InteractivePrompt) String() string {
	if m == InteractivePromptTyped {
		return "typed"
	}
	return "argv"
}

// ParseInteractivePrompt reads --agent-interactive-prompt / a profile's
// interactivePrompt. "" is argv, so a profile that predates the key keeps its
// meaning.
func ParseInteractivePrompt(s string) (InteractivePrompt, error) {
	switch s {
	case "", "argv":
		return InteractivePromptArgv, nil
	case "typed":
		return InteractivePromptTyped, nil
	}
	return 0, fmt.Errorf("interactive prompt %q: want argv or typed", s)
}

// bracketedPasteEnd ends a bracketed paste. A typed prompt holding it would
// end the paste early and turn the rest of the prompt into keystrokes: the
// wakeMarker comment's reason the wake's fixed marker may be pasted and
// arbitrary text may not without this check.
const bracketedPasteEnd = "\x1b[201~"

// errTypedPromptPasteEnd refuses a prompt a typed profile cannot paste whole.
var errTypedPromptPasteEnd = errors.New("the prompt contains ESC[201~, which would end the bracketed paste it is typed as")

// validateTypedProfile: a typed profile's interactive templates carry no
// {prompt}, since the prompt reaches the agent another way and a template
// token would hand it over twice.
func validateTypedProfile(p AgentProfile) error {
	if p.InteractivePrompt != InteractivePromptTyped {
		return nil
	}
	if hasPromptToken(p.InteractiveArgv) || hasPromptToken(p.ResumeInteractiveArgv) {
		return fmt.Errorf("interactivePrompt typed: the interactive templates must not hold %s", agentTemplatePrompt)
	}
	return nil
}

// buildInteractiveArgs builds the argv for a PTY open. template is the FRESH
// open's argv template and resumeTemplate the --resume-conversation one; both
// are optional and both default to the identity `{args}` — an agent whose
// interactive entry point is the bare binary (claude, codex, agy, a shell)
// needs neither.
//
// prompt is the session's initial prompt (A-D3): it fills the template's
// {prompt} token, and an empty prompt drops every token that holds {prompt}
// (a flag-borne `--prompt={prompt}` goes with it). A non-empty prompt with no
// {prompt} in the chosen template — the identity case included — is
// errPromptUnsupported.
//
// The fresh template exists because for a while it did not: this path returned
// the extra args with no template at all, so it was the one launch mode a
// profile could not describe, and anything a profile encoded in its argv
// templates was silently absent here. That cost a wrong-binary bug (`session
// new --agent sandbox-bash` opening Claude Code, task row still reading
// sandbox-bash) that one-shot and direct invocation could not surface.
func buildInteractiveArgs(extra, template, resumeTemplate []string, resumeConversation bool, prompt string) ([]string, error) {
	if !resumeConversation {
		if len(template) == 0 {
			if prompt != "" {
				return nil, errPromptUnsupported
			}
			return extra, nil
		}
		if err := ValidateInteractiveArgvTemplate(template); err != nil {
			return nil, err
		}
		if prompt != "" && !hasPromptToken(template) {
			return nil, errPromptUnsupported
		}
		return expandAgentArgvTemplate(template, extra, prompt, true), nil
	}
	if len(resumeTemplate) == 0 {
		if prompt != "" {
			return nil, errPromptUnsupported
		}
		return withResumeConversationArgs(extra, true), nil
	}
	if err := ValidateResumeInteractiveArgvTemplate(resumeTemplate); err != nil {
		return nil, err
	}
	if prompt != "" && !hasPromptToken(resumeTemplate) {
		return nil, errPromptUnsupported
	}
	return expandAgentArgvTemplate(resumeTemplate, extra, prompt, true), nil
}

func ValidateOneshotArgvTemplate(template []string) error {
	if len(template) == 0 {
		return nil
	}
	return validateAgentArgvTemplate(template, true)
}

// ValidateInteractiveArgvTemplate accepts the FRESH interactive template. At
// most one token may hold {prompt} — the whole token, or embedded in a flag
// such as `--prompt={prompt}` (A-D3).
func ValidateInteractiveArgvTemplate(template []string) error {
	if len(template) == 0 {
		return nil
	}
	return validateAgentArgvTemplate(template, false)
}

func ValidateResumeInteractiveArgvTemplate(template []string) error {
	if len(template) == 0 {
		return nil
	}
	return validateAgentArgvTemplate(template, false)
}

// validateAgentArgvTemplate: a oneshot template holds exactly one whole
// {prompt} token; an interactive one at most one token holding {prompt},
// whole or embedded.
func validateAgentArgvTemplate(template []string, oneshot bool) error {
	whole, holding := 0, 0
	for _, tok := range template {
		if tok == agentTemplatePrompt {
			whole++
		}
		if strings.Contains(tok, agentTemplatePrompt) {
			holding++
		}
	}
	if oneshot {
		if whole != 1 || holding != 1 {
			return fmt.Errorf("oneshot template must contain exactly one %s token", agentTemplatePrompt)
		}
		return nil
	}
	if holding > 1 {
		return fmt.Errorf("at most one token may hold %s", agentTemplatePrompt)
	}
	return nil
}

func hasPromptToken(template []string) bool {
	for _, tok := range template {
		if strings.Contains(tok, agentTemplatePrompt) {
			return true
		}
	}
	return false
}

// expandAgentArgvTemplate replaces {args} with the args and {prompt} — a whole
// token or inside one — with the prompt. With dropEmpty (an interactive open),
// an empty prompt drops every token holding {prompt}, so neither "" nor a
// bare flag reaches the agent; a oneshot keeps its historical "" argument.
//
// A template `--` directly before a whole {prompt} goes with it: it is there
// to keep a dash-leading prompt (or one that names a subcommand) from being
// parsed as an option, and with no prompt it would turn whatever follows the
// argv — a stream adapter appends its own flags — into positionals.
func expandAgentArgvTemplate(template, args []string, prompt string, dropEmpty bool) []string {
	out := make([]string, 0, len(template)+len(args)+1)
	for i, tok := range template {
		switch {
		case tok == agentTemplateArgs:
			out = append(out, args...)
		case tok == "--" && dropEmpty && prompt == "" && i+1 < len(template) && template[i+1] == agentTemplatePrompt:
			continue
		case strings.Contains(tok, agentTemplatePrompt):
			if prompt == "" && dropEmpty {
				continue
			}
			out = append(out, strings.ReplaceAll(tok, agentTemplatePrompt, prompt))
		default:
			out = append(out, tok)
		}
	}
	return out
}

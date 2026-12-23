//go:build linux

package agentloop

import "fmt"

const toolAgentSend = "agent_send"

func def(name, desc string, required []string, props map[string]propSpec) toolDef {
	return toolDef{Type: "function", Function: functionDef{Name: name, Description: desc,
		Parameters: objectSpec{Type: "object", Properties: props, Required: required}}}
}

// sandboxTools are run by the tool server.
var sandboxTools = []toolDef{
	def(toolShell, fmt.Sprintf("Run a command with bash in the working directory, inside the sandbox. "+
		"Returns its output (stdout and stderr together) and exit code. Every call is a new shell. No input is given to the command. "+
		"The command is killed after timeout_sec (default %d, at most %d).", defaultShellTimeoutSec, maxShellTimeoutSec),
		[]string{"command"}, map[string]propSpec{
			"command":     {"string", "the command line"},
			"timeout_sec": {"integer", "seconds before the command is killed"},
		}),
	def(toolRead, "Read a text file, or look at an image (PNG, JPEG, GIF, WebP).",
		[]string{"path"}, map[string]propSpec{
			"path":   {"string", "path, relative to the working directory or absolute"},
			"offset": {"integer", "first line to return, counted from 1"},
			"limit":  {"integer", "how many lines to return"},
		}),
	def(toolWrite, "Write a file whole, creating it and its directories, or replacing what it held.",
		[]string{"path", "content"}, map[string]propSpec{
			"path":    {"string", "path, relative to the working directory or absolute"},
			"content": {"string", "the file's whole content"},
		}),
	def(toolEdit, "Replace text in a file. old_text must be in the file exactly once, unless replace_all is true.",
		[]string{"path", "old_text", "new_text"}, map[string]propSpec{
			"path":        {"string", "path, relative to the working directory or absolute"},
			"old_text":    {"string", "the exact text to replace, line breaks and indentation included"},
			"new_text":    {"string", "the text to put there"},
			"replace_all": {"boolean", "replace every occurrence"},
		}),
}

// sendTool is run by the loop, on the host.
var sendTool = def(toolAgentSend, "Send a message to another agent, or to the operator, on the harness's agentboard. "+
	"Where it may go is decided by the harness server. To answer a message you were given, pass its seq as in_reply_to and leave topic out.",
	[]string{"text"}, map[string]propSpec{
		"topic":       {"string", "where to send, e.g. chat.<first 8 hex digits of the task id>, or chat.operator"},
		"text":        {"string", "the message"},
		"in_reply_to": {"integer", "seq of the message this answers"},
	})

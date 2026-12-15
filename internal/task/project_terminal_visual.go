package task

// ProjectTerminalVisualRequest is the private input from Owner terminal MCP
// to its visual worker. A base commit requests a committed tree, while an
// empty base commit requests the listed edits over the current terminal HEAD.
type ProjectTerminalVisualRequest struct {
	Files            []string                  `json:"files"`
	BaseBranch       string                    `json:"base_branch,omitempty"`
	BaseCommit       string                    `json:"base_commit,omitempty"`
	RequiredCaptures []TerminalRequiredCapture `json:"required_captures,omitempty"`
}

type TerminalRequiredCapture struct {
	Path  string `json:"path"`
	Width int    `json:"width"`
}

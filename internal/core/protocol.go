package core

// Browser actions can never configure or launch a process. ProgramPath and
// ExtensionID are accepted only for authenticated LOCAL CLI setup actions.
// Native capture reads the explicitly selected clipboard under the app's guard.
type Request struct {
	Version     int     `json:"version"`
	Action      string  `json:"action"`
	Origin      string  `json:"origin,omitempty"`
	Context     Context `json:"context"`
	Nonce       string  `json:"nonce"`
	SentAt      int64   `json:"sentAt"`
	JobID       string  `json:"jobId,omitempty"`
	CopyID      string  `json:"copyId,omitempty"`
	Confirmed   bool    `json:"confirmed,omitempty"`
	Enabled     bool    `json:"enabled,omitempty"`
	Auto        bool    `json:"auto,omitempty"`
	ProgramPath string  `json:"programPath,omitempty"`
	ExtensionID string  `json:"extensionId,omitempty"`
}
type Response struct {
	Version        int       `json:"version"`
	OK             bool      `json:"ok"`
	Message        string    `json:"message"`
	Status         string    `json:"status,omitempty"`
	JobID          string    `json:"jobId,omitempty"`
	CopyID         string    `json:"copyId,omitempty"`
	Title          string    `json:"title,omitempty"`
	Execution      Execution `json:"execution,omitempty"`
	Delivery       Delivery  `json:"delivery,omitempty"`
	Available      bool      `json:"available"`
	JobCount       int       `json:"jobCount,omitempty"`
	Running        int       `json:"running,omitempty"`
	AutoClipboard  bool      `json:"autoClipboard"`
	Paused         bool      `json:"paused"`
	StopReady      bool      `json:"stopReady"`
	PowerShellPath string    `json:"powerShellPath,omitempty"`
	PowerShellHash string    `json:"powerShellHash,omitempty"`
	ExtensionID    string    `json:"extensionId,omitempty"`
	HostRegistered bool      `json:"hostRegistered"`
}

func ResponseFor(j Job) Response {
	r := Response{Version: 1, OK: true, Message: Status(j), Status: Status(j), JobID: j.ID, Title: j.Source.Title, Execution: j.Execution, Delivery: j.Delivery, Available: j.Output.Available}
	if len(j.Copies) > 0 {
		last := j.Copies[len(j.Copies)-1]
		if last.State == Copied || last.State == Confirmed {
			r.CopyID = last.ID
		}
	}
	return r
}
func Failure(err error) Response { return Response{Version: 1, OK: false, Message: err.Error()} }
func AllowedAction(action string, browser bool) bool {
	if browser {
		switch action {
		case "capture", "check", "copy", "confirm", "rebind", "open", "auto":
			return true
		}
		return false
	}
	switch action {
	case "status", "open", "stop-all", "setup-pwsh", "setup-edge", "remove-edge":
		return true
	}
	return false
}

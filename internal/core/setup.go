package core

import (
	"errors"
	"flag"
	"io"
	"strings"
	"time"
)

// ParseSetup accepts only named, local CLI setup operations. It creates no
// executable command, approval, browser action or native-host registration by
// itself. The desktop IPC handler applies the operation under its own policy.
func ParseSetup(args []string) (Request, error) {
	if len(args) == 0 {
		return Request{}, errors.New("setup requires pwsh, edge, or remove-edge")
	}
	fs := flag.NewFlagSet("setup "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("path", "", "exact absolute installed pwsh.exe")
	extensionID := fs.String("extension-id", "", "exact Edge extension ID")
	yes := fs.Bool("yes", false, "confirm this local setup change")
	if err := fs.Parse(args[1:]); err != nil {
		return Request{}, err
	}
	if fs.NArg() != 0 || !*yes {
		return Request{}, errors.New("setup requires explicit --yes and no extra arguments")
	}
	request := Request{Version: 1, Nonce: ID(), SentAt: time.Now().UnixMilli(), Confirmed: true}
	switch args[0] {
	case "pwsh":
		if *path == "" || strings.TrimSpace(*path) != *path || *extensionID != "" {
			return Request{}, errors.New("setup pwsh requires --path with the exact PowerShell executable (and no extension ID)")
		}
		request.Action = "setup-pwsh"
		request.ProgramPath = *path
	case "edge":
		if *path != "" || len(*extensionID) != 32 || strings.Trim(*extensionID, "abcdefghijklmnop") != "" {
			return Request{}, errors.New("setup edge requires --extension-id with 32 lowercase Edge ID characters (a-p)")
		}
		request.Action = "setup-edge"
		request.ExtensionID = *extensionID
	case "remove-edge":
		if *path != "" || *extensionID != "" {
			return Request{}, errors.New("setup remove-edge accepts --yes only")
		}
		request.Action = "remove-edge"
	default:
		return Request{}, errors.New("unknown setup operation; choose pwsh, edge, or remove-edge")
	}
	return request, nil
}
